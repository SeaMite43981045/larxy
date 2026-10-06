// Verifies that IP forwarding actually reaches the backend.
//
// The backend here is a socket that records the first bytes it is sent. That is
// the only way to check this: reading larxy's code shows that a PROXY header is
// written, whereas a capture shows that it is written *correctly* — right length,
// right addresses, and a handshake that still parses immediately after it.
//
// The negative control matters as much as the positive one. A backend without
// PROXY protocol enabled sees the Minecraft handshake as the first bytes, and if
// that stopped being true every unmodified server would break.
//
// Usage: LARXY_PASS=<admin password> node verify-forwarding.js

const net = require('net')
const dns = require('dns')

const realLookup = dns.lookup
dns.lookup = function (hostname, options, cb) {
  if (typeof options === 'function') {
    cb = options
    options = {}
  }
  const name = String(hostname).toLowerCase().replace(/\.$/, '')
  if (name === 'larxy.test' || name.endsWith('.larxy.test')) {
    const all = options && options.all
    return process.nextTick(() =>
      cb(null, all ? [{ address: '127.0.0.1', family: 4 }] : '127.0.0.1', all ? undefined : 4),
    )
  }
  return realLookup.call(dns, hostname, options, cb)
}

const mc = require('minecraft-protocol')

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23065'
const USER = process.env.LARXY_USER || 'admin'
const PASS = process.env.LARXY_PASS
const PROXY_PORT = Number(process.env.LARXY_PORT || 25565)
const VERSION = process.env.LARXY_MC_VERSION || '26.1'

const PROXY_INSTANCE = 'e2e-fwd-proxy'
const PLAIN_INSTANCE = 'e2e-fwd-plain'
const BUNGEE_INSTANCE = 'e2e-fwd-bungee'
const PROXY_ROUTE = 'e2e-fwd-proxy-route'
const PLAIN_ROUTE = 'e2e-fwd-plain-route'
const BUNGEE_ROUTE = 'e2e-fwd-bungee-route'
const PROXY_HOST = 'fwd-proxy.larxy.test'
const PLAIN_HOST = 'fwd-plain.larxy.test'
const BUNGEE_HOST = 'fwd-bungee.larxy.test'

const PROXY_BACKEND_PORT = 35566
const PLAIN_BACKEND_PORT = 35567
const BUNGEE_BACKEND_PORT = 35568
const BUNGEE_PLAYER = 'LarxyBungee'

const SIGNATURE = Buffer.from([0x0d, 0x0a, 0x0d, 0x0a, 0x00, 0x0d, 0x0a, 0x51, 0x55, 0x49, 0x54, 0x0a])

let cookie = ''
let checks = 0
let failures = 0

function check(label, actual, expected) {
  checks++
  const ok = JSON.stringify(actual) === JSON.stringify(expected)
  if (!ok) failures++
  console.log(`  ${ok ? 'PASS' : 'FAIL'}  ${label}`)
  if (!ok) {
    console.log(`        expected: ${JSON.stringify(expected)}`)
    console.log(`        actual:   ${JSON.stringify(actual)}`)
  }
}

function checkThat(label, condition, detail) {
  checks++
  if (!condition) failures++
  console.log(`  ${condition ? 'PASS' : 'FAIL'}  ${label}`)
  if (!condition && detail !== undefined) console.log('        ' + JSON.stringify(detail))
}

async function api(method, path, body) {
  const headers = {}
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (cookie) headers.Cookie = cookie
  const res = await fetch(BASE + path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (res.headers.getSetCookie) {
    for (const raw of res.headers.getSetCookie()) {
      const pair = raw.split(';')[0]
      if (pair.startsWith('larxy_session=')) cookie = pair
    }
  }
  const text = await res.text()
  let parsed = null
  if (text) {
    try {
      parsed = JSON.parse(text)
    } catch {
      parsed = text
    }
  }
  return { status: res.status, body: parsed }
}

/**
 * A socket that records the first bytes it receives, then closes.
 *
 * It deliberately does not speak Minecraft: the question is what larxy sends
 * first, and answering a status ping would only add noise.
 */
function captureFirstBytes(port) {
  return new Promise((resolve, reject) => {
    const server = net.createServer()
    let settled = false

    const finish = (buf) => {
      if (settled) return
      settled = true
      server.close()
      resolve(buf)
    }

    server.on('connection', (socket) => {
      const chunks = []
      socket.on('data', (data) => {
        chunks.push(data)
        // A moment, so anything written in the same burst is captured too.
        setTimeout(() => {
          socket.destroy()
          finish(Buffer.concat(chunks))
        }, 250)
      })
      socket.on('error', () => {})
    })
    server.on('error', reject)
    server.listen(port, '127.0.0.1')
  })
}

/**
 * Logs in through larxy, ignoring that the capture backend never answers.
 *
 * A status ping is not enough for BungeeCord forwarding: its fields carry the
 * player name, which only a login sends.
 */
async function loginThroughProxy(host, username) {
  return new Promise((resolve) => {
    const client = mc.createClient({
      host,
      port: PROXY_PORT,
      username,
      version: VERSION,
      auth: 'offline',
    })
    client.on('error', () => {})
    client.on('end', () => {})
    setTimeout(() => {
      try {
        client.end()
      } catch {
        // Already gone; nothing to do.
      }
      resolve()
    }, 1500)
  })
}

/** Connects through larxy, ignoring the failure the capture backend causes. */
async function dialThroughProxy(host) {
  return new Promise((resolve) => {
    mc.ping({ host, port: PROXY_PORT, version: VERSION }, () => resolve())
  })
}

/** The offset just past the handshake at the start of the buffer. */
function handshakeEnd(buf) {
  let offset = 0
  const readVarInt = () => {
    let result = 0
    let shift = 0
    for (let i = 0; i < 5; i++) {
      const byte = buf[offset++]
      result |= (byte & 0x7f) << shift
      if ((byte & 0x80) === 0) return result
      shift += 7
    }
    return null
  }
  const length = readVarInt()
  if (length === null) return null
  return offset + length
}

/** Decodes the login start frame at an offset, or null if it is not one. */
function readLoginStart(buf, offset) {
  if (offset === null || offset >= buf.length) return null
  let cursor = offset
  let length = 0
  let shift = 0
  for (let i = 0; i < 5; i++) {
    const byte = buf[cursor++]
    length |= (byte & 0x7f) << shift
    if ((byte & 0x80) === 0) break
    shift += 7
  }
  const packetId = buf[cursor++]
  if (packetId !== 0x00) return null
  const nameLength = buf[cursor++]
  const name = buf.slice(cursor, cursor + nameLength).toString('utf8')
  return { length, name }
}

/** Decodes the handshake at the start of a buffer. Returns null if it is not one. */
function readHandshake(buf) {
  let offset = 0
  const readVarInt = () => {
    let result = 0
    let shift = 0
    for (let i = 0; i < 5; i++) {
      if (offset >= buf.length) return null
      const byte = buf[offset++]
      result |= (byte & 0x7f) << shift
      if ((byte & 0x80) === 0) return result
      shift += 7
    }
    return null
  }

  const length = readVarInt()
  if (length === null || length <= 0 || offset + length > buf.length) return null
  const packetId = readVarInt()
  if (packetId !== 0x00) return null
  const protocol = readVarInt()
  if (protocol === null) return null
  const hostLength = readVarInt()
  if (hostLength === null || offset + hostLength > buf.length) return null
  const host = buf.slice(offset, offset + hostLength).toString('utf8')
  offset += hostLength
  const port = buf.readUInt16BE(offset)
  return { length, protocol, host, port }
}

const crypto = require('crypto')

/**
 * The offline-mode UUID, computed here rather than taken from larxy.
 *
 * Independent implementations agreeing is worth far more than one implementation
 * agreeing with itself: if larxy has the derivation subtly wrong, a test that
 * asked larxy what it thought the UUID should be would pass anyway.
 */
function offlineUUID(name) {
  const sum = crypto.createHash('md5').update('OfflinePlayer:' + name, 'utf8').digest()
  sum[6] = (sum[6] & 0x0f) | 0x30
  sum[8] = (sum[8] & 0x3f) | 0x80
  const hex = sum.toString('hex')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

function parseProxyV2(buf) {
  if (buf.length < 16) return null
  if (!buf.slice(0, 12).equals(SIGNATURE)) return null
  const versionCommand = buf[12]
  const family = buf[13]
  const addressLength = buf.readUInt16BE(14)
  if (buf.length < 16 + addressLength) return null

  const result = { versionCommand, family, addressLength, totalHeaderLength: 16 + addressLength }
  if (family === 0x11) {
    result.sourceIP = Array.from(buf.slice(16, 20)).join('.')
    result.destIP = Array.from(buf.slice(20, 24)).join('.')
    result.sourcePort = buf.readUInt16BE(24)
    result.destPort = buf.readUInt16BE(26)
  }
  return result
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  const login = await api('POST', '/api/auth/login', { username: USER, password: PASS })
  check('login succeeds', login.status, 200)

  console.log('\n== set up two instances: one forwarding, one not ==')
  for (const [name, port, forwarding] of [
    [PROXY_INSTANCE, PROXY_BACKEND_PORT, 'proxy_v2'],
    [PLAIN_INSTANCE, PLAIN_BACKEND_PORT, 'none'],
    [BUNGEE_INSTANCE, BUNGEE_BACKEND_PORT, 'bungee_legacy'],
  ]) {
    const res = await api('POST', '/api/instances', {
      name,
      address: `127.0.0.1:${port}`,
      forwarding,
    })
    checkThat(`create ${name} (${forwarding})`, res.status === 200 || res.status === 409, res.body)
  }
  for (const [name, host, target] of [
    [PROXY_ROUTE, PROXY_HOST, PROXY_INSTANCE],
    [PLAIN_ROUTE, PLAIN_HOST, PLAIN_INSTANCE],
    [BUNGEE_ROUTE, BUNGEE_HOST, BUNGEE_INSTANCE],
  ]) {
    const res = await api('POST', '/api/routes', { name, hosts: [host], instances: [target] })
    checkThat(`create route ${name}`, res.status === 200 || res.status === 409, res.body)
  }

  console.log('\n== proxy_v2: the header arrives before anything else ==')
  const proxyCapture = captureFirstBytes(PROXY_BACKEND_PORT)
  await dialThroughProxy(PROXY_HOST)
  const proxyBytes = await proxyCapture

  checkThat('bytes were received', proxyBytes.length > 0, proxyBytes.length)
  check('the first 12 bytes are the signature', proxyBytes.slice(0, 12).equals(SIGNATURE), true)

  const header = parseProxyV2(proxyBytes)
  checkThat('the header parses', header !== null, proxyBytes.slice(0, 32).toString('hex'))
  if (header) {
    check('version and command are v2 PROXY', header.versionCommand, 0x21)
    check('family is IPv4 over TCP', header.family, 0x11)
    check('the address block is 12 bytes', header.addressLength, 12)
    check('source address is the client', header.sourceIP, '127.0.0.1')
    check('destination address is the proxy listener', header.destIP, '127.0.0.1')
    check('destination port is the larxy listener', header.destPort, PROXY_PORT)
    checkThat(
      'source port is a real ephemeral port',
      header.sourcePort > 0 && header.sourcePort < 65536,
      header.sourcePort,
    )

    // The strongest check available: the Minecraft handshake must parse at
    // exactly the offset the header claims to end at. An off-by-one in the length
    // field would show up here and nowhere else.
    const handshake = readHandshake(proxyBytes.slice(header.totalHeaderLength))
    checkThat('the handshake follows the header intact', handshake !== null, proxyBytes.toString('hex'))
    if (handshake) {
      check('the handshake carries the requested hostname', handshake.host, PROXY_HOST)
      check('and the listener port', handshake.port, PROXY_PORT)
    }
  }

  console.log('\n== no forwarding: the handshake is the first thing sent ==')
  const plainCapture = captureFirstBytes(PLAIN_BACKEND_PORT)
  await dialThroughProxy(PLAIN_HOST)
  const plainBytes = await plainCapture

  checkThat('bytes were received', plainBytes.length > 0, plainBytes.length)
  // A backend without PROXY protocol support reads the first VarInt as a frame
  // length, so an unexpected header here would break every unmodified server.
  check(
    'no PROXY header is sent',
    plainBytes.slice(0, 12).equals(SIGNATURE),
    false,
  )
  const plainHandshake = readHandshake(plainBytes)
  checkThat('the handshake is the first thing', plainHandshake !== null, plainBytes.toString('hex'))
  if (plainHandshake) {
    check('carrying the requested hostname', plainHandshake.host, PLAIN_HOST)
  }

  console.log('\n== bungee_legacy: the address travels in the handshake ==')
  const bungeeCapture = captureFirstBytes(BUNGEE_BACKEND_PORT)
  await loginThroughProxy(BUNGEE_HOST, BUNGEE_PLAYER)
  const bungeeBytes = await bungeeCapture

  checkThat('bytes were received', bungeeBytes.length > 0, bungeeBytes.length)
  // A connection-level header belongs to proxy_v2, not to this mode, and sending
  // one would make a backend without PROXY protocol support drop the connection.
  check('no PROXY header is sent', bungeeBytes.slice(0, 12).equals(SIGNATURE), false)

  const bungeeHandshake = readHandshake(bungeeBytes)
  checkThat('the handshake parses', bungeeHandshake !== null, bungeeBytes.toString('hex'))
  if (bungeeHandshake) {
    const parts = bungeeHandshake.host.split('\u0000')
    check('the address carries four fields', parts.length, 4)
    check('the first is the hostname the client asked for', parts[0], BUNGEE_HOST)
    check('the second is the client address', parts[1], '127.0.0.1')
    check(
      'the third is the offline UUID for the name, computed independently',
      parts[2],
      offlineUUID(BUNGEE_PLAYER),
    )
    check('the fourth is an empty properties array', parts[3], '[]')
  }

  // The login start has to follow the rewritten handshake, or the backend never
  // learns who is connecting.
  const bungeeLoginStart = readLoginStart(bungeeBytes, handshakeEnd(bungeeBytes))
  checkThat('the login start is forwarded after the handshake', bungeeLoginStart !== null, bungeeBytes.toString('hex'))
  if (bungeeLoginStart) {
    check('and carries the player name', bungeeLoginStart.name, BUNGEE_PLAYER)
  }

  console.log('\n== clean up ==')
  for (const name of [PROXY_ROUTE, PLAIN_ROUTE, BUNGEE_ROUTE]) {
    await api('DELETE', `/api/routes/${name}`)
  }
  for (const name of [PROXY_INSTANCE, PLAIN_INSTANCE, 'e2e-fwd-bungee']) {
    await api('DELETE', `/api/instances/${name}`)
  }
  const after = await api('GET', '/api/instances')
  checkThat(
    'no test instances are left behind',
    !(after.body?.instances ?? []).some((i) => i.name.startsWith('e2e-fwd-')),
    (after.body?.instances ?? []).map((i) => i.name),
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-forwarding failed:', err)
  process.exit(1)
})
