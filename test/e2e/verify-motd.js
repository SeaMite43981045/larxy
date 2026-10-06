// Verifies the two per-instance status behaviours: a MOTD override, and
// maintenance mode.
//
// Both are answered by larxy itself rather than by forwarding the backend's
// response, so the risk is not that they do nothing — it is that they answer with
// fabricated data. The checks below therefore look at the version and population
// as well as the message: an override must change the message and nothing else.
//
// Maintenance is checked on both paths. A login that is refused must receive the
// reason, which is why the test waits for a kick rather than for a disconnect: the
// disconnect packet's shape changed in 1.20.3, and a client that cannot parse it
// reports a protocol error instead of the message.
//
// Usage: LARXY_PASS=<admin password> node verify-motd.js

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
const BACKEND = process.env.LARXY_BACKEND || '127.0.0.1:25566'

const INSTANCE = 'e2e-motd'
const ROUTE = 'e2e-motd-route'
const HOST = 'e2e-motd.larxy.test'

const OVERRIDE_MOTD = 'Overridden by larxy'
const MAINTENANCE_MOTD = 'Down for maintenance'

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

function flatten(d) {
  if (d == null) return ''
  if (typeof d === 'string') return d
  if (Array.isArray(d)) return d.map(flatten).join('')
  let out = typeof d.text === 'string' ? d.text : ''
  if (Array.isArray(d.extra)) out += d.extra.map(flatten).join('')
  return out
}

/**
 * The message out of a kick reason.
 *
 * The login disconnect carries a JSON text component, and minecraft-protocol
 * hands that string through without parsing it — its field type is a string,
 * which is itself evidence about the wire format. Parsing here also asserts
 * something worth asserting: that what larxy sent is valid JSON a client can
 * read, not a blob it would choke on.
 */
function kickText(payload) {
  if (payload == null) return ''
  // The login-state event carries the packet, so the reason is a property of it;
  // the play-state kick carries the reason directly.
  let raw = typeof payload === 'object' && 'reason' in payload ? payload.reason : payload
  if (raw == null) return ''
  if (typeof raw === 'object') return flatten(raw)
  const text = String(raw)
  try {
    const parsed = JSON.parse(text)
    return typeof parsed === 'string' ? parsed : flatten(parsed)
  } catch {
    // Not JSON at all; hand back what arrived so a mismatch is visible.
    return text
  }
}

function ping(host) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`ping ${host} timed out`)), 10000)
    mc.ping({ host, port: PROXY_PORT, version: VERSION }, (err, res) => {
      clearTimeout(timer)
      if (err) return reject(err)
      resolve(res)
    })
  })
}

/**
 * Logs in and resolves with the refusal reason, or rejects if none arrives.
 *
 * Both event names are watched because they belong to different states: a
 * refusal during login arrives as "disconnect", while "kick" is what a client
 * emits once it is in play. Listening only for "kick" made a working refusal
 * look like a timeout — the packet was arriving and parsing the whole time.
 */
function loginExpectingKick(host, username) {
  return new Promise((resolve, reject) => {
    const client = mc.createClient({
      host,
      port: PROXY_PORT,
      username,
      version: VERSION,
      auth: 'offline',
    })
    const timer = setTimeout(() => {
      try {
        client.end()
      } catch {
        // Already gone.
      }
      reject(new Error('the login was not refused with a reason'))
    }, 8000)

    const onRefusal = (reason) => {
      clearTimeout(timer)
      try {
        client.end()
      } catch {
        // Already gone.
      }
      resolve(kickText(reason))
    }
    client.on('kick', onRefusal)
    client.on('disconnect', onRefusal)
    client.on('error', (err) => {
      clearTimeout(timer)
      reject(err)
    })
  })
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  const login = await api('POST', '/api/auth/login', { username: USER, password: PASS })
  check('login succeeds', login.status, 200)

  console.log('\n== fixtures ==')
  const created = await api('POST', '/api/instances', {
    name: INSTANCE,
    address: BACKEND,
    motd_override: OVERRIDE_MOTD,
  })
  checkThat('the instance exists', created.status === 200 || created.status === 409, created.body)
  const route = await api('POST', '/api/routes', { name: ROUTE, hosts: [HOST], instances: [INSTANCE] })
  checkThat('the route exists', route.status === 200 || route.status === 409, route.body)

  // Wait for a probe so the version and population below are the backend's rather
  // than larxy's fallback.
  console.log('\n== wait for a health probe ==')
  let backendVersion = ''
  // Two full probe intervals, not one: an instance created just after a round
  // waits for the next, and a round lasts as long as its slowest probe.
  for (let i = 0; i < 160; i++) {
    const list = await api('GET', '/api/instances')
    const found = (list.body?.instances ?? []).find((x) => x.name === INSTANCE)
    if (found?.health?.known && found.health.healthy) {
      backendVersion = found.health.backend_version ?? ''
      break
    }
    await new Promise((r) => setTimeout(r, 250))
  }
  checkThat('the backend reported its version', backendVersion !== '', backendVersion)

  console.log('\n== a MOTD override changes the message and nothing else ==')
  const overridden = await ping(HOST)
  check('the message is the override', flatten(overridden.description), OVERRIDE_MOTD)
  // The whole point: the client still sees a version it can join and the real
  // population, rather than whatever larxy would have invented.
  check('the version is still the backend\'s', overridden.version?.name, backendVersion)
  checkThat(
    'the population is reported, not omitted',
    typeof overridden.players?.online === 'number' && typeof overridden.players?.max === 'number',
    overridden.players,
  )
  checkThat(
    'and the protocol is the backend\'s',
    overridden.version?.protocol > 0,
    overridden.version,
  )

  console.log('\n== maintenance refuses a login with the reason ==')
  const inMaintenance = await api('PUT', `/api/instances/${INSTANCE}`, {
    maintenance: true,
    maintenance_motd: MAINTENANCE_MOTD,
  })
  check('the instance is put into maintenance', inMaintenance.status, 200)

  // Maintenance outranks the override: an instance being worked on should say so,
  // not advertise its usual message.
  const maintenanceList = await ping(HOST)
  check('the server list shows the maintenance message', flatten(maintenanceList.description), MAINTENANCE_MOTD)

  // The reason has to survive the protocol: this is what fails if the disconnect is
  // encoded in the wrong form for the client's version.
  const reason = await loginExpectingKick(HOST, 'LarxyMaint').catch(
    (err) => `ERROR: ${err.message}`,
  )
  check('the login is refused with the maintenance message', reason, MAINTENANCE_MOTD)

  console.log('\n== leaving maintenance restores the override, with no restart ==')
  const restored = await api('PUT', `/api/instances/${INSTANCE}`, { maintenance: false })
  check('maintenance is turned off', restored.status, 200)
  const after = await ping(HOST)
  check('the override is shown again', flatten(after.description), OVERRIDE_MOTD)

  console.log('\n== clean up ==')
  await api('PUT', `/api/instances/${INSTANCE}`, { motd_override: '' })
  await api('DELETE', `/api/routes/${ROUTE}`)
  const removed = await api('DELETE', `/api/instances/${INSTANCE}`)
  check('the fixture is removed', removed.status, 200)

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-motd failed:', err)
  process.exit(1)
})
