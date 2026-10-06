// Checks that the sampler writes rows and that the API serves them.
//
// Usage: LARXY_PASS=<admin password> node verify-metrics.js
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
const PORT = Number(process.env.LARXY_PORT || 25565)
const VERSION = process.env.LARXY_MC_VERSION || '26.1'
// A hostname that exists in the seeded configuration. The fixture hosts the other
// suites create only exist while those suites run, so a ping to one of them lands on
// an unmatched route and its samples carry no instance at all.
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
    cookie =
      res.headers
        .getSetCookie()
        .map((c) => c.split(';')[0])
        .find((c) => c.startsWith('larxy_session=')) ?? ''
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

function login(host, username) {
  return new Promise((resolve) => {
    const client = mc.createClient({ host, port: PORT, username, version: VERSION, auth: 'offline' })
    client.on('error', () => {})
    setTimeout(() => {
      try {
        client.end()
      } catch {
        // Already gone.
      }
      setTimeout(resolve, 500)
    }, 1500)
  })
}

/** The summed counters over a payload's samples. */
function totals(payload) {
  const samples = payload?.samples ?? []
  return {
    connections: samples.reduce((sum, s) => sum + s.connections, 0),
    pings: samples.reduce((sum, s) => sum + s.pings, 0),
  }
}

/**
 * Waits until a sample naming an instance exists, or gives up.
 *
 * Waiting for any sample at all would return immediately on the rows an earlier run
 * left behind, and the traffic this test generated would not have been sampled yet.
 */
async function waitForSamples(range) {
  for (let i = 0; i < 120; i++) {
    const res = await api(`/api/metrics?range=${range}`)
    const samples = res.body?.samples ?? []
    if (samples.some((s) => s.instance)) return res.body
    await new Promise((r) => setTimeout(r, 1000))
  }
  return null
}

/**
 * Waits until the counters have grown by at least what the traffic should produce,
 * or gives up.
 *
 * Two things make "any growth" the wrong condition. The assertion has to be about
 * growth rather than a total, because earlier suites leave samples in the same
 * window; and waiting for only one counter to move is not enough, because the two
 * pings land in an interval the login has not finished in. Returning on the first
 * flush would then read a window that contains the pings and not the login, and
 * the connection assertion would fail on a proxy that was working.
 */
async function waitForGrowth(baseline, want) {
  let last = null
  for (let i = 0; i < 60; i++) {
    const res = await api('/api/metrics?range=1h')
    last = res
    if (res.status !== 200) {
      console.log(`        poll returned ${res.status}: ${JSON.stringify(res.body)}`)
      return null
    }
    const now = totals(res.body)
    if (
      now.connections >= baseline.connections + want.connections &&
      now.pings >= baseline.pings + want.pings
    ) {
      return res.body
    }
    await new Promise((r) => setTimeout(r, 1000))
  }
  // Say what was actually seen rather than only that nothing was.
  console.log('        gave up waiting; the last poll returned', JSON.stringify(totals(last?.body)))
  console.log('        baseline was', JSON.stringify(baseline))
  return null
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  check('the panel accepts the login', await signIn(), 200)

  console.log('\n== the sampler records traffic ==')
  // A baseline first: earlier suites leave samples in the same window, so only the
  // growth can be attributed to the traffic generated here.
  //
  // api() returns a {status, body} wrapper, so it is the body that totals() wants.
  // Passing the wrapper leaves samples undefined and makes the baseline zero, which
  // silently turns the growth check into "the window contains anything at all".
  const baseline = totals((await api('/api/metrics?range=1h')).body)

  // Both a ping and a login, so both counters have something to record.
  await ping(HOST)
  await login(HOST, 'LarxyMetrics')
  // A second ping so the ping count is unambiguous.
  await ping(HOST)

  // The interval is ten seconds, so this has to wait for a tick.
  // The two pings and the one login the traffic above should have produced. Both
  // thresholds, so a flush that caught only the pings cannot end the wait.
  const payload = await waitForGrowth(baseline, { connections: 1, pings: 2 })
  checkThat('samples appeared', payload !== null, payload)
  if (payload === null) {
    // Everything below reads the payload, so failing here has to stop rather than
    // throwing a TypeError that hides which check actually failed.
    console.log(`\n${checks - failures}/${checks} checks passed`)
    process.exit(1)
  }

  const samples = payload.samples
  const byInstance = samples.filter((s) => s.instance)
  checkThat('the samples name an instance', byInstance.length > 0, samples.slice(0, 3))

  const after = totals(payload)
  const pings = after.pings - baseline.pings
  const connections = after.connections - baseline.connections
  checkThat('the pings were counted as pings', pings >= 2, { pings, connections })
  // The discriminating check: a status ping counted as a connection would make every
  // chart show traffic no player generated.
  checkThat('the login was counted as a connection', connections >= 1, { pings, connections })
  checkThat('but the pings were not', connections < pings, { pings, connections })

  console.log('\n== the API describes what it returned ==')
  check('a 1h window is served from raw samples', payload.granularity, 'raw')
  checkThat('it reports the window it used', Boolean(payload.since) && Boolean(payload.until), {
    since: payload.since,
    until: payload.until,
  })
  checkThat(
    'the samples are chronological',
    samples.every((s, i) => i === 0 || Date.parse(samples[i - 1].at) <= Date.parse(s.at)),
    samples.map((s) => s.at),
  )

  const long = await api('/api/metrics?range=30d')
  check('a 30d window is served from hourly buckets', long.body?.granularity, 'hourly')

  console.log('\n== an unnamed range defaults, a wrong one is refused ==')
  const noRange = await api('/api/metrics')
  check('an unset range is a 200', noRange.status, 200)
  check('and defaults to an hour', noRange.body?.granularity, 'raw')
  const badRange = await api('/api/metrics?range=forever')
  check('an unknown range is a 400', badRange.status, 400)

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-metrics failed:', err)
  process.exit(1)
})
