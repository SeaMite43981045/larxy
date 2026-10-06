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

// This test owns a route rather than borrowing the seeded one, so editing the
// real configuration cannot break it and it cannot overwrite the real one.
const FIXTURE_ROUTE = 'e2e-m2'
const FIXTURE_HOST = 'e2e-m2.larxy.test'
const FIXTURE_INSTANCE = 'e2e-m2-backend'
const FIXTURE_BACKEND = process.env.LARXY_BACKEND || '127.0.0.1:25568'
const BACKEND_MOTD = process.env.LARXY_BACKEND_MOTD || 'larxy M1 test backend'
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

function checkThat(label, condition, detail) {
  checks++
  if (!condition) failures++
  console.log(`  ${condition ? 'PASS' : 'FAIL'}  ${label}`)
  if (!condition && detail !== undefined) console.log(`        actual: ${JSON.stringify(detail)}`)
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

  console.log('\n== set up the fixtures this test owns ==')
  // The instance is created rather than borrowed: pointing at whatever happens
  // to be configured would make the result depend on the operator's setup, and
  // borrowing the seeded route would overwrite it.
  const instanceCreate = await api('POST', '/api/instances', {
    name: FIXTURE_INSTANCE,
    address: FIXTURE_BACKEND,
  })
  checkThat(
    'the fixture instance exists',
    // 409 means a previous run left it behind, which is fine.
    instanceCreate.status === 200 || instanceCreate.status === 409,
    instanceCreate.body,
  )

  const routeCreate = await api('POST', '/api/routes', {
    name: FIXTURE_ROUTE,
    hosts: [FIXTURE_HOST],
    instances: [FIXTURE_INSTANCE],
  })
  checkThat(
    'the fixture route exists',
    routeCreate.status === 200 || routeCreate.status === 409,
    routeCreate.body,
  )

  // Normalised to exactly one host, so the hot-reload checks below start from a
  // known state even if a previous run left the route mid-test.
  const normalised = await api('PUT', '/api/routes/e2e-m2', {
    hosts: [FIXTURE_HOST],
    instances: [FIXTURE_INSTANCE],
  })
  check('the fixture route is normalised', normalised.status, 200)
  checkThat(
    'and maps only the fixture hostname',
    JSON.stringify(
      (normalised.body.routes ?? []).find((r) => r.name === FIXTURE_ROUTE)?.hosts,
    ) === JSON.stringify([FIXTURE_HOST]),
    (normalised.body.routes ?? []).find((r) => r.name === FIXTURE_ROUTE)?.hosts,
  )

  console.log('\n== baseline: one host routes, another does not ==')
  check('e2e-m2.larxy.test reaches the backend', await ping('e2e-m2.larxy.test'), BACKEND_MOTD)
  check('e2e-m2-new.larxy.test has no route', await ping('e2e-m2-new.larxy.test'), UNMATCHED_MOTD)

  console.log('\n== hot reload: add a hostname through the API, no restart ==')
  const added = await api('PUT', '/api/routes/e2e-m2', {
    hosts: ['e2e-m2.larxy.test', 'e2e-m2-new.larxy.test'],
  })
  check('PUT /api/routes/paper', added.status, 200)
  check(
    'the response already reports both hosts',
    JSON.stringify((added.body.routes ?? []).find((r) => r.name === FIXTURE_ROUTE)?.hosts),
    JSON.stringify(['e2e-m2.larxy.test', 'e2e-m2-new.larxy.test']),
  )
  check('the new hostname now reaches the backend', await ping('e2e-m2-new.larxy.test'), BACKEND_MOTD)

  console.log('\n== hot reload removes as well as adds ==')
  const removed = await api('PUT', '/api/routes/e2e-m2', { hosts: ['e2e-m2.larxy.test'] })
  check('PUT /api/routes/paper back to one host', removed.status, 200)
  check('the removed hostname stops routing', await ping('e2e-m2-new.larxy.test'), UNMATCHED_MOTD)
  check('the kept hostname still routes', await ping('e2e-m2.larxy.test'), BACKEND_MOTD)

  console.log('\n== disabling an instance takes it out of rotation ==')
  const disabled = await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { enabled: false })
  check('PUT the fixture instance', disabled.status, 200)
  check(
    'a route whose only instance is disabled answers with the backend-down MOTD',
    await ping('e2e-m2.larxy.test'),
    DOWN_MOTD,
  )

  const reEnabled = await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { enabled: true })
  check('re-enabling succeeds', reEnabled.status, 200)
  check('and it routes again', await ping('e2e-m2.larxy.test'), BACKEND_MOTD)

  console.log('\n== a partial update does not clobber the rest ==')
  // Known values first: asserting that something "survived" is only meaningful
  // when the test set it, rather than relying on whatever was already stored.
  // This has to come before the partial update, because the assertions read that
  // update's response — a snapshot taken at the moment it ran.
  await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, {
    maintenance: true,
    maintenance_motd: 'e2e maintenance',
  })
  const weight = await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { weight: 7 })
  check('PUT weight only', weight.status, 200)
  const fixtureView = (weight.body.instances ?? []).find((i) => i.name === FIXTURE_INSTANCE)
  check('weight changed', fixtureView?.weight, 7)
  check('address survived', fixtureView?.address, FIXTURE_BACKEND)
  check('enabled survived', fixtureView?.enabled, true)
  check('maintenance flag survived', fixtureView?.maintenance, true)
  check('maintenance MOTD survived', fixtureView?.maintenance_motd, 'e2e maintenance')
  await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { weight: 1, maintenance: false })

  console.log('\n== an invalid change is refused, and changes nothing ==')
  const badForwarding = await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { forwarding: 'velocity-modern' })
  check('a bogus forwarding mode is a 400', badForwarding.status, 400)
  const unknownTarget = await api('PUT', '/api/routes/e2e-m2', { instances: ['nope'] })
  check('a route pointing at a missing instance is a 400', unknownTarget.status, 400)
  const stillFine = await api('GET', '/api/routes')
  check(
    'the route is unchanged after both refusals',
    JSON.stringify(
      (stillFine.body.routes ?? []).find((r) => r.name === FIXTURE_ROUTE)?.instances,
    ),
    JSON.stringify([FIXTURE_INSTANCE]),
  )
  check('and it still routes', await ping('e2e-m2.larxy.test'), BACKEND_MOTD)

  console.log('\n== deleting an instance a route uses is refused ==')
  const inUse = await api('DELETE', `/api/instances/${FIXTURE_INSTANCE}`)
  check('the delete is a 409', inUse.status, 409)
  check('it names the instance', inUse.body?.instance, FIXTURE_INSTANCE)
  check(
    'it names the blocking route',
    JSON.stringify(inUse.body?.routes),
    JSON.stringify([FIXTURE_ROUTE]),
  )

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
  // Asserting on this fixture, not on the whole list: the list legitimately
  // contains whatever else the operator has configured.
  check(
    'scratch is gone',
    (deleted.body.instances ?? []).some((i) => i.name === 'scratch'),
    false,
  )

  console.log('\n== an anonymous caller cannot write ==')
  const savedCookie = cookie
  cookie = ''
  const anonymous = await api('PUT', `/api/instances/${FIXTURE_INSTANCE}`, { weight: 99 })
  check('a write without a session is rejected', anonymous.status === 401 || anonymous.status === 403, true)
  cookie = savedCookie
  const afterAnonymous = await api('GET', '/api/instances')
  check(
    'and nothing changed',
    (afterAnonymous.body.instances ?? []).find((i) => i.name === FIXTURE_INSTANCE)?.weight,
    1,
  )

  console.log('\n== clean up ==')
  const fixtureRemoved = await api('DELETE', '/api/routes/e2e-m2')
  check('the fixture route is removed', fixtureRemoved.status, 200)
  const fixtureInstanceRemoved = await api('DELETE', `/api/instances/${FIXTURE_INSTANCE}`)
  check('the fixture instance is removed', fixtureInstanceRemoved.status, 200)

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-m2 failed:', err)
  process.exit(1)
})
