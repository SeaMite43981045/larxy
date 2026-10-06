# larxy end-to-end verification

Proves that a **real** Minecraft client, speaking the protocol through an
**independent third-party implementation**, can be routed by hostname and log in
through larxy into a **real** Paper server.

Using someone else's protocol code is the entire point. If the client and the
proxy shared an author, a mutual misunderstanding of the wire format would
cancel out: the test would pass while real players still could not connect.

## What it checks

| # | Check | What it proves |
|---|---|---|
| 1 | A routed hostname reaches the backend | Status passthrough: the backend's own MOTD, protocol number and player counts survive the proxy |
| 2 | `MC.Larxy.TEST`, `mc.larxy.test.`, `MC.larxy.TEST.` all route | Hostname normalisation works on the real path, not only in unit tests |
| 3 | An unmatched hostname gets a readable status response | The "no such server" path answers instead of hanging, and echoes the client's protocol number so the message is actually displayed |
| 4 | A bare IP gets no answer at all | The anti-scanning behaviour: a port scanner learns nothing |
| 5 | A real client completes the login handshake | The M1 completion criterion: the client reaches the login state, and Paper's own log records the join |

## The DNS trick

The client is pointed at hostnames under `.larxy.test` and `dns.lookup` is
patched to resolve them to loopback. This makes the client behave exactly like a
real one — resolve the name, then put the name in the handshake — without
editing the machine's hosts file and without needing a fake-host option.

Note that the patch must itself be case-insensitive and tolerate a trailing dot.
When it is not, the harness fails to resolve `MC.Larxy.TEST` and the proxy never
sees the request at all, which looks like a proxy bug but is not. That mistake
was made once already.

## Prerequisites

1. **A real Paper server.** The version must be one the client library supports:
   `minecraft-protocol` 1.68.0 knows up to **26.1** (protocol **775**), so a
   26.2/26.3 server will refuse the login. The verification was run against
   **Paper 26.1.2 build 74**.

   Note when picking a download that *newest version* is not the same as *newest
   stable build*: at the time of writing the API's newest version is 26.3, but
   26.3 has zero STABLE builds (all BETA/ALPHA), so the newest stable release is
   26.2. Always filter on `channel == "STABLE"` rather than taking the first
   build.
   Put it in `testserver/paper261/` (git-ignored) with:

   ```
   eula=true
   online-mode=false
   enforce-secure-profile=false   # required: offline clients have no Mojang chat key
   server-ip=127.0.0.1
   server-port=25568
   level-type=minecraft:flat      # a flat world starts in seconds
   view-distance=4
   ```

   Start it with (note the array splat — PowerShell mangles `-Dfoo.bar=true`
   written inline):

   ```powershell
   $javaArgs = @('-Xms512M','-Xmx1G','-Ddisable.watchdog=true','-jar','paper.jar','--nogui','--port','25568')
   & java @javaArgs
   ```

   Download route as of 2026-10: `api.papermc.io/v2` returns **410 Gone**. Use the
   v3 Fill API — `https://fill.papermc.io/v3/projects/paper` → `/versions/{v}/builds`
   → `downloads."server:default".url`, with a non-generic `User-Agent` header. The
   download URL path *is* the sha256 of the jar.

2. **larxy, built and running** with this directory's config:

   ```powershell
   go build -o larxy.exe ./cmd/larxy
   .\larxy.exe --config test\e2e\larxy-test-config.json
   ```

   `larxy-test-config.json` listens on 25565, routes `mc.larxy.test` to
   `127.0.0.1:25566`, and doubles as a worked example of the config file format.

3. **The fixture runs on its own port.** The suites default to **25568** because their
assertions are about *this* backend's MOTD and version. Point them at a port a real
server also uses and a run silently tests against whatever is there: the failure
then looks like a proxy bug and is not one. That happened once, when a live server
on 25566 made two suites fail for no reason.

`--port` overrides `server-port`, so a Paper installed on the standard port does not
have to be edited.

`LARXY_BACKEND` and `LARXY_BACKEND_MOTD` override what the suites expect, which is
what makes running them against a different backend possible at all.

**This harness:**

   ```powershell
   cd test\e2e
   npm install
   npm run verify
   ```

## Reading the result

```
10/10 checks passed
```

A failing check prints what it actually saw. When a check fails, look at the
proxy's own log before assuming the harness is right: it records `raw_host`
(what the client literally sent), the matched `route`, the `backend`, and the
parsed `player` name for every session.

## Platform note

Stopping a Paper server on Windows needs care: `java` on `PATH` is often a
wrapper that spawns the real JVM as a child, so the PID from `Start-Process` is
the wrapper's and killing it leaves the server holding the port. Kill by port
instead, and note that `taskkill /PID <x>` without `/F` cannot terminate a
console JVM.
