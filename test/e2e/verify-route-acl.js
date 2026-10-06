// Verifies each route's own access rules.
//
// Two routes point at the same backend: one denies this machine, the other has no
// rules. That is the assertion worth making. A rule that leaked across routes would
// be worse than no rule at all, because it would be invisible from the route that
// appeared to be open — so the test checks both directions, not just that the
// restricted route refuses.
//
// The denial is also checked to be answered by larxy rather than forwarded: the
// restricted host shows larxy's denial message where the open host shows the
// backend's own MOTD, which is what proves nothing was dialled.
//
// Usage: LARXY_PASS=<admin password> node verify-route-acl.js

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

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23069'
const USER = process.env.LARXY_USER || 'admin'
const PASS = process.env.LARXY_PASS
const PORT = Number(process.env.LARXY_PORT || 25580)
const VERSION = process.env.LARXY_MC_VERSION || '26.1'

const BACKEND_MOTD = process.env.LARXY_BACKEND_MOTD || 'larxy M1 test backend'
const DENIED_MOTD = 'larxy ACL test denial'

const RESTRICTED = 'acl-restricted'
const OPEN = 'acl-open'
const RESTRICTED_HOST = 'restricted.larxy.test'
const OPEN_HOST = 'open.larxy.test'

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
    mc.ping({ host, port: PORT, version: VERSION }, (err, res) => {
      clearTimeout(timer)
      if (err) return reject(err)
      resolve(flatten(res.description))
    })
  })
}

/** Logs in and resolves with how it ended: the refusal text, or a marker. */
function login(host, username) {
  return new Promise((resolve) => {
    const client = mc.createClient({ host, port: PORT, username, version: VERSION, auth: 'offline' })
    let settled = false
    const finish = (outcome) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      try {
        client.end()
      } catch {
        // Already gone.
      }
      resolve(outcome)
    }
    const timer = setTimeout(() => finish('reached the backend'), 5000)

    const onRefusal = (payload) => {
      let raw = payload && typeof payload === 'object' && 'reason' in payload ? payload.reason : payload
      if (raw && typeof raw === 'object') raw = raw.text ?? JSON.stringify(raw)
      let text = String(raw ?? '')
      try {
        const parsed = JSON.parse(text)
        text = typeof parsed === 'string' ? parsed : (parsed.text ?? text)
      } catch {
        // Not JSON; the library handed the string through.
      }
      finish(text)
    }
    client.on('kick', onRefusal)
    client.on('disconnect', onRefusal)
    client.on('error', (err) => finish('error: ' + err.message))
  })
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

  console.log('\n== one route denies this machine, the other has no rules ==')
  const restricted = await api('POST', '/api/routes', {
    name: RESTRICTED,
    hosts: [RESTRICTED_HOST],
    instances: ['paper'],
    access: { deny_ips: ['127.0.0.1'] },
  })
  check('the restricted route is created', restricted.status, 200)
  const open = await api('POST', '/api/routes', {
    name: OPEN,
    hosts: [OPEN_HOST],
    instances: ['paper'],
  })
  check('the open route is created', open.status, 200)

  console.log('\n== a denied status ping is answered by larxy, not forwarded ==')
  check('the restricted host shows the denial', await ping(RESTRICTED_HOST), DENIED_MOTD)

  console.log('\n== and the rule does not reach the other route ==')
  // The discriminating check. If the rule leaked, this would show the denial too.
  check('the open host shows the backend', await ping(OPEN_HOST), BACKEND_MOTD)

  console.log('\n== a denied login is refused with the same text ==')
  check('the login is refused', await login(RESTRICTED_HOST, 'AclDenied'), DENIED_MOTD)

  console.log('\n== while the open route still admits the same client ==')
  const admitted = await login(OPEN_HOST, 'AclAllowed')
  checkThat('the open login is not refused', admitted !== DENIED_MOTD, admitted)

  console.log('\n== the route view carries the rules back ==')
  const list = await api('GET', '/api/routes')
  const restrictedView = (list.body?.routes ?? []).find((r) => r.name === RESTRICTED)
  check('the deny list is returned', restrictedView?.access?.deny_ips, ['127.0.0.1'])
  const openView = (list.body?.routes ?? []).find((r) => r.name === OPEN)
  checkThat(
    'the open route has none',
    (openView?.access?.deny_ips ?? []).length === 0,
    openView?.access,
  )

  console.log('\n== rules can be edited, and an empty list clears them ==')
  const cleared = await api('PUT', `/api/routes/${RESTRICTED}`, { access: { deny_ips: [] } })
  check('the update succeeds', cleared.status, 200)
  await new Promise((r) => setTimeout(r, 300))
  check('the host is reachable again', await ping(RESTRICTED_HOST), BACKEND_MOTD)

  const restored = await api('PUT', `/api/routes/${RESTRICTED}`, { access: { deny_ips: ['127.0.0.1'] } })
  check('and the rule can be put back', restored.status, 200)
  await new Promise((r) => setTimeout(r, 300))
  check('the denial is in force again', await ping(RESTRICTED_HOST), DENIED_MOTD)

  console.log('\n== an unparseable rule is refused where it is written ==')
  const bad = await api('PUT', `/api/routes/${RESTRICTED}`, {
    access: { deny_ips: ['not-an-address'] },
  })
  check('an invalid address is a 400', bad.status, 400)
  // And it was refused before anything was written, so the working rule survives.
  await new Promise((r) => setTimeout(r, 300))
  check('the previous rule still applies', await ping(RESTRICTED_HOST), DENIED_MOTD)

  console.log('\n== a rule on one list does not disturb the others ==')
  const partial = await api('PUT', `/api/routes/${RESTRICTED}`, {
    access: { deny_names: ['AclDeniedName'] },
  })
  check('a partial update succeeds', partial.status, 200)
  const after = (await api('GET', '/api/routes')).body?.routes?.find((r) => r.name === RESTRICTED)
  check('the address rule survived it', after?.access?.deny_ips, ['127.0.0.1'])
  check('and the name rule was added', after?.access?.deny_names, ['AclDeniedName'])

  console.log('\n== a denied name is refused on its route only ==')
  check('the name is refused here', await login(RESTRICTED_HOST, 'AclDeniedName'), DENIED_MOTD)
  const elsewhere = await login(OPEN_HOST, 'AclDeniedName')
  checkThat('but not on the open route', elsewhere !== DENIED_MOTD, elsewhere)

  console.log('\n== clean up ==')
  await api('DELETE', `/api/routes/${RESTRICTED}`)
  await api('DELETE', `/api/routes/${OPEN}`)
  const left = (await api('GET', '/api/routes')).body?.routes ?? []
  checkThat(
    'no test routes are left behind',
    !left.some((r) => r.name.startsWith('acl-')),
    left.map((r) => r.name),
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-route-acl failed:', err)
  process.exit(1)
})
