# Crew Platform 桌面客户端（`client/`）— v3

Tauri 2 + React 18 + TypeScript + Vite 的私有游戏平台桌面客户端。中文界面、手写原生 CSS、无大型 UI 库。契约依据：[docs/CONTRACT.md](../docs/CONTRACT.md) 第 2 / 4 / 5 节与 **第 8 节 v2/v3 变更（§8.3 界面/密钥/拖放/发布 + §8.6 内置 VPN 与自动启停，冲突处以 §8 为准）**。

v3 一句话流程：**管理员在客户端「+」里添加游戏 → 本地可玩 + 生成分发包（`<exe目录>/dist/<gameId>-<version>.crewpack.zip`）+ 游戏信息自动上传平台 → 其他人把分发包拖进客户端（或「+」导入）即自动校验、解压、准备 GBE；点「启动」时客户端自动连上内置 VPN（WireGuard 随客户端内置，无需安装任何东西），游戏退出后自动断开；手动「连接/断开」与直接点「启动」都保留。**

- 内置服务器：`http://106.54.223.171:18080`（不可在界面修改；`VITE_CREW_SERVER_URL` 构建期覆盖、桌面端 `CREW_SERVER_URL` 运行时覆盖，仅供本地联调）。
- 登录：密码登录 或 Ed25519 公私钥登录（挑战-响应，私钥只存本机 `<exe目录>/data/auth-key.json`）。
- 便携布局：`<exe目录>/{Games,data,vpn,dist,gbe,wireguard}`；设置只剩 显示名 / 语言 / 覆盖层 / 登录密钥。
- **内置 VPN（v3 / v3.1）**：`<exe目录>/wireguard/wireguard.exe`（官方 WireGuard for Windows 组件随客户端分发）→ `C:\Program Files\WireGuard\wireguard.exe` → PATH；用户无需安装 WireGuard。**首次连接（v3.1）**：干净 Windows 上必须先有 `WireGuardManager` 服务（`wireguard.exe /installmanagerservice`），否则 `/installtunnelservice` 会报 “The specified service does not exist as an installed service.”；`vpn_connect` 会先确保管理器存在且 Running（已运行则无额外 UAC；非管理员时**一次 UAC** 安装管理器并创建隧道，之后管理器常驻）。非管理员时 `/installtunnelservice`、`/uninstalltunnelservice` 仍会各经一次 UAC 提权重试（`Start-Process -Verb RunAs -Wait`）。**启动游戏自动连 VPN、退出自动断（仅断开本次自动连接的；手动连接保持不动）**，手动连接/断开/复制/导出/撤销重置照旧。
- 界面精简：无说明性小字；需要解释处一律用自定义 `InfoTip`（悬停 3 秒后显示，移出/失焦立即隐藏）。
- 运行/退出检测（v3）：loader 启动模式下以 manifest `launch.executable` 对应的游戏进程名为准（`tasklist` 轮询），loader 先退出不影响「运行中」；只有 loader 退出且 20 秒内始终没看到游戏进程才回退为 loader 子进程生命周期。

桌面壳（Rust 命令、设置文件、路径、自测）的完整说明见 **[src-tauri/README.md](src-tauri/README.md)**。

## 目录结构

```
client/
  package.json  vite.config.ts  tsconfig.json  index.html
  scripts/gen-icons.mjs          纯 Node（zlib）生成 icons/*.png + icon.ico
  src/
    main.tsx  App.tsx  styles.css  types.ts
    lib/bridge.ts                window.__TAURI__ 检测 + invoke 封装 + 原生拖放订阅（subscribeDragDrop）
    lib/api.ts                   DEFAULT_SERVER_URL、REST/WS 封装、错误码中文映射、upsertCatalog(POST→PUT)
    lib/runtime.ts               resolveServerUrl()：桌面 get_runtime_config 覆盖 → 否则内置默认
    lib/keyLogin.ts              keyLoginSigningMessage() + keyLoginWithRetry()（challenge_invalid 重试一次）
    lib/infotip.ts               TipTimer（3000 ms 悬停计时状态机，可假时钟测试）
    lib/publish.ts               平台发布 body 构造、校验规则（gameId/slug/version）、公钥指纹、路径/拖放辅助
    lib/vpnFlow.ts               内置 VPN 自动准备：findConnectedPeer() / ensureVpnConnected() / friendlyVpnError()
    lib/vpnSession.ts            启动游戏自动 VPN 状态机：startGameWithVpn() / startGameIgnoringVpn() / settleExitedGames()
    lib/chat.ts  lib/chatSocket.ts  lib/format.ts  lib/storage.ts（只存 crew.session；清理旧 crew.server）
    lib/*.test.ts                vitest 单元测试（见「测试」）
    lib/server.integration.test.ts  可选：对真实 crewserver 的联调（默认 skip；含 v2 公钥登录/改显示名/清单 upsert）
    components/InfoTip.tsx       3 秒悬浮提示（自定义；不用 title/data-tip 原生提示）
    components/icons.tsx         内联 SVG 图标集
    components/ui.tsx            Notice/Modal/Spinner/EmptyState/Field/Badge/IconButton
    components/LoginView.tsx     密码登录 | 密钥登录
    components/ChatView.tsx      频道、历史、在线成员、发送、重连（精简文案）
    components/LibraryView.tsx   卡片网格、右上角 +（添加游戏模态）、拖放目标、管理员添加并发布/重发、平台清单弹层
    components/VpnView.tsx       大状态卡 + 自动准备流程（密钥→peer→配置→连接）+ 连接/断开 + 复制/导出/撤销重置
    components/SettingsView.tsx  显示名（同步 GBE 账号名）、语言、覆盖层、登录密钥卡片
  src-tauri/                     Tauri 2 桌面壳（Cargo.toml、tauri.conf.json、capabilities、icons、src/*.rs、testdata/sleepy-game.exe）
  docs/screenshots/              真实 Tauri 窗口验证截图（见「真实窗口验证」）
  dist/                          前端构建产物（gitignore）
```

## 环境与快速开始

每次新开 PowerShell 先加载工具链（Node / Rust / 缓存）：

```powershell
. D:\AgentProject\steamlike\scripts\env.ps1
```

### 1. 浏览器预览（登录 / 聊天 / 清单 / VPN 元数据）

```powershell
cd D:\AgentProject\steamlike\client
npm install
npm run dev          # http://localhost:5173
npm run typecheck    # tsc --noEmit
npm run build        # tsc --noEmit && vite build -> dist/
npm test             # vitest run（单元测试；联调默认 skip）
```

纯 Web 预览：登录（密码）、聊天、平台清单、VPN 元数据（peer 列表/配置文本）可用；密钥登录、游戏库全部按钮、VPN 配置写入/连接、桌面设置都会给出「仅桌面客户端可用」的中文提示并禁用（`bridge.ts` 检测 `window.__TAURI__` 缺少）。

### 2. 桌面客户端

先构建前端（`dist/` 会被嵌入 exe），再构建 Rust：

```powershell
cd D:\AgentProject\steamlike\client
npm run build
cd src-tauri
# 建议独立 target，避免与其他模块共用 .tools\target 抢锁（client/src-tauri/target/ 已 gitignore）
$env:CARGO_TARGET_DIR = 'D:\AgentProject\steamlike\client\src-tauri\target\dev'
cargo check
cargo build --features custom-protocol
# 产物：target\dev\debug\crew-platform.exe（独立可执行，内嵌 dist）
# 复制到发布目录（与 crewpack.exe / crew-compat.exe / gbe\ 同层即为便携安装目录）：
Copy-Item 'D:\AgentProject\steamlike\client\src-tauri\target\dev\debug\crew-platform.exe' 'D:\AgentProject\steamlike\bin\crew-platform.exe'
```

> **`custom-protocol` feature（重要）**：`cargo build`（不带 feature）是 dev 模式，exe 加载 `http://localhost:5173`（需要 `npm run dev`，即 `npm run desktop:dev`）；`cargo build --features custom-protocol`（或 `tauri build`）才把 `dist/` 嵌进 exe、独立运行。`Cargo.toml` 已定义 `custom-protocol = ["tauri/custom-protocol"]`。
> `npm run desktop:build`（`tauri build`，release + NSIS）**未在本环境运行**；`cargo build --release --features custom-protocol` 也未构建（LTO 耗时）。

### 3. 便携安装布局（exe 所在目录 = 安装目录）

```
<exe目录>/
  crew-platform.exe   crewpack.exe   crew-compat.exe   (可再放 wireguard 相关无需)
  Games/<gameId>/{crewpack.json, game/}        本地游戏库（默认位置，无设置项）
  data/settings.json  data/auth-key.json       设置与登录密钥（不可写时回退 %APPDATA%/CrewPlatform/client）
  vpn/keys.json  vpn/<peerId>.conf             WireGuard 密钥与配置
  dist/<gameId>-<version>.crewpack.zip(+.sha256)  管理员生成的分发包
  gbe/<release>/                               GBE 载荷（release 默认 2026_09_27）
  wireguard/wireguard.exe (+ wintun.dll)       内置 WireGuard 组件（v3；官方 WireGuard for Windows，随客户端分发，用户无需安装）
```

- `crewpack.exe` / `crew-compat.exe` 查找：exe 同目录 → `<exe目录>/bin/` → 上级各目录的 `bin/`（开发布局会命中仓库根 `bin/`）→ PATH。
- **WireGuard 组件（v3）查找**：`<exe目录>/wireguard/wireguard.exe`（内置，优先）→ `C:\Program Files\WireGuard\wireguard.exe` → PATH；都没有才提示「内置 WireGuard 组件缺失（客户端包不完整）」，不再引导用户安装 WireGuard。开发机可直接用仓库 `bin\wireguard\`（把 `wireguard.exe`/`wintun.dll` 复制到 `<exe目录>\wireguard\`，或用 junction 指向 `bin\wireguard`）。缺少 `wintun.dll` 时隧道无法创建（组件不完整）。
- GBE 载荷：`<exe目录>/gbe/2026_09_27` → `<exe目录>/gbe/` 下最新子目录 → `%LOCALAPPDATA%/CrewPlatform/gbe/2026_09_27` → 同目录最新子目录。都没有时把 release 名传给 crew-compat 让它按自己的默认路径查找。
- `CREW_GBE_DIR`（开发/自测覆盖，指定载荷目录）与 `CREW_INSTALL_DIR`（自测覆盖安装目录）仅用于无窗口自测（`CREW_CLIENT_SELFTEST=1`），正常使用不需要。
- 旧 v1 数据兼容：`<库>/vpn/keys.json` 仍可被读取（下次写入落到新位置）；旧 `settings.json` 中多余字段被忽略。

### 4. 服务器地址（全部不可在界面修改）

| 场景 | 生效地址 |
| --- | --- |
| 默认（所有构建） | `DEFAULT_SERVER_URL = (import.meta.env.VITE_CREW_SERVER_URL as string \| undefined)?.trim() \|\| 'http://106.54.223.171:18080'` |
| 构建期覆盖 | 设置 `VITE_CREW_SERVER_URL=http://host:port` 后 `npm run build` |
| 桌面端运行时覆盖（本地联调） | 启动客户端前 `$env:CREW_SERVER_URL='http://127.0.0.1:18081'`；启动时 Tauri `get_runtime_config` 返回规范化值，非空则使用（未设置则 `serverUrl: null` → 用默认） |
| Web 预览 | 仅默认值 / 构建期覆盖（不读 localStorage） |

`localStorage["crew.server"]` 不再读写，启动时清理旧值；`localStorage["crew.session"]` 仍是 `{token, expiresAt, user}`（user 额外带 `publicKey`，来自 `/me`）。

### 5. 无窗口自测（Rust 层端到端，`CREW_CLIENT_SELFTEST=1`）

`src-tauri/src/selftest.rs` 用与 Tauri 命令相同的函数跑完整流程（不开窗、隔离在 `%TEMP%\crew-client-selftest`，通过 `CREW_GBE_DIR` 指向仓库 `bin/gbe/<最新>` 或 `testdata/gbe` 夹具；**不会碰真实便携目录**）：

```powershell
$env:CREW_CLIENT_SELFTEST = '1'
# 可选：$env:CREW_SELFTEST_SOURCE = '<源游戏目录>'（默认自动找 testdata/crewpack/sample-game）
# 可选：$env:CREW_SELFTEST_GBE_DIR = '<GBE 载荷目录>'（默认自动找 <repo>/bin/gbe/<最新> 或 testdata/gbe）
# 可选：$env:CREW_SELFTEST_ZIP = '<zip>'（额外导入一个 zip 并删除）
# 可选（v3）：$env:CREW_SELFTEST_WIREGUARD = '<wireguard.exe>'（默认自动找 <repo>/bin/wireguard/wireguard.exe）
# 可选（v3）：$env:CREW_SELFTEST_SLEEPY = '<sleepy-game.exe>'（默认自动找 client/src-tauri/testdata/sleepy-game.exe）
D:\AgentProject\steamlike\bin\crew-platform.exe
# 最后一行应为 SELFTEST_OK
```

### 6. 与真实服务端联调（可选）

```powershell
# 另开终端：构建并启动 crewserver（server-dev；v2 默认端口 18080）
cd D:\AgentProject\steamlike
go build -o bin\crewserver.exe ./cmd/crewserver
$env:CREW_LISTEN='127.0.0.1:18081'; $env:CREW_IT_SERVER='http://127.0.0.1:18081'
$env:CREW_ADMIN_USER='admin'; $env:CREW_ADMIN_PASSWORD='IT-Admin-Pass-2026'
.\bin\crewserver.exe

# client/ 下：
$env:CREW_IT_SERVER='http://127.0.0.1:18081'; $env:CREW_IT_USER='admin'; $env:CREW_IT_PASSWORD='IT-Admin-Pass-2026'
npx vitest run src/lib/server.integration.test.ts
```

## 已验证结果（2027-01-01 03:11 本机实测，v3.1）

工具链：Node v24.19.0 / npm 11.17.0 / Rust 1.101.0 / MSVC Build Tools / WebView2 Runtime 159；依赖：`tauri 2.13.1`、`ed25519-dalek 2.2.0`、`sha2 0.10.9`、`x25519-dalek 2.0.1`、`rfd 0.15`、`react 18.3`、`vite 5.4.21`、`vitest 2.1.9`、`typescript 5.6`（v3/v3.1 未新增任何 Cargo/npm 依赖）。

| 项目 | 命令 | 结果 |
| --- | --- | --- |
| 类型检查 | `npm run typecheck` | **通过** |
| 前端构建 | `npm run build` | **通过**（`dist/index.html` 0.45 kB、CSS 37.40 kB、JS 230.31 kB / gzip 74.46 kB，约 0.8 s） |
| 单元测试 | `npm test` | **通过**：12 个文件 **128 个测试**（api 20、vpnSession 18、chat 16、vpnFlow 12、publish 11、bridge 11、chatSocket 9、keyLogin 8、format 6、infotip 6、storage 6、runtime 5）；联调文件默认 skip。v3 新增：`vpnSession.test.ts`（18：已连接不重连/未连接自动连→启动/连接失败→vpn_failed 不启动/仍然启动/自动连后退出自动断/手动连退出不断/手动断后再启动重连/game_launch 失败回滚断开/status 失败按未连接/退出结算各分支）、`vpnFlow.test.ts`（12：findConnectedPeer、ensureVpnConnected 复用与新建 peer、VPN 禁用、错误传播、friendlyVpnError 含 v3.1 的 `vpn_manager_install_failed:` / `vpn_manager_missing:` 前缀） |
| 真实服务端联调 | `CREW_IT_SERVER=http://127.0.0.1:18081 npx vitest run src/lib/server.integration.test.ts`（自建 `crewserver.exe`，独立 DB；v3/v3.1 未改 API，沿用 v2 结果） | **6/6 通过**：登录/me(含 publicKey)/meta/channels/消息分页+校验+401/404；错误密码；WS hello/广播/错误帧/历史；VPN peer 注册幂等/配置文本/坏公钥/未知 peer/撤销；catalog+admin 读取+登出失效；v2：PATCH /me 改显示名（/me 与聊天 senderName 同步变化并恢复）、创建临时成员并 PUT /me/public-key、WebCrypto Ed25519 签名完成 challenge→key/login、challenge 一次性、错误签名/未知用户 401 invalid_key_credentials、坏公钥 400 invalid_public_key、admin users 返回 publicKey/hasPublicKey、upsertCatalog POST 创建 + 第二次 409 回退 PUT 更新 + 清理 |
| `cargo check` | `CARGO_TARGET_DIR=client\src-tauri\target\dev cargo check` | **通过**（0 warning） |
| `cargo test` | 同上 | **通过**：6 个单测（ps_quote 转义；`/installmanagerservice` 参数/服务名常量；`Start-Process` 提权脚本的文件与参数引号/空白包裹/非法字符拒绝；管理器+隧道脚本的步骤顺序、`AddSeconds(30)`、路径含空格/单引号的转义） |
| `cargo build` | `cargo build --features custom-protocol` | **通过**（debug exe 14,906,368 字节；已复制到 `bin\crew-platform.exe`） |
| Rust 端到端自测 | `CREW_CLIENT_SELFTEST=1`，用最终 `bin\crew-platform.exe` 运行 | **SELFTEST_OK**（见下；不安装/启动系统服务） |
| 真实 Tauri 窗口 | 独立 exe + 真实 `crewserver.exe`（18081）+ 真实 `bin/` CLI + 真实 GBE 载荷（`bin/gbe/2026_09_27`）+ 内置组件 `bin/wireguard`（junction） | 见「真实窗口验证」（为 v3.0 时结果；v3.1 未重跑窗口） |

> 真实服务端联调为 v2 阶段结果；v3/v3.1 只改了客户端，未重跑联调（`crewserver` 仍兼容）。v3.1 只改了 Rust `vpn_connect/disconnect/status` 与前端错误前缀展示，前端自动化测试与自测均重跑通过；窗口路径未重跑（见下）。

`CREW_CLIENT_SELFTEST=1` 实际覆盖并通过的检查（全部 `[ok]`，摘要）：

- 便携路径：`install_dir()` = `CREW_INSTALL_DIR`（自测）/ exe 目录；`Games`、`data`（portable）、`settings.json`、`auth-key.json`、`vpn`、`dist` 路径均符合布局。
- 设置：默认 `{language: schinese, overlay: true}`；保存/读取往返；旧 v1 settings.json（含 `serverUrl` 等多余字段）可正常加载；空白语言归一为 schinese。
- 运行时配置：`CREW_SERVER_URL` 未设置 → null；`127.0.0.1:18080//` → `http://127.0.0.1:18080`；多余空白/尾部斜杠被规范化。
- 登录密钥（ed25519）：初始无密钥；无密钥签名报 `key_missing`；生成 44 字符公钥；状态一致；不带 force 重复生成报 `key_exists`；`auth-key.json` 写在 `<installDir>/data`；签名 88 字符（64 字节）；`crew-key-login-v1\n<username>\n<challengeId>\n<nonce>` 原文精确匹配；验签通过且换 challenge 失败；导入固定私钥派生新公钥并验签；非法私钥被拒；`generate(force)` 替换密钥。
- VPN 密钥/配置：x25519 密钥对（44 字符）；按公钥查回私钥；空公钥 → None；配置写 `<installDir>/vpn/<peerId>.conf`、占位符被替换、缺服务端公钥告警、导出到 `Documents/CrewPlatform/vpn`、缺客户端占位符告警、非法私钥/peerId 被拒；`vpn_remove_conf` 删除并二次返回 false；`vpn_read_conf` 读回渲染后配置；旧 `<library>/vpn/keys.json` 兼容读取。
- **内置 WireGuard（v3 / v3.1）**：把真实 `bin/wireguard/wireguard.exe` 复制到 `<installDir>/wireguard/wireguard.exe` 后 `wireguard_status(None)` 返回 `installed=true, source="bundled", exePath=<installDir>/wireguard/wireguard.exe`，状态文案不含「请先安装」；对无隧道 peer 返回 installed 且未连接（**不创建真实隧道/不安装管理器/UAC——自测不调用 `/installtunnelservice` 与 `/installmanagerservice`，不改任何系统服务**）；打印 `managerActive` 观测值；无隧道时 `disconnect` 为安全 no-op（不碰管理器）；管理器未运行且无隧道时状态文案说明「首次连接会自动安装 WireGuard 管理器服务…」；临时移走内置组件（且本机无系统 WireGuard）→ `wireguard_status` 报「内置 WireGuard 组件缺失（客户端包不完整）」且 `source=null`，`connect`/`disconnect` 返回含该字样的中文错误；恢复组件后再次为 bundled。
- 源目录扫描：`scan_source_dir` 推断出 `DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe`、`title/gameId = sample-game`，候选里不包含 `steamclient_loader*`；不存在的目录报错。（自测把夹具复制到 `<root>/source/sample-game`，并用 `client/src-tauri/testdata/sleepy-game.exe`（真实小 exe，驻留约 2.5–3 秒）替换假游戏 exe。）
- 源目录导入（成员）：构建临时 zip → 导入 → **自动准备 GBE（overlay=true / steamclient）** → `state=installed, mode=steamclient, launchVia=loader`；`configs.user.ini` 中 `account_name=Selftest User`；verify 通过；launch-info loader（`steamclient_loader_x64.exe`, `[]`）。
- **loader 模式运行/退出检测（v3）**：`game_launch` 返回 `launchVia=loader`、`gameExe=DemoGame-Win64-Shipping.exe`、`monitor="process"`；真实 `steamclient_loader_x64.exe` 启动 sleepy 游戏 exe 后 loader 先退出，`game_running` 仍报告运行中且 `gamePid` 被观测到（`monitor=process`）；游戏进程结束（实测 4.13 秒，多次运行 3.5–4.1 秒）后运行状态被清除、`is_running` 为 false（`LaunchResult`/`RunningGame` 新字段 `gameExe/gamePid/loaderPid/monitor` 均验证）。若换成原始假 exe（loader 无法启动游戏进程）则走 20 秒回退分支。
- **显示名同步**：`sync_gbe_account_name("Selftest Renamed")` 更新 `selftest-game`，`configs.user.ini` 账号名改写且 verify 仍通过；空白账号名被拒。
- 卸载 → `not_installed`；显式 `overlay=false` 安装 → `regular/direct`，launch-info 返回 manifest 的 exe 与 `["-selftest"]`；重复导入拒绝；`library_list` 可见。
- 管理员添加 + 分发包 + 重发：`admin_add_game` 生成 `<installDir>/dist/admin-game-1.0.0.crewpack.zip`（+ `.sha256`，`archiveSha256` 与边车一致）、导入到库、自动 GBE（steamclient）、`manifestJson` 为 source 模式 crewpack.json、`game.distZipPath` 指向该 zip；`admin_publish_info(rebuild=false)` 复用现有 zip 且 SHA 一致；`admin_publish_info(rebuild=true)` 重新生成 zip，`crewpack inspect` 确认**只包含 manifest files 列表的 5 个原始文件、无 `.crewcompat`/`steam_settings`/`steamclient_loader`/`ColdClientLoader`**；不存在的游戏报错。
- zip 导入：篡改 `.sha256` 边车被拒（提示包含 SHA-256 不一致）；已存在 gameId 拒绝；不存在路径报错；`CREW_SELFTEST_ZIP` 可选。
- 拖放路径解析：目录 → dir；zip 优先 → zip；非 zip 文件 → other；无法解析 → None；`open_install_subdir` 拒绝未知名称。
- 清理：删除不存在的游戏报错；删除 admin-game；删除 selftest-game；库清空。

### 真实窗口验证（独立 exe，`bin\crew-platform.exe` 的副本放到隔离安装目录）

环境：exe 复制到 `client/.selftest-gui/CrewPlatform/`（其 `gbe` 目录用 junction 指向仓库 `bin/gbe`），CLI 通过上级 `bin/` 自动定位；隔离 `APPDATA/LOCALAPPDATA/USERPROFILE`；自建 v2 `crewserver.exe` 跑在 `127.0.0.1:18081`（`CREW_SERVER_URL` 覆盖）；Win32 鼠标/键盘自动化 + 截屏（脚本未入库）。截图在 [docs/screenshots/](docs/screenshots/)：

1. [login.png](docs/screenshots/login.png)：登录页（品牌 + ⓘ、密码登录 | 密钥登录 标签、用户名/密码），无服务器地址、无脚注、无注册入口。
2. [login-key.png](docs/screenshots/login-key.png)：切到「密钥登录」→ 点「生成登录密钥」→ 真实 IPC `auth_key_generate`（`<安装目录>/data/auth-key.json` 落盘）→ 显示公钥指纹 `yUY2H5SE…bVLj8=`、复制公钥/刷新、提示「已生成登录密钥，请绑定到账号后再登录」、启用「使用本机密钥登录」。
3. 用 REST 把该公钥 `PUT /api/v1/me/public-key` 绑定到 admin 后，在窗口输入用户名并点「使用本机密钥登录」→ **挑战→Rust Ed25519 签名→key/login 成功**，进入聊天页 [chat.png](docs/screenshots/chat.png)（toast「登录成功，欢迎 管理员」、`#general`、实时连接正常、在线成员、侧栏 聊天/游戏库/VPN/设置、无顶栏/无模式徽标）。
4. [library-empty.png](docs/screenshots/library-empty.png)：游戏库空态（标题行右侧 平台清单图标 + 「+」）。
5. 点「+」→ [add-game.png](docs/screenshots/add-game.png)：管理员默认「源游戏目录」标签（CrewPack 分发包 | 源游戏目录 + ⓘ）；填入源目录后点「重新扫描」→ 自动填出 标题 `sample-game`、gameId `sample-game`、版本 `1.0.0`、AppId `480`、启动 exe `DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe`；「更多选项」可折叠（工作目录/备注/启动参数）。
6. 点「添加并发布」→ [add-publish.png](docs/screenshots/add-publish.png)：约 16 秒后结果面板显示「已上传游戏信息到平台」（绿色）、分发包路径 `<安装目录>/dist/sample-game-1.0.0.crewpack.zip`、导入到 `Games/sample-game`、`已自动准备 GBE：GBE 安装完成（2026_09_27）`、`GBE 校验通过，可以直接启动`、复制路径/打开所在文件夹；同时在服务器 `GET /api/v1/catalog` 实测到 1 条记录（`slug=sample-game`、`latestVersion=1.0.0`、`packageSha256=7431ac3a…`、`distributionNote=把分发包拖入 Crew Platform 客户端即可导入并开始游戏`）。
7. [library-card.png](docs/screenshots/library-card.png)：关闭弹窗后的卡片：标题/v1.0.0、徽标 `source`/`GBE 已安装`/`平台 v1.0.0`、`sample-game AppID 480`、状态「GBE 已安装（2026_09_27 · steamclient 模式，经 loader 启动）」、分发包路径 + 复制/打开文件夹图标、主按钮「启动」+ 7 个图标按钮（校验/修复/卸载/打开目录/删除/重新上传/重新生成分发包）。
8. [vpn.png](docs/screenshots/vpn.png)：进入 VPN 页后自动流程运行（注册 peer、`GET config`、`vpn_write_config` 写入 `<安装目录>/vpn/<peerId>.conf` 与 `keys.json`）；本机未装 WireGuard → 大状态卡「未安装 WireGuard」+ 服务器地址/本机地址/隧道/本机公钥指纹 + 「连接」主按钮 + 复制/导出/撤销重置图标；无端点/服务器可编辑项。
9. [settings.png](docs/screenshots/settings.png)：设置页仅四块：显示名（保存）、语言 + Steam 覆盖层（`steamclient` 徽标）、登录密钥（本机公钥全文、复制公钥、账号已绑定公钥徽标、状态、重新生成密钥/刷新/导入私钥…/清除账号绑定的公钥）；无服务器/库目录/二进制路径/导出目录/端口/WireGuard 路径等配置。
10. 会话持久化：正常关闭窗口（CloseMainWindow）后重启 exe → 自动恢复登录（`/me` 校验通过，WS 实时连接正常）。**注意**：用 `Stop-Process -Force`/任务管理器强行结束进程时，若 WebView2 尚未把 localStorage 落盘，重启后需重新登录（实测遇到一次）；正常退出不受影响。

#### v3 真实窗口验证（2026-12-31 03:00 左右；截图未入库，临时目录已清理）

环境：独立 exe 复制到隔离安装目录（`gbe`、`wireguard` 用 junction 指向仓库 `bin/gbe`、`bin/wireguard`）+ 新自建 `crewserver.exe`（18081，**未配置 `CREW_VPN_SERVER_PUBLIC_KEY`/VPN 环境变量**）+ 以 `sleepy-game.exe` 替换游戏 exe 的 `sample-game` 源目录（短路径 `D:\ct\sample-game`，否则自动化键入长路径会被 WebView2 截断——非应用缺陷）；当前 Windows 会话**非管理员**。Win32 鼠标/键盘自动化 + 截屏。

1. 密码登录（admin）→ 聊天页；游戏库 → 「+」→ 源目录扫描 → **添加并发布**：分发包生成、导入、`GBE 自动安装`、`已上传游戏信息到平台`（与 v2 相同，结果面板正常）。
2. 点卡片「启动」：前端按 §8.6 执行「查 VPN 状态（无活跃 peer 隧道）→ 自动准备（生成密钥、`POST /vpn/peers`、取配置、`vpn_write_config` 写入 `<安装目录>/vpn/<peerId>.conf`；因服务端未配公钥出现「VPN 配置提示：配置中仍包含 REPLACE_WITH_SERVER_PUBLIC_KEY…」toast）→ `vpn_connect`」。
3. 非管理员下 `vpn_connect` 先直连（内置 `wireguard.exe` 3 秒内未起来即被结束）再走 `powershell Start-Process -Verb RunAs -Wait` → **系统 UAC 弹窗**（无法被自动化点击；本次通过结束该 PowerShell 子进程模拟用户取消/失败）→ 客户端收到失败 → 弹出确认框：**标题「VPN 连接失败」，正文「VPN 连接失败（管理员授权执行 WireGuard 失败（退出码 -1）：无输出）。仍然启动游戏？」，按钮「取消 / 仍然启动」**（截图核对）。
4. 点「仍然启动」→ 无 VPN 启动：toast「已启动「sample-game」（PID 51432，未使用 VPN）」（`game_launch` PID 为 loader 进程）；真实 `steamclient_loader_x64.exe` 随即拉起 sleepy 游戏进程（`tasklist` 实测到 `DemoGame-Win64-Shipping.exe`，窗口短暂出现终端窗口约 2.5 秒后退出；真实游戏不会弹控制台）；约 3 秒后 App 级 2 秒轮询/库内 2.5 秒轮询看到游戏退出，卡片恢复「启动」可用（`autoStarted=false`，未调用 `vpn_disconnect`，无「VPN 已断开」toast，符合手动/未连语义）。
5. 本次未能验证（受非管理员 + UAC 无法自动化限制）：自动连接**成功**路径（UAC 点「是」后隧道建立 → 启动游戏 → 退出后自动断开 + toast「游戏已退出，VPN 已断开」）、手动连接后启动不断开、真实 WireGuard 隧道建立/撤销重置/导出/复制点击。这些逻辑由 `vpnSession.test.ts` / `vpnFlow.test.ts` 的状态机单测与 Rust 自测的组件查找/缺失/状态分支覆盖；真实隧道与 UAC 成功路径留待 lead 在管理员会话验收。

> **v3.1 备注（管理器服务）**：上述窗口验证发生在 v3.0——当时 `vpn_connect` 在 UAC 之后直接调用 `/installtunnelservice`，在未安装过 WireGuard 的干净机器上会因缺少 `WireGuardManager` 服务而失败（lead 真机部署发现）。v3.1 已改为在 `/installtunnelservice` 前自动确保 `WireGuardManager` 存在且 Running（非管理员时把「`/installmanagerservice` → 等管理器 Running → 清理旧隧道 → `/installtunnelservice`」合并到**同一次** UAC 提权脚本里；脚本构造有 `cargo test` 单测，自测不触达系统服务）。**v3.1 的窗口/真机隧道成功路径未重跑**（仍受非管理员 + UAC 无法自动化限制）；请在干净机器 / 管理员会话验收首次连接。
## 功能说明

### 登录页（LoginView）
- 顶部/中央 `密码登录 | 密钥登录` 切换；无服务器地址/测试连接/脚注/注册入口；品牌旁 ⓘ（3 s）：私有平台、账号由管理员创建。
- 密码登录：用户名 + 密码 + 显示/隐藏 + 回车提交；错误/限流用 Notice 展示（`invalid_credentials`→「用户名或密码错误」等）。
- 密钥登录（仅桌面）：`auth_key_status` → 未生成时「生成登录密钥」；已生成显示短公钥指纹（前 8 + … + 后 6）与「复制公钥」「刷新」；ⓘ（3 s）说明绑定方式（登录后在设置绑定，或请管理员在 Web 后台绑定）。流程：`POST /auth/key/challenge` → `auth_key_sign_challenge` → `POST /auth/key/login`；服务端回 `challenge_invalid` 时自动重取 challenge 重试**一次**（`keyLoginWithRetry`，单测覆盖）。纯 Web 预览显示「密钥登录仅桌面客户端可用」并禁用。

### 聊天（ChatView）
- 与 v1 相同的 WS 协议（hello/presence/message/pong/error、心跳、退避 1→30 s 重连、立即重连）、频道/历史分页/未读/在线成员/发送（WS 优先，断开回退 HTTP）。
- 文案精简：无频道说明副标题、无页脚提示；占位符「输入消息…」；空态仅「还没有消息」；历史起点仅分隔线；状态徽标与「实时通道未连接，发送时将改用 HTTP 提交」保留。

### 游戏库（LibraryView）
- **卡片网格**（`repeat(auto-fill, minmax(330px, 1fr))`，2–4 列）。卡片：标题、版本、徽标（`source`/`prepared`、GBE 状态「已安装/可修复/未安装/未找到 CLI」、运行中+时长、平台登记版本「平台 vX」（与本地不一致时告警色，3 s 提示差异）、「发布失败」）；`gameId AppID`；状态说明（含安装模式/启动方式/运行中 PID 等）；校验结果行；管理员可见分发包路径 + 复制/打开文件夹；底部主按钮「启动」+ 图标按钮：**校验 GBE**、**修复 GBE**（已安装）/ **安装 GBE**（未安装或可修复时带 force）、**卸载 GBE**（已安装）、**打开游戏目录**、**删除**、管理员可见 **重新上传游戏信息**（用现有 dist zip）与 **重新生成分发包并发布**（只打包 manifest 原始文件）/ 无分发包时显示 **生成分发包并发布**。所有图标按钮 `aria-label` + 3 s 提示。
- 启动前检查：`compat_status` 非 installed → 弹窗「安装/修复 GBE」「仍然启动」「取消」；启动成功 toast 显示 PID 与是否经 loader；每 2.5 s 轮询 `game_running` 显示运行中并禁用启动/删除。
- **启动游戏自动 VPN（v3，`lib/vpnSession.ts` + `lib/vpnFlow.ts`；App 级 2 秒轮询）**：
  - 点击「启动」（或 GBE 弹窗里的「仍然启动」）→ 先查当前 VPN：`findConnectedPeer`（`GET /vpn/info` 的启用且未撤销 peer 逐个 `vpn_wireguard_status(peerId)`）。**已连接**（通常是用户在 VPN 页手动连的）→ 直接 `game_launch`，`autoStarted=false`，不动隧道。
  - **未连接** → `ensureVpnConnected`：复用「启用且未撤销、本机有私钥（`vpn_get_private_key`）」的 peer，否则 `vpn_generate_keypair` + `POST /vpn/peers {publicKey, label: "Crew Platform (<显示名>)"}`；`GET /vpn/config?peerId=` → `vpn_write_config` 写 `<安装目录>/vpn/<peerId>.conf`（配置警告以 toast 提示）；`vpn_connect(peerId)`。成功 → `game_launch`，`autoStarted=true`，toast「已自动连接 VPN 并启动「X」（PID n）」。
  - **VPN 连接失败**（如取消 UAC、组件缺失、服务端未启用）→ **不启动游戏**，弹简洁确认框「VPN 连接失败（<原因>）。仍然启动游戏？」按钮「取消 / 仍然启动」；点「仍然启动」→ `startGameIgnoringVpn` 直接 `game_launch`（`autoStarted=false`，toast 带「未使用 VPN」）；点「取消」什么都不做。不自动循环重试；可到 VPN 页手动重试。错误文案经 `friendlyVpnError` 去掉 `vpn_elevation_cancelled:` 等机器前缀（保留中文解释）。
  - **启动失败且 VPN 是本次自动连的** → 自动 `vpn_disconnect(peerId)` 回滚并 toast「启动失败：…」（回滚自身失败不掩盖启动错误）；手动/已连接的隧道不动。
  - **游戏退出**：App 级每 2 秒 `game_running`（无论当前在哪个页面）；某会话的游戏不在运行列表时：`autoStarted=true` → 先 `vpn_wireguard_status(peerId)` 看隧道是否还在（用户手动断开过则跳过），再 `vpn_disconnect(peerId)` + toast「游戏已退出，VPN 已断开」；断开失败 toast「游戏已退出，但 VPN 断开失败：…」（不无限重试）；`autoStarted=false`（手动连接或「仍然启动」）→ 保持连接不动。**手动断开 VPN 后下次启动会再次自动连接**（状态机每次都先查状态）。
  - 手动控制全部保留：VPN 页 连接/断开/复制配置/导出配置/撤销重置；游戏卡片「启动」主按钮不变。退出登录时清空跟踪列表（不主动断 VPN）。
  - 该逻辑为纯函数 + 注入依赖（`startGameWithVpn` / `startGameIgnoringVpn` / `settleExitedGames` / `runningGameIds`），单测见 `vpnSession.test.ts`。
- **右上角 +**：添加游戏模态，两种来源标签：
  - **CrewPack 分发包**：输入或「选择 zip…」→「导入」（自动校验/解压/准备 GBE）；ⓘ 提示可直接把 zip 拖进窗口。
  - **源游戏目录**：选择目录或输入 + 「重新扫描」→ `scan_source_dir` 自动推断标题/gameId/启动 exe（`datalist` 候选，可手改）；最少字段 标题、gameId、版本（1.0.0）、AppId（默认 480）、启动 exe；「更多选项」折叠 工作目录（默认 `.`）/ 备注 / 启动参数（每行一个）。
  - 管理员在该模态提交走 `admin_add_game`（生成分发包 → 导入 → 自动 GBE → verify）后自动发布到平台；结果面板显示步骤消息、分发包路径/复制/打开文件夹、上传成功或失败；上传失败时保留 **「发布到服务器」** 重试按钮（POST 409/`slug_taken` 自动回退 PUT，由 `CrewApi.upsertCatalog` 处理）。普通成员只做本地导入（不上传）。
- **拖放直玩**（`App` 级监听 `subscribeDragDrop`，基于 Tauri `webview.getCurrentWebview().onDragDropEvent`）：拖入文件时显示全屏遮罩「松手导入」；松开后 `resolve_drop_paths`：`.zip` → 切到游戏库并走自动导入（verify → 解压 → 自动 `crew-compat install --overlay=true --mode steamclient --account-name <当前显示名>`（若包内已有 `.crewcompat`/`steam_settings` 自动 `--force`）→ verify → 刷新）；目录 → 切到游戏库并打开添加游戏模态预填源目录（自动扫描）；其他文件 → toast 提示只接受 zip/目录；未登录 → toast「请先登录后再导入游戏」且不显示遮罩。失败（如缺 GBE 载荷）保留已导入游戏并 toast 警告，卡片显示未安装/可修复，可点「修复/安装」重试。
- **平台清单**：标题行清单图标 → 弹层显示 `GET /api/v1/catalog` 条目（标题、版本、slug、描述、分发说明、整包 SHA-256 + 复制、更新时间）；加载失败可重试；空态「平台清单为空」。每次进入/发布后刷新；卡片按 `slug === gameId` 显示「平台 vX」。

### 管理员添加并发布（Rust `admin_add_game` + 前端上传）
1. `crewpack build --game-dir <源目录> --id … --title … --version … --mode source --installed=false --gbe-release 2026_09_27 --appid … --exe … --workdir … [--arg…] [--notes…] --out <安装目录>/dist/<gameId>-<version>.crewpack.zip`（crewpack 自带 `.sha256` 边车；`gameId` 必须是平台 slug 合法值 `[a-z0-9][a-z0-9-]{1,47}`，Rust 与前端均校验/规范化）。
2. 导入本地库 `<安装目录>/Games/<gameId>`（校验 + 解压 + 回读 manifest）。
3. 自动 GBE：`--overlay=true --mode steamclient --account-name <当前显示名>`（包内已有 GBE 文件时 `--force`）→ verify。
4. 返回 `{gameId, zipPath, archiveSha256, manifestJson, title, version, game, messages, warning}`；前端随即 `POST /api/v1/admin/catalog`，409/`slug_taken`/`already_exists` 回退 `PUT /api/v1/admin/catalog/{slug}`；body = `{slug: gameId, title, description: "", latestVersion: version, packageSha256: archiveSha256, manifestJson, distributionNote: "把分发包拖入 Crew Platform 客户端即可导入并开始游戏"}`（`lib/publish.ts` `buildCatalogPayload`，单测断言字段精确匹配）。
5. 失败处理：`admin_add_game` 失败 → toast + 表单错误（不留下半成品：build 到 dist 的 zip 可保留复用）；上传失败 → 结果面板/卡片显示「发布失败」，可用重试按钮（用现有 zip 重新上传）或卡片「重新生成分发包并发布」。
6. 重新生成（`admin_publish_info(gameId, rebuild=true)`）：按 `crewpack.json` 的 `files` 清单从库内逐文件复制到临时目录并校验每个文件的 SHA-256 与 manifest 一致（**不拷贝 GBE 注入的 `.crewcompat`/`steam_settings`/`steamclient_loader` 等**）→ 重建 zip 到 dist → 返回新 SHA/manifestJson 给前端 PUT。若库内文件与 manifest 哈希不一致（例如以 `regular` 模式安装过导致 `steam_api64.dll` 被替换），会报错并提示先卸载 GBE 再重发。

### VPN 页（VpnView，v3：内置 WireGuard 语义）
- 无任何端点/服务器/密钥可编辑项；服务器信息来自 `GET /api/v1/vpn/info`。**用户无需安装 WireGuard**（组件随客户端内置在 `<安装目录>/wireguard/`）。
- **进入页面自动流程（每次进入最多一次）**：`vpn/generate_keypair`（仅当没有可复用的活跃 peer+本地私钥：遍历 info.peers 找 enabled 且未撤销、且 `vpn_get_private_key(peer.publicKey)` 有值则复用）→ 否则生成新密钥对并 `POST /api/v1/vpn/peers {publicKey, label: "Crew Platform (<显示名>)"}` → `GET /api/v1/vpn/config?peerId=` → `vpn_write_config` 写 `<安装目录>/vpn/<peerId>.conf`（自动替换占位私钥）→ `vpn_wireguard_status(peerId)`；若组件可用且隧道未运行 → 自动 `vpn_connect(peerId)` 一次（失败仅显示在卡片内，不阻塞；**首次连接在非管理员会话下只弹一次 UAC：合并安装 `WireGuardManager` 服务并创建隧道**）。组件彻底缺失 → 标题「内置 WireGuard 组件缺失」，仅当内置组件与系统 WireGuard 都不存在时才出现该状态，不再出现「请先安装 WireGuard」类文案。
- 大状态卡：状态点 + 标题（内置 WireGuard 组件缺失 / 已连接 / 未连接）+ 简短状态；事实：服务器 endpoint、本机地址、隧道 peerId、本机公钥指纹（3 s 提示完整公钥）、**WireGuard 来源**（内置组件 / 系统安装 / PATH / 缺失；3 s 提示实际 `exePath`）；主按钮 连接/断开（失败时错误经 `friendlyVpnError` 去掉 `vpn_elevation_cancelled:` / `vpn_manager_install_failed:` / `vpn_manager_missing:` 等前缀）；图标：复制配置（读回 `<vpnDir>/<peerId>.conf` 含私钥文本，3 s 提示「请勿分享」）、导出配置（写 `文档/CrewPlatform/vpn/<peerId>.conf`）、撤销重置（确认弹窗：断开隧道 → DELETE peer → 删除本地 conf → 重新走自动准备注册新 peer）；标题行右侧刷新 WireGuard 状态图标。错误/警告用卡片内 Notice 展示，不显示长表格。
- 与自动启动的关系：进入 VPN 页会自动连接一次（手动语义）；游戏退出时只断开 `autoStarted=true` 的隧道，手动连接的保持不动；手动断开后下次点「启动」会再次自动连接。

### 设置页（SettingsView）
- **显示名**：输入 + 保存（未变化/为空禁用）→ `PATCH /api/v1/me {displayName}` → 更新 `crew.session` 与 App 状态 → 桌面端 `sync_gbe_account_name({name})` 遍历已安装 GBE 的游戏执行 `crew-compat set-account --game-dir … --account-name … --json`；toast/Notice 汇总已同步数量与失败游戏列表（含错误）。
- **语言 + Steam 覆盖层**：改完立即 `save_settings`（语言 schinese/tchinese/english；覆盖层开=steamclient，关=regular）；仅桌面可用。
- **登录密钥**：账号绑定状态徽标（已绑定/未绑定 + 指纹）、本机公钥全文（3 s 完整提示）、复制公钥、绑定到账号（`PUT /api/v1/me/public-key`）、重新生成密钥（确认；若账号绑定的是本机旧公钥则自动绑定新公钥）、刷新、导入私钥…（`auth_key_import`）、清除账号绑定的公钥（PUT 空串）。状态/错误用 Notice。
- 退出登录在侧栏底部保留（图标 + 文字）。

### 3 秒提示（InfoTip）
`components/InfoTip.tsx` + `lib/infotip.ts`：`TipTimer` 在 `mouseenter`/`focus` 后计时 3000 ms 才显示气泡，`mouseleave`/`blur` 立即隐藏并取消计时，重复进入重新计时（单测用假时钟断言 2999/3000 ms 边界）。所有图标按钮（`IconButton`）以 `label` 同时作为 `aria-label` 与提示文本；徽标/ⓘ/字段说明用 `InfoTip` 包裹。**不使用 `title` 原生提示**（`styles.css` 中的 `data-tip` 仅作属性记录，提示由组件渲染）。

## 桥接层与命令表

`src/lib/bridge.ts`：`isDesktop()`（`window.__TAURI__` 存在）、`invokeDesktop<T>(cmd,args)`（`window.__TAURI__.core.invoke`，兼容旧 `window.__TAURI__.invoke`；缺失抛 `DesktopOnlyError`，消息「此功能仅桌面客户端可用：请在 Crew Platform 桌面客户端（Tauri）中运行。当前为浏览器预览模式，登录、聊天与清单查看仍可使用。」；Rust `Err(String)` 原样转为 `Error.message`）、`subscribeDragDrop(handlers)`（见上；非桌面返回 no-op）。JS 参数 camelCase → Rust snake_case。

| JS（`desktop.*`） | Tauri 命令 | 参数 | 返回 |
| --- | --- | --- | --- |
| `getSettings` / `saveSettings(s)` / `getRuntimeConfig` | `get_settings` / `save_settings` / `get_runtime_config` | — / `{settings}` / — | `Settings` / `Settings` / `{serverUrl: string\|null}` |
| `pickFile(title?, extensions?)` / `pickDirectory(title?)` | `dialog_pick_file` / `dialog_pick_directory` | 见左 | `string \| null` |
| `authKeyStatus` / `authKeyGenerate(force?)` / `authKeyImport(privateKey)` | `auth_key_status` / `auth_key_generate` / `auth_key_import` | — / `{force?}` / `{privateKey}` | `{hasKey, publicKey, algorithm}` / `{publicKey, algorithm}` / `{publicKey, algorithm}` |
| `authKeySignChallenge(username, challengeId, nonce)` | `auth_key_sign_challenge` | `{username, challengeId, nonce}` | `{signature}` |
| `libraryList` | `library_list` | — | `LibraryGame[]`（含 `distZipPath`） |
| `importCrewpack(zipPath, accountName?)` | `library_import_crewpack` | `{zipPath, accountName?}` | `ImportOutcome` |
| `importSource(request)` | `library_import_source` | `{request}` | `ImportOutcome` |
| `removeGame(gameId)` / `openGameDir(gameId, sub?)` / `openInstallSubdir(sub)` | `library_remove` / `library_open_dir` / `open_install_subdir` | `{gameId}` / `{gameId, sub?}` / `{sub}` | — |
| `scanSourceDir(dir)` / `resolveDropPaths(paths)` | `scan_source_dir` / `resolve_drop_paths` | `{dir}` / `{paths}` | `SourceScan` / `DropTarget\|null` |
| `adminAddGame(request)` / `adminPublishInfo(gameId, rebuild?)` | `admin_add_game` / `admin_publish_info` | `{request}` / `{gameId, rebuild?}` | `AdminAddGameResult` / `PublishInfo` |
| `syncGbeAccountName(name)` | `sync_gbe_account_name` | `{name}` | `{updated: string[], failed: {gameId, error}[]}` |
| `compatStatus(gameId)` / `compatInstall(gameId, options?)` / `compatRepair` / `compatVerify` / `compatUninstall` / `compatLaunchInfo` | `compat_status` / `compat_install` / `compat_repair` / `compat_verify` / `compat_uninstall` / `compat_launch_info` | `{gameId, options?}` 等 | `CompatStatus` / `CompatActionResult` / `VerifyResult` / `LaunchInfo` |
| `launchGame(gameId, force?)` / `runningGames` | `game_launch` / `game_running` | `{gameId, force?}` / — | `LaunchResult` / `RunningGame[]`（v3 新增 `gameExe/gamePid/loaderPid/monitor`，向后兼容） |
| `generateKeypair` / `getPrivateKey(publicKey)` | `vpn_generate_keypair` / `vpn_get_private_key` | — / `{publicKey}` | `KeyPair` / `string \| null` |
| `writeVpnConfig(peerId, privateKey, configText, exportToDocuments?)` / `vpnReadConf(peerId)` / `vpnRemoveConf(peerId)` | `vpn_write_config` / `vpn_read_conf` / `vpn_remove_conf` | 见左 | `WriteConfigResult` / `string\|null` / `bool` |
| `wireguardStatus(peerId?)` / `vpnConnect(peerId)` / `vpnDisconnect(peerId)` | `vpn_wireguard_status` / `vpn_connect` / `vpn_disconnect` | `{peerId?}` / `{peerId}` | `WireguardStatus`（v3 新增 `source: "bundled"\|"programfiles"\|"path"\|null`；v3.1 新增 `managerActive: boolean`）/ `WireguardActionResult` |

`vpn_read_conf`/`vpn_remove_conf`/`open_install_subdir`/`scan_source_dir`/`resolve_drop_paths`/`admin_*`/`auth_key_*`/`sync_gbe_account_name`/`get_runtime_config` 为 v2 新增；`get_default_paths`、`open_external_url` 已删除。v3 未新增 Tauri 命令（只扩展返回值字段与 Rust 内部行为：内置 WireGuard 查找、UAC 提权重试、loader 运行检测）。字段级签名与实现细节见 [src-tauri/README.md](src-tauri/README.md)。

## 本地存储与文件

| 位置 | 内容 |
| --- | --- |
| `localStorage["crew.session"]` | `{token, expiresAt, user:{id,username,displayName,role,publicKey}}`（v2 由 `/me` 更新 publicKey；不再有 `crew.server`） |
| `<exe目录>/data/settings.json` | `{language, overlay}`（回退 `%APPDATA%\CrewPlatform\client\settings.json`） |
| `<exe目录>/data/auth-key.json` | `{version:1, algorithm:"ed25519", privateKey, publicKey, createdAtMs}`（含私钥，仅本机；Unix 0600 尽力而为，Windows 无 ACL 限制） |
| `<exe目录>/Games/<gameId>/{crewpack.json,game/}` | 本地游戏 |
| `<exe目录>/dist/<gameId>-<version>.crewpack.zip(+.sha256)` | 管理员生成的分发包（可直接发给别人；对方拖入客户端） |
| `<exe目录>/vpn/{keys.json,<tunnelName>.conf}` | VPN 密钥与已写入私钥的配置（隧道名 = 文件名 stem = `WireGuardTunnel$<tunnelName>`；`tunnelName` 由 peerId 派生：已是合法隧道名时原样，否则去连字符/截断到 ≤32 字符，如 UUID `550e8400-…` → `550e8400e29b41d4a716446655440000`；v3.2 修复「Tunnel name is not valid」） |
| `<exe目录>/wireguard/wireguard.exe(+wintun.dll)` | 内置 WireGuard 组件（v3；优先级最高，其次 Program Files、PATH） |
| `文档/CrewPlatform/vpn/<peerId>.conf` | 「导出配置」副本 |
| `<gameDir>/.crewcompat/`、`<gameDir>/steam_settings/` | crew-compat 维护的 GBE 状态/备份/配置 |
| `%TEMP%/crew-client-selftest/` | 无窗口自测的隔离目录（可随时删除） |

安全提示：`auth-key.json` 与 `vpn/*.conf` 含本机私钥，请不要提交/分享；`crew.session` 按契约存 localStorage。仓库根 `.gitignore` 忽略了整个 `bin/`（所以 `bin\` 里的 exe/组件是本地构建/取用产物，由打包脚本复制到分发目录），本客户端运行在 `bin\` 旁时产生的 `data/`、`Games/`、`vpn/`、`dist/` 也在被忽略的 `bin/` 内；但请勿把含私钥的 `data/`、`vpn/` 随安装包发给别人（分发目录只应包含 exe、CLI、`gbe/`、`wireguard/`）。

## 未验证项 / 已知问题

1. **真实 WireGuard 隧道 / UAC 成功路径未验证（v3/v3.1 最大缺口）**：当前 Windows 会话非管理员，隧道创建需要 UAC，而 UAC 安全桌面无法被自动化点击。已验证的：内置组件查找顺序与 `source`、组件缺失分支文案、自动准备（密钥→peer→配置写入）、`vpn_connect` 失败后的「VPN 连接失败…仍然启动游戏？」确认框与「仍然启动」不连 VPN 启动、状态机单测覆盖的自动连/自动断开/回滚/手动保留各分支、**v3.1 提权脚本构造的纯函数单测（管理器+隧道脚本步骤顺序/引号/空白/非法字符）**。**v3.2（2027-01-01 17:00）新增真机证据与修复**：在开发机（干净无 WireGuard 的 Windows）上用 v3.1 客户端实测，客户端自动安装 `WireGuardManager` **真实成功**（服务指向 `<客户端目录>\wireguard\wireguard.exe /managerservice` 并 Running）→ 管理器自动安装路径得到真机验证；但随后 `wireguard.exe /installtunnelservice` 弹出 **"Tunnel name is not valid"**：客户端之前用 36 字符 UUID（peerId）作为配置文件名/隧道名，超过 wireguard-windows 的 32 字符上限（`^[a-zA-Z0-9_=+.-]{1,32}$` + 保留设备名限制）。v3.2 修复：`wg_tunnel_name(peer_id)`（合法短 id 原样；UUID 去连字符 → 32 位十六进制；超长截断；Windows 保留名加 `wg-` 前缀），配置文件、`/installtunnelservice` 路径、`/uninstalltunnelservice` 参数、`WireGuardTunnel$<name>` 服务名、`tunnelName` 状态字段全部改用 `tunnelName`；Rust 单测 8 个全过 + selftest SELFTEST_OK。**修复后的真实连接/UAC 成功路径（一次 UAC → 隧道 Running → 断开）尚待实测**。**未验证（v3.1/v3.2 其余）**：非管理员**一次 UAC 合并脚本**在 UAC 点「是」后的真实执行结果（脚本输出转义、`Start-Process -PassThru -Wait` 退出码回传、PowerShell 5.1 对 UTF-8 BOM 临时脚本的执行）、`vpn_manager_install_failed:` 在真实失败下的触发、管理器已运行后直连 `/installtunnelservice` 仍需 UAC 的路径、管理员会话下全直连无 UAC；`/uninstalltunnelservice` 真正删除服务、自动连接成功后启动游戏并在退出后真正自动断开 + toast「游戏已退出，VPN 已断开」、手动连接后启动不断开、VPN 页进入时自动连接成功、撤销重置/复制/导出按钮点击。请在**干净机器 + 管理员会话**里实际验收（建议验证一次自动流程与一次手动流程）。
2. **UAC 提权的实际行为**：v3.0 用单命令 `run_wireguard_elevated`；v3.1 新增 `run_script_elevated`（把提权脚本写入 UTF-8 BOM 临时 `.ps1`，外层 `Start-Process -FilePath powershell.exe -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-File','<tmp>' -Verb RunAs -PassThru -Wait; exit $p.ExitCode`）并复用了 `build_elevated_start_script` 的转义单测。窗口实测（v3.0）只触发到 UAC 弹窗层面（并通过结束 PowerShell 子进程模拟失败/取消，得到 `vpn_elevation_failed` / `vpn_elevation_cancelled` 类错误并显示确认框）。**未验证**：用户点「是」后的成功等待与退出码（含 `-PassThru -Wait` 的 `$p.ExitCode` 回传）、用户点「否」时 PowerShell 的本地化取消文案是否被 `canceled/cancelled/取消` 判定命中（若未命中会显示 `vpn_elevation_failed` 而非 `vpn_elevation_cancelled`，两者都走同一个失败确认框，仅文案差异）、`Start-Process` 参数带空格路径（`conf`/临时脚本路径含空格时已加引号，自测未实际走提权）、`Get-Service`/`$svc.Status -eq 'Running'` 在非中文/非英文系统语言下的行为（`Status` 是枚举，理论上与语言无关）。**已知体验**：非管理员时第一次直连可能短暂弹出 WireGuard 自身的权限错误框（3 秒内被结束）随后弹 UAC；v3.1 首次连接还会先直连 `/installmanagerservice`（非管理员同样会被结束）再弹 UAC；以管理员身份运行客户端可全程无 UAC、也无该闪框。
3. **`disconnect` 的自动路径需要 UAC（且依赖管理器服务）**：自动断开（游戏退出时）若客户端非管理员，同样会弹一次 UAC；用户取消 → toast「游戏已退出，但 VPN 断开失败：已取消管理员授权（UAC）…」，隧道保持。v3.1：若隧道服务存在但 `WireGuardManager` 未运行，`vpn_disconnect` 直接返回 `vpn_manager_missing: …` 可读错误（不安装管理器）；该分支未在真实机器上触发（本机无管理器也无隧道）。未在管理员会话验证成功路径。
4. **真实 OS 文件拖放未手工验证**：`subscribeDragDrop` 的 Tauri `onDragDropEvent` 接线通过单测（假 webview 派发 enter/drop/leave）与 `resolve_drop_paths` 自测覆盖，但「从资源管理器把 zip/目录拖进窗口」这一实际操作没有在窗口里做过；请在 UI 验收时实际拖一次 zip 与一次目录。
5. **真实游戏启动/loader 注入/覆盖层/联机**：v3 用 `client/src-tauri/testdata/sleepy-game.exe`（真实小 exe，驻留约 2.5–3 秒）验证了「真实 `steamclient_loader_x64.exe` 拉起游戏进程 → loader 先退出 → 状态仍运行 → 游戏进程结束 → 状态清除」，selftest 与窗口均看到 `DemoGame-Win64-Shipping.exe` 进程。**未验证**：真实商业游戏 exe、Shift+Tab 覆盖层、联机、游戏 exe 名与 manifest `launch.executable` 不一致的场景（此时会走 20 秒回退：loader 已退出且 20 秒内未见游戏进程 → 清除；若 loader 仍在 → 等 loader 退出才清除）、`game_running` 的 `tasklist` 解析在非中文/非英文系统语言下的表现（按 `"name","pid"` CSV 解析，理论上与语言无关；无匹配时 INFO 行已忽略）。
6. **20 秒回退分支**：原始 331 字节假 exe 无法被 loader 启动，会等待 20 秒后清除运行状态。`CREW_SELFTEST_SLEEPY` 缺失时 selftest 会走该分支（`[skip]` 提示并等待）；本次实测使用 sleepy 分支（约 3.5 秒清除），20 秒回退分支未在当前 selftest 输出中实际等待验证（逻辑由同一监视循环与 README 说明保证）。真实商业游戏均会被 loader 拉起，不会走该分支。
7. **真实游戏内容的添加并发布**：验证用 `testdata/crewpack/sample-game`（5 个文件）与真实 GBE 载荷；未用真实大体量游戏目录。`regular` 模式下「重新生成分发包」会因 `steam_api64.dll` 与 manifest 哈希不一致而拒绝（设计如此，提示先卸载 GBE）——该错误分支只由逻辑保证，未在窗口中实际触发。
8. **未在真实窗口逐项点击的 UI**：平台清单弹层、卡片上的 校验/修复/安装/卸载/打开目录/删除/重新上传/重新生成 图标按钮；登录密钥卡片的 重新生成/绑定/清除/导入 按钮（对应命令与 API 已测）；设置页保存显示名+GBE 同步的完整窗口流程；退出登录；VPN 页的 复制/导出/撤销重置/连接/断开 点击（本次未进 VPN 页；进入会自动弹 UAC）。组件级 DOM 测试（jsdom）未做——只做纯函数单测 + 类型检查 + 真实窗口关键路径。
9. **VPN 页进入自动连接**：v2 时本机未装 WireGuard 所以不触发；v3 有内置组件后，非管理员进入 VPN 页会自动弹 UAC（契约要求保留自动流程）。未在窗口里实际进入此页验证（避免 UAC 阻塞）；状态卡「内置组件」文案与 `source` 字段由类型/单测/自测覆盖。
10. **登录表单自动化观察**：用 SendKeys 向 WebView2 输入长路径时出现字符丢失（例如 50 字以后的字符/最后一个字符），改用短路径或粘贴即可；这是自动化键入速度与受控输入的交互，不是普通用户键入问题（手工/粘贴正常）。`vpn_elevation_cancelled` 的本地化取消文案判定见第 2 条。
11. **`challenge_invalid` 自动重试**：由 `keyLoginWithRetry` 单测覆盖（首次失败重取 challenge 再试一次、第二次失败抛出、其他错误不重试）；未在真实窗口中制造过期挑战。
12. **`tauri build` / NSIS / release 构建**：未运行。`npm run desktop:dev`（`tauri dev`）未实跑。
13. **`crew.session` 在强杀进程时可能未落盘**：实测一次 `Stop-Process -Force` 后重启需重新登录（WebView2 localStorage 未及时刷盘）；正常关闭窗口后会话正常恢复。
14. **v3 未重跑真实服务端联调**：`server.integration.test.ts` 的 6 个用例是 v2 阶段对真实 `crewserver` 的结果；本轮客户端未改 API 调用，未重跑（可随时按第 6 节命令重跑）。
15. **Linux/macOS**：代码含 `cfg` 分支（打开目录/默认 wireguard/wg 路径、`find_processes_by_name` 非 Windows 返回空 → loader 模式退化为 20 秒回退/loader 生命周期、UAC 提权非 Windows 返回错误），只在 Windows 构建/测试。
16. **`docs/screenshots/` 为 v2 截图**：v3 界面改动仅 VPN 页文案/字段与启动确认框（新增 1 个 VPN 失败确认框），本次 v3 窗口验证截图在临时目录（已清理）未入库；v2 截图仍基本代表登录/聊天/库/设置/添加发布界面，VPN 页的 v2 截图显示的是旧「未安装 WireGuard」状态（v3 应为「内置组件/已连接/未连接」）。
17. 管理只读页与 `open_external_url`、`get_default_paths` 已随 v2 简化移除；`CrewApi.adminUsers/adminChannels` 仍保留并有联调用例，但客户端 UI 不再调用。
18. **`crewpack` CLI 参数顺序**：Go `flag` 要求 flags 在位置参数前（`verify --json <zip>`、`inspect --json <zip>`、`extract --dest <dir> --json <zip>`、`build … --out`），客户端已如此调用；`docs/CONTRACT.md` §3.4 的 `inspect <zip> [--json]` 字面写法会报 usage（v1 已发现，v2/v3 未变）。
19. `CSP`：`connect-src 'self' ipc: http://ipc.localhost http://*:* https://*:* ws://*:* wss://*:*`（`http://*` 不匹配非默认端口，必须带 `:*`）。

## 排障

| 现象 | 处理 |
| --- | --- |
| 独立 exe 打开显示 `localhost 拒绝连接` | 用了不带 `custom-protocol` 的 `cargo build`（dev 模式）：重跑 `cargo build --features custom-protocol` 或先 `npm run dev`。 |
| 登录报「无法连接服务器」 | 检查网络/服务端是否启动（默认 `http://106.54.223.171:18080`）；本地联调设 `CREW_SERVER_URL=http://127.0.0.1:18081` 再启动客户端。 |
| 密钥登录报 `challenge_invalid` | 会自动重试一次；仍失败通常是时钟偏差或网络重试导致挑战过期（有效期 120 秒），再点一次即可。 |
| 密钥登录报「密钥登录失败：该账号未绑定当前公钥…」 | 在设置页点「绑定到账号」，或请管理员在 Web 后台给该用户设置公钥；确认登录用户名与该公钥绑定的是同一账号。 |
| 「找不到 crewpack.exe / crew-compat.exe」 | 把两个 exe 放到 `crew-platform.exe` 同目录，或在仓库根 `go build -o bin\crewpack.exe ./cmd/crewpack`、`go build -o bin\crew-compat.exe ./cmd/crew-compat`（开发布局自动命中上级 `bin/`）。错误信息会列出已尝试路径。 |
| 自动准备 GBE 失败 / 卡片显示「可修复/未安装」 | 检查 `<exe目录>/gbe/2026_09_27`（或 `bin/gbe/2026_09_27` 旁边、或 `%LOCALAPPDATA%\CrewPlatform\gbe\2026_09_27`）是否存在且为有效载荷；修正后点卡片上的「修复 GBE」或「安装 GBE」。 |
| 安装 GBE 报 `already_installed` | 用「修复 GBE」或先「卸载 GBE」。 |
| 添加并发布后提示「发布失败」 | 查看卡片/结果面板错误；确认账号为管理员、服务端 catalog 可用；修好后点卡片「重新上传游戏信息」或结果面板「发布到服务器」重试（分发包和本地游戏已在库中，无需重做）。 |
| 「重新生成分发包」报「库内文件已被 GBE 修改」 | 以 regular 模式安装过 GBE。先在卡片上「卸载 GBE」，再重新生成并发布，发布后再安装 GBE。 |
| 启动提示需要安装/修复 GBE | 按弹窗选择「安装 GBE / 修复 GBE」；游戏不需要 GBE 时可选「仍然启动」（仍会按需自动连接 VPN）。 |
| 启动游戏时弹「VPN 连接失败（…）。仍然启动游戏？」 | 原因在括号里：取消 UAC/超时 → 重新点「启动」并在系统提示时点「是」，或以管理员身份运行客户端（之后不再弹 UAC）；「服务器未启用 VPN」→ 管理员在服务端配置 WireGuard 公钥；「内置 WireGuard 组件缺失（客户端包不完整）」→ 重新解压完整客户端包（`<安装目录>\wireguard\wireguard.exe` + `wintun.dll`）；「未能启动 WireGuard 管理器服务（WireGuardManager）」→ 看提示里是否有 WireGuard 自己的错误框，关闭后以管理员身份重试（首次连接会自动安装管理器服务）。也可先点「仍然启动」直接玩。 |
| VPN 连接失败/提示权限 | 优先以管理员身份运行 `crew-platform.exe`（内置组件直连成功，无 UAC，首次连接也会直接安装管理器服务）；非管理员时**首次**连接系统会弹一次 UAC（合并安装管理器 + 建隧道），之后每次连接/断开仍各需一次 UAC。不需要另装 WireGuard 客户端，也不需要手动安装 WireGuard 管理器。 |
| 干净电脑首次连接报 “The specified service does not exist as an installed service.” | 旧版（v3.0）未先安装 `WireGuardManager`；v3.1 起 `vpn_connect` 会自动 `wireguard.exe /installmanagerservice`（非管理员经同一次 UAC）。看到该错误请更新客户端 exe；也可手动以管理员运行 `<安装目录>\wireguard\wireguard.exe /installmanagerservice` 后再点「连接」。 |
| 游戏退出后 VPN 没有自动断开 | 非管理员时自动断开同样需要一次 UAC；若取消了会 toast「游戏已退出，但 VPN 断开失败：…」，隧道保持，可在 VPN 页手动「断开」。`自动连接` 的隧道才会自动断；手动连接/「未使用 VPN」启动的不会被动断开。若提示「未找到正在运行的 WireGuard 管理器服务（WireGuardManager）」→ 以管理员身份运行客户端后重试，或重新点「连接」（会自动安装管理器）。 |
| 手动断开 VPN 后希望保持断开 | 下次点「启动」会再次自动连接（契约要求）；只想不连 VPN 启动时，在「VPN 连接失败」确认框里选「仍然启动」，或先在 VPN 页手动断开后不启动游戏。 |
| VPN 页显示「内置 WireGuard 组件缺失」 | 客户端包不完整：确认 `<安装目录>\wireguard\wireguard.exe`（以及 `wintun.dll`）存在；开发机用 `bin\wireguard\`（junction 或复制到安装目录）。 |
| 设置里改了显示名，游戏内 GBE 账号名没变 | 看设置页 Notice：失败的游戏会列出原因（典型：该游戏不存在/未安装 GBE/CLI 被占用）；也可在游戏卡片上点「修复 GBE」重试（会使用当前显示名）。 |

## 相关文档

- [docs/CONTRACT.md](../docs/CONTRACT.md)：总契约（§2 服务端 API、§4 crew-compat、§5 客户端、**§8 v2/v3 变更**：§8.3 界面/密钥/拖放/发布、§8.6 内置 VPN 与自动启停）
- [src-tauri/README.md](src-tauri/README.md)：Rust 命令签名、设置/密钥文件、便携路径、GBE 载荷解析、内置 WireGuard 查找与 UAC 提权、loader 运行检测、自测
- [docs/screenshots/](docs/screenshots/)：真实 Tauri 窗口验证截图（v2 阶段；v3 仅 VPN 文案/字段变化，见「未验证项」）
