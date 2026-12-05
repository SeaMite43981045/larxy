# larxy 设计方案

> Minecraft Java 版反向代理（单机自托管，单二进制 + 内嵌 Web 面板）
> **基准日期：2026-10-06**（Minecraft Java 最新正式版 **26.3 / 协议 777**；Go 最新稳定 1.27.x）
> 状态：**待评审**。「§16.2 未决项」里带编号的条目需要你拍板。
> 本文档中的协议结论均标注来源；未确证的条目标为「不确定」，不作为实现依据。

---

## 1. 目标与非目标

### 1.1 目标

| 项 | 结论 |
|---|---|
| 形态 | **单机反向代理**：一个进程监听 MC 端口，按客户端上报的域名把连接转发到不同的本地/内网后端 |
| 客户端 | Minecraft **Java 版**，1.8 – 最新（含 26.x 年份版本号） |
| 协议层级 | **L7 只读握手 + 数据透传**：只解析到「明文阶段」，之后字节级盲转发 |
| 加密 | **不终止加密**，端到端仍是「客户端 ↔ 后端」 |
| 面板 | 内嵌 Vue 3 + TypeScript + naive-ui，挂在独立端口 |
| 部署 | 单个 Go 二进制（前端产物 `go:embed`），Windows 为主要运行平台 |
| 存储 | SQLite 单文件 |

### 1.2 非目标（明确不做，避免范围蔓延）

- ❌ **不终止加密**：不做登录接管，因此无法改 `online-mode`、无法强制正版、无法伪造玩家身份。
- ❌ **不做跨服/传送**：没有 `/server` 命令、不能在代理层切换后端。一个连接的整个生命周期只对应一个后端。
- ❌ **不支持基岩版**：不做 UDP/RakNet。Java 与 Bedrock 是两套完全不同的协议，混做会拖垮架构。
- ❌ **不做 Agent / 多节点**：没有中转服务器、没有内网穿透、没有远程节点管理。这是你已确认的。
- ~~**不做多用户 RBAC**~~：**该决策已被取代**——多用户、8 个权限、按实例作用域限定均已实现，规则见 [RBAC.md](RBAC.md)。保留此条只为记录当初的范围判断。
- ⏸ **不做后端 RCON 控制台**：广播/踢人/执行命令暂缓，视后续需要再加。

---

## 2. 协议约束事实（已查证，作为实现依据）

> 来源：minecraft.wiki 的 [Java Edition protocol/Packets](https://minecraft.wiki/w/Java_Edition_protocol/Packets)、[Server List Ping](https://minecraft.wiki/w/Java_Edition_protocol/Server_List_Ping)、[Protocol version](https://minecraft.wiki/w/Protocol_version)、[Encryption](https://minecraft.wiki/w/Java_Edition_protocol/Encryption)、[FAQ](https://minecraft.wiki/w/Java_Edition_protocol/FAQ)，协议号表与 PrismarineJS minecraft-data 交叉验证一致。

### 2.1 Handshake（state=handshaking, packet id `0x00`）

```
Protocol Version : VarInt
Server Address   : String(255)     // 客户端填写的地址（见 2.5）
Server Port      : Unsigned Short
Intent           : VarInt          // 1=Status, 2=Login, 3=Transfer
```

- **Intent=3（Transfer）自 1.20.5 引入，语义等同 Login**，必须走同一条登录处理路径。
- Server Address 上限 255 字符（UTF-16 code unit 计）。

### 2.2 明文边界：这是整个代理的立足点

登录顺序（在线模式）：`Handshake(2)` → **C→S Login Start** → `S→C Encryption Request` → Encryption Response → 启用加密 → Set Compression → Login Success。

- ✅ **Login Start 在 Encryption Request 之前发送，因此是明文。代理无需终止加密即可拿到玩家名。**
- ⚠️ **加密启用后，连帧长度字段都被加密**（原文：length、packet ID、data length 都在加密范围内）。→ 一旦读到 Encryption Request，**必须立刻停止一切解析，转纯字节转发**，否则必然把密文当协议解析并造成数据损坏。
- ⚠️ **不要把 `online-mode=false` 等同于「永不明文」**：1.20.5+ 的协议支持「不认证但仍加密」（发 `Should authenticate=false` 的 Encryption Request），第三方服务端可能这么做。→ 判据只能是「有没有看到 Encryption Request 包」，不能是配置推断。
- ⚠️ Login Start 里的 UUID 字段**原版服务端不使用**（wiki 原文 "Unused by the vanilla server"），离线模式下**不可作为身份依据**。
- ⚠️ 不要假设 Login Start 的下一帧就是 Encryption Request（可能夹 Set Compression 或插件包）→ **必须按帧循环解析，逐帧判断**。

### 2.3 帧格式与压缩

| 状态 | 结构 |
|---|---|
| 未压缩 | `[Length VarInt][Packet ID VarInt][Data]` |
| 压缩启用后 | `[Packet Length VarInt][Data Length VarInt][ID+Data]` |

- 压缩：`Set Compression`（login `0x03`，字段 `Threshold VarInt`）。**阈值从包里读，不硬编码**（社区共识 256，但未反编译 jar 验证）。
- **切换帧解析器的时机 = 解析完 Set Compression 这一帧之后**，提前或延后都会错位。
- 包长上限 `2^21-1 = 2097151`，且 Length 字段自身 ≤ 3 字节。
- VarInt ≤ 5 字节；**负数必满 5 字节**（`-1` = `FF FF FF FF 0F`）；**超长编码合法**（`81 00` 也是 1）。
- ⚠️ **绝不能"一次 read 就当拿到完整包"**：必须累积缓冲、反复试读 Length VarInt、读不满就等更多数据、满 Length 才切帧、余字节留给下一帧。VarInt 本身也可能被 TCP 拆开，"读不到停止位"必须当作「等数据」而非「报错」。

### 2.4 Server List Ping（Intent=1）

`Handshake(1)` → `Status Request(0x00, 无字段)` → `Status Response(0x00, JSON String(32767))` → `Ping Request(0x01, Long)` → `Pong Response(0x01, 同值)` → 关闭。

- **Status Request 可被客户端完全跳过**，直接发 Ping Request → 服务端实现必须容忍。
- **Ping 的 Long 自 1.7 就存在**（"1.19 引入"的说法已证伪），**必须原样回显**。
- 客户端若拿不到格式正确的 JSON，会**关连接并退回 legacy ping**（所以畸形响应会导致看到 `0xFE` 包，别误判为攻击）。
- `description` **同时可能是字符串或 chat component 对象**（Spigot/Paper 返回完整 component）→ 解析器两种都要能处理。
- `favicon` 必须恰好 64×64 PNG、Base64、前缀 `data:image/png;base64,`，1.13 起不支持换行。
- `players.max/online` 上限 `2^31-1`，超出会被回落成 20。
- ⚠️ `previewsChat` 字段在 wiki 字段列表中**不存在**，存在性与语义无法确认 → **不实现**，未知字段按原文透传。

### 2.5 域名路由的前提（已按你的部署方式简化）

wiki 原文：SRV 记录是**完整重定向**——`_minecraft._tcp.example.com` 指向 `mc.example.org` 时，连 `example.com` 的用户会在 Server Address 里送 **`mc.example.org`**。

**你的部署用 A 记录，不使用 SRV → 客户端送出的就是用户输入的域名原文**，因此：

- ✅ 可以做干净的**精确域名匹配**，不需要 mc-router 那套 `-simplify-srv` 归一化。
- ⚠️ 仍有一个例外要兜底：**1.17.1+ 若用户填字面 IP，客户端会做反向 DNS**，成功则用反查结果填该字段。→ 端口绑定 + 默认后端 + 未匹配诊断三者都要有。
- ⚠️ Port 字段是**客户端实际连接的端口**（不是恒为 25565）。

### 2.6 Legacy ping

- 判据：**首字节 `0xFE`** → legacy 分支；否则按现代帧解析。Handshake 帧长远小于 127，首字节永不为 `0xFE`，判定无冲突。
- 现代客户端也会发它（服务端 30 秒无响应、或连接被立即关闭时）→ **可作为上游不健康的信号**。
- 客户端不会主动关闭该连接 → **代理必须自己设超时清理**。
- 处理策略：回一个 `0xFF` kick 包（协议号字段填 `127`，让老客户端认为不兼容）后关闭。是否需要支持完整 1.6 应答，见 §16 未决项。

### 2.7 版本与状态机

- 1.20.2（`764`）引入 **Configuration 状态**。但**对本代理几乎无影响**，因为：在线模式下加密后已是纯字节管道；离线模式下我们**只解析 Login Start，到 Login Success 之后就不再解析**（不需要解析 config/play）。
- 若未来要解析离线模式的 config/play：`login/configuration/play` 三个状态里的 `0x00` 是**三个不同的包**，绝不可复用同一张 packet id 映射表。
- **未知/超前协议号一律保守处理**（只透传不解析）。
- 协议号参考：1.8.9=47、1.9=107、1.12.2=340、1.16.5=754、1.17=755、1.18.2=758、1.19.4=762、1.20.1=763、1.20.2=764、1.20.4=765、1.20.6=766、1.21=767、1.21.2/3=768、1.21.4=769、1.21.5=770、**1.21.6=771**、1.21.7/1.21.8=772、1.21.9/10=773、1.21.11=774、26.1=775、26.2=776、**26.3=777**。开发版 ≥ `0x40000000`。
- ⚠️ 协议号相同只是兼容的**必要条件**，不能据此断定兼容。

---

## 3. 架构与进程模型

单进程、单二进制。分层：

```
                 ┌──────────────────────────────────────────┐
   MC 客户端 ───▶ │ Listener (TCP :25565)                    │
                 │   ↓ ACL / 连接速率限制                    │
                 │ Handshake Reader (明文阶段解析)            │
                 │   ↓                                       │
                 │ Router (域名 → Route)                     │
                 │   ↓                                       │
                 │ Balancer + HealthChecker (后端池)          │
                 │   ↓                                       │
                 │ Forwarder (PROXY v2 注入 / \0 注入 / 透传)  │
                 │   ↓                                       │
                 │ Splice (双向 io.Copy，纯字节)  ───────────▶ │ MC 后端
                 └──────────────────────────────────────────┘
                                    │ 事件 / 采样
                                    ▼
                 ┌──────────────────────────────────────────┐
                 │ Store(SQLite) │ Metrics │ Session Registry │
                 └──────────────────────────────────────────┘
                                    ▲
                 ┌──────────────────────────────────────────┐
                 │ HTTP API (:8080) + WebSocket + 内嵌 SPA    │
                 └──────────────────────────────────────────┘
```

**关键设计原则**

1. **数据面与控制面隔离**：连接处理路径不查 SQLite，路由表/规则表常驻内存（写时更新 + 原子替换），避免每连接一次 DB 查询。
2. **解析器可降级**：任何解析异常都不导致断连，而是**直接退化到纯透传**（把已读字节原样回放）。宁可少统计数据，也不能影响玩家进服。
3. **一个连接 == 一个后端**：选定后不变，不做连接中途迁移。
4. **未知即透传**：不认识的协议号、状态、包类型 → 停止解析。

---

## 4. 连接生命周期（核心时序）

```
accept
 │  设置首包读超时（默认 5s，可配）
 ├─▶ [可选] 若开启 receive-proxy-protocol：先解析 PROXY 头，得到真实客户端 IP
 ├─▶ 取客户端 IP → 全局 + 单 IP 令牌桶
 │       ├─ 超限 → 记录 → （按配置）直接关闭，或回自定义状态响应
 │       └─ 通过
 ├─▶ Peek 首字节
 │       └─ == 0xFE → Legacy 分支：回 0xFF kick（协议号 127）→ 关闭
 ├─▶ 按帧读 Handshake → { protocolVersion, host, port, intent }
 │       ├─ 解析失败 / 帧过大 / 未知 intent → 停止解析，按"无匹配"策略处理
 │       └─ 成功
 ├─▶ Router 匹配 host → Route（含后端池）或 default
 │       └─ 无匹配 → 无匹配策略（见 §5.4）
 ├─▶ intent == 1（STATUS）
 │       ├─ 本地应答路径（路由标记为离线/维护/无健康后端）：
 │       │     构造 Status Response（自定义 MOTD / 维护文案 / 聚合人数）
 │       │     → 读 Ping Request → 原样回显 Long → 关闭
 │       └─ 透传路径（默认）：
 │             选后端 → [PROXY 头] → 回放 Handshake → 转发后续帧
 │             → 读 Status Response → 按需改写 JSON（覆盖 MOTD / 聚合人数 / 保留 favicon 与 sample）
 │             → Ping 原样透传 → 关闭
 └─▶ intent == 2 或 3（LOGIN / TRANSFER）
        ├─ 选后端 → dial（默认 5s 超时）
        │     └─ 失败 → 若配置了"后端不可用提示"：尝试以该协议号发 Disconnect 包
        │              （可选能力，见 §16）；否则直接关闭
        ├─ [可选] 写 PROXY protocol v2 头
        ├─ 回放 Handshake（原文，或按 §6 改写 Server Address 做 \0 注入）
        ├─ 明文解析循环：
        │     ├─ Login Start        → 取 player name（+ UUID，标记不可信）→ 写入连接档案
        │     ├─ Set Compression    → 记录 threshold → 切换帧解析器 → 继续
        │     ├─ Encryption Request → 立即停止解析 → break
        │     └─ 其它/无法识别       → 停止解析 → break
        └─ Splice：两个 goroutine io.Copy + CloseWrite 半关闭
              ├─ 累计上下行字节、首字节延迟、持续时长
              └─ [可选] 空闲超时（默认关闭，MC 有心跳）
close
 └─▶ 落库会话记录 → 更新在线注册表 → 推送 WebSocket 事件（join/leave）
```

**为什么「停止解析」要放在 Encryption Request**：加密后连 length 都是密文（§2.2）。这是整条链路上最不能错的一步，会作为单元测试的头号用例。

### 4.1 从 mc-router 源码学到的硬性约束（已核实，逐条附证据）

参考实现：`itzg/mc-router` @ `3b9fb8f`（本地完整 clone 已审阅）。以下每条都对应它的实测缺陷或刻意取舍，我据此定规则：

1. **帧读取遇到 EOF 必须立即返回错误。** mc-router 的 `mcproto/read.go:220-243` 吞掉了 `io.EOF`，导致「客户端声明包长后直接断开」时读循环以 10Hz 空转且永不返回 → goroutine + socket 永久泄漏，**一个纯扫描器就能打垮进程**（已实测复现）。我们的读路径：EOF → 立即返回并关闭。**禁止任何「读不满就 sleep 重试」的循环。**
2. **不要假设「长度字段占 1 字节」。** mc-router 把 `PacketLengthFieldBytes` 硬编码为 1（`types.go:145`），当 Handshake 线上长度 ≥128 字节（外层 VarInt 变 2 字节，例如 Forge 或长域名）时偏移少 1 → 后续 status 解析错位（issue #596 根因）。我们要**用计数 reader 记录实际消费字节数**。
3. **回放缓冲不能假设「里面只有 Handshake」。** `bufio` 会按块（默认 4096）预读，缓冲里往往已含客户端同段发来的 Login Start / Status Request。→ 回放对象必须是「缓冲 + 已消费偏移」，并显式记录 Handshake 占多少字节。
4. **自己应答 status 时必须先消费掉客户端已发出的 Status Request**，再写响应；正确做法是 `io.MultiReader(已缓冲, liveConn)` 拼回流。mc-router 曾因新建 reader 丢掉缓冲（白等 3 秒），并因 ping 载荷类型断言写错（`*PingPayload` vs `PingPayload`）导致 **pong 永不发送 → Java 客户端判定列表查询失败、不显示 MOTD**（issue #596）。
5. **`version.protocol` 必须回显客户端自己的协议号**，不能回死值，否则客户端把该服务器项标为「版本不兼容」而不显示 MOTD。同时 `version.name` 要给像样的版本名（mc-router 恒回 `"1.7+"` 属半成品）。
6. **收到 Ping 必须回同一 Long 值**，否则客户端不认。
7. **内存分配前先校验上限**：VarInt ≤5 字节、帧长 ≤ `2^21-1`。mc-router 按声明长度直接 `make([]byte, frame.Length)`，缺校验即内存放大攻击面。
8. **status 请求不得产生任何「玩家上线」副作用**（mc-router 专门断言 status ping 不得触发后端唤醒；对应我们：不计入在线玩家、不触发启动类动作，只计 ping 指标）。
9. **路由归一化必须有且只有一个函数**，所有查表路径（匹配、是否有路由、ACL、MOTD 覆盖）共用。mc-router 的 `HasRoute()` 漏了归一化 → SRV 风格主机名静默断连。
10. **玩家名只读到 Login Start 为止**；UUID 按版本分段解析（1.19–1.19.2 有签名数据；1.19.2 ≤ v < 1.20.2 有可选 UUID 布尔；v ≥ 1.20.2 无条件 16 字节）。**离线模式要自己派生 UUID**（原版算法：`OfflinePlayer:<name>` 的 MD5 版本 3 UUID），mc-router 直接输出全零 UUID 是缺陷。
11. **PROXY protocol 的信任策略不能用「默认信任」。** mc-router 在 `-trusted-proxies` 为空时一律 `USE`（等于信任任何客户端发来的 PROXY 头），可被用来**伪造源 IP 绕过 IP 黑白名单**。我们不启用接收模式即无此面；若启用，**强制要求非空信任列表**，并拒绝非信任来源的头部。
12. **限流不该做成「全局延迟型 accept 节奏控制」。** mc-router 用全局单桶 + `Take()` 延迟 accept 且**永不拒绝**：一个 IP 就能占满全局配额把正常玩家一起拖慢。我们改成 **per-IP 令牌桶 + 全局并发上限 + 立即拒绝**。

---

## 5. 路由与匹配

### 5.1 归一化

取 Handshake 的 Server Address，依次：去首尾空白 → 转小写 → 去末尾 `.`。匹配键为**主机名（不含端口）**。IP 字面量保留原样。

### 5.2 匹配顺序（首个命中即返回）

1. **精确匹配** 主机名（路由可绑定多个别名主机名）
2. **通配符匹配** `*.example.com`（多个命中时取**最长后缀**优先）
3. **端口绑定**（`监听端口 → 路由`，用于「用户填了 IP」或不分域名的场景）
4. **默认后端**（default route）
5. **无匹配策略**（见 §5.4）

### 5.3 未匹配诊断（替代 SRV 归一化）

记录未命中的主机名到 `unmatched_hosts`（次数、最近时间、来源 IP、协议号）。面板上提供「候选路由」列表，一键把某个未命中主机名加成某路由的别名。

> 这条是为了解决「用户填了 `MC.example.com`（大小写）」「填了 IP（1.17.1+ 反向 DNS 得到别的名字）」「填了带尾点的 FQDN」这类问题——**用诊断+一键修复代替猜测式的模糊匹配**。

### 5.4 无匹配时的行为（**待确认**）

候选方案：

- **A. 直接关闭连接**（mc-router 默认思路，可挡掉端口扫描器，但用户侧只看到 "Connection refused/超时"，无解释）
- **B. 回一个自定义 Status Response**（例如 "No route for this address"），仅在 intent=1 时可行；intent=2 时仍需关闭
- **C. 落到默认后端**（若配置了）

**推荐（细化后的规则）**：

1. host 形如**裸 IP 字面量**（扫描器的默认行为）→ **静默立即关闭**，不回任何字节（保持反扫描姿态，且绝不 hang）。
2. host 落在**你已声明的域名空间**（某路由的通配范围内）但未映射到路由 → 若是 status 请求则回一个**最小 Status Response**（`description.text` 给提示文案、`version.protocol` **回显客户端自己的协议号**、`version.name` 给占位版本名）后关闭；若是登录请求则直接关闭。
3. 配置了**默认后端** → 直接走默认后端（优先级高于 1、2）。
4. 三种情况全部记入 `unmatched_hosts` 诊断。

> 这样既不变成「可枚举路由的扫描器」，又不至于让打错域名的玩家完全看不到提示。**需要你确认。**

---

## 6. 真实 IP 透传（已确认要做）

后端要知道玩家真实 IP（封禁/白名单/日志）。两条路，**按后端粒度配置**（不同后端能力不同）：

| 模式 | 机制 | 后端要求 | 代价 |
|---|---|---|---|
### 6.1 模式 A：PROXY protocol v2（推荐默认）

- **Paper 侧开关**：`config/paper-global.yml` → `proxies.proxy-protocol: false`（默认 `false`）
  - 证据：`_research\paper_GlobalConfiguration.java:106-140`（`class Proxies` 下的 `public boolean proxyProtocol = false;` 在 `:137`）+ PaperMC 官方文档 `### proxy-protocol` 条目（描述 *"Whether the server should process PROXY Protocol messages. This is completely unrelated to Velocity or BungeeCord. Only enable this if you are using HAProxy or similar"*）。
  - 官方文档明确：**与 BungeeCord / BungeeGuard / Velocity 转发完全无关**——我们正是它的目标用途。
- **v1 还是 v2**：Paper 用 Netty `HAProxyMessageDecoder`，**v1 与 v2 都接受**（`_research\netty_HAProxyMessageDecoder.java:323-334` 的 `detectProtocol` 同时返回 V1/V2）。**我们发 v2**（二进制、无 v1 的 108 字节行上限）。`TransportProtocol` 依本端地址族选 `TCPv4`/`TCPv6`。
- **时序（硬性）**：必须是**连接建立后的第一批字节，先于任何 MC 字节**。规范原文：*"sent immediately and at once upon the connection establishment and prepended before any data"*、*"The receiver MUST NOT start processing the connection before it receives a complete and valid PROXY protocol header"*（`_research\proxy-protocol-spec.txt:169-199`）。不要求同一 TCP 段（TCP 是流）。
- **开了之后后端发生什么**：Paper 直接 `connection.address = new InetSocketAddress(message.sourceAddress(), message.sourcePort())` → **IP 封禁、登录日志、`player.getAddress()` 自动使用真实 IP**；白名单按名字/UUID，不受影响。**不需要改任何其它配置，`online-mode` 可以保持 `true`。** 插件另可读 `connection.haProxyAddress`（`getHAProxyAddress()`）看代理地址。
- ⚠️ **必须配套的运维动作（容易漏）**：开启后**任何直连都会直接失败**——客户端不发 header，decoder 报错断连，**玩家连 MC 的报错都看不到**。且 Paper 启动会警告 *"Using HAProxy, please ensure the server port is adequately firewalled."* → **后端端口必须用防火墙只放行代理 IP**，否则任何客户端都能伪造源 IP。面板的「配置自检」要把这条作为强制检查项。
- **各服务端支持情况**：
  | 服务端 | 支持方式 |
  |---|---|
  | Paper / Purpur / Folia | 原生，键同上（Purpur/Folia 为 Paper 分叉，继承该键，未逐字验证文档） |
  | Spigot | **无内建支持**（该功能是 Paper 自己加在 patch 里的），需插件 `HAProxyDetector` / `HAProxyDetector-Fork`（Spigot 端还需 ProtocolLib）；**与 Paper 内建不兼容，需关掉 Paper 的 `proxy-protocol`** |
  | Fabric / Quilt | mod `PanSzelescik/proxy-protocol-support`，配置 `config/proxy_protocol_support.json`：`enableProxyProtocol`（默认 true）、`proxyServerIPs`（默认 `["127.0.0.1"]`）、`directAccessIPs`、`whitelistTCPShieldServers` |
  | NeoForge | mod `AurLemon/proxy-protocol`，配置 `proxy-protocol.json`（服务器根目录）：`enable-proxy-protocol`（默认 false）、`proxy-protocol-whitelisted-ips`、`allow-direct-connections`、`whitelist-mode` 等。**仅 NeoForge 1.21.1 在维护**；Forge 1.16.5/1.18.2/1.20.1 模块已停止维护 |
  | 原版加载器 | **均不支持** |
  → 面板按后端标注「该后端是否支持 / 需要哪个 mod」，避免误配。

### 6.2 模式 B：BungeeCord 传统转发（`\0` 注入）

**精确格式（两处独立一手来源，注意它们并不一致）**

BungeeCord 自己的实现（`ServerConnector.connected()`，原文）：
```
newHost = host + "\00" + sanitizeAddress(ip) + "\00" + user.getUUID()
// 仅当 loginProfile.getProperties().length > 0 时再追加：
//   + "\00" + GSON.toJson( properties )
```
→ **最少 3 段、最多 4 段**；第 4 段（属性 JSON）**只在正版登录且有属性时才出现**。

Velocity 的实现（`v4_PlayerDataForwarding.java:154-173`）**总是写 4 段**（无属性时写 `[]`），且用 `profile.getUndashedId()`。其注释：*"...the original host, the player's IP, their UUID (undashed), and if you are in online-mode, their login properties (from Mojang)."*（`LEGACY_SEPARATOR = '\0'` 见 `:50`；BungeeGuard 变体在属性里追加 `bungeeguard-token`，见 `:52,175-196`。）

**UUID 带不带横线**：BungeeCord 写**带横线**、Velocity 写**不带横线**；Paper 用 `UndashedUuid.fromStringLenient(split[2])` 解析 → **两者都接受**。我们输出不带横线。

**后端的校验逻辑（直接决定"我们能否冒充"）**——Paper/Spigot 的 `ServerHandshakePacketListenerImpl` 补丁：

- `packet.hostName().split("\00")`，要求**段数 == 3 或 4**；
- 且 `split[1]` 必须匹配 `HOST_PATTERN = [0-9a-f\.:]{0,45}`，否则断开并提示 `If you wish to use IP forwarding, please enable it in your BungeeCord config as well!`
- `split[3]` 被当作 `connection.spoofedProfile`；
- 若后端 `bungeecord: false` 却收到 3/4 段且 `split[1]` 合法 → 断开并提示 `Unknown data in login hostname, did you forget to enable BungeeCord in spigot.yml?`

→ **格式上没有任何密码学校验**，"我们自己冒充 BungeeCord"技术上完全可行。**上面两条错误消息直接给面板的「配置自检」用**：后端报这两句，就是模式 B 的配置没对上。

**后端配置**：

- `spigot.yml` → `settings.bungeecord: true`（默认 `false`；文档 *"Receiving forwarded player-data and source ips"*，证据 `_research\paperdocs_spigot.yml:53-58`）
- **强制** `server.properties` → `online-mode=false`：`spoofedUUID` / `spoofedProfile` 只在 `createOfflineProfile()` 分支被消费，而该分支**仅当 `usesAuthentication()==false` 时可达**（online-mode=true 会发 Encryption Request，之后全程密文，注入也无意义）。
- 通常还需 `enforce-secure-profile=false`（默认 `true`，会拒绝无 Mojang 签名公钥的玩家）。
- `paper-global.yml` → `proxies.bungee-cord.online-mode`：**已核实它不做任何 Mojang 校验**，只影响重名重复登录判定与用户名校验（参与 `isProxyOnlineMode()`，`paper_GlobalConfiguration.java:109-113,138-139`）→ 应与代理自身的 online-mode 语义保持一致。
- 后端**不需要**访问 Mojang 会话服务（离线模式不调 `hasJoinedServer`）。

**我们的实现约束**：

- 不跟 Mojang 认证 → **推荐省略第 4 段**（写 3 段，与 BungeeCord 行为一致），因为第 4 段正是长度风险的主要来源。
- UUID 自行派生：原版离线算法（`OfflinePlayer:<name>`，MD5 版本 3，输出不带横线）。
- **长度处理（比原先写的更细）**：
  - Spigot/Paper 把 host 读取上限从 255 提到了 `Short.MAX_VALUE`(32767)（`ClientIntentionPacket` 补丁 "Spigot - increase max hostName length"）→ **Paper 系不卡 255**；但**原版 / Fabric / Forge / NeoForge 仍是 `readUtf(255)`**，超限会在**解码阶段直接抛异常断连**（连 Paper 的友好提示都看不到）。
  - 外层 frame 的 Length VarInt 与字符串长度 VarInt 都必须按 **UTF-8 字节数**重算（**不是**字符数）。
  - 最易爆的是第 4 段正版属性 JSON（皮肤签名），能把总长推到几百字节 → 又一个省略第 4 段的理由。
- **IPv6 约束**：`sanitizeAddress` 会剥掉 `%scope`，且 `HOST_PATTERN` 只允许**小写十六进制 / 点 / 冒号** → IPv6 必须**小写、无方括号、无 scope**。面板的输入校验必须按这个规则，否则后端会静默断开。

**安全警告（Paper 官方原话）**：源码注释直言 BungeeCord IP forwarding *"is not secure"*（`_research\paper_VelocityProxy.java:22-25`），官方文档写 *"Legacy forwarding is fundamentally insecure"*。Paper **完全信任** `split[1]` 的 IP 与 `split[2]` 的 UUID，不向 Mojang 核验、无签名 → **后端端口必须只对代理开放**，否则任何人都能伪造 IP / UUID / 皮肤属性。缓解手段是 BungeeGuard。

### 6.3 不可行方案（已排除，避免以后返工）

**Velocity Modern Forwarding 不可用**：它走 Login Plugin Request/Response，且需要代理持有玩家公钥并做 HMAC 签名（`v4_PlayerDataForwarding.java:40,44-48`，`MODERN_DEFAULT / WITH_KEY / WITH_KEY_V2 / LAZY_SESSION`，依赖 `IdentifiedKey`）。这意味着**代理必须自己完成 encryption request/response 与 Mojang 认证**——与「不终止加密」的架构根本冲突。**永久排除，不列入路线图。**

### 6.4 安全影响（你已确认接受，此处明确记录）

开启模式 B 后，后端的正版校验实际由**代理**承担，而**代理不做任何认证** → 等价于整条链路是离线模式：任何名字都能进服、UUID 由代理派生。故定下三条硬规则：

1. 模式 B **默认关闭**；开启时面板必须显示红色安全提示（后端将不再验证正版）。
2. 代理的 IP 黑白名单与玩家名规则必须**在代理层真正生效**，不能依赖后端——因为后端的 IP 与身份都来自代理注入。
3. 若未来需要正版校验，唯一出路是实现认证（＝放弃「不终止加密」），届时应作为独立架构决策重新评估，而不是偷偷加进现有链路。

> ✅ **已核实（原「待实测」项）**：`proxies.bungee-cord.online-mode` **不做 Mojang 校验**，只影响重名重复登录判定与用户名校验。M3 实测仍会验证「Paper 是否信任注入 UUID、是否回退到离线派生」，但它已不再是设计阻塞项。

---

## 7. 负载均衡与健康检查

- **适用前提**：一条路由可挂多个后端（`backends` 表）。单后端时逻辑退化。
- **策略**（**待确认**推荐值）：`最少连接`（默认）/ `轮询` / `随机`。选后端发生在 **Handshake 之后、dial 之前**；连接选定后不变（天然粘性）。
- **主动健康检查**：周期性对该后端做 SLP ping（TCP 连接 + Status 请求 + 读响应），间隔默认 10s（**待确认**）。
  - 连续失败 `N` 次（默认 3）→ 标记 `unhealthy` → 不再分配新连接
  - 连续成功 `M` 次（默认 2）→ 恢复
- **被动探测**：dial 失败 / 转发中途立即 RST 也计入失败计数，避免只依赖轮询间隔。
- **全后端不健康**：降级为 §5.4 的本地 Status 应答（配合「维护中」MOTD）。
- ⚠️ 客户端连接超时约 **30 秒**（mc-router 文档与社区经验），所有 dial / 等待逻辑必须远小于它，否则玩家看到超时。

---

## 8. 限流与访问控制

| 能力 | 设计 |
|---|---|
| 连接速率限制 | 全局令牌桶 + **每 IP 令牌桶**（默认 `1 conn/s`，burst `3`）→ **待确认**数值 |
| IP/CIDR 规则 | 允许列表优先于拒绝列表（与 mc-router 语义一致）；支持全局规则 + 按路由规则 |
| 自动封禁 | 连续超限 `K` 次 → 临时封禁 `N` 分钟（内存表 + 可选持久化） |
| 玩家名黑白名单 | 在解析到 Login Start 之后判断；命中拒绝则**在加密前断开**（此时还未进入不可解析阶段，可安全断开） |
| 连接数上限 | 全局 + 每 IP 并发连接数上限 |

### 8.1 已实现的部分与两处偏离

已实现：**每 IP 令牌桶**（立即拒绝，不延迟）、全局令牌桶、允许/拒绝 CIDR 规则、
全局与每 IP 并发连接上限、连续超限后的临时封禁，以及每地址状态的有界表。
**玩家名黑白名单已实现**：在解析到 Login Start 之后判定，命中则在**拨后端之前**拒绝，
所以后端完全不知道这个玩家来过（测试用一个抓包 socket 断言后端字节里从未出现该名字）。
名字按**大小写不敏感**匹配——Minecraft 的唯一性判定就是大小写不敏感的，
否则把 `Notch` 写成 `notch` 就能绕过规则。

这个判定要求**先读 Login Start 再拨后端**，因此预读逻辑不再只服务于 `bungee_legacy`：
凡是「需要玩家名」的模式都会预读（bungee 转发要它构造握手字段，名字规则要它做判定）。
其它模式仍然逐字节转发握手，Forge 的 `\0FML3\0` 令牌不受影响。
若预读失败则**拒绝**而不是放行：拿不到名字就无法判断是否允许，放行等于让客户端
用一个解析不了的 Login Start 绕过规则。

**按路由的规则已实现**：每条路由可以有自己的 IP/CIDR 与玩家名黑白名单，存为 `route_rules`
子表（迁移 0006），由面板的路由编辑器维护。

**两层的组合语义：都要放行。** 全局列表决定"谁能连上这个代理"，路由列表决定"其中的谁能
到达这条路由"——路由层**只能收紧**。全局放行不能覆盖路由拒绝，路由放行也不能覆盖全局拒绝。
这样读一条路由就知道谁能到达它，不必再去核对全局列表。

**「准入即豁免限流」只属于全局列表。** 路由的允许列表说的是"谁能到达这条路由"，
不是"谁可信到可以跳过限流"。

**被拒绝的客户端会得到应答，而不是被静默断开。** 状态查询返回配置的拒绝提示
（`denied_motd`），登录则以同样的文案断开。主机名是存在的、客户端也礼貌地问了，
一个死掉的 socket 会看起来像代理坏了，把运维引向错误的方向。拒绝发生在**选择实例之前**，
所以被拒的客户端连"本该由哪个后端服务它"都看不到。

### 8.2 一处语义变更：允许列表是排他的

实现按路由规则时发现，原来的全局 `allow` 列表**并不排他**：不在列表里的地址照样放行，
它实际只是"豁免限流名单"。这与字段名不符，而且是个**安全陷阱**——运维加了白名单以为锁上了，
实际什么都没发生。按路由的允许列表如果不排他更是毫无意义。

所以现在的语义是：**允许列表准入它列出的，拒绝其余全部**；同时命中的地址仍然豁免限流
（那是"可信网络"的含义，保留）。**两个列表都命中的地址会被放行**，因此允许范围里的
拒绝条目是无效的——这一点现在写在配置注释、路由编辑器的提示和测试里。

**偏离一：限流默认关闭。** 上表写的 `1 conn/s, burst 3` 旁边本来标着"待确认"。
这两个数不能当默认值用：**Minecraft 客户端在多人游戏界面打开时约每秒刷新一次
服务器列表（SLP）**，1/s 的预算会把正常玩家的列表刷新一起拒掉。既然数值本身待定，
未定的问题按「关闭」处理，建议值写在配置示例里。

**偏离二：允许列表同时豁免限流。** 上表只说"允许列表优先于拒绝列表"。实现里
允许列表命中即**不再计入限流与并发上限**——否则把你自己的监控或可信上游放进允许列表
反而会被限流挡住，那这个列表就没什么用了。副作用要写清楚：**同时出现在两个列表里的
地址会被放行**，所以允许范围里的拒绝条目是**无效的**。

> 另外，每次连接都会先查策略再读任何字节，拒绝是**立即关连接**而不是延迟 accept——
> 这正是 §16.2 第 12 条要求的行为。

---

## 9. 可观测性

### 9.1 实时（内存）

当前连接总数、每路由在线人数、每后端在线人数、上下行字节速率、玩家列表（名字/IP/协议版本/后端/时长/流量）。

### 9.2 历史（SQLite，保留 30 天）

- **原始采样**：每 `10s` 一行，维度 `(route, backend)`，字段：连接数、在线玩家数、上行字节、下行字节、ping 次数、错误数。
- **降采样**：保留 `N` 天（默认 7）的 10s 原始数据 → 转小时聚合保留 30 天。避免 30 天 × 8640 行/天/维度 的膨胀。
- 面板按时间范围自动选择粒度（1h → 原始；1d → 小时；30d → 日）。

> ⚠️ **待确认**：10s 采样 × 30 天是否偏大（约 259k 行/维度/30 天，SQLite 完全可承受，但会明显影响备份体积）。若你更在意体积，可改为 30s/60s 采样。我倾向 10s + 7 天原始保留。

### 9.3 日志

- **连接日志**（结构化）：时间、客户端 IP、host、协议号、intent、匹配路由、后端、玩家名、字节数、时长、结果（成功/无匹配/后端失败/拒绝）。
- **系统日志**：启动、配置变更、健康状态翻转、错误。
- 落点：结构化日志写 SQLite（保留期较短，默认 7 天，便于面板搜索）+ 同时输出 stdout（便于 systemd/文件收集）。
- **待确认**：日志保留天数与是否可关闭入库。

### 9.5 指标采样的实现

采集器在两次采样之间累积，定时器每 10 秒为每个 `(route, instance)` 写一行。
两个决定值得说明：

**字节按使用量归属，而不是在连接结束时一次性记。** 采集器记住每条在途连接上一次的
累计字节，只记增量——否则一个在线三小时的会话会把三小时的流量全部倒进玩家恰好断线的
那一个间隔里，图表上会出现一个从未发生过的尖峰。

**安静下来的路由会继续上报 0，一分钟之后才被遗忘。** 第一个空间隔就把键丢掉的话，
"所有人离开前的那一行"就成了最后一行，线会直接断掉——而**路由安静下来恰恰是最值得看的
事件**。空闲宽限期让曲线回落到 0，同时又不给没人用的路由永久写行。这一点是第一个实现
的测试失败后才浮现的。

历史存两份：10 秒原始数据保留 7 天，之后折叠成小时桶保留 30 天。**折叠与删除在同一个
事务里**——只折叠不删除会让下一轮把同样的行再加一遍，只删除不折叠则会丢掉小时表存在的
意义。只折叠**整点小时**，所以正在写入的那个小时不会被部分求和。
聚合时**求和与取峰值是分开的**：`online` 一个桶内取 `MAX`，把它也求和会声称某一刻有
12 人在线，而实际最多只有 7 人。

结果集有 12000 行上限；查询按**最新优先**取，再反转成时间正序——如果按正序取再截断，
超长窗口会保留最旧的行、丢掉最近的全部，在图表上看起来就像代理停止记录了。

> 仪表盘的图表用 ECharts，只引入用到的模块。图表是面板里唯一**失败方式是视觉性的**
> 部件：一个 ECharts 不接受的 option 会渲染出空盒子而不抛异常，类型检查和构建都抓不到。
> 因此 `web/visual/` 下有一个组件 harness（`pnpm build:visual`），用真实组件、真实 API
> client、真实主题与样式表渲染固定数据，配合无头 Edge 截图，见 `docs/chart-light.png`
> 与 `docs/chart-dark.png`。它**不**覆盖已登录的仪表盘页面本身。

### 9.4 连接日志的实现（与 §9.3 的两处差别）

落地为一张 `session_logs` 表（迁移 0004），面板按结果 / 玩家 / 域名筛选、分页，
**筛选在 SQL 里做**：否则搜索要把整张表送到浏览器，而且面板显示的总数可能与它
正在展示的行不是同一批。

**差别一：入库的只有「已结束的连接」，且成功的服务器列表查询不记录。**
成功的 SLP 是 larxy 见过的**最高频、信息量最低**的事件——开着多人游戏界面的客户端
每秒一次。收进去会把整个保留窗口塞满噪声。**但路由失败的 SLP 会记录**：那通常说明
是扫描器，或者客户端指向了错误的主机名，两者都值得看见。

**差别二：日志不是 slog 的落点。** §9.3 写的是"结构化日志写 SQLite + 同时输出 stdout"。
实现上分成两条：**连接日志**（按连接一行的结构化记录）进 SQLite 并由面板查询；
**系统日志**继续走 slog 到 stdout，不入库。把 slog 的每一行都镜像进库会让面板的
日志页混入进程内部噪声，而这恰恰是运维用 stdout 收集器看的东西。

结果分类（`ok` / `closed` / `no_route` / `no_backend` / `maintenance` / `legacy_ping` / `error`）
由 `proxy.Session.Result()` 决定，而不是让调用方从错误字符串反推——错误定义在代理包里，
把映射放在别处，两边迟早会漂移。这些是**存进库的值**，改动等于数据迁移。

清理与登录会话共用同一个每小时的任务；保留天数默认 7 天（`log.session_retention_days`，
写 0 取默认值而不是"不保留"——一个静默什么都不留的日志比没有日志更糟，因为面板照样
显示那张空表）。

---

## 10. 数据模型（SQLite）

> 下面是**实际落地**的表结构（迁移 0001–0007）。它与本节最初的设计草案有几处不同，
> 差异列在表后——草案是按"每个属性一张表"推演的，实现按"谁拥有这个属性"归位。

```
users            (id, username, password_hash, role_name, disabled, created_at, updated_at)
roles            (name, builtin, all_permissions, all_instances, created_at, updated_at)
role_permissions (role_name, permission)
role_instances   (role_name, instance_name)
auth_sessions    (token_hash, user_id, created_at, expires_at, last_seen_at)  -- 只存哈希

instances        (name, address, enabled, weight, forwarding,
                  maintenance, maintenance_motd, motd_override, created_at, updated_at)
routes           (name, lb, created_at, updated_at)
route_hosts      (route_name, kind, host, position)          -- kind: exact | wildcard
route_instances  (route_name, instance_name, position)       -- ON DELETE RESTRICT
route_rules      (route_name, kind, value, position)         -- allow_ip|deny_ip|allow_name|deny_name

session_logs     (id, started_at, ended_at, duration_ms, client_ip, host, raw_host,
                  protocol, intent, route, instance, backend, player,
                  bytes_up, bytes_down, result, error)
metric_samples   (at, route, instance, connections, online, players, bytes_up, bytes_down, pings, errors)
metric_hours     (at, route, instance, ...同上聚合...)
```

索引：`auth_sessions(expires_at)`、`session_logs(ended_at DESC)`、`session_logs(player)`、
`metric_samples(at)`、`metric_hours(at)`、`route_instances(instance_name)`。

**与草案的差异，以及为什么：**

| 草案 | 实现 | 理由 |
|---|---|---|
| 配置写在 `routes`/`backends` 上，实例是路由的从属 | 实例（`instances`）是**一等实体**，路由按名字引用 | 后端可以被重新寻址或改名而不动引用它的每条路由；面板也要独立管理它们 |
| MOTD 覆盖与维护模式在 `routes` 上 | 在 **`instances`** 上 | 它们是**后端的属性**：一台机器进维护，所有指向它的路由都该看到；放在路由上会出现"同一台机器在某些路由上维护、另一些上正常" |
| `fallback_backend_id` | **未实现** | 需要它的场景（后端全挂时兜底）目前用「路由下多个实例 + 健康摘除」覆盖；真要兜底也应该是路由级的一条普通实例，而不是一个特殊字段 |
| `listeners` 表 | 在**配置文件**里 | 监听端口是启动参数，改它必须重启，放进可热改的库里只会造成"改了没反应"的错觉 |
| `ip_rules` / `player_rules`（带 `scope` 列） | `route_rules`，作用域由所在路由隐含；全局规则在配置文件里 | 一张表两种作用域要靠一个可空的 `scope` 列表达，而"这条规则属于谁"其实是外键关系 |
| `sessions` + `log_entries` | 合并为 `session_logs` 一张表 | 连接的结构化字段（IP/域名/路由/后端/玩家/流量/结果）本身就是"日志条目"，拆成两张表只会让面板要 join |
| `settings` KV 表 | **已删除**（迁移 0007） | 建了但从未读写。配置属于配置文件——它可被审阅、可进版本控制 |
| `unmatched_hosts` 表 | **未实现** | 未匹配的域名已经记在 `session_logs` 里（`result = no_route`），可以按需聚合；单独再存一份计数是冗余 |

索引：`sessions(started_at)`、`sessions(client_ip)`、`sessions(player_name)`、`metric_samples(ts, route_id)`、`log_entries(ts)`、`route_hosts(host)` 唯一。

> 数据面只读内存快照；写库全部走单写协程 + 批量事务（SQLite 单写者特性）。

---

### 11.1 配置自检（`GET /api/diagnostics`）

这个功能在设计文档里被点名 5 次（§6.1、§6.2、§11、§13、§16.6），是最后补上的那一块。
它存在的理由很具体：**这个代理有好几种配错的方式，都会表现为「面板一切正常、服务器列表全挂」**。

面板上一个绿点**不是**玩家能连上的证据。自检就是说出这句话的地方。

| 代码 | 级别 | 抓什么 |
|---|---|---|
| `route_no_capacity` | error | 路由下的实例全部被停用 → 每个玩家都会看到「后端不可用」 |
| `instance_unreachable` | warning | 已启用但探测不通的实例（带具体错误） |
| `forwarding_mismatch` | error | 透传模式 + 探测不通 → **直接点名要改的后端配置项**（`proxies.proxy-protocol` / `settings.bungeecord`） |
| `proxy_v2_firewall` | info | 用 PROXY v2 时必须把后端端口只对代理放行。**larxy 无法验证这一条**，所以是忠告而不是结论——但它必须一直显示，因为失败的后果是静默且严重的（任何客户端都能伪造源 IP） |
| `listener_loopback` | warning | 监听只绑了环回 → 只有本机能连 |
| `nothing_configured` / `no_routes` | info | 空配置的两种情况 |

**健康探测现在跳过已停用的实例**，并清掉它们的结果。之前它照探不误，于是面板给一个不在轮换里的后端显示绿点和人数，而路由早就跳过了它——"面板说健康、数据面说没有可用实例"正是这个矛盾的现场，也正是它促成了这个包。

**没有做的检查，以及为什么**：§6.2 建议「后端报出那两句 BungeeCord 错误时，自检直接提示」。这需要在数据面上解析**后端返回的登录断连包**——而 larxy 的设计前提是登录之后字节级盲转。为了一个提示语在热路径上加解析，代价与风险都不划算；真要做得作为独立决策重新评估。

发现项按严重程度排序，并且**受 RBAC 范围过滤**：关于范围外实例的告警会连同它的存在与状态一起被隐藏。

## 11. HTTP API 契约

**认证**：`POST /api/auth/login`（用户名+密码）→ 下发 **HttpOnly + Secure + `SameSite=Lax` Cookie 会话**。

- 会话 ID：`crypto/rand` 32 字节，**数据库只存哈希**，登出即删 → 真正可撤销（这正是 JWT 做不到的）。
- **不用 JWT + localStorage**：OWASP 明确 "avoid storing any sensitive information in local storage"、"A single XSS can be used to steal all the data in these objects"。同源单二进制场景下 JWT 的好处一个都用不上，坏处（无法撤销、refresh、`alg` 混淆）全要承担。
- **CSRF 防护用标准库**：Go 1.25+ 的 `net/http.CrossOriginProtection`（OWASP CSRF Cheat Sheet 直接点名推荐），基于 `Sec-Fetch-Site` / `Origin` 校验，包在 `/api/` 上；配合 `SameSite=Lax` 与「状态变更一律非 GET」。**不引第三方 CSRF 库。**
- `SameSite` 选 `Lax` 而非 `Strict`：`Strict` 会让从外链进入面板时表现为未登录，体验差且易被误报为 bug。
- **不设 Cookie `Domain`**（OWASP 警告子域共享风险）。
- 密码哈希用 **argon2id**（OWASP：minimum 19 MiB memory, iteration 2, parallelism 1），不用 bcrypt（仅限遗留系统，且有 72 字节截断）。

另提供 **API Token**（设置页生成，DB 只存哈希）供 CLI / 脚本调用，走 `Authorization: Bearer`。

```
POST   /api/auth/login            登录
POST   /api/auth/logout           登出
GET    /api/auth/me               当前会话

GET    /api/status                版本、监听端口、运行时长、总计
GET    /api/routes                路由列表（含后端池与健康状态）
POST   /api/routes                新建路由
GET    /api/routes/{id}
PUT    /api/routes/{id}           修改（含别名、LB 策略、MOTD、维护模式）
DELETE /api/routes/{id}
POST   /api/routes/{id}/backends  增删改后端
POST   /api/routes/reload         手动重载（一般不需要，改动即热生效）

GET    /api/players               实时在线玩家
GET    /api/connections           实时连接明细（可筛选）
GET    /api/sessions              历史会话（分页 + 按 IP/玩家名/路由/时间筛选）
GET    /api/logs                  日志查询（分页 + 关键词 + 级别 + 时间范围）
GET    /api/metrics/series        时序数据（range + granularity）
GET    /api/metrics/current       当前值快照

GET    /api/acl/ip                 IP 规则列表
POST   /api/acl/ip                 新增 IP 规则
DELETE /api/acl/ip/{id}
GET    /api/acl/players            玩家名规则
GET    /api/unmatched             未匹配域名诊断
POST   /api/unmatched/{host}/adopt 一键加成别名

GET    /api/settings              全局设置
PUT    /api/settings
POST   /api/tokens                生成 API Token
GET    /api/health                健康检查（免认证，供外部监控）

GET    /api/events                SSE：事件流 + 指标推送（单向推流）
```

**SSE 事件格式**：`snapshot`（1s 周期指标）、`event`（`kind: join | leave | health | route | unmatched`）。标准库 `http.Flusher` 实现，需带心跳注释行防中间层断流；同源部署无跨域问题。

**热重载语义**：任何路由/后端/规则变更 → 立即重建内存路由表（原子替换）→ 立即生效，**不重启、不断开既有连接**（既有连接继续用原后端）。

---

## 12. 前端（Vue 3 + TS + naive-ui）

| 页面 | 内容 |
|---|---|
| 登录 | 单账号密码 |
| 仪表盘 | 实时卡片（连接数/在线玩家/带宽/后端健康） + ECharts 时序图（可切路由与时间范围） |
| 路由管理 | 路由 CRUD、别名主机名管理、后端池编辑（地址/权重/启停/IP 透传模式）、LB 策略、MOTD 与维护模式、健康状态指示 |
| 玩家与连接 | 实时在线玩家表、实时连接明细（可筛 IP/路由）、历史会话查询 |
| 访问控制 | IP 规则、玩家名规则、临时封禁列表 |
| 日志 | 结构化日志表格：级别/关键词/时间范围筛选、详情抽屉 |
| 诊断 | 未匹配域名列表 + 一键加成别名；配置自检（如后端不可达、PROXY 模式与后端能力不匹配的警告） |
| 设置 | 监听端口、采样间隔、保留天数、API Token、管理员改密 |

技术要点：Pinia 状态、vue-router、naive-ui 按需引入（`unplugin-vue-components` + `NaiveUiResolver`）、ECharts 封装为按需引入的图表组件、SSE 自动重连（浏览器原生 EventSource + `Last-Event-ID`）。
**界面语言**：**中英双语 i18n**（`vue-i18n` 11 + naive-ui 内置文案联动，运行时可切换、选择持久化到 localStorage），已实现于 M0。

---

## 13. 目录结构与依赖

### 13.1 工具链（有硬性前置条件）

| 项 | 结论 | 依据 |
|---|---|---|
| **Go** | **需 ≥ 1.26**。本机 `go1.25.0` **已 EOL**（Go 只支持最近两个大版本）→ **建议先升级到 go1.27.x** | `modernc.org/sqlite v1.60.1` 的 `go.mod` 要求 `go 1.26.0`；在 1.25.0 上构建会触发 toolchain 自动下载 go1.26.8，CI 易出意外 |
| Node | 24 ✓（vite 8 要求 `^20.19.0 || >=22.12.0`） | 实测 |
| **TypeScript** | **锁 `6.0.3`，绝不用 `latest`** | TS 7.x 只发平台原生二进制、**没有经典 JS 编译器 API**，`vue-tsc@3.3.12` 会直接报 `ERR_PACKAGE_PATH_NOT_EXPORTED: './lib/tsc'` 并 exit 1；换 6.0.3 后 `vue-tsc --noEmit` exit 0（已实测复现） |

### 13.2 前端（实测跑通的组合：`pnpm install` 16.9s / `vue-tsc --noEmit` exit 0 / `vite build` ✓ 3255 modules 460ms）

```
vue 3.5.43 · vite 8.3.2 · @vitejs/plugin-vue 6.0.9 · typescript 6.0.3 · vue-tsc 3.3.12
naive-ui 2.45.3 · pinia 4.0.3 · vue-router 5.3.1
unplugin-vue-components 32.1.0 · @lucide/vue 1.52.0
echarts 6.1.0（直接使用 `echarts/core` 按需引入，未用 vue-echarts 封装）
```

- 约束依据：vite 8 `engines.node ^20.19.0||>=22.12.0`（Node 24 ✓）；plugin-vue 6 的 peer 含 `vite ^8`；pinia 4 peer `vue ^3.5.11` + `typescript >=5.6.0`；vue-router 5 peer `vue ^3.5.34`；icon 库用 `@lucide/vue`（注意：包名不是 `lucide-vue` 或 `lucide-vue-next`）。
- **Vue 3.6 尚未 GA**（最新 `3.6.0-rc.10`）→ 锁 3.5.43。
- naive-ui：`peer vue ^3.0.0`、`sideEffects: false`、**CSS-in-JS 无需引任何 CSS**；按需引入用 `NaiveUiResolver`（已实测生成 `components.d.ts`）。
- ⚠️ **Vite 8 已换 Rolldown** → 配置里 `build.rollupOptions` 需写成 `build.rolldownOptions`。
- 体积参考（gzip 增量）：基线 vue 23.8 KB → +naive-ui(6 组件按需) ≈145 KB → +echarts(按需) ≈208 KB。

### 13.3 后端依赖

| 用途 | 选择 | 理由 |
|---|---|---|
| SQLite 驱动 | `modernc.org/sqlite v1.60.1`（纯 Go，driver 名 `"sqlite"`） | **已实测 CGO-free 交叉编译**：Windows 上 `GOOS=linux/amd64`、`linux/arm64`、`windows/amd64` 全部通过。`mattn/go-sqlite3` 因需 CGO **否决** |
| SQL 写法 | `database/sql` + **手写 SQL**，不引 ORM | gorm 的 sqlite driver 需 CGO；`glebarez/sqlite` 发布停在 2024-03 |
| SQLite 参数 | DSN `?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)`，**写连接 `SetMaxOpenConns(1)`** | 已实测输出 `journal_mode = wal`；SQLite 单写者特性与驱动无关 |
| HTTP 路由 | **标准库 `net/http.ServeMux`**，不引 chi/gin/echo | Go 1.22+ 支持 `"GET /routes/{id}"`、最具体者优先、自动 405 + `Allow`、`{name...}`；反向代理瓶颈在字节转发，框架性能差异无意义 |
| SPA 内嵌 | `//go:embed all:dist` + `fs.Sub` + `http.FileServerFS` | `all:` 前缀才能收 `.`/`_` 开头的文件；`index.html` 必须 `no-cache` |
| 实时推送 | **未实现，面板用轮询**（仪表盘 5 秒一次） | 当初选型是 SSE（标准库 `http.Flusher`，单向推流、浏览器自动重连 + `Last-Event-ID`），但监控页最终用轮询就够了，**没有引入任何推流实现**。真要加时 SSE 仍是首选，WebSocket 的双向能力在此是纯负担 |
| MC 协议 | **自研**（VarInt + 帧 + Handshake / Login Start / Status，约 125 行），**不引 go-mc** | `Tnze/go-mc` 最新 tag `v1.20.2`（2024-03），README 徽标只到 1.21 → 对当前 26.3（协议 **777**）包 ID 表全部失效 |
| 密码哈希 | `golang.org/x/crypto/argon2` 的 `argon2.IDKey`，自管 salt / PHC 编码 | OWASP 推荐 argon2id；bcrypt 仅限遗留系统且有 72 字节截断 |
| 日志 | 标准库 `log/slog`，**只输出到 stdout** | slog 够用。当初考虑过 lumberjack 做文件轮转，实际没引入——进程输出交给运维侧收集。结构化的**连接日志**另行入库（见 §9.4），两条通道刻意分开 |
| 配置 | `encoding/json` + 结构体 + 环境变量覆盖，**不引 viper** | viper 维护放缓且过度设计 |
| 入参校验 | **手写校验**，未引入 validator | 请求体形态固定且字段少；手写能给出面板直接可读的中文提示，也少一个依赖 |
| PROXY protocol | 发送侧约 30 行自研（v2 头格式固定）；**需要接收/解析时**再引 `pires/go-proxyproto v0.15.0` | 避开其 `DefaultPolicy = REQUIRE` 与 mc-router 的错误信任用法（见 §4.1 第 11 条） |

**拟定结构**（保留作为当时的规划；**实际落地的目录以 [README 的「目录结构」](../README.md#目录结构) 为准**）：

```
larxy/
├─ cmd/larxy/main.go
├─ internal/
│  ├─ mcproto/       VarInt、帧编解码、Handshake/Login Start/Status 解析、SLP 构造
│  ├─ proxy/         listener、连接状态机、splice、forwarder
│  ├─ router/        路由表、匹配、热重载
│  ├─ backend/       后端池、负载均衡、健康检查
│  ├─ acl/           限流、IP/玩家规则
│  ├─ store/         SQLite、迁移、仓储
│  ├─ metrics/       采样、聚合、保留策略
│  ├─ api/           HTTP 路由、认证、WebSocket
│  └─ config/        配置加载
├─ web/              Vue 3 + TS + naive-ui（Vite）
├─ docs/
└─ Makefile / scripts
```

---

## 14. 里程碑

| 阶段 | 内容 | 完成判据 |
|---|---|---|
| **M0 骨架** ✅ | Go module、Vite 工程、`go:embed` 打通、SQLite 迁移、登录、`/api/health` | 单二进制启动，浏览器能登录看到空面板 → **已完成**（§16.3） |
| **M1 核心转发** ✅ | `mcproto` 解析器、单路由、Handshake 分流、splice、status 路径 | **真 MC 客户端**连代理能进一个真实 Paper 后端 → **已完成**（§16.3） |
| **M2 路由与面板** ✅ | 路由/别名/后端 CRUD、热重载、实时监控、玩家列表 | 面板加一条路由，不重启即生效并能看到玩家名字 → **已完成**（§16.5） |
| **M3 高级能力** ✅ | LB 与**基于健康状态的摘除**、限流与 ACL、离线/维护 MOTD、IP 透传两模式、日志（基础健康探测已在 M2 提前落地，见 §16.5） | Paper 侧日志显示玩家真实 IP → **已完成** |
| **M4 历史统计** ✅ | 采样落库、降采样保留、ECharts 图表、会话历史 | 30 天数据能按粒度正确绘制 → **已完成**（§9.5、§11.1） |
| **M5 收尾** ⏳ | 端到端回归 ✅、压测、Windows 服务安装、发布脚本 | 端到端已就绪（`npm run verify` 跑 10 个套件）；**其余三项未做** |

---

## 15. 验证方案（本机环境已就绪：Java 25、Docker 29.5.2、25565/8080 空闲）

1. **单元测试（最高优先级，因为这里最容易出静默错位）**
   - VarInt：负数、超长编码、5 字节边界、跨 TCP 拆包逐字节喂入。
   - 帧解码：Length 与 payload 分片到达、压缩前后两种格式、阈值边界（`== threshold`）。
   - Handshake 解析：正常 / 超长地址 / 未知 intent / 截断。
   - **「读到 Encryption Request 即停止解析」**：构造合成字节流断言此后不再解析。
   - 路由匹配表驱动：精确/通配符最长后缀/端口/默认/无匹配。
   - SLP 响应构造：JSON 合法、description 字符串与 component 两种形态、favicon 校验。
2. **集成测试（Docker）**：起真实 Paper（`online-mode=true` 与 `false` 两种），用自写的 Go 假客户端跑完整握手 + 登录；断言路由命中、玩家名解析、PROXY 头被后端识别、`\0` 注入被后端识别。
3. **真客户端手测**：真 MC 客户端连本地代理 → 服务器列表正确显示 MOTD/人数 → 进服 → Paper 控制台看到玩家名与**真实 IP**。
4. **抓包**：确认 PROXY v2 头字节、Handshake 原样、加密后无解析痕迹。
5. **压测**：自写并发假客户端（千级连接）测吞吐、内存、goroutine 泄漏、SQLite 写放大。
6. **回归**：跨协议号（47 / 340 / 754 / 767 / 770 / 777）跑 M1 流程。

---

## 16. 风险与未决项

### 16.1 风险

| 风险 | 缓解 |
|---|---|
| 加密后仍在解析 → 数据损坏 | §2.2 硬性规则 + 专项单测；解析异常一律降级为透传 |
| 1.20.5+ 离线模式仍加密（第三方服务端） | 判据用「是否见到 Encryption Request」，不用配置推断 |
| 协议号相同但实际不兼容 | 未知/超前协议号保守处理，只透传不解析 |
| 客户端 30s 连接超时 | 所有 dial / 等待逻辑上限远小于 30s |
| Windows 作为部署平台 | 防火墙规则、服务安装、`SO_REUSEPORT` 不可用（多监听端口需共享 socket 时要注意）→ M5 处理 |
| SQLite 单写者 | 数据面不写库；写库走单协程 + 批量事务 |
| 后端误配 PROXY 模式 | 面板做「配置自检」告警（模式与后端能力不匹配） |
| 读路径吞 EOF → goroutine/socket 永久泄漏（参考实现已实测复现） | §4.1 第 1 条：EOF 立即返回；**禁止 sleep 重试循环** |
| 帧长度偏移算错 → status 解析错位 | §4.1 第 2 条：用计数 reader 记录实际消费字节数，不硬编码长度字段宽度 |
| Go 工具链过旧 → 构建期自动下载 toolchain | §13.1：升到 go1.27.x 并在 `go.mod` 声明 |
| 前端用 `typescript@latest` 直接破坏 `vue-tsc` | §13.1：锁 `6.0.3` |
| 开启 `proxies.proxy-protocol` 后**直连全部失败**（玩家看不到任何 MC 报错） | §6.1：面板自检强制提示「必须防火墙只放行代理 IP」；文档明写这是启用前提 |
| 模式 B 注入后 Server Address 超长 → 原版/Fabric/Forge 在**解码阶段**直接断连 | §6.2：省略第 4 段属性 JSON；按 UTF-8 字节数校验上限（Paper 32767 / 原版 255），超限则拒绝并记录 |

### 16.2 决策记录（已全部确认）

| # | 议题 | 决定 |
|---|---|---|
| 1 | §5.4 无匹配域名的行为 | ✅ 采纳推荐：裸 IP 静默关闭；落在已声明域名空间但未映射 → 回最小 status 提示（`version.protocol` 回显客户端值）；配了默认后端则优先；三种情况都记入 `unmatched_hosts` |
| 2 | §7 LB 与健康检查 | ✅ 最少连接 + 10s 探测 + 连续 3 次失败摘除 / 2 次成功恢复 |
| 3 | §8 限流默认值 | ✅ per-IP `1 conn/s` + burst 3 + 全局并发上限，**立即拒绝**（不排队） |
| 4 | §9 采样与保留 | ✅ 10s 采样 + 7 天原始 + 30 天小时聚合 |
| 5 | §9.3 日志保留 | ✅ 默认 7 天，入库 + 同时输出 stdout |
| 6 | **§12 界面语言** | ✅ **中英双语 i18n** |
| 7 | **面板绑定与 TLS** | ✅ **`127.0.0.1:23065` + HTTP 明文，HTTPS 由 nginx 反代终止**（示例见 `docs/nginx-example.conf`）。⚠️ 由此**必须**配置 `panel.trusted_proxies`，否则 `X-Forwarded-Proto` 被忽略（Cookie 不带 `Secure`），且所有访客共用一个客户端地址 → 登录限流退化为**全局锁定** |
| 8 | **代理监听端口** | ✅ **支持多监听端口/多实例**，按子域名把玩家转发到不同后端（`listeners` 表已建，M1 落地） |
| 9 | CLI 子命令 | ✅ 暂不做 |
| 10 | legacy ping | ✅ 只回 `0xFF` kick，不投入更多 |
| 11 | Go 工具链 | ✅ 已用 **go1.27.1**（`go.mod` 声明，`GOTOOLCHAIN=auto` 自动获取；本机原 1.25.0 已 EOL） |
| 12 | 项目元信息 | ✅ module `github.com/SeaMite43981045/larxy`；已 `git init`；**暂不选许可证** |
| 13 | §6 IP 透传、§13 依赖 | ✅ 已从一手源码 / 官方文档核实，版本组合已实测锁定 |

### 16.3 M0 完成情况（已验证）

对照 M0 判据「单二进制启动，浏览器能登录看到空面板」，全部项都以**真实进程 + 真实 HTTP** 验证（非仅单元测试）：

| 验证项 | 结果 |
|---|---|
| 单二进制内嵌面板 | ✅ `dashboard_built=true`；`/` 返回 SPA 外壳，`Cache-Control: no-cache` |
| SPA 深链回退 | ✅ `/some/deep/link` 返回 `index.html` |
| 哈希资源缓存 | ✅ `/assets/*` → `public, max-age=31536000, immutable` |
| 未登录访问受保护接口 | ✅ 401 |
| 登录（argon2id + 会话） | ✅ 200，`Set-Cookie: …; HttpOnly; SameSite=Lax` |
| 经可信反代的 Cookie 硬化 | ✅ 带 `X-Forwarded-Proto: https` → **`Secure` 出现**，`scheme=https`、`client_ip` 取自 `X-Forwarded-For` |
| CSRF 防护 | ✅ 跨站 POST（`Origin` 不匹配 / `Sec-Fetch-Site: cross-site`）→ **403** |
| 未知 API 路径 | ✅ JSON 404（不被 SPA 吞掉） |
| 登出撤销 | ✅ 204；复用旧 cookie → 401 |
| 登录限流 | ✅ 8 次失败后，第 9 次起 429 |
| SQLite | ✅ WAL 生效 |
| 构建健康度 | ✅ `gofmt` 无输出、`go vet ./...` 干净 |

### 16.4 M1 完成情况（已验证）

对照 M1 判据「**真 MC 客户端连代理能进一个真实 Paper 后端**」。验证采用**第三方独立客户端实现**（`node-minecraft-protocol` 1.68.0）驱动，因为如果客户端和代理出自同一作者，双方对协议的同一个误解会互相抵消——测试会通过，而真实玩家依然连不上。

后端：**Paper 26.1.2 build 74**（协议 775），`online-mode=false`，独立目录 `testserver/paper261/`。
客户端版本被约束在 26.1（775）：`minecraft-protocol` 支持的版本到 26.1 为止，而 26.2 是协议 776，对不上会登录失败。

| 验证项 | 结果 |
|---|---|
| 按域名路由 + 状态透传 | ✅ 客户端拿到的是**后端自己的** MOTD（`larxy M1 test backend`）、协议号 **775**、人数 `0/20` |
| 域名归一化在真实路径生效 | ✅ `MC.Larxy.TEST`、`mc.larxy.test.`、`MC.Larxy.TEST.` 全部命中；代理日志同时记录了 `raw_host` 原文 |
| 未匹配域名 | ✅ 回可读状态响应，且 `version.protocol` **回显客户端协议号**（否则该条目会被标为版本不兼容、提示根本不显示） |
| 裸 IP（扫描器行为） | ✅ **一个字节都不回** |
| **真实客户端登录** | ✅ 客户端走完 `connect → login`；**Paper 自己的日志**记录 `UUID of player LarxyBot is c74396ac-…`、`LarxyBot joined the game`、`logged in with entity id 1` |
| 代理侧会话记录 | ✅ `player=LarxyBot route=paper backend=127.0.0.1:25566 bytes_up=54 bytes_down=33036` |
| 跨协议版本构建 | ✅ `GOOS=linux/amd64` 与 `linux/arm64` 交叉编译通过；`go vet` 干净；所有单测通过 |
| 仓库内回归测试 | ✅ `internal/mcproto`（VarInt/帧/包，含**读到一半遇 EOF 必须立即报错**的专项用例）、`internal/router`（归一化/通配符优先级/配置校验）、`internal/proxy`（14 个集成用例，含**握手与登录包同段到达**的字节精确性断言） |

`test/e2e/` 下的验证脚本与配置已纳入版本控制，可按 `test/e2e/README.md` 复现。

#### M1 期间对设计的两处修正

1. **不需要检测 `Encryption Request` 就能安全停止解析**（比 §4 原设计更保守）。
   原设计是「解析到 Encryption Request 即停止解析」。但客户端在登录态下**必须先发 Login Start**，而它一定早于服务端给出的任何加密协商——所以**读完 Login Start 就停**即可，永远不必去解析服务端方向的包。这既简化了实现，也把「误把密文当协议解析」的可能性从根上消除了。
2. **回放方案从「记录已读字节 + 偏移」改为「每个 Frame 自带原始字节」**。
   frame reader 逐帧返回它在线上占用的完整字节，转发一帧、再转发一帧，读完即交给 `io.Copy`；读失败时 `Pending()` 交回**读到一半的字节**，保证零丢失、零重复。这样从结构上不可能出现 mc-router 那类「假设长度字段占 1 字节 / 只回放已消费部分」的错位 bug。

#### 另外修掉一个只在 Windows 上暴露的缺陷

`syscall.ECONNRESET` 在 Windows 上并非真实的 socket 错误码（它属于 Go 那段「为满足 os 包期望而发明」的常量），连接被重置时携带的是 **`WSAECONNRESET`(10054)**。原先的 `errors.Is(err, syscall.ECONNRESET)` 因此在 Windows 上**静默失效**，每次玩家直接关闭客户端都会被记成 `WARN`，把真正的故障淹掉。已按平台拆分为 `errno_windows.go` / `errno_other.go` 两个构建标签文件。

### 16.5 M2 进展（进行中）

| 事项 | 状态 |
|---|---|
| 实例升为一等实体（路由按**名字**引用实例；`enabled` 用指针，以免省略字段即等于禁用） | ✅ 已实现 |
| 实时会话注册表（玩家名、路由、实例、**实时**字节计数） | ✅ 已实现 |
| 面板读 API：`overview` / `instances` / `instances/{name}` / `routes` / `sessions` | ✅ 已实现，已用真实在线会话验证 |
| **实例健康检查提前落地** | ✅ 已实现（原计划在 M3）。用 SLP 探测（协议号 `-1`），每 10s 一轮、并发上限 4、单次超时 3s；顺带取回后端自报的版本 / 协议号 / MOTD / 人数 |
| favicon | ✅ 已实现（源图字形为纯黑且透明，深色浏览器标签栏下几乎不可见，因此置于品牌色底板上） |
| 实例 / 路由的**写入**（CRUD）与配置热重载 | ✅ 已实现（配置已从配置文件迁入 SQLite；配置文件仅用于给空库播种） |
| 两种 IP 透传（`proxy_v2` / `bungee_legacy`） | ✅ 已实现。`bungee_legacy` 转发的是**离线 UUID**（详见该模式的提示文字） |
| 基于健康状态的摘除 | ✅ 已实现（优先选可达实例；全部不可达时仍会尝试，避免探测误报把整条路由打死） |
| 维护模式 / MOTD 覆盖 | ✅ 已实现（由代理自己应答，并带上探测到的真实版本与人数） |
| 限流与 ACL | ✅ 已实现（IP/CIDR、令牌桶、并发上限、临时封禁、玩家名黑白名单），含**按路由规则**，见 §8.1–8.2 |
| 加权负载均衡 | ✅ 已实现（`weight` 按比例分配连接；权重相同即普通轮询） |
| 配置自检 | ✅ 已实现，见 §11.1 |
| 指标采样与保留 | ✅ 已实现（10 秒原始 7 天 → 小时聚合 30 天），见 §9.5 |
| 图表 | ✅ 已实现（ECharts，仪表盘内可切换 1h / 6h / 24h / 7d / 30d） |
| 连接日志与日志页 | ✅ 已实现（SQLite + 面板筛选分页），见 §9.4 |
| 前端外壳与页面接入真实数据 | ✅ 已实现（仪表盘 + 实例管理，只读） |
| 面板界面里的**编辑操作**（把只读控件变成可写、新建/删除入口） | ✅ 已实现（实例页与路由页均可增删改） |
| **多用户 + RBAC + 按实例限定** | ✅ 已实现，规则见 [RBAC.md](RBAC.md)。原「单管理员 + 无 RBAC」决策已被取代 |
| 修改密码（设置页） | ✅ 已实现，改密后**吊销全部会话并轮换**，其它设备需重新登录 |

**健康状态的语义**：`known` 与 `healthy` 分开。首次探测完成前 `known=false`，面板显示"未知"而**不是**"健康"——把未检查当成健康，正是坏掉的服务器看起来正常的成因。

**M2 判据已达**：面板能增删改实例与路由，改动无需重启即生效。验证方式为 `test/e2e/verify-m2.js`（39 项）与 `test/e2e/verify-rbac.js`（39 项），两者都从进程外驱动真实 API 与真实客户端。

> 原 §14 把"健康检查"列在 M3。基础探测已提前到 M2，因为已确认的仪表盘设计里有「实例健康」卡片，留空或填假值都比提前实现更糟。M3 仍负责在此基础上做**连续失败摘除**与**负载均衡参与**。

**写入路径为什么这么绕**：每次改动都是「在事务里改 → 读出改动后**将会产生**的配置 → 用 `router.NewTable` 构建路由表 → 合法才提交」。这换来两件事：非法配置**永远到不了数据面**；校验用的就是启动时那份路由代码，所以「配置文件」和「面板」两个入口的规则不会各自漂移。

路由表**先构建、后发布**，所以被拒绝的改动既不改数据库、也不改运行中的配置。代理通过 `router.Holder` 读取路由表，因此替换能抵达在线连接；**已经解析过路由的连接继续用它原来那条**，因为一次编辑不该把玩家踢下线。

**验证方式**：`test/e2e/verify-m2.js`（39 项断言）驱动真实 API，再用**第三方客户端**问运行中的数据面实际怎么做的。热重载的证据是一个域名从「未匹配」变成「已匹配」、再变回「未匹配」，中途不重启——两者可区分，因为未匹配的域名收到 larxy 自己的 MOTD，匹配到的收到后端的 MOTD。

### 16.6 明确「不确定」的条目（不阻塞设计，但**不得当事实使用**）

| 条目 | 状态 |
|---|---|
| Purpur / Folia 是否逐字继承 `proxies.proxy-protocol` | 仅确认为 Paper 分叉，**未逐字验证文档** |
| Paper ≤ 1.18.2 的旧键名 | 疑为 `paper.yml` 的 `settings.proxy-protocol`，**未逐字确认** → 面板自检应同时提示新旧两种键名 |
| Forge 1.20+ 是否有维护中的 PROXY protocol mod | **未查证** |
| 压缩默认阈值 256（§2.3） | 社区共识，**未反编译 jar 验证** → 实现从 `Set Compression` 包里读实际值 |
| `previewsChat` 字段（§2.4） | 该字段在 wiki 字段列表中**不存在** → 不实现，未知字段原文透传 |
| Ping(Long) 引入的确切快照号（§2.4） | 只确认属 1.7+ 现代 SLP；「1.19 引入」已证伪 |
| `_minecraft._tcp` 的字面写法（§2.5） | 语义可靠，协议页未逐字给出（对你无影响，你不走 SRV） |
| 官方文档「服务端等 Ping Request 30 秒才发 Response」（§2.4） | wiki 该句**自相矛盾**（与「收到 Status Request 就回」的公认行为冲突）→ **不据此设计超时** |
| vue-tsc 对 TS 7 的正式支持进度 | 当前实测不兼容；锁 TS 6.0.3 规避 |
