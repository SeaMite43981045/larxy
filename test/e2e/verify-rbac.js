// RBAC integration test.
//
// Everything here is checked from the outside: a real scoped account signs in and
// the API is asked what it returns. Reading the code would show that scope checks
// exist; only this shows that a scoped account cannot see or touch what it should
// not.
//
// Usage: LARXY_PASS=<admin password> node verify-rbac.js

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23065'
const ADMIN_USER = process.env.LARXY_USER || 'admin'
const ADMIN_PASS = process.env.LARXY_PASS

const ROLE = 'e2e-scoped'
const USER = 'e2e-scoped-user'
const IN_SCOPE = 'e2e-in-scope'
const OUT_OF_SCOPE = 'e2e-out-of-scope'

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

// A client with its own cookie, so two accounts can be signed in at once.
function client() {
  let cookie = ''
  return {
    async call(method, path, body) {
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
    },
  }
}

async function main() {
  if (!ADMIN_PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  const admin = client()
  const scoped = client()

  console.log('\n== administrator signs in ==')
  const login = await admin.call('POST', '/api/auth/login', {
    username: ADMIN_USER,
    password: ADMIN_PASS,
  })
  check('login succeeds', login.status, 200)
  check('holds the administrator role', login.body?.user?.role, 'admin')
  checkThat(
    'holds every permission',
    (login.body?.user?.permissions ?? []).length === 8,
    login.body?.user?.permissions,
  )
  check('is unrestricted', login.body?.user?.all_instances, true)

  console.log('\n== set up two instances, one inside the future scope ==')
  for (const name of [IN_SCOPE, OUT_OF_SCOPE]) {
    const res = await admin.call('POST', '/api/instances', { name, address: '127.0.0.1:25599' })
    checkThat(`create ${name}`, res.status === 200 || res.status === 409, res.body)
  }

  console.log('\n== create a role scoped to one instance ==')
  const roleCreate = await admin.call('POST', '/api/roles', {
    name: ROLE,
    permissions: ['dashboard.view', 'instances.view', 'instances.write', 'routes.view', 'routes.write'],
    all_instances: false,
    instances: [IN_SCOPE],
  })
  check('role created', roleCreate.status, 200)
  const role = (roleCreate.body?.roles ?? []).find((r) => r.name === ROLE)
  check('scope holds one instance', role?.instances, [IN_SCOPE])
  check('it is not built-in', role?.builtin, false)

  console.log('\n== create an account holding it ==')
  const userCreate = await admin.call('POST', '/api/users', {
    username: USER,
    password: 'e2e-scoped-password',
    role: ROLE,
  })
  check('account created', userCreate.status, 200)

  console.log('\n== the scoped account signs in ==')
  const scopedLogin = await scoped.call('POST', '/api/auth/login', {
    username: USER,
    password: 'e2e-scoped-password',
  })
  check('login succeeds', scopedLogin.status, 200)
  check('holds the scoped role', scopedLogin.body?.user?.role, ROLE)
  check('is not unrestricted', scopedLogin.body?.user?.all_instances, false)
  checkThat(
    'has no user permissions',
    !(scopedLogin.body?.user?.permissions ?? []).includes('users.view'),
    scopedLogin.body?.user?.permissions,
  )

  console.log('\n== it sees only what is in scope ==')
  const instances = await scoped.call('GET', '/api/instances')
  const names = (instances.body?.instances ?? []).map((i) => i.name)
  checkThat('the in-scope instance is visible', names.includes(IN_SCOPE), names)
  checkThat('the out-of-scope instance is not', !names.includes(OUT_OF_SCOPE), names)
  check('exactly one instance is visible', names.length, 1)

  const detail = await scoped.call('GET', `/api/instances/${OUT_OF_SCOPE}`)
  // Reported as missing rather than forbidden, so the answer does not confirm
  // that an instance outside the scope exists.
  check('asking for the out-of-scope instance is a 404', detail.status, 404)

  console.log('\n== the dashboard cannot be used to infer what is hidden ==')
  const scopedOverview = await scoped.call('GET', '/api/overview')
  const adminOverview = await admin.call('GET', '/api/overview')
  check('the scoped account counts one instance', scopedOverview.body?.instances, 1)
  checkThat(
    'the administrator counts more',
    (adminOverview.body?.instances ?? 0) > 1,
    adminOverview.body?.instances,
  )

  console.log('\n== writes outside the scope are refused ==')
  const createInstance = await scoped.call('POST', '/api/instances', {
    name: 'e2e-should-not-exist',
    address: '127.0.0.1:25599',
  })
  check('creating an instance is forbidden for a scoped account', createInstance.status, 403)

  const editOutside = await scoped.call('PUT', `/api/instances/${OUT_OF_SCOPE}`, { weight: 9 })
  check('editing an out-of-scope instance is a 404', editOutside.status, 404)

  const deleteOutside = await scoped.call('DELETE', `/api/instances/${OUT_OF_SCOPE}`)
  check('deleting an out-of-scope instance is a 404', deleteOutside.status, 404)

  const routeOutside = await scoped.call('POST', '/api/routes', {
    name: 'e2e-bad-route',
    hosts: ['e2e-bad.example.test'],
    instances: [OUT_OF_SCOPE],
  })
  check('pointing a route outside the scope is forbidden', routeOutside.status, 403)

  console.log('\n== but writes inside the scope work ==')
  const editInside = await scoped.call('PUT', `/api/instances/${IN_SCOPE}`, { weight: 3 })
  check('editing the in-scope instance succeeds', editInside.status, 200)
  check(
    'and the change is visible',
    (editInside.body?.instances ?? []).find((i) => i.name === IN_SCOPE)?.weight,
    3,
  )

  const routeInside = await scoped.call('POST', '/api/routes', {
    name: 'e2e-good-route',
    hosts: ['e2e-good.example.test'],
    instances: [IN_SCOPE],
  })
  check('creating a route inside the scope succeeds', routeInside.status, 200)

  console.log('\n== pages the role does not cover are refused ==')
  check('listing accounts is forbidden', (await scoped.call('GET', '/api/users')).status, 403)
  check('listing roles is forbidden', (await scoped.call('GET', '/api/roles')).status, 403)
  check(
    'creating an account is forbidden',
    (await scoped.call('POST', '/api/users', { username: 'x', password: 'y', role: ROLE })).status,
    403,
  )

  console.log('\n== an account cannot escalate itself ==')
  const me = await scoped.call('GET', '/api/auth/me')
  const selfId = me.body?.id
  check('own role change is refused', (await scoped.call('PUT', `/api/users/${selfId}`, { role: 'admin' })).status, 403)

  console.log('\n== the administrator cannot be locked out ==')
  const adminMe = await admin.call('GET', '/api/auth/me')
  const adminId = adminMe.body?.id
  check(
    'an administrator cannot disable itself',
    (await admin.call('PUT', `/api/users/${adminId}`, { disabled: true })).status,
    400,
  )
  check(
    'the built-in administrator role cannot be narrowed',
    (
      await admin.call('PUT', '/api/roles/admin', {
        permissions: ['dashboard.view'],
        all_instances: true,
      })
    ).status,
    400,
  )
  check(
    'a role in use cannot be deleted',
    (await admin.call('DELETE', `/api/roles/${ROLE}`)).status,
    409,
  )
  check(
    'a built-in role cannot be deleted',
    (await admin.call('DELETE', '/api/roles/viewer')).status,
    409,
  )

  console.log('\n== sampled history is filtered by the same scope ==')
  // The metrics endpoint describes every instance at once, so it is the same class
  // of leak the overview counts once were: a scoped account must not see traffic
  // for a backend it cannot see.
  const scopedMetrics = await scoped.call('GET', '/api/metrics?range=1h')
  check('the scoped account may read the history', scopedMetrics.status, 200)
  const metricsInstances = [
    ...new Set((scopedMetrics.body?.samples ?? []).map((s) => s.instance)),
  ].filter(Boolean)
  // Every named instance, not merely this suite's out-of-scope one: the seeded
  // instances and whatever else is configured are outside the scope too, and any of
  // them appearing here would be the leak.
  checkThat(
    'every instance it sees is inside its scope',
    metricsInstances.every((name) => name === IN_SCOPE),
    metricsInstances,
  )

  const adminMetrics = await admin.call('GET', '/api/metrics?range=1h')
  check('an unrestricted account may read it too', adminMetrics.status, 200)

  console.log('\n== the self-check is filtered by the same scope ==')
  // A finding names what is wrong with a backend, so one about an instance outside
  // the scope would leak both its existence and its state.
  //
  // The admin is waited for first: asserting only that the scoped account sees
  // nothing would pass just as well if the check had produced nothing at all.
  let adminFindings = []
  for (let i = 0; i < 40; i++) {
    const res = await admin.call('GET', '/api/diagnostics')
    adminFindings = res.body?.findings ?? []
    if (adminFindings.some((f) => f.instance === OUT_OF_SCOPE)) break
    await new Promise((r) => setTimeout(r, 500))
  }
  checkThat(
    'the admin sees a finding about the out-of-scope instance',
    adminFindings.some((f) => f.instance === OUT_OF_SCOPE),
    adminFindings.filter((f) => f.instance),
  )

  const scopedDiag = await scoped.call('GET', '/api/diagnostics')
  check('the scoped account may read the self-check', scopedDiag.status, 200)
  const scopedFindings = scopedDiag.body?.findings ?? []
  checkThat(
    'it sees no finding about the out-of-scope instance',
    !scopedFindings.some((f) => f.instance === OUT_OF_SCOPE),
    scopedFindings.filter((f) => f.instance),
  )
  checkThat(
    'and no finding that names a route it cannot see',
    !scopedFindings.some((f) => f.route === 'e2e-good-route'),
    scopedFindings.filter((f) => f.route),
  )

  console.log('\n== an unknown permission is refused rather than stored ==')
  check(
    'a bogus permission is a 400',
    (
      await admin.call('POST', '/api/roles', {
        name: 'e2e-bogus',
        permissions: ['instances.destroy'],
        all_instances: true,
      })
    ).status,
    400,
  )

  console.log('\n== clean up ==')
  await admin.call('DELETE', '/api/routes/e2e-good-route')
  await admin.call('DELETE', '/api/instances/e2e-should-not-exist')
  check('the account is removed', (await admin.call('DELETE', `/api/users/${selfId}`)).status, 200)
  check('then the role can be removed', (await admin.call('DELETE', `/api/roles/${ROLE}`)).status, 200)
  await admin.call('DELETE', `/api/instances/${IN_SCOPE}`)
  await admin.call('DELETE', `/api/instances/${OUT_OF_SCOPE}`)

  const after = await admin.call('GET', '/api/instances')
  const remaining = (after.body?.instances ?? []).map((i) => i.name)
  checkThat(
    'no test instances are left behind',
    !remaining.some((n) => n.startsWith('e2e-')),
    remaining,
  )

  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-rbac failed:', err)
  process.exit(1)
})
