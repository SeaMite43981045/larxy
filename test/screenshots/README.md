# 面板截图工具

生成 `docs/screenshots/` 里的截图。

## 为什么要有它

README 里的截图不该是设计稿。这个脚本每次都用**真实的二进制、真实的 Vue 包、真实的 API**
重新拍一遍，所以截图和代码不会悄悄分叉——设计稿做不到这一点（`docs/mockups/` 是样稿，
不能当成品截图用，那样会误导）。

它会：

1. 起两个最小的 SLP 应答服务当作后端（本机没有 Minecraft 服务端）；
2. 用一次性数据库起一个 larxy（`data/` 下，跑完即删，**不碰你的 `data/larxy.db`**）；
3. 通过真实代理产生真实流量：7 次状态查询 + 5 次登录，于是日志页有真实行；
4. 用无头 Edge 登录面板，按明/暗两种主题逐页截图。

唯一的假数据是后端（两个 SLP 应答器）。日志、路由、实例、字节数都是真的。

## 用法

```powershell
go build -ldflags "-X main.version=0.1.0" -o larxy.exe ./cmd/larxy   # 截图里会显示这个版本号
node test/screenshots/make-screenshots.js
```

依赖 `test/e2e/node_modules`（借它的 `minecraft-protocol` 发客户端流量）：

```powershell
cd test/e2e && npm install
```

## 为什么不用 puppeteer

不需要。Node 24 自带 `WebSocket`，而 Chrome DevTools Protocol 只要一个 HTTP 端点加一条
WebSocket 就能用：`Page.navigate` + `Network.setCookie` + `Page.captureScreenshot`。
会话 Cookie 是 `HttpOnly`，所以只能在这一层注入，页面脚本设置不了。

## 两个踩过的坑

**DevTools 端口不能用保留区间内的号。** Windows 的 Hyper-V 保留了一批端口
（`netsh int ipv4 show excludedportrange protocol=tcp`），落在里面的端口 `bind()` 会返回
`WSAEACCES`，表现为「DevTools 端点起不来」，很容易误判成浏览器的问题。脚本用的 `45123`
在区间之外。

**客户端流量必须打 DNS 补丁。** 演示用的域名是虚构的，`mc.ping` 会走真实解析器，解析失败
就意味着**一条连接都没有到达代理**——第一版截图因此得到一张空图表和一个空日志页，而代理
本身完全正常。脚本在 `require('minecraft-protocol')` 之前替换 `dns.lookup`，和 e2e 套件
的做法一致。
