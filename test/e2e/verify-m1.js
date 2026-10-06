// End-to-end verification of the larxy M1 data plane, driven by an independent
// third-party Minecraft client implementation (node-minecraft-protocol).
//
// Using someone else's protocol code matters here: if the client and the proxy
// shared an author, a mutual misunderstanding of the wire format would cancel
// out and the test would pass while real players still could not connect.
//
// The client is pointed at real hostnames under .larxy.test and dns.lookup is
// patched to resolve them to loopback. That makes the client behave exactly like
// a real one — resolve the name, then put the name in the handshake — without
// touching the machine's hosts file.
//
// Run:  node verify-m1.js
// Assumes Paper is on 127.0.0.1:25566 and larxy listens on 127.0.0.1:25565 with a
// route for mc.larxy.test.

const dns = require('dns')

const TEST_ZONE = '.larxy.test'
const realLookup = dns.lookup
dns.lookup = function (hostname, options, cb) {
  if (typeof options === 'function') {
    cb = options
    options = {}
  }
  // Resolution must be as forgiving as DNS itself: names are case-insensitive and
  // an absolute name may carry the root-zone dot. The proxy normalises these
  // variants, so the harness has to resolve them or the proxy never sees the
  // request at all.
  const name = String(hostname).toLowerCase().replace(/\.$/, '')
  if (name === TEST_ZONE.slice(1) || name.endsWith(TEST_ZONE)) {
    // net.connect asks with all:true and expects an array of records.
    const all = options && options.all
    return process.nextTick(() => cb(
      null,
      all ? [{ address: '127.0.0.1', family: 4 }] : '127.0.0.1',
      all ? undefined : 4,
    ))
  }
  return realLookup.call(dns, hostname, options, cb)
}

const mc = require('minecraft-protocol')

const PROXY_PORT = 25565
const ROUTED_HOST = 'mc.larxy.test'
const CLIENT_VERSION = '26.1' // Paper is 26.1.2, protocol 775

let failures = 0
let checks = 0

function check(name, ok, detail) {
  checks++
  if (ok) {
    console.log(`  PASS  ${name}`)
  } else {
    failures++
    console.log(`  FAIL  ${name}${detail ? ` -- ${detail}` : ''}`)
  }
}

function ping(host, timeoutMs = 10000) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('ping timed out')), timeoutMs)
    mc.ping({ host, port: PROXY_PORT, version: CLIENT_VERSION }, (err, res) => {
      clearTimeout(timer)
      if (err) reject(err)
      else resolve(res)
    })
  })
}

// The status description is either a plain string or a chat component. Both forms
// occur in the wild, so the check must handle both.
function describe(description) {
  if (description == null) return ''
  if (typeof description === 'string') return description
  if (typeof description.text === 'string') return description.text
  if (Array.isArray(description.extra)) return description.extra.map(describe).join('')
  return JSON.stringify(description)
}

async function testStatusPassthrough() {
  console.log('\n[1] A routed hostname is proxied to the real backend')
  const res = await ping(ROUTED_HOST)
  console.log(`      version=${res.version.name} protocol=${res.version.protocol} ` +
    `players=${res.players.online}/${res.players.max}`)
  console.log(`      motd=${JSON.stringify(describe(res.description))}`)

  check('the backend MOTD reached the client through the proxy',
    describe(res.description).includes('larxy M1 test backend'),
    `got ${JSON.stringify(describe(res.description))}`)
  check('the backend protocol number was passed through (775 = MC 26.1.x)',
    res.version.protocol === 775, `got ${res.version.protocol}`)
  check('the players object came from the backend',
    res.players && res.players.max === 20, `got ${JSON.stringify(res.players)}`)
}

async function testHostNormalisation() {
  console.log('\n[2] Hostname lookup is case- and trailing-dot-insensitive')
  for (const variant of ['MC.Larxy.TEST', 'mc.larxy.test.', 'MC.larxy.TEST.']) {
    try {
      const res = await ping(variant)
      check(`"${variant}" routed to the backend`,
        describe(res.description).includes('larxy M1 test backend'),
        `motd=${JSON.stringify(describe(res.description))}`)
    } catch (err) {
      check(`"${variant}" routed to the backend`, false, err.message)
    }
  }
}

async function testUnmatchedName() {
  console.log('\n[3] An unmatched hostname gets a readable status response')
  const res = await ping('nope.larxy.test')
  const motd = describe(res.description)
  console.log(`      version=${res.version.name} protocol=${res.version.protocol} motd=${JSON.stringify(motd)}`)

  check('the proxy answered with its own message',
    motd.includes('No larxy route'), `got ${JSON.stringify(motd)}`)
  // Replying with a fixed protocol number would make the client mark the entry
  // as version-incompatible and hide the message entirely.
  check("the client's own protocol number was echoed back",
    res.version.protocol === 775, `got ${res.version.protocol}`)
}

async function testBareIPIsSilent() {
  console.log('\n[4] A bare IP gets no answer at all (anti-scanning)')
  try {
    const res = await ping('127.0.0.1', 6000)
    check('a bare IP received nothing', false, `unexpectedly got ${JSON.stringify(describe(res.description))}`)
  } catch {
    check('a bare IP received nothing', true)
  }
}

function login(username) {
  return new Promise((resolve, reject) => {
    const client = mc.createClient({
      host: ROUTED_HOST,
      port: PROXY_PORT,
      username,
      version: CLIENT_VERSION,
      auth: 'offline',
    })

    const events = []
    let settled = false

    const finish = (err, value) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      try { client.end() } catch { /* already gone */ }
      if (err) reject(err)
      else resolve(value)
    }

    const timer = setTimeout(
      () => finish(new Error(`login timed out; events: ${events.join(', ')}`)),
      25000,
    )

    client.on('connect', () => events.push('connect'))
    client.on('login', () => {
      events.push('login')
      finish(null, { events: [...events] })
    })
    client.on('error', (err) => {
      events.push(`error(${err.message})`)
      finish(err)
    })
    client.on('kick_disconnect', (packet) => {
      events.push(`kick_disconnect(${JSON.stringify(packet.reason)})`)
      finish(new Error(`kicked: ${JSON.stringify(packet.reason)}`))
    })
    client.on('end', (reason) => events.push(`end(${reason})`))
  })
}

async function testRealLogin() {
  console.log('\n[5] A real client completes the login handshake through the proxy')
  try {
    const result = await login('LarxyBot')
    console.log(`      events: ${result.events.join(' -> ')}`)
    check('the client reached the login state', result.events.includes('login'))
  } catch (err) {
    check('the client reached the login state', false, err.message)
  }
}

async function main() {
  console.log('larxy M1 end-to-end verification')
  console.log(`client: node-minecraft-protocol, version ${CLIENT_VERSION}`)

  await testStatusPassthrough()
  await testHostNormalisation()
  await testUnmatchedName()
  await testBareIPIsSilent()
  await testRealLogin()

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('verification aborted:', err)
  process.exit(1)
})
