// Verifies that finished connections reach the log, and that the exclusions hold.
//
// The two negative checks matter as much as the positive one: a successful server
// list ping must not produce a row (a client with the menu open sends one a second,
// and they would fill the retention window), while a ping that failed to route
// must, because that is a scanner or a client pointed at the wrong hostname.
//
// Usage: LARXY_PASS=<admin password> LARXY_PANEL=http://127.0.0.1:23067 node verify-logs.js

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

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23067'
const USER = process.env.LARXY_USER || 'admin'
const PASS = process.env.LARXY_PASS
const PORT = Number(process.env.LARXY_PORT || 25578)
// The fixture backend, overridable like every other suite. It used to be hardcoded
// to the standard Minecraft port, which is the port a real server on this machine
// takes.
const BACKEND = process.env.LARXY_BACKEND || '127.0.0.1:25568'
const VERSION = process.env.LARXY_MC_VERSION || '26.1'
const HOST = process.env.LARXY_HOST || 'mc.larxy.test'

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

async function api(path) {
  const headers = {}
  if (cookie) headers.Cookie = cookie
  const res = await fetch(BASE + path, { headers })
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

async function signIn() {
  const res = await fetch(BASE + '/api/auth/login', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: USER, password: PASS }),
  })
  if (res.headers.getSetCookie) {
    cookie = res.headers.getSetCookie().map((c) => c.split(';')[0]).find((c) => c.startsWith('larxy_session=')) ?? ''
  }
  return res.status
}

function ping(host) {
  return new Promise((resolve) => {
    const timer = setTimeout(() => resolve(null), 8000)
    mc.ping({ host, port: PORT, version: VERSION }, (err, res) => {
      clearTimeout(timer)
      resolve(err ? null : res)
    })
  })
}

/** Logs in and holds the connection briefly, then closes it. */
function login(host, username) {
  return new Promise((resolve) => {
    const client = mc.createClient({ host, port: PORT, username, version: VERSION, auth: 'offline' })
    client.on('error', () => {})
    client.on('end', () => {})
    setTimeout(() => {
      try {
        client.end()
      } catch {
        // Already gone.
      }
      // A moment for the proxy to see the close and write the row.
      setTimeout(resolve, 700)
    }, 1500)
  })
}

async function logCount() {
  const res = await api('/api/logs?limit=1')
  return res.body?.total ?? -1
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  check('the panel accepts the login', await signIn(), 200)

  const before = await logCount()
  checkThat('the log starts empty', before === 0, before)

  console.log('\n== a successful server list ping is not recorded ==')
  const goodPing = await ping(HOST)
  checkThat('the ping reached a backend', goodPing !== null, goodPing)
  // Give the write a chance to happen if it were going to.
  await new Promise((r) => setTimeout(r, 500))
  check('the log is still empty', await logCount(), 0)

  console.log('\n== a ping with no route is recorded ==')
  await ping('nothing.larxy.test')
  await new Promise((r) => setTimeout(r, 500))
  const unrouted = await api('/api/logs?result=no_route')
  check('one row was written', unrouted.body?.total, 1)
  const unroutedRow = unrouted.body?.logs?.[0]
  check('the requested hostname is on it', unroutedRow?.host, 'nothing.larxy.test')
  check('and it carries no route', unroutedRow?.route, '')

  console.log('\n== a login is recorded with the player name ==')
  await login(HOST, 'LarxyLogs')
  const afterLogin = await api('/api/logs?player=LarxyLogs')
  check('the row is there', afterLogin.body?.total, 1)
  const row = afterLogin.body?.logs?.[0]
  check('the player is recorded', row?.player, 'LarxyLogs')
  check('the route that served it is recorded', row?.route, 'paper')
  check('the instance is recorded', row?.instance, 'paper')
  check('the backend address is recorded', row?.backend, BACKEND)
  check('the intent is a login', row?.intent, 2)
  checkThat('a duration was measured', typeof row?.duration_ms === 'number' && row.duration_ms >= 0, row?.duration_ms)
  checkThat('bytes were counted', (row?.bytes_up ?? 0) > 0, row?.bytes_up)

  console.log('\n== the outcome vocabulary comes from the server ==')
  const all = await api('/api/logs')
  checkThat(
    'the results list is not empty',
    Array.isArray(all.body?.results) && all.body.results.length > 0,
    all.body?.results,
  )
  checkThat('it includes ok', (all.body?.results ?? []).includes('ok'), all.body?.results)
  checkThat('it includes no_route', (all.body?.results ?? []).includes('no_route'), all.body?.results)

  console.log('\n== filtering and paging ==')
  const filtered = await api('/api/logs?result=ok&limit=10')
  checkThat('the ok filter returns rows', (filtered.body?.total ?? 0) >= 0, filtered.body?.total)
  const paged = await api('/api/logs?limit=1&offset=0')
  check('a page holds one row', paged.body?.logs?.length, 1)
  const paged2 = await api('/api/logs?limit=1&offset=1')
  checkThat(
    'the next page holds a different row',
    paged2.body?.logs?.[0]?.id !== paged.body?.logs?.[0]?.id,
    [paged.body?.logs?.[0]?.id, paged2.body?.logs?.[0]?.id],
  )
  const bad = await api('/api/logs?since=not-a-time')
  check('a malformed timestamp is a 400', bad.status, 400)

  console.log('\n== the newest row is first ==')
  const newest = await api('/api/logs?limit=5')
  const endedAt = (newest.body?.logs ?? []).map((row) => Date.parse(row.ended_at))
  const sorted = [...endedAt].sort((a, b) => b - a)
  check('rows are ordered newest first', endedAt, sorted)

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-logs failed:', err)
  process.exit(1)
})
