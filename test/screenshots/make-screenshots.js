// Captures real screenshots of the panel from a throwaway demo instance.
//
// The point of doing it this way rather than rendering a mock is that every pixel is
// the shipped code: the real Vue bundle embedded in the real binary, talking to the
// real API, with real connection-log rows produced by real traffic through the proxy.
// The only thing that is fake is the backend: two minimal server-list-ping responders
// stand in for Minecraft servers because none is running here.
//
// Nothing in this demo touches the project's working database or its ports.
const dns = require('node:dns')

// Every hostname in this demo is fictional, so the client library has to be told
// where they live. Without this the pings fail in the resolver and the proxy never
// sees a connection: the first attempt at these screenshots produced an empty chart
// and an empty log for exactly that reason.
const realLookup = dns.lookup
dns.lookup = function (hostname, options, cb) {
  if (typeof options === 'function') {
    cb = options
    options = {}
  }
  const name = String(hostname).toLowerCase().replace(/\.$/, '')
  if (name.endsWith('mc.example.com')) {
    const all = options && options.all
    return process.nextTick(() =>
      cb(null, all ? [{ address: '127.0.0.1', family: 4 }] : '127.0.0.1', all ? undefined : 4),
    )
  }
  return realLookup.call(dns, hostname, options, cb)
}

const { spawn } = require('node:child_process')
const fs = require('node:fs')
const http = require('node:http')
const net = require('node:net')
const path = require('node:path')

const PROJECT = path.resolve(__dirname, '..', '..')
// Scratch files live under data/, which is ignored, so a run never leaves anything
// in the tracked tree.
const SCRATCH = path.join(PROJECT, 'data')
const LARXY = path.join(PROJECT, 'larxy.exe')
const EDGE = 'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe'

const PANEL_PORT = 23070
const LISTENER_PORT = 25569
const BACKENDS = [
  { port: 25570, motd: 'Survival — Paper 26.1.2', online: 3, max: 20 },
  { port: 25571, motd: 'Creative — Paper 26.1.2', online: 1, max: 20 },
]
const CDP_PORT = 45123
const ADMIN_PASSWORD = 'screenshot-demo-password'

const HOST = {
  survival: 'survival.mc.example.com',
  creative: 'creative.mc.example.com',
  unknown: 'old.mc.example.com',
}

let larxy = null
const servers = []

function say(...args) {
  console.log(...args)
}

// ---- minimal Minecraft status responder -----------------------------------------
function varint(n) {
  const out = []
  let v = n >>> 0
  for (;;) {
    const byte = v & 0x7f
    v >>>= 7
    if (v === 0) {
      out.push(byte)
      return Buffer.from(out)
    }
    out.push(byte | 0x80)
  }
}

function mcString(s) {
  const body = Buffer.from(s, 'utf8')
  return Buffer.concat([varint(body.length), body])
}

function frame(packetId, payload) {
  const body = Buffer.concat([varint(packetId), payload])
  return Buffer.concat([varint(body.length), body])
}

/** Reads one VarInt-prefixed frame; resolves null when the peer goes away. */
function readFrame(socket, buffered) {
  return new Promise((resolve) => {
    const tryParse = () => {
      let len = 0
      let shift = 0
      let i = 0
      for (; i < 5 && i < buffered.value.length; i++) {
        const byte = buffered.value[i]
        len |= (byte & 0x7f) << shift
        shift += 7
        if ((byte & 0x80) === 0) break
      }
      if (i >= 5 || i >= buffered.value.length) return false
      const start = i + 1
      if (buffered.value.length < start + len) return false
      const payload = buffered.value.subarray(start, start + len)
      buffered.value = buffered.value.subarray(start + len)
      resolve(payload)
      return true
    }
    if (tryParse()) return
    const onData = (chunk) => {
      buffered.value = Buffer.concat([buffered.value, chunk])
      if (tryParse()) socket.off('data', onData)
    }
    socket.on('data', onData)
    socket.once('close', () => resolve(null))
    socket.once('error', () => resolve(null))
  })
}

function listenStatus(backend) {
  return new Promise((resolve) => {
    const server = net.createServer((socket) => {
      socket.on('error', () => {})
      const buffered = { value: Buffer.alloc(0) }
      void (async () => {
        // Handshake, then the status request.
        const handshake = await readFrame(socket, buffered)
        if (!handshake) return
        const request = await readFrame(socket, buffered)
        if (!request) return
        // The second byte of the handshake payload is the start of the address
        // string, which is not needed: this responder answers whatever it is asked.
        const doc = {
          version: { name: 'Paper 26.1.2', protocol: 775 },
          players: {
            online: backend.online,
            max: backend.max,
            sample: [{ name: 'Player', id: '00000000-0000-0000-0000-000000000000' }],
          },
          description: { text: backend.motd },
        }
        socket.write(frame(0x00, mcString(JSON.stringify(doc))))
        // A login attempt never gets an answer, so the client holds the connection
        // until it gives up. That is enough for the proxy to record the session.
        socket.on('data', () => {})
      })()
    })
    server.listen(backend.port, '127.0.0.1', () => {
      servers.push(server)
      resolve()
    })
  })
}

// ---- helpers --------------------------------------------------------------------
function getJSON(url) {
  return new Promise((resolve, reject) => {
    http
      .get(url, (res) => {
        let body = ''
        res.on('data', (c) => (body += c))
        res.on('end', () => {
          try {
            resolve(JSON.parse(body))
          } catch (err) {
            reject(err)
          }
        })
      })
      .on('error', reject)
  })
}

async function waitFor(fn, timeoutMs, what) {
  const deadline = Date.now() + timeoutMs
  let lastErr
  while (Date.now() < deadline) {
    try {
      const value = await fn()
      if (value) return value
    } catch (err) {
      lastErr = err
    }
    await new Promise((r) => setTimeout(r, 300))
  }
  throw new Error(`timed out waiting for ${what}${lastErr ? ': ' + lastErr.message : ''}`)
}

function rpcFactory(ws) {
  let id = 0
  return (method, params) =>
    new Promise((resolve, reject) => {
      const mine = ++id
      const onMessage = (event) => {
        const msg = JSON.parse(event.data)
        if (msg.id !== mine) return
        ws.removeEventListener('message', onMessage)
        msg.error ? reject(new Error(`${method}: ${JSON.stringify(msg.error)}`)) : resolve(msg.result)
      }
      ws.addEventListener('message', onMessage)
      ws.send(JSON.stringify({ id: mine, method, params }))
    })
}

// ---- the demo -------------------------------------------------------------------
async function main() {
  if (!fs.existsSync(LARXY)) throw new Error(`larxy.exe not found at ${LARXY}`)

  fs.mkdirSync(SCRATCH, { recursive: true })
  const configPath = path.join(SCRATCH, 'screenshot-config.json')
  const database = path.join(SCRATCH, 'screenshot.db')
  for (const suffix of ['', '-wal', '-shm']) {
    fs.rmSync(database + suffix, { force: true })
  }

  const config = {
    panel: { bind: `127.0.0.1:${PANEL_PORT}` },
    database: { path: 'data/screenshot.db' },
    log: { level: 'info' },
    proxy: {
      listeners: [{ bind: `0.0.0.0:${LISTENER_PORT}` }],
      instances: [
        { name: 'survival', address: '127.0.0.1:25570', enabled: true, weight: 2, forwarding: 'none' },
        { name: 'creative', address: '127.0.0.1:25571', enabled: true, weight: 1, forwarding: 'none' },
      ],
      routes: [
        { name: 'survival', hosts: [HOST.survival], instances: ['survival'], lb: 'round_robin' },
        { name: 'creative', hosts: [HOST.creative], instances: ['creative'], lb: 'round_robin' },
      ],
      status_version_name: 'larxy',
      unmatched_motd: 'No server is configured for this address',
      backend_down_motd: 'This server is currently unavailable',
      answer_unmatched_status: true,
    },
  }
  fs.writeFileSync(configPath, JSON.stringify(config, null, 2) + '\n')

  for (const backend of BACKENDS) await listenStatus(backend)
  say('backends listening:', BACKENDS.map((b) => b.port).join(', '))

  const out = fs.openSync(path.join(SCRATCH, 'screenshot-larxy.log'), 'w')
  larxy = spawn(LARXY, ['--config', configPath], {
    cwd: PROJECT,
    env: { ...process.env, LARXY_ADMIN_PASSWORD: ADMIN_PASSWORD },
    stdio: ['ignore', out, out],
  })
  await waitFor(async () => (await getJSON(`http://127.0.0.1:${PANEL_PORT}/api/health`)) && true, 20000, 'the panel')
  say('panel up')

  // Sign in, so the cookie can be handed to the browser.
  const loginRes = await fetch(`http://127.0.0.1:${PANEL_PORT}/api/auth/login`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ username: 'admin', password: ADMIN_PASSWORD }),
  })
  const cookie = loginRes.headers
    .getSetCookie()
    .map((c) => c.split(';')[0])
    .find((c) => c.startsWith('larxy_session='))
  if (!cookie) throw new Error('login did not return a session cookie')
  say('signed in')

  // Real traffic through the real proxy, so the dashboard and the log have content.
  await generateTraffic()

  // Give the health prober and the metric sampler time to record something.
  say('waiting for the health probe and a metric sample…')
  await new Promise((r) => setTimeout(r, 22000))

  // Exactly what the README uses, so a re-run reproduces the committed set and does
  // not leave extra files behind. The dashboard is deliberately not among them: a
  // freshly started instance has about thirty seconds of samples, and a time chart
  // holding thirty seconds of data looks like a fault rather than a chart.
  await capture(cookie.split('=')[1], [
    {
      route: '/instances',
      file: 'instances-light.png',
      theme: 'light',
      click: "document.querySelectorAll('.inst-list li')[0].click()",
    },
    { route: '/logs', file: 'logs-light.png', theme: 'light' },
  ])
}

/** Pings and logs in over raw sockets, the same way the e2e harness does. */
async function generateTraffic() {
  const mc = require(path.join(PROJECT, 'test', 'e2e', 'node_modules', 'minecraft-protocol'))

  const pingOnce = (host) =>
    new Promise((resolve) => {
      mc.ping(
        { host, port: LISTENER_PORT, version: '26.1', timeout: 4000 },
        () => resolve(),
      )
    })

  const loginOnce = (host, username) =>
    new Promise((resolve) => {
      const client = mc.createClient({
        host,
        port: LISTENER_PORT,
        username,
        version: '26.1',
        auth: 'offline',
      })
      client.on('error', () => {})
      client.on('kick', () => {})
      client.on('end', () => {})
      setTimeout(() => {
        try {
          client.end()
        } catch {
          // already gone
        }
        setTimeout(resolve, 400)
      }, 1200)
    })

  // Typed hostnames are normalised by the proxy, so a couple of variants are sent to
  // make the log show what it really records.
  for (const host of [HOST.survival, HOST.creative, 'SURVIVAL.mc.example.com.']) {
    await pingOnce(host)
  }
  for (let i = 0; i < 4; i++) await pingOnce(HOST.unknown)

  const players = [
    [HOST.survival, 'Alex'],
    [HOST.survival, 'Steve'],
    [HOST.survival, 'Herobrine'],
    [HOST.creative, 'Notch'],
    [HOST.creative, 'jeb_'],
  ]
  for (const [host, name] of players) await loginOnce(host, name)
  say(`generated traffic: 7 pings, ${players.length} logins`)
}

/** Drives headless Edge over CDP and writes the screenshots. */
async function capture(token, shots) {
  const userDataDir = process.env.TEMP + '\\larxy-shot-profile'
  fs.rmSync(userDataDir, { recursive: true, force: true })

  const edge = spawn(
    EDGE,
    [
      '--headless=new',
      '--disable-gpu',
      '--hide-scrollbars',
      '--no-first-run',
      '--window-size=1400,900',
      `--remote-debugging-port=${CDP_PORT}`,
      `--user-data-dir=${userDataDir}`,
      'about:blank',
    ],
    { stdio: 'ignore' },
  )

  const outDir = path.join(PROJECT, 'docs', 'screenshots')
  fs.mkdirSync(outDir, { recursive: true })

  try {
    await waitFor(() => getJSON(`http://127.0.0.1:${CDP_PORT}/json/version`), 20000, 'devtools')
    const targets = await getJSON(`http://127.0.0.1:${CDP_PORT}/json/list`)
    const page = targets.find((t) => t.type === 'page')
    if (!page) throw new Error('no page target')

    const ws = new WebSocket(page.webSocketDebuggerUrl)
    await new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve, { once: true })
      ws.addEventListener('error', () => reject(new Error('websocket failed')), { once: true })
    })
    const call = rpcFactory(ws)

    await call('Page.enable')
    await call('Network.enable')
    await call('Emulation.setDeviceMetricsOverride', {
      width: 1400,
      height: 860,
      deviceScaleFactor: 2,
      mobile: false,
    })

    // The session cookie is HttpOnly, which is exactly why it has to be injected at
    // the protocol level rather than set from page script.
    const set = await call('Network.setCookie', {
      name: 'larxy_session',
      value: token,
      url: `http://127.0.0.1:${PANEL_PORT}/`,
      path: '/',
      httpOnly: true,
    })
    if (set.success === false) throw new Error('the browser refused the session cookie')

    for (const shot of shots) {
      await call('Emulation.setEmulatedMedia', {
        features: [{ name: 'prefers-color-scheme', value: shot.theme }],
      })
      await call('Page.navigate', { url: `http://127.0.0.1:${PANEL_PORT}${shot.route}` })
      // The panel fetches its data after mount, so a fixed settle is simpler and more
      // reliable here than trying to detect the last XHR.
      await new Promise((r) => setTimeout(r, 2600))
      // The instances page deliberately starts with nothing selected, so showing the
      // detail pane means clicking a row the way a person would.
      if (shot.click) {
        await call('Runtime.evaluate', { expression: shot.click })
        await new Promise((r) => setTimeout(r, 1200))
      }
      const png = await call('Page.captureScreenshot', { format: 'png' })
      const file = path.join(outDir, shot.file)
      fs.writeFileSync(file, Buffer.from(png.data, 'base64'))
      say('  wrote', path.relative(PROJECT, file), fs.statSync(file).size, 'bytes')
    }
    ws.close()
  } finally {
    edge.kill()
  }
}

async function cleanup() {
  if (larxy) {
    larxy.kill()
    await new Promise((r) => setTimeout(r, 600))
  }
  for (const server of servers) server.close()
  for (const suffix of ['', '-wal', '-shm']) {
    fs.rmSync(path.join(SCRATCH, 'screenshot.db') + suffix, { force: true })
  }
  fs.rmSync(path.join(SCRATCH, 'screenshot-config.json'), { force: true })
  fs.rmSync(path.join(SCRATCH, 'screenshot-larxy.log'), { force: true })
}

main()
  .then(async () => {
    await cleanup()
    say('done')
    process.exit(0)
  })
  .catch(async (err) => {
    console.error('screenshot run failed:', err.message)
    await cleanup()
    process.exit(1)
  })
