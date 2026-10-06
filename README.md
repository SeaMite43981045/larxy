# larxy

A Minecraft **Java Edition** reverse proxy: one port in front of many backends,
selected by the hostname the player typed, with an embedded web panel.

Status: **milestones M0 (control plane) and M1 (the Minecraft data plane) are
complete and verified end to end** — a real third-party client logs into a real
Paper server through the proxy. See [docs/DESIGN.md](docs/DESIGN.md) for the full
design, the verified protocol constraints and the milestone plan.

## What works today

- Single binary containing the Go backend **and** the Vue dashboard (`go:embed`).
- **A Minecraft listener that reads the plaintext handshake and routes by
  hostname**, then forwards every byte verbatim. Encryption is never terminated,
  so modded and future clients work without larxy knowing anything about them.
- **Status passthrough**: the player's server list shows the backend's own MOTD,
  version and player counts.
- **Anti-scanning**: an address that matches no route either gets a readable
  message (when it is a hostname, which means a real player made a typo) or
  silence (when it is a bare IP, which means a port scanner).
- The player's name is recovered from the login start frame without decrypting
  anything, and recorded per session.
- SQLite storage with migrations and a first-run administrator bootstrap.
- Panel authentication: argon2id password hashing, opaque session cookies stored
  only as SHA-256 hashes, logout that actually revokes.
- CSRF protection from the Go standard library (`http.CrossOriginProtection`).
- Per-address login throttling.
- Reverse-proxy aware: `X-Forwarded-*` is honoured only from configured trusted
  peers, and the cookie's `Secure` flag follows the real scheme.
- Bilingual panel (简体中文 / English) with a runtime language switcher.

Not yet implemented: routes are configured in the config file rather than edited
in the panel, and there are no backend pools, health checks, real-IP forwarding,
statistics or webhooks yet. Those are M2–M4.

## Requirements

| Tool | Version | Notes |
|---|---|---|
| Go | **1.26+** (1.27.1 used here) | `modernc.org/sqlite` requires Go 1.26. With `GOTOOLCHAIN=auto` the toolchain in `go.mod` is fetched automatically. |
| Node | 20.19+ or 22.12+ | Vite 8 requirement; Node 24 was used here. |
| pnpm | 10+ | 12.8.1 was used here. |

## Build

```bash
# 1. Frontend first: it emits into internal/web/dist, which the Go build embeds.
cd web
pnpm install
pnpm build          # vite build && vue-tsc --noEmit && postbuild

# 2. Then the binary.
cd ..
go build -ldflags "-X main.version=0.1.0 -X main.commit=$(git rev-parse --short HEAD)" -o larxy ./cmd/larxy
```

`//go:embed all:dist` requires `internal/web/dist` to exist, which is why a
tracked `.gitkeep` lives there and `web/scripts/postbuild.mjs` restores it after
every build.

### Frontend development

```bash
cd web && pnpm dev
```

Vite serves the dashboard with hot reload on its own port and proxies `/api` to
`http://127.0.0.1:23065`, so the Go binary can keep running unchanged.

## Run

```bash
./larxy
```

On a fresh database an administrator account is created and its password is
printed **once**:

```
 larxy: created the panel administrator account
   username:  admin
   password:  <generated>
```

Set `LARXY_ADMIN_PASSWORD` before the first start to choose your own instead.
The panel then listens on <http://127.0.0.1:23065/>.

## Configuration

Precedence: built-in defaults → JSON file (`--config`) → environment → flags.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--config` | — | none | JSON configuration file |
| `--bind` | `LARXY_PANEL_BIND` | `127.0.0.1:23065` | Panel listen address |
| `--db` | `LARXY_DB_PATH` | `data/larxy.db` | SQLite path |
| `--log-level` | `LARXY_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| — | `LARXY_TRUSTED_PROXIES` | empty | Comma-separated CIDRs whose `X-Forwarded-*` is trusted |
| — | `LARXY_PUBLIC_URLS` | empty | Extra browser origins accepted by the CSRF check |
| — | `LARXY_ADMIN_USERNAME` | `admin` | First-run administrator name |
| — | `LARXY_ADMIN_PASSWORD` | generated | First-run administrator password |

`--version` prints the build version and exits.

### JSON file

```json
{
  "panel": {
    "bind": "127.0.0.1:23065",
    "trusted_proxies": ["127.0.0.1/32"],
    "public_urls": ["https://mc.example.com"],
    "session_ttl_hours": 12
  },
  "database": { "path": "data/larxy.db" },
  "log": { "level": "info" },
  "proxy": {
    "listeners": [{ "bind": "0.0.0.0:25565" }],
    "routes": [
      {
        "name": "survival",
        "hosts": ["survival.example.com"],
        "wildcards": ["*.survival.example.com"],
        "backends": [{ "address": "127.0.0.1:25566" }]
      },
      {
        "name": "creative",
        "hosts": ["creative.example.com"],
        "backends": [{ "address": "127.0.0.1:25567" }]
      }
    ],
    "unmatched_motd": "No larxy route for this address",
    "backend_down_motd": "This backend is currently unavailable"
  }
}
```

`proxy` notes:

- **`listeners`** — one entry per listen socket. A listener may carry a
  `default_route` (a route `name`) used when the requested hostname matches
  nothing, which lets several unrelated servers share a host.
- **`routes[].hosts`** — exact hostnames. Matching ignores case and a trailing
  dot, and strips the `\0FML3\0`-style tokens that Forge and similar mod loaders
  append to the address, so a modded client routes to the same server.
- **`routes[].wildcards`** — `*.example.com`. The longest matching suffix wins,
  and a wildcard never matches its own apex.
- **`routes[].backends`** — `host:port`. Several backends rotate; health-aware
  selection arrives in M3.
- **`answer_unmatched_status`** (default `true`) — a hostname that matches
  nothing gets a readable status response; a bare IP never does, so the proxy
  does not announce itself to port scanners.
- Every timeout is in seconds and defaults to a value well inside the Minecraft
  client's own ~30 second connection timeout, so a player always sees an error
  message rather than a generic failure.

Unknown keys are rejected rather than silently ignored.

## Deploying behind nginx

See [docs/nginx-example.conf](docs/nginx-example.conf). Two details there are
mandatory and easy to miss:

1. `proxy_set_header Host $host;` — the CSRF check compares `Origin` against
   `Host`; rewriting `Host` makes every POST fail with 403.
2. `LARXY_TRUSTED_PROXIES=127.0.0.1` — otherwise `X-Forwarded-Proto` is ignored
   (so the cookie is never marked `Secure`) and every visitor shares one client
   address, turning the login throttle into a global lockout.

## Layout

```
cmd/larxy/          entry point, flags, first-run bootstrap, graceful shutdown
internal/config/    defaults, JSON file, environment, validation
internal/store/     SQLite open + pragmas, migrations, repositories
internal/auth/      argon2id hashing, session tokens
internal/api/       HTTP routing, CSRF, auth, SPA embedding, access logging
internal/mcproto/   VarInt, frame reading, handshake / login start / status
internal/router/    hostname normalisation and the immutable routing table
internal/proxy/     Minecraft listeners, the connection state machine, splicing
internal/web/       //go:embed of the built dashboard (dist/)
web/                Vue 3 + TypeScript + naive-ui source
test/e2e/           end-to-end verification driven by an independent client
docs/               design document and deployment examples
```

## Testing

```bash
go vet ./... && go test ./...
```

The unit and integration suites cover the parts that are silent when wrong:
frame decoding across arbitrary TCP segmentation, the byte-exactness of
forwarding (including a handshake and login start arriving in one segment),
hostname normalisation and wildcard precedence, and truncated frames — a stream
that declares a packet length and then vanishes must fail immediately rather than
spin, which is the bug that lets one port scanner exhaust a proxy.

End-to-end verification against a real Paper server, driven by an independent
third-party client implementation, lives in [test/e2e](test/e2e/README.md):

```bash
cd test/e2e && npm install && npm run verify
```

Behaviour verified end to end against a running binary: first-run bootstrap,
login and session issuance, cookie attributes on plain HTTP versus behind a
TLS-terminating proxy, CSRF rejection of cross-origin POSTs, JSON 404s for
unknown API paths, deep-link SPA fallback, immutable caching of hashed assets,
logout revocation, the login rate limiter, hostname routing with status
passthrough, the unmatched-hostname and bare-IP paths, and a real client logging
into a real Paper server through the proxy.
