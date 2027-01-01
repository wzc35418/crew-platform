# Crew Platform（自建 Steam-like 游戏平台）

自用、非商用的轻量游戏平台（公开快照，仅供学习交流）：**简易聊天 + 账号（仅管理员建号，支持密码与公私钥登录）+ 轻量游戏清单 + WireGuard VPN（自动连接）+ 本地 CrewPack 游戏包导入/拖入即玩 + gbe_fork（GBE）安装器 + Tauri 桌面客户端**。服务器不保存、不上传、不分发任何游戏文件。

> 公开说明（2027-01-01）：本仓库是作者个人项目的公开快照，仅供同学/朋友学习交流。`bin/`、`dist/` 等构建产物与内置第三方二进制（WireGuard for Windows、GBE）不在仓库中，需要按文档自行构建/获取；源码与文档里的默认服务器地址 `106.54.223.171` 是作者自用的私有服务器（客户端默认连接地址），请勿依赖或滥用。

> 状态（2026-12-31 03:00）：v2 客户端改版（极简界面 + 3 秒悬浮提示、密钥登录、便携目录、卡片游戏库、右上角加号、拖放即玩、管理员添加并发布、VPN 自动）、服务端公钥登录/显示名/默认端口 18080/WireGuard 自动同步、`crew-compat set-account` 已在本机自动化测试与真实 Tauri 窗口验证。**v3（2026-12-31）** 追加：Windows Server 一键服务端（`deploy/oneclick/install-server.ps1` + `scripts/package-server.ps1`）、客户端**内置 WireGuard**（免单独安装）、**点启动游戏自动连 VPN、退出自动断**（保留手动连接/断开）、`crewserver keygen` 与 WireGuard「service 模式」自动同步、loader 模式下真实游戏退出检测。**2027-01-01 真机验证**：Windows Server 一键安装 / WireGuard 管理器与隧道服务 / 计划任务 / 真实 peer 同步已通过；客户端首次连接自动安装管理器通过，v3.2 修复了隧道名（Tunnel name is not valid，UUID→≤32 字符）；客户端完整连接→联机→自动断开与真实游戏联机仍待验收——详见 [docs/VERIFICATION_CHECKLIST.md](docs/VERIFICATION_CHECKLIST.md) 与 [docs/PROGRESS_LOG.md](docs/PROGRESS_LOG.md)。

## 最终使用流程（v2）

1. **一键服务端（Windows Server）**：把 `dist\ServerOneclick.zip` 上传到 `106.54.223.171`，解压后管理员 PowerShell 执行 `install-server.ps1 -AdminPassword '强密码'`（见 [docs/ONE_CLICK_SERVER.md](docs/ONE_CLICK_SERVER.md)）：安装 crewserver 到 `C:\CrewPlatform\server`、注册开机计划任务、用**内置** wireguard.exe 装隧道服务（UDP 51820）、放行防火墙 TCP 18080/UDP 51820、开启 IP 转发，得到 `http://106.54.223.171:18080/` + WireGuard。客户端已**内置**该平台地址，界面上没有任何改服务器的地方。（Linux 备选脚本 `deploy/oneclick/install-server.sh` 仍在。）
2. **管理员在客户端添加游戏**：登录管理员账号 → 游戏库右上角「**+**」→ 选源游戏目录（填最少信息：标题/版本/AppID/启动 exe）→「**添加并发布**」。客户端自动完成：生成可玩的本地游戏（安装 GBE `steamclient` 模式）→ 生成**分发包** `<客户端目录>\dist\<gameId>-<version>.crewpack.zip` → 把游戏信息（manifest + 整包 SHA-256）**自动上传到服务器**。
3. **朋友拿到分发包**：把该 zip 发给朋友（微信/网盘/硬盘，随便什么渠道）。朋友启动客户端并登录 → **把 zip 拖进客户端窗口** → 自动校验、导入、安装 GBE（账号名用朋友自己的聊天显示名）→ 卡片显示可玩 → 点「启动」→ 客户端**自动连 VPN**（内置 WireGuard，无需安装 WireGuard；非管理员会弹一次 UAC 确认）→ 游戏启动；**游戏退出后自动断开 VPN**。**不需要改任何设置**。
4. **GBE 账号名**＝你的聊天显示名：在客户端「设置」里改显示名 → 自动同步服务器（聊天名字）并更新库里所有已安装游戏的 GBE 账号名，随时可改。
5. **VPN（内置 + 自动）**：客户端自带官方 WireGuard for Windows（`<客户端目录>\wireguard\`），朋友不需要安装任何 VPN 软件；客户端自动向服务器注册 peer、拉取配置、写入本地；点游戏「启动」时自动连接 `106.54.223.171:51820`、游戏退出自动断开；VPN 页仍保留手动连接/断开/复制/导出/撤销重置；服务端自动把 peer 同步进隧道（Windows 上重启 `WireGuardTunnel$wg0` 服务，Linux 上 `wg syncconf`）。
6. **登录**：密码登录，或「密钥登录」（客户端生成 Ed25519 登录密钥；用密码登录后在「设置」里绑定本机公钥，或请管理员在 Web 后台给账号设置公钥；之后即可用私钥登录）。

## 目录结构

```
cmd/crewserver/       Go 服务端入口（REST + WebSocket + 嵌入式 Web 聊天/管理页）
cmd/crew-compat/      crew-compat：GBE 安装/校验/修复/卸载/set-account/launch-info CLI
cmd/crewpack/         crewpack：CrewPack v1 Builder / 校验 / 安全解压 CLI
internal/server/      服务端（账号、聊天、清单、VPN、公钥登录、WG 自动同步）
internal/crewpack/    CrewPack 库
internal/compat/      crew-compat 库
server/web/           嵌入式 Web 页面（原生 JS/CSS，无构建步骤；3 秒悬浮提示）
client/               Tauri 2 + React + TypeScript 桌面客户端（见 client/README.md）
deploy/server/        Dockerfile / docker-compose.yml / Caddyfile.example / systemd / .env.example
deploy/oneclick/      install-server.ps1/uninstall-server.ps1：Windows Server 一键服务端（crewserver + 内置 WireGuard 隧道 + 计划任务 + 防火墙）；install-server.sh：Linux 备选
deploy/wireguard/     WireGuard 服务端示例与步骤
testdata/             合成测试夹具（假游戏目录、假 GBE 载荷；不是真实 GBE）
docs/                 契约、规范、决策备忘录、部署、验证清单、进度、QA、一键服务端说明
scripts/              env.ps1、fetch-gbe.ps1、fetch-wireguard.ps1、smoke.ps1、package-client.ps1、package-server.ps1
dist/                 （gitignore）package-client.ps1 组装的便携客户端 dist/CrewPlatform(.zip)
bin/                  （gitignore）构建产物：crewserver(.exe/-linux-amd64)、crewpack.exe、crew-compat.exe、crew-platform.exe、gbe/2026_09_27
.tools/               （gitignore）便携 Go 1.27.5 / Rust 1.101.0 与构建缓存
```

## 快速开始（本机开发）

```powershell
cd D:\AgentProject\steamlike
. .\scripts\env.ps1
```

### 测试与一键冒烟

```powershell
go build ./...; go vet ./...; go test ./... -count=1
pwsh -File scripts\smoke.ps1          # 构建 + Go 测试 + CLI 端到端 + 服务端 REST 冒烟（92 checks，临时目录不污染仓库）
cd client; npm test; npm run build    # 客户端：98 单测 + 构建
```

### 启动服务端（默认端口 18080，避开 8080）

```powershell
go build -o bin\crewserver.exe ./cmd\crewserver
$env:CREW_ADMIN_USER='admin'; $env:CREW_ADMIN_PASSWORD='Crew-Admin-2026'
.\bin\crewserver.exe
# 浏览器打开 http://127.0.0.1:18080/ ，用上面的管理员登录
```

- 不设置 `CREW_ADMIN_PASSWORD` 时首次启动会生成随机密码并只打印一次；无注册页/注册 API。
- 默认值：`CREW_LISTEN=127.0.0.1:18080`、`CREW_VPN_ENDPOINT=106.54.223.171:51820`；WireGuard 自动同步见 `CREW_WG_AUTO_SYNC=1`（`CREW_WG_INTERFACE=wg0`、`CREW_WG_CONFIG=/etc/wireguard/wg0.conf`）。完整环境变量见 [docs/CONTRACT.md](docs/CONTRACT.md) 第 2 节与第 8 节。

### 启动客户端（本地联调）

```powershell
# 客户端默认连接 http://106.54.223.171:18080；本地联调时用环境变量临时指向本机：
$env:CREW_SERVER_URL='http://127.0.0.1:18080'
.\bin\crew-platform.exe
```

- `bin\crew-platform.exe` 是最新构建（`cargo build --features custom-protocol`），同目录已有 `crewpack.exe`、`crew-compat.exe`、`gbe\2026_09_27\`，运行数据（`Games\`、`data\`、`vpn\`、`dist\`）都在同目录。
- 重新构建客户端：见 [client/README.md](client/README.md)（`npm run build` → `cd src-tauri` → `cargo build --features custom-protocol`）；构建后复制到 `bin\crew-platform.exe`。

### GBE 载荷 / 分发包 / 客户端打包

```powershell
pwsh -File scripts\fetch-gbe.ps1        # 下载+SHA-256 校验+解压上游 GBE 到 bin\gbe\2026_09_27
pwsh -File scripts\fetch-wireguard.ps1  # 获取内置 WireGuard for Windows 组件到 bin\wireguard\（wireguard.exe + wintun.dll + licenses）
pwsh -File scripts\package-client.ps1 -Zip      # 组装 dist\CrewPlatform\（含 wireguard\）并压成 dist\CrewPlatform.zip
pwsh -File scripts\package-server.ps1 -Zip      # 组装 dist\ServerOneclick\（Windows 一键服务端）并压成 dist\ServerOneclick.zip
```

- 分发包（游戏）由管理员在客户端添加游戏时自动生成到 `<客户端目录>\dist\<gameId>-<version>.crewpack.zip`；也可以手工用 `crewpack.exe build` 生成。
- 客户端目录 `dist\CrewPlatform\`（= `bin\` 里的 exe + `gbe\2026_09_27` + `wireguard\`）可直接压缩发给朋友；对方解压运行 `crew-platform.exe`、登录后拖入游戏分发包即可；点启动自动连 VPN，无需安装 WireGuard。
- 内置 WireGuard 组件（官方 WireGuard for Windows `wireguard.exe` v1.1 + `wintun.dll` + licenses/NOTICE）放在 `bin\wireguard\`（gitignored），由 `scripts\fetch-wireguard.ps1` 从 npm `the-wireguard-effect` 内附官方分发自动获取（本机访问 download.wireguard.com 会超时；如你可直连 wireguard.com，也可手工用官方分发包替换后重新打包）。

### 服务端部署

- **Windows Server 一键服务端（推荐，你的 106.54.223.171）**：[docs/ONE_CLICK_SERVER.md](docs/ONE_CLICK_SERVER.md) + `deploy/oneclick/install-server.ps1`（crewserver 计划任务开机自启 + 内置 WireGuard 隧道服务 + 自动 peer 同步 + 防火墙 + IP 转发 + 管理员密码）；上传 `dist\ServerOneclick.zip` 解压后管理员运行即可。
- Linux 一键脚本（备选）：`deploy/oneclick/install-server.sh`（systemd + WireGuard 密钥/wg0 + 自动 peer 同步 + 防火墙）。
- Docker Compose + Caddy HTTPS（有域名后加固）：[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)（默认端口 18080；**未在真实服务器执行过**）。

## 关键文档

- [docs/PHASE0_DECISION_MEMO.md](docs/PHASE0_DECISION_MEMO.md)：背景、已确认决定、真实 gbe_fork 结构发现、Phase 1 拆分、风险
- [docs/CONTRACT.md](docs/CONTRACT.md)：内部契约（第 8 节为 2026-12-31 v2 变更，含公钥登录/显示名/WG 自动同步/客户端新流程）
- [docs/CREWPACK_SPEC.md](docs/CREWPACK_SPEC.md) / [docs/GBE_COMPAT.md](docs/GBE_COMPAT.md)：游戏包格式与安装器行为（含 `set-account`）
- [docs/GBE_UPSTREAM_NOTES.md](docs/GBE_UPSTREAM_NOTES.md)：上游 release 真实结构（overlay 在 `steamclient_experimental`）
- [docs/ONE_CLICK_SERVER.md](docs/ONE_CLICK_SERVER.md)：一键服务端用法与安全提示
- [docs/VERIFICATION_CHECKLIST.md](docs/VERIFICATION_CHECKLIST.md)：真机验证清单（v2 追加项见文末）
- [docs/PROGRESS_LOG.md](docs/PROGRESS_LOG.md)：进度、已验证/未验证清单（含 v2 章节）
- [docs/QA_REPORT.md](docs/QA_REPORT.md)：v1 独立 QA 报告（v2 的验证结果见 PROGRESS_LOG）

## 安全边界与明确不做

- 无注册页/注册 API/OAuth/邀请码自助注册；账号只由管理员创建。
- 服务端不存游戏文件，也没有游戏上传/下载接口（游戏分发包走你的外部渠道）。
- 不内置 DRM 绕过；GBE/overlay 只用于合法拥有、无反作弊的私有游戏。
- GBE 来自上游 [gbe_fork](https://github.com/Detanup01/gbe_fork)（LGPL-3.0），保留 LICENSE/CREDITS/来源；不使用 TDTD 改版 `td.exe`/`tdtd/`。
- 内置的 WireGuard 组件是官方 WireGuard for Windows（GPLv2，`wireguard.exe` v1.1，来自官方分发包；见 `wireguard/NOTICE.txt` 与 `LICENSE*`），仅随客户端/服务端一键包分发用于本私有部署；未修改其二进制。
- 当前一键脚本是 IP + HTTP 明文（方便无域名直接用）；上线后建议尽快加域名 + HTTPS 反代（见 docs/DEPLOYMENT.md）。
- 未实现：2FA、好友/私聊/群聊、未读、图片/表情、邀请卡片、平台聊天进游戏内（后续）、自动更新、崩溃日志、安装包签名、多版本/增量更新。
