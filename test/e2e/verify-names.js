// Verifies the player name rules, and that a refusal happens before the backend
// knows anything.
//
// The backend here is a socket that records whether it was connected to at all.
// That is the assertion that matters: reading the code shows a refusal exists, but
// only this shows the refused player never reached the backend — which is the whole
// difference between a proxy-side rule and one delegated to the server.
//
// Usage: LARXY_PASS=<admin password> node verify-names.js

const net = require('net')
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

const BASE = process.env.LARXY_PANEL || 'http://127.0.0.1:23068'
const USER = process.env.LARXY_USER || 'admin'
const PASS = process.env.LARXY_PASS
const PORT = Number(process.env.LARXY_PORT || 25579)
const VERSION = process.env.LARXY_MC_VERSION || '26.1'
const HOST = 'capture.larxy.test'

const BACKEND_PORT = 35577
const DENIED_NAME = 'LarxyDenied'
const ALLOWED_NAME = 'LarxyAllowed'
const DENY_MESSAGE = 'This name is not allowed here.'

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

/**
 * A backend that records every connection it is given and never answers.
 *
 * Never answering is deliberate: it keeps the connection open so both the handshake
 * and the login start arrive, and it means an allowed login is distinguished from a
 * refused one purely by whether a connection happened.
 */
function captureBackend(port) {
  const connections = []
  const server = net.createServer((socket) => {
    const record = { bytes: Buffer.alloc(0) }
    connections.push(record)
    socket.on('data', (data) => {
      record.bytes = Buffer.concat([record.bytes, data])
    })
    socket.on('error', () => {})
  })
  server.listen(port, '127.0.0.1')
  return { connections, close: () => server.close() }
}

/**
 * Whether any connection to the backend carried this player name.
 *
 * The connection count cannot answer this: the health checker probes the same
 * socket, so a probe landing in the window would make a count-based assertion
 * fail for the wrong reason. The name only appears in a login start, which only a
 * real login sends.
 */
function backendSawName(backend, name) {
  const needle = Buffer.from(name, 'utf8')
  return backend.connections.some((record) => record.bytes.includes(needle))
}

/** Attempts a login and resolves with how it ended. */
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
    const timer = setTimeout(() => finish('timeout'), 6000)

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
    client.on('end', () => finish('closed'))
  })
}

async function main() {
  if (!PASS) {
    console.error('LARXY_PASS is required')
    process.exit(2)
  }

  check('the panel accepts the login', await signIn(), 200)

  const backend = captureBackend(BACKEND_PORT)
  console.log(`  capture backend listening on 127.0.0.1:${BACKEND_PORT}`)

  console.log('\n== a denied name is refused with the configured message ==')
  const denied = await login(HOST, DENIED_NAME)
  check('the player is told why', denied, DENY_MESSAGE)

  // The assertion the whole test exists for. The extra moment is for the write to
  // happen if it were going to, and the check survives a health probe arriving
  // because a probe never sends a login start.
  await new Promise((r) => setTimeout(r, 700))
  check('the backend never saw the refused name', backendSawName(backend, DENIED_NAME), false)

  console.log('\n== the refusal is in the log, and classified as a refusal ==')
  await new Promise((r) => setTimeout(r, 500))
  const refused = await api('/api/logs?player=' + DENIED_NAME)
  check('one row was written', refused.body?.total, 1)
  check('it is classified as refused', refused.body?.logs?.[0]?.result, 'refused')
  checkThat(
    'the vocabulary offers it as a filter',
    (await api('/api/logs')).body?.results?.includes('refused'),
    (await api('/api/logs')).body?.results,
  )

  console.log('\n== an allowed name reaches the backend ==')
  const allowed = await login(HOST, ALLOWED_NAME)
  // The capture backend never answers, so the client eventually closes. What
  // matters is that a connection happened at all.
  checkThat('the login ended without a refusal', allowed !== DENY_MESSAGE, allowed)
  await new Promise((r) => setTimeout(r, 700))
  check('the backend saw the allowed name', backendSawName(backend, ALLOWED_NAME), true)
  checkThat(
    'and it received bytes on that connection',
    backend.connections.some((record) => record.bytes.length > 0),
    backend.connections.map((record) => record.bytes.length),
  )

  console.log('\n== the log records the allowed name too ==')
  const allowedRows = await api('/api/logs?player=' + ALLOWED_NAME)
  check('the allowed login is logged', allowedRows.body?.total, 1)
  check('and is not classified as refused', allowedRows.body?.logs?.[0]?.result !== 'refused', true)

  backend.close()
  console.log(`\n${checks - failures}/${checks} checks passed`)
  process.exit(failures === 0 ? 0 : 1)
}

main().catch((err) => {
  console.error('\nverify-names failed:', err)
  process.exit(1)
})
