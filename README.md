# larxy

一个 **Minecraft Java 版**反向代理：一个端口接住所有玩家，按玩家输入的域名把连接送到不同的后端服务器，配一个内嵌的 Web 面板。

**单文件部署**：面板（Vue 3 + naive-ui）用 `go:embed` 编进 Go 二进制，配置和历史数据存 SQLite，没有 Node、没有外置数据库、没有附属进程。

> **状态**：M0–M4 已完成，并用真实第三方客户端 + 真实 Paper 服务端做过端到端验证。
> M5 的压测、Windows 服务安装、发布脚本尚未做（见[已知限制](#已知限制与非目标)）。

![实例管理](docs/screenshots/instances-light.png)

---

## 目录

- [特性](#特性)
- [工作原理](#工作原理)
- [快速开始](#快速开始)
- [使用教程](#使用教程)
- [配置参考](#配置参考)
- [部署](#部署)
- [测试](#测试)
- [发布](#发布)
- [目录结构](#目录结构)
- [文档索引](#文档索引)
- [已知限制与非目标](#已知限制与非目标)
- [许可](#许可)

---

## 特性

### 路由与转发

| 能力 | 说明 |
|---|---|
| 按域名路由 | 精确域名 + `*.example.com` 通配。匹配前统一归一化：忽略大小写、去尾部 `.`、剥掉 Forge 的 `\0FML3\0` 之类令牌，所以加了 mod 的客户端也能路由到同一台服务器 |
| L7 只读握手 | 只解析到「明文的握手 + 登录起始包」为止，之后**字节级盲转** |
| **不终止加密** | 加密始终是「客户端 ↔ 后端」端到端，larxy 看不见也改不了。这是它和 BungeeCord 类代理的根本差别，也是它**无法**强制正版的原因 |
| Status 透传 | 服务器列表里显示的是**后端自己的** MOTD、版本号、在线人数 |
| 反扫描 | 匹配不到路由时：域名类型（玩家打错字）给一句可读的提示；裸 IP（扫描器）**不作任何回应** |
| 真实 IP 透传 | `proxy_v2`（PROXY protocol v2，Paper 系原生支持）与 `bungee_legacy`（BungeeCord 传统注入），按实例分别配置 |

### 可用性

| 能力 | 说明 |
|---|---|
| 健康检查 | 每 10 秒一次 SLP 探测，顺带取回后端版本与人数。**`known` 与 `healthy` 是两回事**：没探测过显示「未知」，不冒充健康 |
| 基于健康的摘除 | 优先选可达实例；**全部不可达时仍会尝试**，避免探测误报把一条能用的路由打死 |
| 加权轮询 | `weight` 按比例分配连接（1–1000）；权重相同即普通轮询 |
| 维护模式 | 实例留在轮换里但**拒绝登录**，服务器列表仍然可见（与「停用」不同：停用是整个移出轮换） |
| 离线 MOTD 覆盖 | 不改后端配置也能在列表里显示自定义文案，同时带出探测到的真实版本与人数 |
| 热重载 | 改实例/路由**无需重启**，且已经解析过路由的连接不会被踢下线 |

### 访问控制

| 能力 | 说明 |
|---|---|
| 限流 | 每 IP 令牌桶 + 全局令牌桶，**立即拒绝**而不是延迟接受（延迟会让一个洪水客户端替所有人定节奏）；全局与每 IP 并发上限 |
| 临时封禁 | 连续超限 N 次后封禁 M 分钟 |
| IP / CIDR 规则 | 全局 + **按路由**。允许列表优先于拒绝列表，且是**排他的**：不在允许列表里就拒绝 |
| 玩家名黑白名单 | 全局 + 按路由，大小写不敏感。判定发生在**拨号后端之前**，被拒的玩家不会被后端看到 |
| 用户与权限 | 8 个权限、3 个内置角色（admin / operator / viewer）、按实例限定作用域、防锁死不变式（始终至少有一个全权限管理员） |

### 可观测性

| 能力 | 说明 |
|---|---|
| 连接日志 | 每条连接一行：时间、来源 IP、域名、路由、实例、玩家名、时长、上下行字节、结果。面板可筛选分页，默认保留 7 天 |
| 实时会话 | 内存注册表：当前每个连接的玩家名、路由、实例、实时字节数 |
| 指标采样 | 每 10 秒一行，原始保留 7 天 → 折叠成小时聚合保留 30 天 |
| 图表 | 仪表盘内的 ECharts 流量图，可切 1h / 6h / 24h / 7d / 30d |
| 配置自检 | 主动指出「面板看着正常、玩家却连不上」的那几类配置错误 |

![连接日志](docs/screenshots/logs-light.png)

---

## 工作原理

```
玩家客户端                larxy                         后端 Minecraft 服务器
    │                      │                                    │
    │  TCP 到 25565  ────▶ │  1. ACL / 限流（读任何字节之前）    │
    │                      │  2. 读握手，取出 host / port / 意图 │
    │                      │  3. 归一化 host，查路由表           │
    │                      │  4. 选实例（健康优先 + 权重）       │
    │                      │  5. 拨号后端 ─────────────────────▶ │
    │                      │  6. 按模式决定是否先写 PROXY 头     │
    │                      │                                    │
    │  ────────────────────┼──── 之后字节级双向转发 ───────────▶ │
    │                      │                                    │
    │          加密在客户端与后端之间端到端建立（larxy 不参与、不解析）
```

**为什么「不终止加密」是核心设计而不是偷懒**：

- 不接管登录，就**不可能**强制正版、伪造身份或改 `online-mode`——这是明确写下来的非目标；
- 反过来，任何加密方式（包括未来版本的改动、各种 mod）都不会让代理失效，因为它根本不看加密之后的内容；
- 代价是代理拿不到玩家 UUID（需要时只能按名字派生离线 UUID），以及拿不到加密后的任何统计。

**为什么要做健康检查**：一条路由挂多台后端时，「轮询」和「别把玩家送到挂掉的机器上」是两件事。健康状态只影响**选择顺序**，不阻止尝试——探测误报比后端真挂更常见。

---

## 快速开始

### 环境要求

| 工具 | 版本 | 说明 |
|---|---|---|
| Go | **1.26+**（本仓库用 1.27.1） | `modernc.org/sqlite` 要求 Go 1.26+。`GOTOOLCHAIN=auto` 会按 `go.mod` 自动拉取 |
| Node | 20.19+ 或 22.12+ | Vite 8 的要求；实测用 24 |
| pnpm | 12.x | 前端包管理；实测 12.8.1 |
| npm | 任意近期版本 | 只用于 `test/e2e` 的端到端套件 |

### 构建

**必须先构建前端**：Vite 的输出直接写进 `internal/web/dist`，Go 用 `//go:embed all:dist` 把它编进二进制。

最省事的方式是用仓库自带的构建脚本，它会先构建前端、再编译二进制，并且**版本号自动从 git tag 派生**：

```bash
cd web && pnpm install && cd ..   # 只需一次
./scripts/build.sh                # 前端 + 二进制
```

Windows（PowerShell）：

```powershell
cd web; pnpm install; cd ..       # 只需一次
.\scripts\build.ps1
```

脚本做三件事，最后一行会打印实际的 `--version`：

```
==> frontend
==> binary  version=v1.0 commit=<短哈希>
==> larxy v1.0 (<短哈希>)
```

| 参数 | 作用 |
|---|---|
| `--skip-web` / `-SkipWeb` | 跳过前端，只重编译 Go。改了 Go 代码时用 |
| `--out <path>` / `-Out <path>` | 指定输出路径（默认 `larxy` / `larxy.exe`） |

手动构建也行，只是**不会带上版本信息**：

```bash
cd web && pnpm build              # = vite build && vue-tsc --noEmit && postbuild
cd .. && go build -o larxy ./cmd/larxy
```

> `internal/web/dist` 里有一个被跟踪的 `.gitkeep`，因为 `//go:embed` 要求目录存在。每次
> `pnpm build` 会清空该目录，`web/scripts/postbuild.mjs` 负责把它放回去。

### 版本号从哪来

构建脚本用 `git describe --tags --always --dirty` 取版本，用 `git rev-parse --short HEAD` 取提交：

| 情况 | `--version` 显示 |
|---|---|
| 正好在打了 tag 的提交上（当前为 `v1.0`） | `larxy v1.0 (<sha>)` |
| 在两次 tag 之间 | `larxy <sha> (<sha>)` |
| 工作区有未提交改动 | 追加 `-dirty` |
| 没有 git（源码包、无 tag 的浅克隆） | `larxy dev (none)` |

**刻意不手写版本号**：手写正是"二进制声称自己是某个发布版、实际却不匹配"的来源。
`dev` / `none` 是"没有注入构建元数据"时唯一诚实的标签，所以源码里的默认值永远是它们。

### 前端开发

```bash
cd web && pnpm dev
```

Vite 起在独立端口并把 `/api` 转发到 `http://127.0.0.1:23065`，所以 Go 那边的进程不用动。

### 首次启动

不需要任何配置文件：

```bash
./larxy
```

默认行为：面板监听 `127.0.0.1:23065`，Minecraft 监听 `0.0.0.0:25565`，数据库落在 `data/larxy.db`（目录会自动创建）。

首次启动会创建管理员账号，**密码随机生成并只打印一次到 stderr**：

```
======================================================================
 larxy: created the panel administrator account

   username:  admin
   password:  <随机生成，形如 xxxxxxxxxxxxxxxxxxxxxxxx>

 Write this down now. It is shown once and cannot be recovered, because only
 its argon2id hash is stored. ...
======================================================================
```

> ⚠️ 这条横幅打在 **stderr**。如果你把 stdout 重定向了、或作为服务运行没接住 stderr，
> 就会错过它。**数据库里只有哈希，找不回来**，只能删库重来。

想自己指定密码，在**首次启动之前**设置环境变量：

```bash
LARXY_ADMIN_USERNAME=admin LARXY_ADMIN_PASSWORD='你的密码' ./larxy
```

> 这两个变量只在 `users` 表为空时被读取。**已有账号时它们会被静默忽略**，不会重置密码。

打开 <http://127.0.0.1:23065/> 登录。

### 建实例、建路由、进游戏

1. **实例管理 → 新建实例**：填后端的 `地址:端口`（如 `127.0.0.1:25566`）。保存后面板会在 10 秒内探测到它的版本与人数。
2. **路由管理 → 新建路由**：填一个域名（如 `survival.example.com`），选择上一步的实例。
3. **给域名加 A 记录**，指向这台服务器的公网 IP（larxy 不走 SRV，就是普通 A 记录）。
4. **进游戏**，在「添加服务器」里填**你在路由里配的域名**：
   - 监听端口是 `25565` → 只填域名：`survival.example.com`
   - 监听端口是别的 → 带上端口：`survival.example.com:25566`

> 你在游戏里打的那串字，就是 larxy 用来选路由的键。所以**路由的 `hosts` 里只写域名，不带端口**；
> 端口是握手包里单独的字段。
>
> **不要直接用 IP 连**：那样握手里的就是 IP，匹配不到域名路由；而且裸 IP 是刻意不作回应的（反扫描）。

---

## 使用教程

### 实例（后端服务器）

一个实例就是一台真实的 Minecraft 服务端。字段：

| 字段 | 说明 |
|---|---|
| `name` | 唯一名字，路由用它来引用实例 |
| `address` | `host:port`，larxy 从这里拨号 |
| `enabled` | 关掉 = **移出轮换**（路由选实例时跳过它）。注意：被停用的实例**不会被健康探测**，面板会显示「已停用 · 不在轮换中」 |
| `weight` | 加权轮询的相对份额，`1`–`1000`。权重 2 的实例会拿到权重 1 的两倍连接。**要把后端移出轮换请用 `enabled`，不要把权重设为 0**（0 会被当作 1） |
| `forwarding` | 真实 IP 透传模式，见下 |
| `maintenance` | 维护模式：留在轮换里但**拒绝登录**，服务器列表仍可见 |
| `maintenance_motd` | 维护期间的列表文案 |
| `motd_override` | 不改后端配置也能覆盖列表文案；留空则透传后端自己的 |

**维护模式 vs 停用**：停用是「这台机器暂时不参与」，路由可能因此没有可用实例；维护是「这台机器在做维护，别送人进来」。单实例路由在维护期间**仍然在服务器列表里可见**，这正是两者分开的意义。

### 路由（域名 → 实例）

| 字段 | 说明 |
|---|---|
| `name` | 唯一名字，也是监听器 `default_route` 引用的名字 |
| `hosts` | 精确域名列表 |
| `wildcards` | `*.example.com` 形式。最长后缀优先，且通配**不匹配自己的顶点**（`*.example.com` 不含 `example.com`） |
| `instances` | 目标实例名字列表。多个时按 `lb` 与健康状态选择 |
| `lb` | 负载均衡策略。目前只有 `round_robin`（留空即默认）。**未知策略会被拒绝**，不会被静默忽略 |
| `access` | 本路由自己的 IP / 玩家名规则，见下 |

改完立即生效，无需重启。已经在跑的游戏连接不受影响。

### 真实 IP 透传

| 模式 | 机制 | 后端要求 |
|---|---|---|
| `none` | 不做任何事 | 无。后端看到的是代理的 IP，后端的 IP 封禁与白名单会失效 |
| `proxy_v2` | 在**任何 MC 字节之前**先写 PROXY protocol v2 头 | Paper / Purpur / Folia 原生支持，键为 `proxies.proxy-protocol: true`。Spigot 无内建支持；Fabric / Forge 需要额外的 mod 或插件 |
| `bungee_legacy` | 把客户端 IP / UUID / 属性注入握手地址字段（BungeeCord 的做法） | `spigot.yml` 的 `settings.bungeecord: true`、`server.properties` 的 `online-mode=false`，通常还要 `enforce-secure-profile=false` |

**开启了 `proxy_v2` 之后必须做的运维动作**：后端端口要用防火墙**只放行代理的 IP**。否则任何客户端都能直连后端并伪造自己的源 IP，你配的所有 IP 规则都会失效。larxy 无法替你验证这一点，所以「配置自检」会一直把这条作为提示显示。

**`bungee_legacy` 转发的 UUID 是离线 UUID**（由玩家名派生）。larxy 不终止加密，拿不到正版 UUID；该模式要求后端处于离线模式，后端自己算出的也是同一个离线 UUID，所以身份没变，真正换来的是**客户端 IP**。这个模式会让后端**不再校验正版**。

### 访问控制

**限流与封禁**（全局）

| 字段 | 默认 | 说明 |
|---|---|---|
| `per_second` / `burst` | 关闭 | 每 IP 令牌桶。**默认关闭是有意的**：开着多人游戏界面时客户端每秒刷新一次服务器列表，过紧的预算会把正常玩家也拒掉 |
| `global_per_second` / `global_burst` | 关闭 | 全局令牌桶 |
| `max_connections` / `max_connections_per_ip` | 无限 | 并发连接上限 |
| `ban_after_strikes` / `ban_minutes` | 关闭 | 连续超限多少次后临时封禁多久。封禁在内存里，重启即失效 |

**IP / CIDR 黑白名单**（全局 `proxy.access` + 按路由 `routes[].access`）

两条语义必须记住：

1. **允许列表优先于拒绝列表**——两个列表都命中的地址会被**放行**，所以写在允许范围内的拒绝条目是无效的。
2. **允许列表是排他的**——一旦配置了允许列表，不在里面的地址**会被拒绝**（而不是"仍然允许，只是不享受豁免"）。

**玩家名黑白名单**（`proxy.access.players` + `routes[].access`）

在解析到登录起始包之后、拨号后端之前判定；命中则用配置的文案断开，后端完全不知道这个玩家来过。大小写不敏感。

**两层规则怎么叠加**：全局与路由规则**都要放行**。路由层只能收紧——全局放行不能覆盖路由拒绝，路由放行也不能覆盖全局拒绝。

### 健康检查与负载均衡

- 每 10 秒探测一轮，单次超时 3 秒，并发上限 4。
- `known=false` 表示**还没探测过**，面板显示「尚未探测」；这与「探测了但不通」是两回事。
- 选实例时优先选可达的；**全部不可达时仍会尝试**，因为探测误报比后端真挂更常见。
- 多个可达实例之间按 `weight` 分配。权重相同就是普通轮询。

### 日志与指标

- **连接日志**：每条结束的连接一行，默认保留 7 天（`log.session_retention_days`）。
- **成功的服务器列表查询不记录**：客户端开着多人游戏界面时每秒一次，记下来会把保留窗口塞满噪声。**路由失败的查询会记录**，那通常意味着扫描器或配错的客户端。
- **指标**：每 10 秒一行（`metrics.interval_seconds`），原始保留 7 天，之后折叠成小时聚合保留 30 天。
- 时间序列的**并发数取区间峰值**而不是求和。

### 用户与权限

| 内置角色 | 权限 |
|---|---|
| `admin` | 全部（隐式，不落库） |
| `operator` | 仪表盘、实例读写、路由读写、日志 |
| `viewer` | 仪表盘、实例查看、路由查看、日志 |

8 个权限：`dashboard.view`、`instances.view`、`instances.write`、`routes.view`、`routes.write`、`logs.view`、`users.view`、`users.write`。

- 角色可以按**实例作用域**限定：受限账号只能看到、也只能操作范围内的实例；**路由只有在它的所有目标实例都在范围内时**才可见。
- 受限账号**不能创建实例**（那会绕过作用域）。
- 授权不能超过自己的权限。
- **防锁死不变式**：系统始终保证至少有一个启用状态的全权限管理员。

### 配置自检

仪表盘顶部会自动列出发现的问题。它存在的理由很具体：**这个代理有好几种配错方式，都表现为「面板一切正常、服务器列表全挂」**——面板上一个绿点不是玩家能连上的证据。

| 发现项 | 级别 | 含义 |
|---|---|---|
| `route_no_capacity` | 错误 | 路由下的实例全部被停用，玩家会看到「后端不可用」 |
| `instance_unreachable` | 警告 | 已启用但探测不通（带具体错误） |
| `forwarding_mismatch` | 错误 | 透传模式与「探测不通」同时出现，直接点名要改的后端配置项 |
| `proxy_v2_firewall` | 提示 | 用了 PROXY v2 时的防火墙要求（larxy 无法验证，只能提醒） |
| `listener_loopback` | 警告 | 监听只绑了环回，只有本机能连 |
| `nothing_configured` / `no_routes` | 提示 | 空配置的两种情况 |

---

## 配置参考

### 优先级

```
内置默认值  →  JSON 文件（--config）  →  环境变量  →  命令行参数
```

配置文件里**未知字段会被拒绝**，不会被静默忽略。

### 命令行参数与环境变量

| 参数 | 环境变量 | 默认 | 含义 |
|---|---|---|---|
| `--config` | — | 无 | JSON 配置文件路径 |
| `--bind` | `LARXY_PANEL_BIND` | `127.0.0.1:23065` | 面板监听地址 |
| `--db` | `LARXY_DB_PATH` | `data/larxy.db` | SQLite 路径 |
| `--log-level` | `LARXY_LOG_LEVEL` | `info` | `debug` / `info` / `warn` / `error` |
| `--version` | — | — | 打印版本后退出 |
| — | `LARXY_TRUSTED_PROXIES` | 空 | 逗号分隔的 CIDR。**只有这些对端**发来的 `X-Forwarded-For` / `X-Forwarded-Proto` 会被采信 |
| — | `LARXY_PUBLIC_URLS` | 空 | CSRF 检查额外信任的浏览器来源，如 `https://mc.example.com` |
| — | `LARXY_ADMIN_USERNAME` | `admin` | 首次启动的管理员名（仅空库时生效） |
| — | `LARXY_ADMIN_PASSWORD` | 随机生成 | 首次启动的管理员密码（仅空库时生效） |

### 配置文件

```json
{
  "panel": {
    "bind": "127.0.0.1:23065",
    "trusted_proxies": ["127.0.0.1/32"],
    "public_urls": ["https://mc.example.com"],
    "session_ttl_hours": 12
  },

  "database": { "path": "data/larxy.db" },

  "log": {
    "level": "info",
    "session_retention_days": 7
  },

  "metrics": {
    "interval_seconds": 10,
    "retention_days": 7,
    "hourly_retention_days": 30
  },

  "proxy": {
    "listeners": [
      { "bind": "0.0.0.0:25565" },
      { "bind": "0.0.0.0:25566", "default_route": "survival" }
    ],

    "instances": [
      { "name": "survival-1", "address": "127.0.0.1:30001", "weight": 2, "forwarding": "proxy_v2" },
      { "name": "survival-2", "address": "127.0.0.1:30002", "weight": 1, "forwarding": "proxy_v2" },
      { "name": "creative-1", "address": "127.0.0.1:30003", "forwarding": "none" }
    ],

    "routes": [
      {
        "name": "survival",
        "hosts": ["survival.example.com"],
        "wildcards": ["*.survival.example.com"],
        "instances": ["survival-1", "survival-2"],
        "lb": "round_robin",
        "access": { "deny_ips": ["203.0.113.0/24"], "deny_names": ["Griefer"] }
      },
      {
        "name": "creative",
        "hosts": ["creative.example.com"],
        "instances": ["creative-1"]
      }
    ],

    "status_version_name": "larxy",
    "unmatched_motd": "No server is configured for this address",
    "backend_down_motd": "This server is currently unavailable",
    "denied_motd": "You are not allowed on this server.",
    "answer_unmatched_status": true,

    "handshake_timeout_seconds": 5,
    "login_start_timeout_seconds": 5,
    "backend_dial_timeout_seconds": 3,
    "status_exchange_timeout_seconds": 3,

    "access": {
      "deny": ["198.51.100.0/24"],
      "per_second": 3,
      "burst": 5,
      "max_connections_per_ip": 8,
      "ban_after_strikes": 20,
      "ban_minutes": 10,
      "players": { "deny": ["Griefer"], "message": "This name is not allowed here." }
    }
  }
}
```

### 默认值

| 项 | 默认 |
|---|---|
| 面板监听 | `127.0.0.1:23065` |
| Minecraft 监听 | `0.0.0.0:25565` |
| 数据库 | `data/larxy.db`（目录自动创建） |
| 日志级别 | `info` |
| 面板会话有效期 | 12 小时 |
| `status_version_name` | `larxy` |
| `unmatched_motd` | `No server is configured for this address` |
| `backend_down_motd` | `This server is currently unavailable` |
| `denied_motd` | `You are not allowed on this server.` |
| `answer_unmatched_status` | `true` |
| 四个超时 | 5 / 5 / 3 / 3 秒（都远小于 Minecraft 客户端自己的约 30 秒超时，所以玩家总能看到错误信息而不是干等） |
| 连接日志保留 | 7 天 |
| 指标采样 / 原始保留 / 聚合保留 | 10 秒 / 7 天 / 30 天 |
| 限流与连接上限 | **全部关闭** |

> 配置文件只在**空库**时用来播种实例与路由。一旦面板被使用过，数据以 SQLite 为准——
> 重新套用配置文件会悄悄覆盖你在面板里的修改。

---

## 部署

### 基本形态

```
玩家 ──TCP 25565──▶ larxy ──TCP──▶ 后端 Minecraft
浏览器 ──HTTPS 443──▶ nginx ──HTTP──▶ larxy 面板 127.0.0.1:23065
```

**两条通道是独立的**：面板走 HTTP 反向代理，游戏流量走裸 TCP 直连。**不要把 Minecraft 端口放进 nginx 的 `server` 块**——nginx 的 `http` 处理不了它。

### 放在 nginx 后面（TLS 由 nginx 终止）

完整示例见 [docs/nginx-example.conf](docs/nginx-example.conf)。其中两条是硬要求：

1. **`proxy_set_header Host $host;`**
   larxy 的 CSRF 防护（`net/http.CrossOriginProtection`）在 `Sec-Fetch-Site` 缺失时会比较 `Origin` 与 `Host`。把 Host 改写成 `127.0.0.1:23065` 之后，旧浏览器发出的 POST 会被 403。现代浏览器因为带着 `Sec-Fetch-Site` 而不会暴露这个问题，所以配错了也不一定立刻发现。

2. **`LARXY_TRUSTED_PROXIES=127.0.0.1/32`**（或 `panel.trusted_proxies`）
   否则 nginx 发来的 `X-Forwarded-*` 一律被忽略：
   - 会话 Cookie 不会带 `Secure`；
   - **所有访客都被当成同一个 IP**，于是登录限流（8 次失败 / 5 分钟，按客户端 IP 分桶）变成**全局锁死**——任何人输错 8 次就能把管理员一起关在门外。

   改这两项之后要**重启 larxy**，`panel` 段的配置只在启动时读取。

### 防火墙

| 端口 | 放行给 | 用途 |
|---|---|---|
| `25565`（或你的监听端口） | 公网 | 游戏 |
| `443` | 公网 | 面板（经 nginx） |
| `23065` | **不放行** | 面板本体，只监听环回 |
| 后端端口 | **只放行 larxy** | 尤其开了 `proxy_v2` 之后，这是安全前提而不是优化 |

### 已知的运维陷阱

- **配置了 `proxy_v2` 而没放防火墙**：任何客户端都能直连后端并伪造源 IP。larxy 会一直提示这条。
- **监听只绑了 `127.0.0.1`**：局域网/公网都连不上。自检会报 `listener_loopback`。
- **域名解析出多条 A 记录**：Minecraft 客户端不做故障转移，解析到哪个就连哪个。只有一条是对的时，表现为**时好时坏**。
- **`--config` 里的数据库路径是相对路径**：相对于**进程工作目录**，不是配置文件所在目录。从别的目录启动会打开另一个空库。

---

## 测试

### 单元与集成

```bash
go vet ./...
go test ./...
```

覆盖那些「错了也不报错」的部分：任意 TCP 分段下的帧解码、转发的字节精确性（包括握手与登录起始包挤在同一段里到达）、域名归一化与通配优先级、截断帧必须**立刻失败**而不是空转（空转会让一个端口扫描器耗尽代理）、PROXY v2 头、BungeeCord 字段、限流令牌桶、加权分配、路由规则优先级、指标采样的增量语义。

### 端到端

```bash
cd test/e2e
npm install
npm run verify
```

`run-all.js` 会：

- 为每个套件起**它自己需要的 larxy 进程**，每个用**一次性数据库**（`--db`），所以不会碰你的 `data/larxy.db`；
- 先检查端口是否被占用（占用会导致看起来像代理 bug 的失败）；
- 依赖夹具后端的套件在没有后端时**报 SKIP 而不是 PASS**——跳过不是证据，输出里会写明原因。

夹具后端跑在 **25568**（不是标准的 25565/25566，避免和本机真实服务器抢端口）：

```powershell
cd testserver/paper261
$javaArgs = @('-Xms512M','-Xmx1G','-Ddisable.watchdog=true','-jar','paper.jar','--nogui','--port','25568')
& java @javaArgs
```

细节见 [test/e2e/README.md](test/e2e/README.md)。

### 截图

README 里的截图由真实二进制 + 真实面板生成，不是设计稿：

```powershell
node test/screenshots/make-screenshots.js
```

说明见 [test/screenshots/README.md](test/screenshots/README.md)。

---

## 发布

**打标签就是发布。** `.github/workflows/release.yml` 在推送 `v*` 标签时自动跑：

1. `go vet` + `go test`（**测试不过就不发布**）；
2. 构建前端，再交叉编译三个目标；
3. 解出 `linux/amd64` 产物并执行 `--version`，断言它报出的版本包含该标签——这是唯一能证明"发出去的二进制真能启动"的检查；
4. 用该标签的说明作为发布正文，创建 Release 并上传资产。

产物：

| 文件 | 内容 |
|---|---|
| `larxy_<版本>_windows_amd64.zip` | `larxy.exe` + `README.md` + `LICENSE` |
| `larxy_<版本>_linux_amd64.tar.gz` | 同上，`larxy` |
| `larxy_<版本>_linux_arm64.tar.gz` | 同上 |
| `SHA256SUMS` | 校验和；下载后 `sha256sum -c SHA256SUMS` |

归档解压后是**单个顶层目录**，不会散落一地把当前目录弄乱。加一个平台只需在 `scripts/release.sh` 的 `targets` 里加一行。

**为什么能在 Linux 上交叉编译 Windows 产物**：二进制是纯 Go（`CGO_ENABLED=0`，SQLite 用 `modernc.org/sqlite`），不需要目标平台的头文件和链接器。

### 本地复现

```bash
./scripts/release.sh          # 产物落在 dist/（已被 .gitignore 忽略）
```

### 补发已存在的标签

`v1.0` 在本工作流存在之前就已推送，**推送事件不会再触发**。这种情况用 `workflow_dispatch` 手动指定标签发布（GitHub → Actions → Release → Run workflow），而不是删掉标签重推。

### 推送

```bash
git push
git push origin v1.0     # 标签要单独推，git push 不带它
```

---

## 目录结构

```
cmd/larxy/           入口：参数、首次启动引导、优雅关闭
scripts/             构建与发布脚本（版本号从 git tag 派生）
internal/
  config/            默认值、JSON 文件、环境变量、校验
  store/             SQLite 打开与 PRAGMA、迁移、各仓储
  auth/              argon2id 口令哈希、会话令牌
  api/               HTTP 路由、CSRF、认证、面板 API、SPA 内嵌
  rbac/              权限词汇表与作用域判定
  accountsvc/        账号与角色的业务规则（含防锁死）
  configsvc/         配置写入 + 校验 + 热重载发布
  access/            限流、IP/玩家名规则、临时封禁
  mcproto/           VarInt、帧、握手 / 登录起始 / 状态、PROXY v2、BungeeCord、断连包
  router/            域名归一化、路由表、加权选择
  proxy/             MC 监听器、连接状态机、字节转发、会话注册表
  health/            SLP 探测
  metrics/           采样累积与折叠
  diag/              配置自检规则
  web/               //go:embed 的内嵌面板产物（dist/）
web/                 Vue 3 + TypeScript + naive-ui 源码；visual/ 是组件截图工具
test/e2e/            端到端套件（驱动真实第三方客户端）
test/screenshots/    面板截图工具（CDP）
docs/                设计文档、权限规则、UI 约定、部署示例、协议查证报告
```

---

## 文档索引

| 文档 | 内容 |
|---|---|
| [docs/DESIGN.md](docs/DESIGN.md) | 完整设计：协议约束（含来源）、架构、连接生命周期、每个功能的设计理由与偏离说明 |
| [docs/RBAC.md](docs/RBAC.md) | 权限模型的完整规则：权限表、作用域、授权边界、防锁死 |
| [docs/UI.md](docs/UI.md) | 面板 UI 约定：视觉风格、对比度计算、图标选型、信息架构 |
| [docs/nginx-example.conf](docs/nginx-example.conf) | 反向代理 + TLS 的可直接抄的配置 |
| [docs/PROTOCOL-RESEARCH.md](docs/PROTOCOL-RESEARCH.md) | Minecraft 协议查证报告（握手、SLP、Forge 令牌、版本表） |
| [docs/mockups/panel.html](docs/mockups/panel.html) | 面板设计样稿（单页，可切三套风格）——**是样稿，不是成品截图** |
| [test/e2e/README.md](test/e2e/README.md) | 端到端套件的用法与每个套件覆盖什么 |
| [test/screenshots/README.md](test/screenshots/README.md) | 截图工具的原理与两个踩过的坑 |

---

## 已知限制与非目标

### 明确不做

| 不做 | 原因 |
|---|---|
| **不终止加密** | 因此无法强制正版、无法伪造身份、无法拿到正版 UUID |
| **不做跨服 / 传送** | 一个连接的整个生命周期只对应一个后端，没有 `/server` |
| **不支持基岩版** | Java 与 Bedrock 是两套完全不同的协议，混做会拖垮架构 |
| **不做 Agent / 多节点** | 定位就是单机自托管；没有中转、没有内网穿透、没有远程节点 |
| **不做后端 RCON 控制台** | 广播 / 踢人 / 执行命令暂缓 |
| **不接收 PROXY protocol** | 只发送，不接收。接收需要一套信任策略，当前没有这个需求 |

### 还没做（M5）

| 未完成 | 说明 |
|---|---|
| 压测 | 没有做连接数与吞吐的基准测试 |
| Windows 服务安装 | 目前需要自己用 `sc.exe` / NSSM，或者放到启动项 |
| 发布脚本 | 没有自动打包与校验和 |

### 实现里刻意的取舍

- **成功的服务器列表查询不入库**：客户端开着多人界面时每秒一次，记满保留窗口只会把有用的信息挤掉。
- **允许列表是排他的**：这与"豁免名单"不同，是个会影响既有配置的语义决定，详见 [DESIGN.md §8.2](docs/DESIGN.md)。
- **自检不解析后端返回的登录断连包**：那需要在热路径上加解析，而"登录之后字节级盲转"是根本前提。
- **健康探测会跳过已停用的实例**：给一个不在轮换里的后端显示绿点只会误导。

---

## 许可

[MIT](LICENSE)
