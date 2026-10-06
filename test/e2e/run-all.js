// Runs every end-to-end suite, each against a larxy instance configured for it.
//
// Why this exists: the suites fall into groups that need different listeners, panel
// ports and database contents, and `npm run verify` used to run one stale M1 suite.
// A green result therefore meant "the one suite that still ran passed", which is not
// the same thing as "everything passed" — and one suite could not run at all because
// its configuration was never committed.
//
// Each group gets a throwaway database, so a run is reproducible from a clean
// checkout and never touches the database a developer is working with. The first
// group would otherwise run against whatever state that database happened to hold.
//
// Usage:  node run-all.js
//         LARXY_PASS=... node run-all.js      # not needed; each group sets its own
//
// A missing fixture backend is reported as skipped rather than failed, because a
// suite that could not run is not evidence of anything. The summary says which.

const { spawn, spawnSync } = require('node:child_process')
const fs = require('node:fs')
const net = require('node:net')
const path = require('node:path')

const E2E_DIR = __dirname
const PROJECT_ROOT = path.resolve(E2E_DIR, '..', '..')
const LARXY = path.join(PROJECT_ROOT, 'larxy.exe')

const BACKEND = process.env.LARXY_BACKEND || '127.0.0.1:25568'
const BACKEND_MOTD = process.env.LARXY_BACKEND_MOTD || 'larxy M1 test backend'

// The password is generated per run: every group starts from an empty database, so
// the first-run bootstrap creates the account with exactly this value.
const ADMIN_PASSWORD = 'e2e-run-all-password'

const GROUPS = [
  {
    name: 'default',
    config: 'larxy-test-config.json',
    panel: 23065,
    mcPort: 25565,
    suites: [
      { file: 'verify-m2.js', backend: true },
      { file: 'verify-rbac.js' },
      { file: 'verify-forwarding.js' },
      { file: 'verify-motd.js', backend: true },
      { file: 'verify-health-lb.js', backend: true },
      { file: 'verify-metrics.js', backend: true },
      { file: 'verify-diagnostics.js' },
    ],
  },
  {
    name: 'logs',
    config: 'larxy-logs-check.json',
    panel: 23067,
    mcPort: 25578,
    suites: [{ file: 'verify-logs.js', backend: true }],
  },
  {
    name: 'names',
    config: 'larxy-names-check.json',
    panel: 23068,
    mcPort: 25579,
    // The capture socket is the backend, so nothing external is needed.
    suites: [{ file: 'verify-names.js' }],
  },
  {
    name: 'route-acl',
    config: 'larxy-acl-check.json',
    panel: 23069,
    mcPort: 25580,
    suites: [{ file: 'verify-route-acl.js', backend: true }],
  },
]

const results = []

function say(message) {
  process.stdout.write(message + '\n')
}

function rule(title) {
  say('\n' + '='.repeat(72))
  say('  ' + title)
  say('='.repeat(72))
}

/** Whether a TCP port is already taken, so a group cannot bind. */
function portInUse(port) {
  return new Promise((resolve) => {
    const socket = net.connect({ host: '127.0.0.1', port })
    const done = (inUse) => {
      socket.removeAllListeners()
      socket.destroy()
      resolve(inUse)
    }
    socket.once('connect', () => done(true))
    socket.once('error', () => done(false))
    socket.setTimeout(1000, () => done(false))
  })
}

/**
 * Whether the fixture backend is answering with the MOTD the suites expect.
 *
 * A plain TCP check is not enough: the suites assert this backend's MOTD and version,
 * so anything else listening there would make them fail for a reason that has nothing
 * to do with larxy.
 */
function backendReady() {
  return new Promise((resolve) => {
    let mc
    try {
      mc = require('minecraft-protocol')
    } catch {
      resolve({ ok: false, why: 'minecraft-protocol is not installed (run npm install)' })
      return
    }
    const [host, port] = BACKEND.split(':')
    const timer = setTimeout(() => resolve({ ok: false, why: `no answer from ${BACKEND}` }), 6000)
    mc.ping({ host, port: Number(port), version: '26.1' }, (err, res) => {
      clearTimeout(timer)
      if (err) {
        resolve({ ok: false, why: `${BACKEND} did not answer: ${err.message}` })
        return
      }
      const text = flatten(res.description)
      if (text !== BACKEND_MOTD) {
        resolve({
          ok: false,
          why: `${BACKEND} answered with MOTD ${JSON.stringify(text)}, not ${JSON.stringify(BACKEND_MOTD)}`,
        })
        return
      }
      resolve({ ok: true, version: res.version?.name })
    })
  })
}

function flatten(d) {
  if (d == null) return ''
  if (typeof d === 'string') return d
  if (Array.isArray(d)) return d.map(flatten).join('')
  let out = typeof d.text === 'string' ? d.text : ''
  if (Array.isArray(d.extra)) out += d.extra.map(flatten).join('')
  return out
}

/** Waits for the panel to answer, or gives up. */
async function waitForPanel(port, timeoutMs) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      const res = await fetch(`http://127.0.0.1:${port}/api/health`, {
        signal: AbortSignal.timeout(1500),
      })
      // Any HTTP answer means the server is up; 404 would mean the route moved.
      if (res.status < 500) return true
    } catch {
      // Not up yet.
    }
    await new Promise((r) => setTimeout(r, 300))
  }
  return false
}

function removeDatabase(file) {
  for (const suffix of ['', '-wal', '-shm']) {
    try {
      fs.rmSync(file + suffix, { force: true })
    } catch {
      // Nothing to remove.
    }
  }
}

async function runGroup(group, backend) {
  rule(`group: ${group.name}  (${group.config})`)

  const database = path.join(PROJECT_ROOT, 'data', `e2e-${group.name}.db`)
  removeDatabase(database)

  // The database override is what keeps this reproducible: without it the first group
  // would run against whatever the developer's database contains, which is how a run
  // can pass on one machine and fail on another for no code reason.
  const logFile = path.join(PROJECT_ROOT, 'data', `e2e-${group.name}.log`)
  const out = fs.openSync(logFile, 'w')

  const child = spawn(
    LARXY,
    ['--config', path.join(E2E_DIR, group.config), '--db', database],
    {
      cwd: PROJECT_ROOT,
      env: { ...process.env, LARXY_ADMIN_PASSWORD: ADMIN_PASSWORD },
      // File descriptors rather than pipes: the output is kept for debugging without
      // the runner having to read it.
      stdio: ['ignore', out, out],
    },
  )

  let started = false
  let groupFailed = false
  try {
    started = await waitForPanel(group.panel, 15000)
    if (!started) {
      groupFailed = true
      say(`  the panel on ${group.panel} never answered; see data/e2e-${group.name}.log`)
      for (const suite of group.suites) {
        results.push({ group: group.name, file: suite.file, status: 'failed', detail: 'panel did not start' })
      }
      return
    }

    for (const suite of group.suites) {
      if (suite.backend && !backend.ok) {
        say(`  SKIP  ${suite.file}  (${backend.why})`)
        results.push({ group: group.name, file: suite.file, status: 'skipped', detail: backend.why })
        continue
      }

      say(`\n  --- ${suite.file} ---`)
      const run = spawnSync('node', [suite.file], {
        cwd: E2E_DIR,
        env: {
          ...process.env,
          LARXY_PASS: ADMIN_PASSWORD,
          LARXY_PANEL: `http://127.0.0.1:${group.panel}`,
          LARXY_PORT: String(group.mcPort),
          LARXY_BACKEND: BACKEND,
          LARXY_BACKEND_MOTD: BACKEND_MOTD,
        },
        stdio: 'inherit',
      })
      const ok = run.status === 0
      if (!ok) groupFailed = true
      results.push({
        group: group.name,
        file: suite.file,
        status: ok ? 'passed' : 'failed',
        detail: ok ? '' : `exit ${run.status}`,
      })
      say(`  ${ok ? 'PASS' : 'FAIL'}  ${suite.file}`)
    }
  } finally {
    if (started || !child.killed) {
      child.kill()
      // A moment for the process to release its ports before the next group binds.
      await new Promise((r) => setTimeout(r, 700))
    }
    try {
      fs.closeSync(out)
    } catch {
      // Already closed.
    }
    removeDatabase(database)

    // The log is the debugging artefact for a failure, and litter after a pass.
    if (!groupFailed) {
      try {
        fs.rmSync(logFile, { force: true })
      } catch {
        // Nothing to remove.
      }
    } else {
      say(`  larxy's output for this group is in data/e2e-${group.name}.log`)
    }
  }
}

async function main() {
  if (!fs.existsSync(LARXY)) {
    say(`larxy.exe not found at ${LARXY}`)
    say('build it first:  go build -o larxy.exe ./cmd/larxy')
    process.exit(1)
  }
  if (!fs.existsSync(path.join(E2E_DIR, 'node_modules'))) {
    say('the harness dependencies are missing:  cd test/e2e && npm install')
    process.exit(1)
  }

  // A port already in use produces confusing failures inside the suites, so it is
  // checked up front and reported as what it is.
  const busy = []
  for (const group of GROUPS) {
    for (const [what, port] of [
      ['panel', group.panel],
      ['listener', group.mcPort],
    ]) {
      if (await portInUse(port)) busy.push(`${what} ${port} (group ${group.name})`)
    }
  }
  if (busy.length > 0) {
    say('these ports are already in use, so the run cannot be trusted:')
    for (const entry of busy) say('  ' + entry)
    say('\nstop whatever is listening, then run this again.')
    process.exit(1)
  }

  say(`fixture backend: ${BACKEND}`)
  const backend = await backendReady()
  if (backend.ok) {
    say(`  ready (${backend.version})`)
  } else {
    say(`  NOT READY: ${backend.why}`)
    say('  suites that need it will be skipped, not failed.')
    say('  start one with:  cd testserver/paper261 && java -jar paper.jar --nogui --port 25568')
  }

  for (const group of GROUPS) {
    await runGroup(group, backend)
  }

  rule('summary')
  const failed = results.filter((r) => r.status === 'failed')
  const skipped = results.filter((r) => r.status === 'skipped')
  let group = ''
  for (const result of results) {
    if (result.group !== group) {
      group = result.group
      say(`\n  ${group}`)
    }
    const mark = result.status === 'passed' ? 'PASS' : result.status === 'failed' ? 'FAIL' : 'SKIP'
    say(`    ${mark}  ${result.file}${result.detail ? '  (' + result.detail + ')' : ''}`)
  }

  say(
    `\n  ${results.filter((r) => r.status === 'passed').length} passed, ` +
      `${failed.length} failed, ${skipped.length} skipped`,
  )
  if (skipped.length > 0) {
    say('  a skipped suite is not evidence of anything; start the fixture backend to run it.')
  }
  process.exit(failed.length === 0 ? 0 : 1)
}

main().catch((err) => {
  say('run-all failed: ' + (err?.stack ?? err))
  process.exit(1)
})
