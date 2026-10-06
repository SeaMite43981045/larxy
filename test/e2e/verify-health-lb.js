// Verifies that a route stops sending players to a backend the probe found
// unreachable.
//
// The route here points at two instances: the real backend, and a port with
// nothing listening. Without health awareness, round-robin would send roughly half
// the connections to the dead one and those players would get larxy's
// backend-down message. So the check is not "does a healthy instance get picked"
// but "is the dead one never picked" — which only a repeated sample can show.
//
// Usage: LARXY_PASS=<admin password> node verify-health-lb.js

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
const BACKEND_MOTD = process.env.LARXY_BACKEND_MOTD || 'larxy M1 test backend'
const DOWN_MOTD = process.env.LARXY_DOWN_MOTD || 'This backend is currently unavailable'

const HEALTHY_INSTANCE = 'e2e-lb-good'
const DEAD_INSTANCE = 'e2e-lb-dead'
const ROUTE = 'e2e-lb-route'
const HOST = 'e2e-lb.larxy.test'
// Nothing listens here, which is the point.
const DEAD_BACKEND = '127.0.0.1:35599'
const SAMPLES = 8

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

function ping(host) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`ping ${host} timed out`)), 10000)
    mc.ping({ host, port: PROXY_PORT, version: VERSION }, (err, res) => {
      clearTimeout(timer)
      if (err) return reject(err)
      resolve(flatten(res.description))
    })
  })
}

/** Waits for the probe to have an opinion about both instances. */
async function waitForProbes() {
  // Two full probe intervals, not one: an instance created just after a round
  // waits for the next, and a round lasts as long as its slowest probe.
  for (let i = 0; i < 160; i++) {
    const list = await api('GET', '/api/instances')
    const instances = list.body?.instances ?? []
    const good = instances.find((x) => x.name === HEALTHY_INSTANCE)
    const dead = instances.find((x) => x.name === DEAD_INSTANCE)
    if (good?.health?.known && good.health.healthy && dead?.health?.known && !dead.health.healthy) {
      return { good, dead }
    }
    await new Promise((r) => setTimeout(r, 250))
  }
  return null
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  const login = await api('POST', '/api/auth/login', { username: USER, password: PASS })
  check('login succeeds', login.status, 200)

  console.log('\n== a route with one reachable and one unreachable backend ==')
  for (const [name, address] of [
    [HEALTHY_INSTANCE, BACKEND],
    [DEAD_INSTANCE, DEAD_BACKEND],
  ]) {
    const res = await api('POST', '/api/instances', { name, address })
    checkThat(`create ${name}`, res.status === 200 || res.status === 409, res.body)
  }
  const route = await api('POST', '/api/routes', {
    name: ROUTE,
    hosts: [HOST],
    instances: [HEALTHY_INSTANCE, DEAD_INSTANCE],
  })
  checkThat('create the route', route.status === 200 || route.status === 409, route.body)

  console.log('\n== wait for the probe to tell them apart ==')
  const probes = await waitForProbes()
  checkThat(
    'the reachable backend is reported healthy and the other is not',
    probes !== null,
    (await api('GET', '/api/instances')).body?.instances?.map((i) => [i.name, i.health]),
  )

  console.log(`\n== ${SAMPLES} connections all reach the healthy backend ==`)
  const seen = []
  for (let i = 0; i < SAMPLES; i++) {
    seen.push(await ping(HOST))
  }
  const wentToDead = seen.filter((m) => m === DOWN_MOTD).length
  const wentToGood = seen.filter((m) => m === BACKEND_MOTD).length

  // The discriminating assertion: round-robin without health awareness would send
  // roughly half of these to the dead instance.
  check('no connection was sent to the unreachable backend', wentToDead, 0)
  check('every connection reached the healthy backend', wentToGood, SAMPLES)

  console.log('\n== an instance that has never been probed is still used ==')
  // The other half of the rule: unknown must not mean unreachable, or a restart
  // would take every route out of service until the first probe finished.
  const fresh = await api('POST', '/api/instances', {
    name: 'e2e-lb-fresh',
    address: BACKEND,
  })
  check('a new instance is created', fresh.status, 200)
  const freshHealth = (fresh.body?.instances ?? []).find((x) => x.name === 'e2e-lb-fresh')?.health
  check('it has no probe result yet', freshHealth?.known, false)

  const withFresh = await api('PUT', `/api/routes/${ROUTE}`, {
    instances: [HEALTHY_INSTANCE, 'e2e-lb-fresh'],
  })
  check('the route now has an unprobed instance', withFresh.status, 200)
  const firstAfter = await ping(HOST)
  checkThat(
    'an unprobed instance is still usable',
    firstAfter === BACKEND_MOTD || firstAfter === DOWN_MOTD,
    firstAfter,
  )
  check('and it reached a real backend', firstAfter, BACKEND_MOTD)

  console.log('\n== clean up ==')
  for (const name of [ROUTE]) {
    await api('DELETE', `/api/routes/${name}`)
  }
  for (const name of [HEALTHY_INSTANCE, DEAD_INSTANCE, 'e2e-lb-fresh']) {
    await api('DELETE', `/api/instances/${name}`)
  }
  const after = await api('GET', '/api/instances')
  checkThat(
    'no test instances are left behind',
    !(after.body?.instances ?? []).some((i) => i.name.startsWith('e2e-lb-')),
    (after.body?.instances ?? []).map((i) => i.name),
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-health-lb failed:', err)
  process.exit(1)
})
