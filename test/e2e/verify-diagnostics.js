// Verifies the configuration self-check.
//
// The checks that matter are the ones that catch a configuration which looks fine
// on the dashboard and cannot work in practice, so the test drives the states that
// produce them rather than only asserting that the endpoint answers.
//
// Usage: LARXY_PASS=<admin password> node verify-diagnostics.js

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23065'
const USER = process.env.LARXY_USER || 'admin'
const PASS = process.env.LARXY_PASS

const INSTANCE = 'e2e-diag'
const ROUTE = 'e2e-diag-route'
// Nothing listens here, and nothing ever will, so "unreachable" is deterministic.
const DEAD = '127.0.0.1:1'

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

/** The findings from the endpoint, plus a lookup by code. */
async function findings() {
  const res = await api('GET', '/api/diagnostics')
  const list = res.body?.findings ?? []
  const byCode = (code) => list.filter((f) => f.code === code)
  return { list, byCode, status: res.status }
}

/**
 * Waits for the health probe to have an opinion about the test instance.
 *
 * The route-capacity check does not need it, but the forwarding and unreachable
 * checks do, and they only produce a finding once a probe has come back.
 */
async function waitForProbe() {
  for (let i = 0; i < 60; i++) {
    const instances = await api('GET', '/api/instances')
    const found = (instances.body?.instances ?? []).find((x) => x.name === INSTANCE)
    if (found?.health?.known) return found
    await new Promise((r) => setTimeout(r, 500))
  }
  return null
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  check('the panel accepts the login', (await api('POST', '/api/auth/login', {
    username: USER,
    password: PASS,
  })).status, 200)

  console.log('\n== the endpoint answers and the listener check runs ==')
  const initial = await findings()
  check('the endpoint is available', initial.status, 200)
  // This suite's configuration binds the data plane to loopback, which is exactly
  // the mistake that produces "connection timed out" for everyone else.
  checkThat(
    'a loopback listener is reported',
    initial.byCode('listener_loopback').length === 1,
    initial.list,
  )

  console.log('\n== a route whose only instance is disabled ==')
  const created = await api('POST', '/api/instances', {
    name: INSTANCE,
    address: DEAD,
    enabled: false,
  })
  check('the instance is created disabled', created.status, 200)
  check('the route is created', (await api('POST', '/api/routes', {
    name: ROUTE,
    hosts: ['e2e-diag.larxy.test'],
    instances: [INSTANCE],
  })).status, 200)

  const disabled = await findings()
  const capacity = disabled.byCode('route_no_capacity')
  check('the route is reported as having no capacity', capacity.length, 1)
  check('it is an error, not a warning', capacity[0]?.severity, 'error')
  check('it names the route', capacity[0]?.route, ROUTE)
  checkThat('it says what to do', (capacity[0]?.advice ?? '').length > 0, capacity[0])
  // The disabled instance is not in rotation, so complaining that it is unreachable
  // would be noise about a backend nobody is being sent to.
  check(
    'the disabled instance is not also called unreachable',
    disabled.list.filter((f) => f.code === 'instance_unreachable' && f.instance === INSTANCE).length,
    0,
  )

  console.log('\n== enabling it moves the finding from capacity to reachability ==')
  check(
    'the instance is enabled',
    (await api('PUT', `/api/instances/${INSTANCE}`, { enabled: true })).status,
    200,
  )
  const probe = await waitForProbe()
  checkThat('the probe completed', probe !== null, probe)

  const enabled = await findings()
  check('the capacity error is gone', enabled.byCode('route_no_capacity').length, 0)
  const unreachable = enabled.list.filter(
    (f) => f.code === 'instance_unreachable' && f.instance === INSTANCE,
  )
  check('the instance is reported unreachable', unreachable.length, 1)
  check('that is a warning', unreachable[0]?.severity, 'warning')
  checkThat(
    'and it carries the reason',
    (unreachable[0]?.message ?? '').length > 0,
    unreachable[0],
  )

  console.log('\n== PROXY protocol plus an unreachable backend names the setting ==')
  check(
    'forwarding is set to proxy_v2',
    (await api('PUT', `/api/instances/${INSTANCE}`, { forwarding: 'proxy_v2' })).status,
    200,
  )
  await waitForProbe()

  const mismatch = (await findings()).byCode('forwarding_mismatch')
  const mine = mismatch.filter((f) => f.instance === INSTANCE)
  check('a mismatch is reported', mine.length, 1)
  check('it is an error', mine[0]?.severity, 'error')
  // Advice that does not name the setting is advice the operator already had.
  checkThat(
    'the advice names the backend setting',
    (mine[0]?.advice ?? '').includes('proxies.proxy-protocol'),
    mine[0]?.advice,
  )

  const advisory = (await findings()).byCode('proxy_v2_firewall')
  checkThat(
    'the firewall requirement is stated',
    advisory.length === 1 && advisory[0].severity === 'info',
    advisory,
  )
  checkThat(
    'and it names the instance',
    (advisory[0]?.message ?? '').includes(INSTANCE),
    advisory[0]?.message,
  )

  console.log('\n== findings are ordered most severe first ==')
  const ordered = (await findings()).list
  const rank = { error: 0, warning: 1, info: 2 }
  let previous = -1
  let sorted = true
  for (const finding of ordered) {
    const value = rank[finding.severity] ?? 3
    if (value < previous) sorted = false
    previous = value
  }
  checkThat('the list is ordered by severity', sorted, ordered.map((f) => f.severity))

  console.log('\n== clean up ==')
  await api('DELETE', `/api/routes/${ROUTE}`)
  await api('DELETE', `/api/instances/${INSTANCE}`)
  const after = await findings()
  check(
    'the test route no longer produces findings',
    after.list.filter((f) => f.route === ROUTE || f.instance === INSTANCE).length,
    0,
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-diagnostics failed:', err)
  process.exit(1)
})
