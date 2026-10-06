// M2 integration test: configuration writes and hot reload.
//
// It goes through the real panel API and then asks the running data plane what it
// actually does, using a real third-party client instead of larxy's own code to
// read the answer. The two MOTDs make the result unambiguous:
//
//   "No larxy route for this address"  the proxy had no route for that hostname
//   the Paper backend's own MOTD       the connection was routed and forwarded
//
// So a hostname that starts unmatched and becomes matched, with no restart in
// between, is hot reload working.
//
// Usage: LARXY_PASS=<password> node verify-m2.js

const assert = require('assert')
const dns = require('dns')
const realLookup = dns.lookup

// minecraft-protocol's ping ignores fakeHost, so the hostname has to survive as
// the real connection target. Resolving every *.larxy.test to loopback lets the
// handshake carry the hostname while the socket goes to the proxy.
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
const PORT = Number(process.env.LARXY_PORT || 25565)
const VERSION = process.env.LARXY_MC_VERSION || '26.1'

const UNMATCHED_MOTD = process.env.LARXY_UNMATCHED_MOTD || 'No larxy route for this address'
const DOWN_MOTD = process.env.LARXY_DOWN_MOTD || 'This backend is currently unavailable'

let cookie = ''
let checks = 0
let failures = 0

function check(label, actual, expected) {
  checks++
  const ok = actual === expected
  if (!ok) failures++
  console.log(`  ${ok ? 'PASS' : 'FAIL'}  ${label}`)
  if (!ok) console.log(`        expected: ${JSON.stringify(expected)}\n        actual:   ${JSON.stringify(actual)}`)
}

function checkContains(label, haystack, needle) {
  checks++
  const ok = typeof haystack === 'string' && haystack.includes(needle)
  if (!ok) failures++
  console.log(`  ${ok ? 'PASS' : 'FAIL'}  ${label}`)
  if (!ok) console.log(`        expected to contain: ${JSON.stringify(needle)}\n        actual: ${JSON.stringify(haystack)}`)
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

function flattenDescription(d) {
  if (d == null) return ''
  if (typeof d === 'string') return d
  if (Array.isArray(d)) return d.map(flattenDescription).join('')
  let out = typeof d.text === 'string' ? d.text : ''
  if (Array.isArray(d.extra)) out += d.extra.map(flattenDescription).join('')
  return out
}

function ping(host) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`ping ${host} timed out`)), 10000)
    mc.ping({ host, port: PORT, version: VERSION }, (err, res) => {
      clearTimeout(timer)
      if (err) return reject(err)
      resolve(flattenDescription(res.description))
    })
  })
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  console.log('\n== sign in ==')
  const login = await api('POST', '/api/auth/login', { username: USER, password: PASS })
  check('login succeeds', login.status, 200)

  console.log('\n== the seeded configuration is live ==')
  const before = await api('GET', '/api/instances')
  check('GET /api/instances', before.status, 200)
  const names = (before.body.instances ?? []).map((i) => i.name)
  checkContains('the instance from the config file was seeded', JSON.stringify(names), 'paper')

  const routesBefore = await api('GET', '/api/routes')
  const paperRoute = (routesBefore.body.routes ?? []).find((r) => r.name === 'paper')
  check('the route from the config file was seeded', paperRoute !== undefined, true)
  check('its hostname', JSON.stringify(paperRoute?.hosts), JSON.stringify(['mc.larxy.test']))

  console.log('\n== baseline: one host routes, another does not ==')
  check('mc.larxy.test reaches the backend', await ping('mc.larxy.test'), 'larxy M1 test backend')
  check('new.larxy.test has no route', await ping('new.larxy.test'), UNMATCHED_MOTD)

  console.log('\n== hot reload: add a hostname through the API, no restart ==')
  const added = await api('PUT', '/api/routes/paper', {
    hosts: ['mc.larxy.test', 'new.larxy.test'],
  })
  check('PUT /api/routes/paper', added.status, 200)
  check(
    'the response already reports both hosts',
    JSON.stringify((added.body.routes ?? []).find((r) => r.name === 'paper')?.hosts),
    JSON.stringify(['mc.larxy.test', 'new.larxy.test']),
  )
  check('the new hostname now reaches the backend', await ping('new.larxy.test'), 'larxy M1 test backend')

  console.log('\n== hot reload removes as well as adds ==')
  const removed = await api('PUT', '/api/routes/paper', { hosts: ['mc.larxy.test'] })
  check('PUT /api/routes/paper back to one host', removed.status, 200)
  check('the removed hostname stops routing', await ping('new.larxy.test'), UNMATCHED_MOTD)
  check('the kept hostname still routes', await ping('mc.larxy.test'), 'larxy M1 test backend')

  console.log('\n== disabling an instance takes it out of rotation ==')
  const disabled = await api('PUT', '/api/instances/paper', { enabled: false })
  check('PUT /api/instances/paper', disabled.status, 200)
  check(
    'a route whose only instance is disabled answers with the backend-down MOTD',
    await ping('mc.larxy.test'),
    DOWN_MOTD,
  )

  const reEnabled = await api('PUT', '/api/instances/paper', { enabled: true })
  check('re-enabling succeeds', reEnabled.status, 200)
  check('and it routes again', await ping('mc.larxy.test'), 'larxy M1 test backend')

  console.log('\n== a partial update does not clobber the rest ==')
  const weight = await api('PUT', '/api/instances/paper', { weight: 7 })
  check('PUT weight only', weight.status, 200)
  const paper = (weight.body.instances ?? []).find((i) => i.name === 'paper')
  check('weight changed', paper?.weight, 7)
  check('address survived', paper?.address, '127.0.0.1:25566')
  check('enabled survived', paper?.enabled, true)
  check('maintenance MOTD survived', paper?.maintenance_motd, 'This server is under maintenance')
  await api('PUT', '/api/instances/paper', { weight: 1 })

  console.log('\n== an invalid change is refused, and changes nothing ==')
  const badForwarding = await api('PUT', '/api/instances/paper', { forwarding: 'velocity-modern' })
  check('a bogus forwarding mode is a 400', badForwarding.status, 400)
  const unknownTarget = await api('PUT', '/api/routes/paper', { instances: ['nope'] })
  check('a route pointing at a missing instance is a 400', unknownTarget.status, 400)
  const stillFine = await api('GET', '/api/routes')
  check(
    'the route is unchanged after both refusals',
    JSON.stringify((stillFine.body.routes ?? []).find((r) => r.name === 'paper')?.instances),
    JSON.stringify(['paper']),
  )
  check('and it still routes', await ping('mc.larxy.test'), 'larxy M1 test backend')

  console.log('\n== deleting an instance a route uses is refused ==')
  const inUse = await api('DELETE', '/api/instances/paper')
  check('the delete is a 409', inUse.status, 409)
  check('it names the instance', inUse.body?.instance, 'paper')
  check('it names the blocking route', JSON.stringify(inUse.body?.routes), JSON.stringify(['paper']))

  console.log('\n== create and delete a standalone instance ==')
  const created = await api('POST', '/api/instances', {
    name: 'scratch',
    address: '127.0.0.1:25599',
  })
  check('POST /api/instances', created.status, 200)
  const scratch = (created.body.instances ?? []).find((i) => i.name === 'scratch')
  check('defaults: enabled', scratch?.enabled, true)
  check('defaults: weight', scratch?.weight, 1)
  check('defaults: forwarding', scratch?.forwarding, 'none')
  check('it has no probes yet, so health is unknown', scratch?.health?.known, false)

  const dup = await api('POST', '/api/instances', { name: 'scratch', address: '127.0.0.1:25599' })
  check('creating a duplicate is a 409', dup.status, 409)

  const deleted = await api('DELETE', '/api/instances/scratch')
  check('DELETE /api/instances/scratch', deleted.status, 200)
  check(
    'it is gone',
    JSON.stringify((deleted.body.instances ?? []).map((i) => i.name)),
    JSON.stringify(['paper']),
  )

  console.log('\n== an anonymous caller cannot write ==')
  const savedCookie = cookie
  cookie = ''
  const anonymous = await api('PUT', '/api/instances/paper', { weight: 99 })
  check('a write without a session is rejected', anonymous.status === 401 || anonymous.status === 403, true)
  cookie = savedCookie
  const afterAnonymous = await api('GET', '/api/instances')
  check(
    'and nothing changed',
    (afterAnonymous.body.instances ?? []).find((i) => i.name === 'paper')?.weight,
    1,
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-m2 failed:', err)
  process.exit(1)
})
