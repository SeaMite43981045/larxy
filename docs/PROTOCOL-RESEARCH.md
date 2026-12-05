# Minecraft Java 版协议查证报告（面向「L7 只读握手 + 数据透传」反向代理）

查证时间基准：所有 minecraft.wiki 页面均为本次实时抓取（`oldid` / `revid` 已标注）。
注意一个**重要的时效性发现**：Minecraft Java 版在 1.21.11 之后改用年份版本号（26.1 / 26.2 / 26.3 / 26.4-snapshot），
最新正式版为 **26.3，协议号 777**。因此"补全到最新版本"的答案不是 1.21.x 系列。

主要权威来源：
- minecraft.wiki Java Edition protocol/Packets（wiki.vg 合并后的官方协议页）
- minecraft.wiki Java Edition protocol/Server List Ping（原文导入自 wiki.vg）
- minecraft.wiki Protocol version
- minecraft.wiki Java Edition protocol/Encryption 与 /FAQ
- PrismarineJS minecraft-data `protocolVersions.json`（独立交叉验证协议号）

---

## 1. 未加密阶段（明文）能读到哪些包

### 结论

**1.1 Handshake（state=handshaking，serverbound packet id 0x00）**

字段顺序与编码（严格按此顺序）：

| # | 字段 | 类型 | 说明 |
|---|---|---|---|
| 1 | Protocol Version | VarInt | 客户端打算使用的协议号 |
| 2 | Server Address | String (255) | 客户端填写的地址。**最大 255 字符**（即 UTF-16 code unit 数 ≤255；字节上限 255×3+3） |
| 3 | Server Port | Unsigned Short（2 字节大端） | 默认 25565 |
| 4 | Intent / Next state | VarInt Enum | 1=Status，2=Login，3=Transfer |

- **next state 取值**：1 = Status，2 = Login，**3 = Transfer 存在**。
- **3 的引入版本：1.20.5**（协议 766）。同时 1.20.5 新增了 clientbound Transfer 包（Play/Configuration，0x0B）。
- Intent 2 与 3 都进入 Login 状态；3 表示客户端是因收到了另一台服务器的 Transfer 包而连接过来。
  若服务端不支持 transfer，可以回 Disconnect(login) 拒绝。
- **对代理的含义**：Intent 3 必须和 Intent 2 一样按 Login 流程处理，不能当成未知值丢弃。

**1.2 Login Start（state=login，serverbound 0x00）各版本字段差异**

| 版本 | 协议号 | Name | 额外字段 |
|---|---|---|---|
| 1.7 – 1.19.0 | 4 – 759 | String (16) | 无 |
| 1.19 / 1.19.1 / 1.19.2 | 759 / 760 / 760 | String (16) | Signature Data（聊天签名，1.19 引入） |
| 1.19.3 – 1.20.4 | 761 – 765 | String (16) | **Has Player UUID** (Boolean) + **Player UUID** (UUID，仅当上一位为 true) |
| **1.20.5 – 26.3** | 766 – 777 | String (16) | **Player UUID** (UUID)，**始终存在**（Boolean 已移除） |

- Name 上限 **16 字符**（String (16)）。
- UUID 字段的注释明确写着 "**Unused by the vanilla server**"（原话为 Notchian server）——
  服务端不信任它，真正的 UUID 在在线模式下由 sessionserver 的 `hasJoined` 应答给出。
  **这对代理非常有利**：离线模式下不能直接信任 Login Start 里的 UUID 作为身份。
- 1.20.5+ 的 "变化" 从 Login Start 本身看是：可选 UUID 变成**必填**，同时那个 Boolean 消失。

**1.3 【关键问题】在线模式下 Login Start 是否加密前明文发送？**

**是。可以。** 结论与推理链：

1. FAQ 给出的登录顺序（1.21 版本）：
   Handshake(state=2) → **C→S Login Start** → **S→C Encryption Request（可选）** → C→S Encryption Response → 双方启用加密 → Set Compression（可选）→ Login Success。
2. Login Start 出现在 Encryption Request **之前**，因此它一定是以明文、未压缩形式发送的。
3. 服务端在收到 Encryption Request 的响应并**解密共享密钥之后**才启用 AES/CFB8。
   加密启用后 "everything is encrypted, **including the length field, packet ID, and data length**"——
   也就是说**帧长度本身都被加密**了，代理此刻就无法再解析任何东西。
4. 所以：**代理可以在完全不终止加密的前提下获取玩家名（以及 1.19.3+ 的客户端自称 UUID）**。
   代价是：**握手之后的所有字节变成不透明流，只能盲转发。**

**1.4 Encryption Request 是否总在 Login Start 之后立即发送？**

- **顺序上是**：Encryption Request 永远在 Login Start 之后（它是对 Login Start 的响应）。
- **"立即"要打折扣**：中间**可能**夹入 Set Compression（见 §2），而且在 server-list-ping 之外的
  自定义/插件服务端上，可能先发 Login Plugin Request 等。
- **严格结论**：不要假设 "读到一个 Login Start 后，下一个包就是 Encryption Request"。
  正确做法是**按帧循环解析**，直到出现以下任一终止条件：
  - 收到 clientbound Encryption Request（0x01 in login）→ 之后转为盲转发；
  - 收到 clientbound Set Compression（0x03 in login）→ 之后帧格式改变（见 §2），需切换解析器；
  - 收到 clientbound Login Success（0x02 in login）→ 说明是离线模式且无加密，后续都是明文。

**1.5 离线模式（online-mode=false）**

- 原版服务端**不发送** Encryption Request，客户端**不发送** Encryption Response，
  **永远不启用加密**，也不做 Mojang 认证。客户端就是靠"收到了 Login Success 但没收到 Encryption Request"来判断服务端是离线模式。
- 所以离线模式下代理可以**完整、永久地**看到明文包（包含 Configuration 与 Play 阶段），
  但**仍然要处理压缩**（原版离线服务器照样会发 Set Compression）。
- **1.20.5+ 的新变化（重要陷阱）**：1.20.5 起**离线模式也支持协议加密**——
  服务端可以发送 `Should authenticate = false` 的 Encryption Request，双方都不做 Mojang 认证、但仍然加密。
  minecraft.wiki 明确注明：**原版服务端目前无法配置成这样做**（也就是说只有第三方/自定义服务端会这么做）。
  对代理的启示：**不能把 "online-mode=false 服务端" 等同于 "连接永不明文变密文"**。
  必须真正实现"检测到 Encryption Request 就停止解析"的逻辑，而不是靠 online-mode 假设。

### 证据/来源

- Handshake 字段表（含 Intent 1/2/3）：https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=16 （当前版本）
- Login Start 当前字段（Name + Player UUID，UUID 注明未被原版服务端使用）：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=33
- Login Start 历史（1.19.3 时代：Has Player UUID + Player UUID），revid 2773276（2024-04-27）section=27：
  https://minecraft.wiki/api.php?action=parse&oldid=2773276&prop=wikitext&format=json&section=27
- Login Start 历史（2022-12-29 revid 2772969）section=27：同样为 Has Player UUID + Player UUID
- Encryption Request 字段（Server ID / Public Key / Verify Token / Should authenticate）：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=28
- 登录顺序 + Encryption Request 可选 + 离线模式说明 + 1.20.5 离线加密：
  https://minecraft.wiki/w/Java_Edition_protocol/FAQ
- 加密启动时机与"加密后长度字段也被加密"：https://minecraft.wiki/w/Java_Edition_protocol/Encryption
- Intent 3 (Transfer) 与 clientbound Transfer 包引入于 1.20.5：
  https://minecraft.wiki/w/Minecraft_Wiki:Projects/wiki.vg_merge/Protocol_History

---

## 2. 包帧格式与压缩

### 结论

**2.1 无压缩帧格式**

```
[Length: VarInt] [Packet ID: VarInt] [Data: Byte Array]
```
- `Length` = **Packet ID + Data 的总字节数**（不含 Length 自身）。

**2.2 有压缩帧格式（发送过 Set Compression 之后）**

```
[Packet Length: VarInt]  ← (Data Length) 的长度 + 压缩后 (Packet ID + Data) 的长度
[Data Length: VarInt]    ← 未压缩的 (Packet ID + Data) 长度
[Packet ID + Data]       ← zlib 压缩后的内容
```
- 若 `未压缩大小 >= threshold`：`Data Length` = 真实未压缩长度，其后是**压缩**数据。
- 若 `未压缩大小 < threshold`：**`Data Length` = 0**，其后是**未压缩**的 Packet ID + Data。
  （wiki 的原话：相当于在 length 和 packet data 之间多塞了一个 0）
- 默认阈值是 **256**（原版默认值；这是社区长期共识，但**本次未从原版 jar 反编译直接验证**，标注为待确认项）。
- **Set Compression（login state, 0x03）**：字段仅一个 `Threshold: VarInt`。
  阈值非负即启用压缩；**负数表示禁用压缩**；不发这个包也等于不启用压缩
  （原版服务端在 compression 关闭时不会发送它）。

**2.3 读取第一个包（Handshake）时要注意的坑**

1. **最大帧长**：包不允许大于 2²¹−1 = **2097151** 字节；
   而且 **length 字段本身不得超过 3 字节**（即便编码值在范围内也不行）。
   压缩启用后，这个限制作用于 `Packet Length` 字段（即压缩后长度）。
2. **serverbound 压缩包的解压上限**：未压缩 (Packet ID + Data) 不得大于 2²³ = 8388608 字节
   （**等于 2²³ 是被允许的**，与压缩长度上限的规则不同）。原版客户端对收到的压缩包则**没有**未压缩长度上限
   —— 这是"客户端更宽松"，代理做服务端角色时要守住 2²³ 这个上限。
3. **VarInt 最多 5 字节**，VarLong 最多 10 字节。
   **负面取值必然用满 5 字节**（Minecraft VarInt 是有符号 int32 的标准编码，不是 ZigZag）。
   示例：`-1` = `FF FF FF FF 0F`；`-2147483648` = `80 80 80 80 08`。
   超长编码（如 `81 00` 表示 1）是**合法**的，必须接受。
4. **最关键的一条：不要一次 read 就当成完整包。**
   TCP 是字节流，一帧可能被拆成任意多个 TCP segment，也可能多个帧粘在一个 segment 里。
   必须：累积缓冲区 → 反复尝试读 Length VarInt（读不满就等下一批数据）→
   长度解析成功后再等满 `Length` 个字节才切出一帧，**剩余字节留给下一帧**。
   用 `Length` 做循环条件是唯一的正确做法；绝不能依赖单次 `recv()` 的边界。
5. Length 的 VarInt 也可能被拆开（例如 `0x80` 单独到了一批数据里），
   所以 "读 VarInt 时读不到停止位" 必须是 "等待更多数据"，而不是 "报错"。

### 证据/来源

- 帧格式（无压缩 / 有压缩）、2097151 上限、3 字节 length 限制、2²³ 服务端上限、阈值语义、负阈值禁用：
  https://minecraft.wiki/w/Java_Edition_protocol/Packets （Packet format 节）
  raw：https://minecraft.wiki/w/Java_Edition_protocol/Packets?action=raw&section=4 与 `?action=raw&section=6`
- Set Compression 字段与"可选 / 负值禁用"：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=30
- VarInt/VarLong 规则、5 字节上限、负值示例表、超长编码合法：
  https://minecraft.wiki/w/Java_Edition_protocol/Packets （VarInt and VarLong 节）

---

## 3. Server List Ping 完整流程

### 结论

**3.1 完整流程（1.7+）**

```
C→S  Handshake   id 0x00  state=1(status)  [ProtocolVersion VarInt][ServerAddress String][ServerPort u16][NextState=1 VarInt]
C→S  Status Request  id 0x00  无字段
S→C  Status Response id 0x00  [JSON Response: String(32767)]
C→S  Ping Request    id 0x01  [Payload: Long]
S→C  Pong Response   id 0x01  [Payload: Long]  然后服务端关闭连接
```

- **Status Request 可以被客户端完全跳过**：客户端可以直接发 Ping Request。
  （所以代理不能假设一定先收到 Status Request。）
- **原版服务端的怪癖**：Notchian 服务端会**等 30 秒**才超时并发送 Response？——
  wiki 原文为 "Notchian servers will for unknown reasons wait to receive the following
  Ping Request packet for 30 seconds before timing out and sending Response."
  这条描述本身**表述含糊**（与"先发 Response 再收 Ping"的公认行为矛盾），**标注为不确定**，
  不要基于它做超时设计。实测中现代原版服务端是收到 Status Request 就回 Response。
- **Ping 可选但会导致不同的收尾**：如果客户端不发 Ping Request，就收不到 Pong，且**服务端不会关闭连接**。

**3.2 Ping 包里那个 Long 从哪个版本开始出现？**

- 该 Long（Ping Request / Pong Response 的 Payload/Timestamp）**自 1.7 引入现代 Server List Ping 时即存在**，
  **不是 1.19 引入的**。
- **"1.19?" 的说法不成立**：wiki.vg/minecraft.wiki 的 SLP 页把 "Current (1.7+)" 整段（含 Ping/Pong 的 Long）
  统一描述为 1.7 起的流程；`Protocol History` 的 1.19 条目下**没有**任何 ping/long 相关改动。
- **不确定性说明**：wiki 未给出 Ping 包引入的**具体快照号**（只有 "1.7" 这一层级）。
  若需要精确到快照，需查 13w41a 前后的协议历史或反编译 1.7 客户端，本次未做。

**3.3 代理伪造应答时是否必须原样回显这个 Long？**

- **必须原样回显。** Pong Response 的字段说明是 "**Should match the one sent by the client.**"。
- 客户端用它计算延迟（原版客户端填入的是依赖系统的时间毫秒值）。
  回显不一致会得到错误的延迟数字，而**不是**握手失败——但规范要求回显，照做即可。
- Pong Response 的字段名在不同文档里叫 Payload 或 Timestamp，指同一个 Long。

**3.4 Status Response JSON 字段**

```json
{
  "version":  { "name": "1.21.8", "protocol": 772 },
  "players":  { "max": 20, "online": 1,
                "sample": [ { "name": "thinkofdeath",
                              "id": "4566e69f-c907-48ee-8d71-d7ba5aa00d20" } ] },
  "description": { "text": "Hello, world!" },
  "favicon": "data:image/png;base64,<data>",
  "enforcesSecureChat": false
}
```

逐字段的强制性与约束：

| 字段 | 必要性 | 约束 |
|---|---|---|
| `version.name` | **应当视为必填** | 1.20+ 的客户端**可能**省略它，省略时按字符串 `"Old"` 处理 |
| `version.protocol` | 见上 | 协议号；与客户端 sv 不一致时客户端显示版本不兼容 |
| `players.max` / `players.online` | 可选 | 原版上限 2³¹−1；**更大的值会被原版回落到默认 20** |
| `players.sample` | 可选 | 元素需 `name` + `id`；**UUID 在多数原版客户端上是必填且必须格式正确**（虽然客户端并不使用它）。1.20+ 对缺失/畸形 UUID 更宽容，会当作 sample 不存在。原版在没有玩家或 `hide-online-players=true` 时省略此字段。名称以 "Anonymous Player" + 全零 UUID 上报表示玩家关闭了 Allow Server Listings。 |
| `description` | **可选** | **可以是字符串，也可以是 chat component 对象**（详见 3.5） |
| `favicon` | 可选 | **必须是恰好 64×64 的 PNG**，Base64 编码（**1.13 起不再支持换行符 `\n`**），前缀 `data:image/png;base64,` |
| `enforcesSecureChat` | 可选 | 布尔 |
| `previewsChat` | **不确定** | **当前 minecraft.wiki 的 Status Response 字段列表中没有这个字段。** 我在 wiki.vg 导入的页面里未找到它，因此**无法确认其存在、类型与语义**。请不要实现它，或按"未知字段原样透传"处理。 |

**3.5 description 支持什么格式？**

- **两者都支持**：既可以是**纯字符串**，也可以是 **text component（chat component）对象**。
- wiki 原文：`description` 若指定，"it should be a text component"。
- **原版服务端没有提供真正 text component 数据的能力**，它只是把 `§` 格式代码嵌在文本里
  （所以原版发出来的常常等价于简单对象或字符串）。
- **但第三方服务端（Spigot / Paper）会返回完整的 component 对象**。
- **实现要求**：解析器必须能同时处理**字符串**和**对象**两种形态，否则会在真实服务器上崩。
- 另注：若客户端收到的 Response 格式不合法（字段缺失或类型错误），
  客户端会**关闭 socket 并退回 legacy ping**（见 §4）——这意味着 JSON 畸形会产生一个 legacy ping 探测包，
  而不是一个干净的报错。

### 证据/来源

- SLP 全流程、Status Request 可跳过、Ping/Pong 字段、JSON 各字段约束（含 description/favicon/version.name/players.sample）：
  https://minecraft.wiki/w/Java_Edition_protocol/Server_List_Ping
- Status Response 包定义（String 32767）：https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=19
- Pong Response（status）字段 "Should match the one sent by the client"：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=21
- 状态 ping 完整顺序 + Ping 可省略的后果：https://minecraft.wiki/w/Java_Edition_protocol/FAQ
- 1.7–26.3 协议历史（1.19 无 ping 相关改动）：https://minecraft.wiki/w/Minecraft_Wiki:Projects/wiki.vg_merge/Protocol_History

---

## 4. 旧版 legacy ping

### 结论

**4.1 现代代理是否需要处理？**

- **需要，但只需要极简处理**：正确做法是**识别并回一个固定的"版本不兼容"响应**，
  而不是真的去实现 MOTD 渲染。
- 原版服务端的做法就是：**用响应告诉 legacy 客户端"你连不上这个现代服务端"**。
  wiki 原文：这个包 "merely exists to inform legacy clients that they can't join our modern server"。
- **现代客户端自己也会发这个包**：minecraft.wiki 明确记载，用 1.21.5 + 1.21.4 测试，
  当服务端**30 秒内无响应**或**连接被立即关闭**时，现代客户端也会发 `0xFE 0x01` legacy ping。
  - **这对代理是重要信号**：收到 `FE 01` 往往意味着"上游没在 30 秒内回 Status Response"或"上游直接拒绝"。
    可以当作上游健康度的一个信号，而不是单纯当成老客户端。
  - 警告：**客户端不会自己关闭这个连接**，只在 Minecraft 客户端被关闭时才关——
    所以代理必须自己设超时并清理半开连接，否则会泄漏 fd。

**4.2 如何在首字节区分 legacy ping 与现代 Handshake**

- **判据：TCP 流的第一个字节**。
  - 若首字节 == `0xFE` → **legacy ping**（1.6 及更早，以及现代客户端的降级探测）。
  - 否则 → 现代协议：首个字节是 `Length` 的 VarInt 起始字节，随后才是 Packet ID。
- **为什么这个判据是可靠的**：
  - Legacy 包**不是长度前缀**的，packet id 是 Unsigned Byte 而非 VarInt（wiki 明确标注了这个非标准性）。
  - 现代 Handshake 的 packet id 是 `0x00`，所以首字节是 **Length** 而非 id。
    Handshake 典型长度：1.8 时代约 16（`0x10`），现代约 `0x10`–`0x11` 级别；
    **任何情况下首字节都不等于 `0xFE`**，因为 `0xFE` 作为 VarInt 首字节表示"还有后续字节"且低位为 0x7E，
    在 Length 位置上不可能出现（现代 Handshake 帧长远小于 127，绝不会用多字节编码）。
  - 所以：`0xFE` 作为首字节与合法现代帧长度**不冲突**，判定是安全的。

**4.3 legacy 探测包的完整形态（供日志/兼容用）**

- **1.4–1.5**：只发 `FE 01`。
- **1.6**：发 `FE 01 FA`，后接一个 plugin message `MC|PingHost`（UTF-16BE），
  再带协议号、hostname、port。**原版服务端只关心前 3 个字节 `FE 01 FA` 就回响应**——
  换句话说，代理不需要解析 `MC|PingHost` 的剩余内容。
- **Beta 1.8–1.3**：只发 `FE`（仅 1 字节）。
- **服务端响应**：以 `0xFF` 开头的 kick 包：
  `FF` + `Short`（后续 UTF-16BE 字符串的 **code unit 数**，上限 256）+ UTF-16BE 字符串。
  字符串以 `§1` + `\0` 开头，其后是 `\0` 分隔的字段：
  协议号、服务端版本、MOTD、在线人数、最大人数。
  **注意**：1.7.x 及以上的服务端在这个协议版本字段里**总是回 `127`**（这不是真实协议号），
  目的就是让老客户端认为版本不兼容。代理若要模拟，回 `127` 是最省事且最"原版一致"的做法。

**4.4 一句话实现建议**：首字节 `0xFE` → 读掉最多几百字节（或直接不管后续），
回一个 `0xFF` + `§1\0` + `127\0<version>\0<motd>\0<online>\0<max>` 的 UTF-16BE 包，然后关闭。

### 证据/来源

- Legacy Server List Ping 包定义、非标准格式警告、现代客户端 30 秒/立即关闭时也会发它、客户端不会自己关闭连接：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=17
- 1.6 / 1.4–1.5 / Beta 1.8–1.3 各版本探测包字节布局、"只关心前 3 字节 FE 01 FA"、
  响应格式、1.7+ 总是回协议号 127：
  https://minecraft.wiki/w/Java_Edition_protocol/Server_List_Ping
- 客户端因 SLP 响应畸形而退回 legacy ping（0xFE01）：https://minecraft.wiki/w/Java_Edition_protocol/FAQ

---

## 5. Protocol version 数字表

### 结论

**5.1 你给出的数字核实结果（全部正确）**

| 版本 | 协议号 | 核实 |
|---|---|---|
| 1.8.9 | 47 | ✅ |
| 1.9 | 107 | ✅ |
| 1.12.2 | 340 | ✅ |
| 1.16.5 | 754 | ✅ |
| 1.17 | 755 | ✅ |
| 1.18.2 | 758 | ✅ |
| 1.19.4 | 762 | ✅ |
| 1.20.1 | 763 | ✅ |
| 1.20.4 | 765 | ✅ |
| 1.20.6 | 766 | ✅ |
| 1.21 | 767 | ✅ |
| 1.21.4 | 769 | ✅ |
| 1.21.5 | 770 | ✅ |

**5.2 你标注为 "?" 的部分 —— 注意：1.21.6/7/8 并不是同一个号**

| 版本 | 协议号 |
|---|---|
| **1.21.6** | **771** |
| **1.21.7** | **772** |
| **1.21.8** | **772** |

（1.21.6 = 771，1.21.7 与 1.21.8 共享 772。三者不是同一个协议号。）

**5.3 补全到最新版本**

| 版本 | 协议号 | 备注 |
|---|---|---|
| 1.21.2 / 1.21.3 | 768 | 1.21.2 移除了 Login Success 的 Strict Error Handling 字段 |
| 1.21.4 | 769 | |
| 1.21.5 | 770 | |
| 1.21.6 | 771 | |
| 1.21.7 | 772 | |
| 1.21.8 | 772 | |
| 1.21.9 | 773 | |
| 1.21.10 | 773 | |
| **1.21.11（1.21 系列最后正式版）** | **774** | |
| **26.1 / 26.1.1 / 26.1.2** | **775** | 1.21.11 之后改用年份版本号 |
| **26.2** | **776** | 新增 Session ID UUID 到 Login Success |
| **26.3（当前最新正式版）** | **777** | |
| 26.4-snapshot-1 / -2 | 1073742163 / 1073742164 | 开发版，30 位被置 1 |

补充规则（对代理判定很有用）：
- **开发版（快照/pre/rc）从 1.16.4-pre1 起**把第 30 位置 1，即从 `0x40000001`（1073741825）起递增。
  所以看到 ≥ 0x40000000 的协议号就是开发版，应当**按不兼容处理或走"未知版本"分支**。
- 正式版之间可能共享同一协议号（如 1.20 = 1.20.1 = 763）。
- **有反例**：25w41a 与 1.21.9-rc1 曾错误地拥有相同 PVN，但互连会 "Network Protocol Error" 且 25w41a 崩溃。
  → **不要仅凭协议号就断定兼容**，这只是必要条件。

**5.4 数据时效与来源**

- minecraft.wiki `Protocol_version` 页面：**本次实时抓取**，页面自身声明
  "The latest Java Edition release version, 26.3, has a protocol version of 777"。
- PrismarineJS minecraft-data `protocolVersions.json`（独立第二来源，**本次实时抓取**）：
  1.21.6=771、1.21.7=772、1.21.8=772、1.21.9=773、1.21.10=773、1.21.11=774、
  26.1/26.1.1/26.1.2=775、26.2=776、26.3=777、26.4-snapshot-2=1073742164。**与 wiki 完全一致。**
- 两个来源交叉验证一致，可放心使用。**时效声明：截至本次抓取（页面已包含 26.4-snapshot-2）。**
  新版本发布后需要重新核对，因为 Mojang 每个正式版都会改协议号。

### 证据/来源

- https://minecraft.wiki/w/Protocol_version
- https://raw.githubusercontent.com/PrismarineJS/minecraft-data/master/data/pc/common/protocolVersions.json
- 各关键版本的协议号（1.21.6/7/8 等）：https://minecraft.wiki/w/Minecraft_Wiki:Projects/wiki.vg_merge/Protocol_History

---

## 6. SRV 记录

### 结论

**6.1 客户端如何做 SRV 查询**

- 查询记录名：**`_minecraft._tcp.<域名>`**（SRV）。这是公认行为。
  **注意**：本次抓取中 minecraft.wiki 的 Handshake / SLP 页面**没有**用 `_minecraft._tcp` 这个字面量
  （SLP 页只以 `_minecraft._tcp.example.com` 为例说明了"完整重定向"的语义）。
  查询名本身来自社区共识与客户端实现，**标注为"未从官方页面逐字确认"**，但语义无误。
- **SRV 是一次"完整重定向"**：wiki 原文——
  "SRV records are a complete redirect, e.g. if `_minecraft._tcp.example.com` points to `mc.example.org`,
  users connecting to `example.com` will provide **`mc.example.org`** as server address
  **in addition to connecting to it**."
- 也就是说找到 SRV 后，客户端直接用 SRV 的目标主机和端口建立 TCP 连接。
- **若不存在 SRV 记录**，回落到 `A`/`AAAA` 查询该域名本身，端口用 25565。

**6.2 对"按客户端填写的域名路由"意味着什么**

这是本节最关键的部分，**结论是"不能按用户填写的域名路由"**：

1. **Handshake 的 Server Address 字段通常是 SRV 解析后的目标域名，不是用户输入的域名。**
   wiki 原文（我抓到的当前版本）：
   "This is the name obtained after **SRV record resolution**, except in **1.17**
   (and no older or newer version) and **during server list ping** (MC-278651),
   where it is the host portion of the address specified by the user directly."
   - 即：**1.17 这一个版本**、以及**服务器列表 ping 期间**，字段里才是用户**直接填写**的 host；
     其他所有版本都是 **SRV 解析后**的名字。
   - 反例示例（wiki 给的）：`_minecraft._tcp.example.com` → `mc.example.org` 时，
     连 `example.com` 的玩家会在字段里送 **`mc.example.org`**。
2. **1.17.1 及以后，如果用户填的是字面 IP 地址，客户端会尝试反向 DNS（reverse DNS lookup）**，
   成功则用**反查结果**作为该字段的值。
   → 字段里可能是**反向解析出来的主机名**，用户从没输入过它。
3. **端口字段**：默认 25565，但**客户端送的是它实际连接的端口**。
   走 SRV 时就是 **SRV 记录给出的端口**，而不是 25565。

**6.3 实现建议（结论性断言）**

- **不要**用 Handshake 的 Server Address 做"用户填了哪个域名"的权威判据——
  它可能是 SRV 目标、可能是反向 DNS 结果、1.17 又是个特例。
- **可靠的按域名路由只能靠监听端口 / 本地 socket 绑定**（每个域名一个本地端口），
  或者靠客户端侧配置 / 代理自己的映射表。
- 如果确实要用 Server Address 兜底路由，**必须接受以下事实**：
  - 匹配的是"SRV 解析后的名字"或"反向 DNS 名字"，不是用户输入；
  - 需要在匹配表里同时登记 `example.com` 与 `mc.example.org` 这类别名；
  - **1.17 的行为与其他所有版本相反**，需要单独处理。
- **端口字段**可以用来区分走 SRV 的连接（端口 ≠ 25565）与直连。

### 证据/来源

- Handshake 的 Server Address 字段说明（SRV 解析后名字 / 1.17 例外 / SLP 例外 MC-278651 / 1.17.1+ 反向 DNS）：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=16
- "SRV records are a complete redirect"（含 `_minecraft._tcp.example.com` → `mc.example.org` 示例）：
  https://minecraft.wiki/w/Java_Edition_protocol/Server_List_Ping
- 相关 bug 单：https://bugs.mojang.com/browse/MC-278651

---

## 7. 同一连接后续如何区分状态（含 Configuration 阶段）

### 结论

**7.1 状态机全貌**

```
Handshaking --(Handshake intent)--> Status | Login
Login --(Login Success 之后)--> Configuration（1.20.2+） --(Acknowledge Finish Configuration)--> Play
```

- 初始状态：**Handshaking**。
- 状态切换由这两个包触发：**Handshake** 和 **Login Success**
  （wiki 原文：state is switched using the packets Handshake and Login Success）。
- **1.20.2 确实引入了 Configuration 阶段（协议 764）**，而且它**取代了**旧流程中
  Play 阶段开头的 "Join Game" 一部分职责（Registry Data / Update Tags 等迁到了 Configuration）。

**7.2 对"只透传不解密"的代理有没有影响？**

**核心结论：基本没有影响，唯一必须做对的是"何时停止解析"。**

分层说明：

1. **在线模式（真的启用了加密）**：加密启用后连**帧长度字段都是密文**，
   代理已经无法解析任何东西。Configuration 阶段是什么、包 id 是多少，**完全不重要**——
   代理只是字节管道。**Configuration 对整个透传路径零影响。**
2. **离线模式（无加密）**：这是 Configuration 唯一有实际影响的情形，
   因为代理**仍然能解析**明文帧，此时必须知道 **login 之后的包 id 空间完全不同**。
   关键的状态切换点：
   - login 状态收到 **Login Success(0x02)**（在 1.20.5+ 是 0x02）后：
     - **1.20.2+**：客户端会回 **Login Acknowledged(0x03)**，然后进入 **Configuration**。
     - **1.20.2 之前**：直接进入 Play。
   - Configuration 状态结束时：服务端发 **Finish Configuration**，客户端回
     **Acknowledge Finish Configuration**，双方进入 **Play**。
3. **对代理的实践要求**：
   - 如果代理**只需要玩家名/UUID**（§1 的目标）：读到 Login Start 之后，
     一旦看到 Encryption Request 就转盲转发，**根本不需要理解 Configuration**。
     这是最省事也最鲁棒的方案。
   - 如果代理**还想在离线模式下解析**：**绝对不要复用 login 的 packet id 映射表**。
     login / configuration / play 三个状态的 **0x00 是三个不同的包**。
     必须实现状态机，且在 1.20.2+ 上把 `Login Acknowledged` 与
     `Acknowledge Finish Configuration` 作为状态迁移点识别出来。
   - **版本号决定要不要期待 Configuration**：协议号 ≥ 764 才有 Configuration。
     对 < 764 的连接，收到 Login Success 就意味着进入 Play。
     由于 764 以上的包 id 布局各版本仍在变（例如 1.21.2 移除了 Login Success 的
     Strict Error Handling 字段、26.2 又加了 Session ID UUID），
     **对未知协议号应当保守处理（宁可只透传也不解析）**。

**7.3 与压缩的交互（容易漏）**

- **Set Compression 可能出现在 Login Success 之前**，也可能不出现。
- 一旦压缩启用，**帧格式本身改变**（§2.2），且这个改变与状态机**正交**：
  代理需要一个独立的 `compression_enabled + threshold` 标志位，而不是把它塞进状态判断里。
- **顺序陷阱**：Set Compression 之后，**同一个连接上后续所有包（包括 Login Success）都是压缩格式**。
  代理切换格式的时机必须是"**解析完 Set Compression 这一帧之后**"，不能提前也不能延后。
- 原版服务端 compression 默认关闭时不发送 Set Compression；默认阈值 **256**（社区共识，未从 jar 反编译确认）。

**7.4 对"只读握手"代理的最终建议架构**

```
状态: HANDSHAKING
  ├─ 首字节 0xFE → legacy ping 处理，回复 FF...，关闭
  └─ 否则解析现代帧
       ├─ 解 Handshake → 得到 protocol_version / server_address / port / intent
       ├─ intent=1 → STATUS 模式：解 Status Request → 可选自行应答或转发；
       │              解 Ping Request → 原样回显 Long
       └─ intent=2 或 3 → 转 LOGIN 模式
              ├─ 解 Login Start → 拿到 name（+ 1.19.3+ 的 UUID）
              ├─ 若下一帧是 Set Compression → 记录阈值，切换帧解析器
              ├─ 若收到 Encryption Request → 记录"已加密"，之后
              │    【立即停止一切解析，转为纯字节双向转发】← 拿到名字的目的已达成
              └─ 若收到 Login Success → 离线模式且未加密，
                   之后按 protocol_version 决定是否进入 Configuration
```

**证据/来源**

- 状态定义与"由 Handshake 和 Login Success 切换状态"、Configuration 节：
  https://minecraft.wiki/w/Java_Edition_protocol/Packets （Definitions / List of packets / Configuration 节）
- Login Acknowledged 的说明（"This packet switches the connection state to configuration"）：
  https://minecraft.wiki/api.php?action=parse&oldid=2773276&prop=wikitext&format=json&section=26
- 1.20.2 引入 Configuration、1.21.2 移除 Login Success 的 Strict Error Handling、26.2 新增 Session ID UUID：
  https://minecraft.wiki/w/Minecraft_Wiki:Projects/wiki.vg_merge/Protocol_History
- 1.21 的完整登录顺序（含 Configuration 的 11–23 步）：
  https://minecraft.wiki/w/Java_Edition_protocol/FAQ
- Set Compression 语义与可选性：
  https://minecraft.wiki/api.php?action=parse&page=Java_Edition_protocol/Packets&prop=wikitext&format=json&section=30

---

## 汇总：标注为「不确定 / 未完全确认」的条目

为遵守"绝不猜测"的要求，集中列出所有未达确证标准的内容：

1. **`previewsChat` 字段**：minecraft.wiki 当前的 Status Response 字段列表中**不存在**该字段。
   无法确认其存在性、类型与语义。**建议不实现**，按未知字段透传。
2. **压缩默认阈值 256**：长期社区共识，也符合原版 `network-compression-threshold` 默认值；
   但**本次未通过反编译官方 server jar 直接验证**。代理应**从 Set Compression 包里读取实际阈值**，
   而不要硬编码 256。
3. **Ping(Long) 引入的确切快照号**：只能确认"属于 1.7+ 的现代 SLP 流程"，
   **"1.19 引入"的说法已被证伪**（Protocol History 的 1.19 条目无相关改动）。精确快照号未查。
4. **Status Response 前等待 Ping Request 30 秒**：wiki 的这一句表述自相矛盾
   （与"先回 Response 再等 Ping"的公认行为不符），**不要据此设计超时逻辑**。
5. **`_minecraft._tcp` 查询名的字面写法**：wiki 的协议页未逐字给出该查询名
   （SLP 页仅以其为例说明完整重定向语义）。语义可靠，字面形式来自客户端实现与社区共识。
6. **1.19.1/1.19.2 的 Login Start "Signature Data" 精确结构**：
   我确认了 1.19.3 时代（Boolean + UUID）与 1.20.5+ 时代（UUID 必填）的形态，
   并确认 1.19 引入了聊天签名；但**"Signature Data" 在 wire 上的精确字段构成
   （timestamp/salt/signature 的排布）未从存档快照中逐字取出**。
   对代理的影响很小：**它对代理不重要**——因为不管有没有这段数据，
   代理都只需读前面的 Name 字段（String (16)，在最前面）就能拿到玩家名。★这是本报告对实现最关键的一点。
7. **25w41a 与 1.21.9-rc1 共享 PVN 的具体数值**：wiki 记载了该冲突存在，本次未取具体数字。
