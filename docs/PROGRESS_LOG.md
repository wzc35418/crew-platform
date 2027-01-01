# 进度日志（2026-12-30 夜间自动化开发）

> 本文件由 lead 维护。**最终验收以本文第 5 节「已验证 / 未验证」、`docs/QA_REPORT.md`、`docs/PHASE0_DECISION_MEMO.md` 为准。** 没有实际跑过的，不写成已验证。

## 0. 用户确认的决定（2026-12-30 02:20 左右）

| 问题 | 用户选择 |
| --- | --- |
| VPN 选型 | 先做 **WireGuard**（服务端 peer 元数据 + 客户端配置生成/导出；MVP 不内嵌 wireguard-go） |
| 服务端游戏清单 | **保留**轻量清单（游戏名/版本/manifest/整包 SHA-256/分发说明，不含游戏文件） |
| 管理员登记游戏 | **后台粘贴/上传 manifest + 哈希**（实现为管理页粘贴 JSON；无文件上传控件） |
| 覆盖层 | MVP 用 GBE 自带 experimental overlay；**以后也要平台聊天进游戏内**（本期只做架构预留，不实现） |
| 试点游戏/测试数据 | **先用合成夹具**开发；如有必要可把真实 Meltdown Crew 复制进工作区做试点（**本轮未复制、未修改**真实游戏目录） |
| 工具链 | 允许把 Go 与 Rust 便携工具链下载到工作区使用 |
| 会话权限 | 用户把本会话切到「完全权限」(danger-full-access)，审批禁用；只写 `D:\AgentProject\steamlike` 内文件 |

其他由 lead 做出、写入 `docs/CONTRACT.md` 的假设：服务端默认部署目标 Linux x64 + Docker Compose + Caddy HTTPS；管理后台保护 = admin 角色 + 可选 `CREW_ADMIN_ALLOW_CIDRS` IP 白名单（2FA 未做）；引导管理员用环境变量创建（未设密码则随机生成并只打印一次）；客户端默认库目录 `%LOCALAPPDATA%/CrewPlatform/Games`；`crew-compat` 与 CrewPack Builder 用 Go 实现（计划书写 Rust CLI，见 PHASE0 备忘录的偏差说明）。

## 1. 环境与阻塞（02:18–02:30）

- 工作区 `D:\AgentProject\steamlike` 起初为空目录；任何 `pwsh` 命令都报 `Error: SetNamedSecurityInfoW failed (Win32 5): grantWrite(D:\AgentProject\steamlike)`（DSH Windows 沙箱给工作区授权失败，命令未执行）。按 `diagnose-windows-sandbox-acl` 技能与用户确认后，用户把会话切到「完全权限」，shell 恢复正常；此后全程未再触发批准。
- 本机工具链现状：Node v24.19.0 / npm 11.17.0 / pnpm（corepack）/ Git 2.55 / Python 3.12.10 / .NET 10.0.202 / VS Build Tools 2026（MSVC 14.50.35717，link.exe 可用）/ WebView2 Runtime 159.0.4402.78；**Go 和 Rust 原本未安装**；WireGuard、Docker、Tailscale 未安装。
- 已安装（工作区内，gitignore）：
  - Go **1.27.5** windows/amd64 → `.tools/go`（官方 zip，SHA-256 校验通过；`go.dev` 与 `proxy.golang.org` 本机不通，经 `golang.google.cn` 下载）
  - Rust **1.101.0** stable-x86_64-pc-windows-msvc → `.tools/rustup` + `.tools/cargo`（rustup-init 官方下载）；`rustc`/`cargo` 编译 hello 通过（MSVC 链接正常）
  - Go 依赖：gorilla/websocket v1.5.3、modernc.org/sqlite v1.64.0（纯 Go）、golang.org/x/crypto v0.62.0（bcrypt）、google/uuid v1.6.0；`GOPROXY=https://goproxy.cn,direct`；`go mod tidy` 已整理（直接依赖 4 个）
  - npm 缓存 `.tools/npm-cache`；浏览器 E2E 用 `playwright-core`（`.tools/e2e`，配系统 Edge 159）
  - 环境脚本：`scripts/env.ps1`

## 2. gbe_fork 上游调研（02:30–02:50）

- 最新 release：`release-2026_09_27`；资产含 `emu-win-release-vs22.7z`、`emu-win-release-vs26.7z`（各 12.8 MB）、debug 包、Linux 包、migrate_gse。
- GitHub API 取得并保存（`.tools/research/`，gitignore）：`README.release.md`、`README.experimental.md`、`README.lobby_connect.md`、`steam_settings.EXAMPLE/` 下 `configs.main/overlay/user/app.EXAMPLE.ini` 等、`package_win.bat` 片段、`ColdClientLoader.EXAMPLE/README.md`。
- **下载资产**：`github.com/.../releases/download/...` 直连返回 401；后经 `https://ghproxy.net/` 镜像成功下载 `emu-win-release-vs22.7z`（13,455,496 字节，SHA-256 `300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85`），用 bsdtar 解压核对（`.tools/research/gbe-win-release-vs22/release/`）。已写入 `scripts/fetch-gbe.ps1`（下载→SHA-256 校验→解压平铺）并实测成功（`.tools/gbe-test/2026_09_27`）。
- 关键结论（详见 `docs/GBE_UPSTREAM_NOTES.md`）：
  - 上游配置目录是 `steam_settings/`（不是 TDTD 的 `tdtd/`）；overlay 配置在 `[overlay::general] enable_experimental_overlay=1`、`[overlay::hotkeys] key_combo=shift + tab`；README 称 overlay 仅 experimental builds 启用、高度实验性。
  - 真实 release：`regular/x64/steam_api64.dll`、`regular/x86/steam_api.dll`；`experimental/x64/steam_api64.dll + steamclient64.dll`（LAN-only/CPY 版）；**`steamclient_experimental/`** 含 `steamclient.dll`、`steamclient64.dll`、`GameOverlayRenderer.dll`、`GameOverlayRenderer64.dll`、`steamclient_loader_x64/x86.exe`、`ColdClientLoader.ini`、`extra_dlls/steamclient_extra_x64/x86.dll` —— **overlay 只在这一套 steamclient 模式里**；`tools/generate_interfaces`、`tools/lobby_connect`、`steam_settings.EXAMPLE/`、`steam_old_lib/`、文档等。
  - 影响：`crew-compat` 实现 `regular` 与 `steamclient` 两种安装模式（steamclient：保留原 `steam_api64.dll`、生成 `ColdClientLoader.ini`、经 `steamclient_loader_x64.exe` 启动）；客户端 `game_launch` 调用 `crew-compat launch-info` 选择直接启动或 loader。上游 README 的 `steamclient_experimental` 说明：配置放在 `steamclient(64).dll` 旁（游戏目录），`steam_interfaces.txt` 在 steamclient 模式不需要。
- **仍未验证**：真实游戏里 loader 注入/overlay/Shift+Tab/邀请/通知/中文字体/崩溃，LAN 发现是否依赖二层广播（列入 `docs/VERIFICATION_CHECKLIST.md` A、C 节）。

## 3. 仓库与团队（02:40–03:15）

- git 仓库（本地，无远端）：初始骨架 → 部署/验证文档 → 契约更新（真实 GBE 结构+两种模式+launch-info）→ 功能提交 `79fe9d9`（服务端/工具/客户端/夹具/文档）→ 后续文档定稿提交。
- `docs/CONTRACT.md`：服务端 API/数据模型/Web、CrewPack v1、crew-compat、客户端命令与桥接、部署、文档分工、诚实原则。
- 团队（Agent Teams）：
  - lead：契约、研究、骨架、部署/验证/备忘录/进度文档、集成复核、提交。
  - `server-dev`（task-1）：服务端 + 嵌入式 Web + 测试 + `deploy/server/`。
  - `compat-dev`（task-2）：CrewPack 库/CLI + crew-compat + 夹具 + 测试；收尾追加「CLI flags 与位置参数任意顺序」兼容（响应 client-dev 发现）。
  - `client-dev`（task-3）：Tauri 2 + React + TS 客户端 + 文档/截图。
  - `qa-reviewer`（task-4）：独立复核、`docs/QA_REPORT.md`、`scripts/smoke.ps1`。
- lead 额外写：`docs/DEPLOYMENT.md`、`docs/VERIFICATION_CHECKLIST.md`、`docs/GBE_UPSTREAM_NOTES.md`、`deploy/wireguard/README.md` + `wg0.conf.example`、`scripts/fetch-gbe.ps1`、`docs/PHASE0_DECISION_MEMO.md`、更新 `README.md`。

## 4. 各模块结果

### 4.1 服务端（server-dev，task-1 完成；lead/QA 独立复核）

- 交付：`cmd/crewserver/main.go`；`internal/server/`（config/server/store/http/auth/ratelimit/chat/catalog/validation/vpn/admin/hub/ws/web + 9 个测试文件）；`server/web/`（`embed.go` + 原生 JS/CSS SPA：登录/聊天/管理：用户、清单粘贴表单、VPN peers、频道）；`deploy/server/`（Dockerfile 多阶段 CGO=0 非 root、docker-compose.yml 回环 8080 + 可选 Caddy profile、Caddyfile.example、crewserver.service、.env.example）；Linux 交叉编译 `bin/crewserver-linux-amd64`（11.8 MB）通过。
- 测试：`go test ./internal/server/... -count=1` → ok（约 3.5–6.7s）；server-dev 报告 51 个顶层 Test + 子测试，覆盖契约 2.6 全部 9 类；`-count=2`、WS `-count=5` 稳定；无 skip。`go vet`、gofmt 通过。`go test -race` 因本机无 gcc/cgo **未运行**（server-dev 用互斥锁设计 + 并发测试，但 race 未实测）。
- lead 冒烟（独立 DB `.tools/smoke-it`，127.0.0.1:18080）：/healthz、POST /api/v1/auth/register → 404、登录/me、聊天 POST/列表、管理建号、catalog（合法 manifest 入库、member 可读）、VPN peer 提交（44 字符）→ 配置文本 → 禁用 bob → bob token 401 且 peer revoked=true、member 访问 admin 403。**全部通过**。
- server-dev 的 Node WS 冒烟（坏 token 握手失败、query token、`bearer.<token>` 子协议、hello/presence 1→2、ping/pong、HTTP 与 WS 双向广播、logout 断 WS）与无头 Edge 浏览器 E2E 12 步（登录/错密码/聊天分页/发消息/管理用户/清单/频道/`/admin` 路由/XSS 文本化）通过；截图在 `bin/smoke/shots/`（gitignore）。
- 契约裁量（已记录）：manifest 校验额外拒绝 `\`、`..`、空段（`files: []` 合法）；重置密码/禁用删除该用户全部会话并断 WS；channel 缺失/不存在 404 `channel_not_found`；token 43 字符无填充 base64url；VPN `allowedIp`/`address` 为裸 IP；`vpn/info.enabled` 恒 true；CIDR 白名单在鉴权前检查（/admin 拒绝为纯文本 403）；管理后台 channel 列表与聊天频道同结构；`.env.example` 中密码留空。
- **未验证**：Docker 构建/运行（本机无 Docker；compose YAML 用 PyYAML 解析过）、Caddy/systemd 真实运行、真实 WireGuard、长时运行/多实例（内存在线表/限流不跨实例）。

### 4.2 CrewPack + crew-compat（compat-dev，task-2 完成；lead/QA 独立复核）

- 交付：`internal/crewpack/`（errors/limits/path/manifest/archive + 测试）、`internal/compat/`（errors/types/gbe/settings/fsutil/state/verify/install/uninstall + 测试）、`cmd/crewpack`、`cmd/crew-compat`（含参数顺序兼容与 `main_test.go`）、夹具 `testdata/crewpack/sample-game/`、`testdata/gbe/fixture-gbe-2026_09_27/`（`release/regular/x64` + `release/steamclient_experimental/...` 假文件 + `gbe.json`，明确标注 fixture）、文档 `docs/CREWPACK_SPEC.md`、`docs/GBE_COMPAT.md`。
- 测试：`ok internal/crewpack`、`ok internal/compat`（58 个顶层测试 + 子测试）、`ok cmd/crewpack`、`ok cmd/crew-compat`；覆盖恶意 zip（zip slip/绝对/盘符/反斜杠/冒号/`..`/保留名/尾点空格/NUL/超长/超深/符号链接/设备/管道/加密/重复名（含大小写）/文件-目录冲突/缺文件/多余文件/坏 sha/坏 size/坏 CRC/炸弹限额/坏 `launch.executable`）、extract 拒绝/`--replace`/失败清理、compat `steamclient`/`regular` 全往返、备份/恢复原 `steam_api64.dll`、原 `steam_settings` 整体备份恢复、预存 `ColdClientLoader.ini`/loader/extra 备份恢复、overlay 开关、模式切换、`--inject-extra`、无 `gbe.json` 默认映射、缺载荷文件、重复安装、state 损坏/路径穿越、篡改文件 verify 报 issue、repair 修复、失败 repair 不动安装、卸载后逐文件哈希快照还原、`launch-info`/`status` 各形态。
- CLI 实测（lead）：`crewpack build → verify → inspect → extract → 二次 extract 拒绝 → --replace`；flags 与位置参数两种顺序均可用（`inspect <zip> --json`、`verify --json <zip>` 等，exit 0 且输出一致）。
- 真实 release 载荷（`.tools/research/gbe-win-release-vs22/release`，无 gbe.json）：对解压的夹具游戏 `crew-compat install --overlay=true` → `mode=steamclient`、`launchVia=loader`、`gbeSource=upstream`、原 `steam_api64.dll` 哈希不变、`ColdClientLoader.ini`（`Exe=DemoGame\Binaries\Win64\DemoGame-Win64-Shipping.exe`、`AppId=123456`、`SteamClientDll=steamclient.dll`、`SteamClient64Dll=steamclient64.dll`、`ForceInjectSteamClient=1`、`ForceInjectGameOverlayRenderer=1` 等）与 `steam_settings/*`（overlay=1、shift+tab、listen_port=47584）正确；`verify` ok；`launch-info` → loader；`uninstall` 后仅剩原文件（与原快照一致）；`--mode regular --overlay=false` 替换 `steam_api64.dll`（与真实 `regular/x64/steam_api64.dll` 哈希一致）并备份，`uninstall` 恢复原 297 字节夹具 `steam_api64.dll`（`FAKE ORIGINAL ...`）。
- 已知限制（已写入 GBE_COMPAT §10/§12）：真实游戏启动/overlay/联机未验证；`regular` 模式不生成 `steam_interfaces.txt`（未集成上游 `generate_interfaces`）；`steam_settings` 其它可选文件未生成；`experimental/`（LAN-only/CPY）、`steam_old_lib`、`tools` 未纳入默认映射；备份只校验存在不校验内容哈希；`--font` 不从载荷外复制字体；`state` 仅 schemaVersion=1；载荷 `to` 命中 `launch.executable` 时拒绝（防覆盖 exe）。

### 4.3 客户端（client-dev，task-3 完成；lead/QA 独立复核）

- 交付：`client/`（React 18 + TS + Vite 前端、手写 CSS、无 UI 库；`src-tauri/` Tauri 2.13.1 桌面壳；25 个 Tauri 命令；`client/README.md`、`src-tauri/README.md`；`client/docs/screenshots/` 5 张真实 Tauri 窗口截图）。功能：登录（无注册）、聊天（WS hello/presence/message、历史分页、在线成员、退避重连、心跳）、游戏库（CrewPack zip 导入 + `.sha256` 边车校验、源目录导入、GBE 状态与安装/修复/校验/卸载/启动/删除/打开目录、服务器清单）、VPN（WireGuard 状态、x25519 密钥生成/本地存储、提交公钥、配置替换/写入/导出、连接/断开/撤销、未安装提示）、设置、管理只读摘要。桥接层：纯 Web 预览时本地功能提示「仅桌面客户端可用」，登录/聊天可用。
- 依赖：tauri 2.13.1、tauri-build 2.8.1、wry 0.58.2、tao 0.38.0、x25519-dalek 2.0.1、rand 0.8.8、base64 0.22.1、rfd 0.15.x、react 18.3、vite 5.4.21、vitest 2.1.9、typescript 5.6。
- 验证（lead/QA 复跑）：`npm test` 71 passed / 5 skipped（api 32、chat 16、chatSocket 9、bridge 8、format 6；联调文件默认 skip）；`npm run typecheck`、`npm run build` 通过（JS 218.95 kB、CSS 24.73 kB）；真实服务端联调 `server.integration.test.ts` 5/5（登录/聊天分页/WS/VPN/catalog/admin/登出）；`cargo check` 通过（0 warning；QA 复跑 1.04s）；`cargo build --features custom-protocol` 通过（debug exe 13.99 MB）；`CREW_CLIENT_SELFTEST=1` → **SELFTEST_OK**（36 个 [ok]：设置、VPN 密钥/配置/未装 WireGuard 分支、源目录导入→自动 steamclient 安装→verify→launch-info loader→启动假 exe 清晰报错→uninstall→regular 模式→remove、zip 导入与 `.sha256` 篡改拒绝）；真实 Tauri 窗口（独立 exe + 真实 crewserver + 真实 bin CLI + 夹具，Win32 键鼠自动化 + 截图）登录→聊天（WS 在线/历史）→库显示 GBE steamclient/loader→校验通过→启动失败中文提示；重启恢复会话。
- 注意点：`cargo build`（不带 `custom-protocol`）是 dev 模式加载 `http://localhost:5173`；独立 exe 必须 `--features custom-protocol`（README 已写明）；CSP `connect-src` 需带 `:*` 才匹配 8080 等非默认端口（已改并实测）；一次「启动游戏」按钮停留「正在启动…」未复现（后续 4 次重试正常），根因未定位，已写入 client README 已知问题 6。
- **未验证**：真实游戏启动/loader 注入/overlay/联机、真实 GBE release 运行（夹具验证）、WireGuard 真机连接/断开/UAC、`tauri build`/NSIS/release LTO、`tauri dev`、窗口内逐项点击的 UI（原生选文件框、源目录导入表单、VPN 页全部按钮、设置保存、弹窗确认、管理页、退出登录）、非 Chromium 内核、Linux/macOS。

### 4.4 独立 QA（qa-reviewer，task-4 完成）

- 产物：`docs/QA_REPORT.md`（31.8 KB，结论/证据/14 条发现/契约偏差/诚实性核对/未验证清单）、`scripts/smoke.ps1`（24.8 KB 一键冒烟，纯 PowerShell，不依赖 Node/`.tools/research`）。
- QA 结论：**可交付（带条件）——无阻断/高危缺陷**；条件为文档诚实性（当时 PROGRESS_LOG 待回填、PHASE0 备忘录未生成、真实 GBE 过时表述）以及真实环境未验证项。
- QA 独立验证：`go build/vet/test` 全绿；3 个 bin 重建；Linux 交叉编译通过；CLI 夹具 + 真实 GBE release 全流程（steamclient/regular、篡改→verify 失败→repair、uninstall 快照还原）；服务端独立实例 18090 **109/109** 断言（含无注册、403、聊天 30/min 限流、WS、VPN 上限/幂等/撤销/他人 404、catalog 合法+6 类非法、禁用联动、last_admin、登录 5 失败后 429、CORS/安全头、日志无密码 token）；另测 CIDR 白名单 403 与随机引导密码只打印一次；Web UI Edge headless **22/22**（无注册、错密码、登录、在线人数、`<img onerror>` 不执行且原文显示、刷新保留、UI 建用户/建 catalog/删除、退出清 sessionStorage）；客户端 `npm test` 71 passed/5 skipped、typecheck/build、cargo check、Rust 自测 SELFTEST_OK（36 个 [ok]）；client README 已知问题诚实。
- `scripts/smoke.ps1` 实测：**`SMOKE OK: 92 checks passed`，exit 0**（日志 `.tools/qa/smoke-run.log`；QA 临时证据 `.tools/qa/`，未入库）。
- QA 发现与处置：
  - QA-01（中，PROGRESS_LOG 待回填/过时）→ **已修**：本文件已定稿。
  - QA-02（中，PHASE0 备忘录缺失）→ **已修**：`docs/PHASE0_DECISION_MEMO.md` 已写入。
  - QA-03（中，VERIFICATION_CHECKLIST/GBE_UPSTREAM_NOTES 过时表述）→ **已修**：已更新为「真实 release 已解压核对/文件级冒烟；真实游戏 overlay/联机未验证」。
  - 低：GBE_COMPAT:206 typo、:420 regular x86 矛盾 → **已修**；README scripts 描述 → 已随 README 重写修正；仓库根 `crewpack.exe` → 已删除；引导管理员随机密码打印日志与契约「不打印密码」张力 → 契约/DEPLOYMENT 已写明例外并限制只打印一次；`CREW_TRUST_PROXY` 反代风险 → 契约/DEPLOYMENT 已加明确警告；客户端 `keys.json` 私钥明文（仅本地、README 已提示）；crew-compat 备份无哈希（已披露）；`/admin` 白名单拒绝为纯文本（记录）。
  - 信息：首轮 `go build/vet` 因 compat-dev 并发改 cmd 包出现瞬时语法错误，重跑全绿（非缺陷）；CLI flag 顺序问题已修复并双序实测。

### 4.5 集成结果（lead 亲自复核）

- `go build ./...`、`go vet ./...`、`go test ./... -count=1`：`internal/server`、`internal/crewpack`、`internal/compat`、`cmd/crewpack`、`cmd/crew-compat` 全 ok；`go mod tidy` 后 `go.mod` 直接依赖 4 个。
- `crewpack`/`crew-compat` CLI 与真实 GBE 载荷端到端（见 4.2）。
- `crewserver.exe` 真实进程 + REST/管理/VPN/catalog/禁用联动冒烟（见 4.1）。
- 客户端 `npm test`/`npm run build` 复跑通过；Tauri debug exe 存在（13.99 MB，02:59 构建）；客户端联调（client-dev 建立）5/5、自测（QA 复跑）SELFTEST_OK。
- 文档：README、CONTRACT、PHASE0_DECISION_MEMO、GBE_UPSTREAM_NOTES、CREWPACK_SPEC、GBE_COMPAT、DEPLOYMENT、VERIFICATION_CHECKLIST、QA_REPORT、PROGRESS_LOG 已对齐；`scripts/smoke.ps1` 存在并通过。

## 5. 已验证 / 未验证（最终清单）

### 已验证（本机 Windows 开发机，2026-12-30 02:20–03:20）

1. 工具链：便携 Go 1.27.5 与 Rust 1.101.0 可构建（`go build`、`rustc`/`cargo` 链接 MSVC 成功）。
2. Go 全量：`go build ./...`、`go vet ./...` 通过；`go test ./... -count=1` 五个带测试包全部 ok（server、crewpack、compat、cmd/crewpack、cmd/crew-compat）；无 skip。`go test -race` 未运行（无 gcc/cgo）。
3. 服务端真实进程：/healthz、无注册 404、登录/me、聊天 POST/历史、管理（建号/禁用/重置/角色/最后 admin/清单/频道/VPN peers）、member 403、VPN peer 提交/幂等/配置/撤销/禁用联动、登录限流 429、CORS/安全头、`/` 与 `/admin` 页面、日志不含常规请求的密码/token；QA 109/109 断言 + server-dev 51 测试 + lead 冒烟通过。
4. Web UI 浏览器 E2E：server-dev 12 步、client 无、QA 22/22（Edge 159 headless）；XSS 载荷不执行且原文显示；无注册入口。
5. crewpack CLI：build/verify/inspect/extract、二次拒绝、`--replace`、参数双序；恶意 zip 单测全拒；真实进程 E2E 通过。
6. crew-compat：夹具与**真实 `release-2026_09_27` 载荷**（文件级）的 steamclient/regular 安装、verify、repair、launch-info、uninstall、篡改检测、快照还原、ColdClientLoader.ini 与 steam_settings 生成；参数双序；CLI E2E 通过。
7. 客户端：`npm test` 71 passed/5 skipped、typecheck/build 通过；`cargo check`、`cargo build --features custom-protocol` 通过；SELFTEST_OK；真实 Tauri 窗口（截图）登录→聊天→库→GBE 校验→启动失败提示；与真实 crewserver 联调 5/5。
8. `scripts/fetch-gbe.ps1`：镜像下载 + SHA-256 校验 + 解压 + 必备文件检查通过（产物 `.tools/gbe-test/2026_09_27`）。
9. `scripts/smoke.ps1`：92 checks passed，exit 0。
10. Linux 交叉编译 `crewserver` 通过（未运行）。

### 未验证（必须在真机/真实环境确认——见 `docs/VERIFICATION_CHECKLIST.md`）

1. **真实 GBE / overlay**：真实游戏里经 `steamclient_loader_x64.exe` 启动、Shift+Tab 打开 overlay、好友邀请/接受/通知/提示音、`auto_accept_invite.txt`、中文字体（`Font_Override`）、是否崩溃/被检测；真实 release 的 `steamclient_experimental` 与 `experimental/` 两套的差异实测；`generate_interfaces`/`steam_interfaces.txt` 是否必需（regular 模式）。
2. **联机**：GBE 大厅/邀请在两层（同 LAN）与三层（WireGuard）网络下的发现；若依赖二层广播需评估 ZeroTier/OpenVPN TAP 或中继。
3. **WireGuard**：真实服务端 `wg0.conf` 生效、peer 手工同步、两台 Windows 客户端握手/ping/游戏流量、Windows 防火墙、UAC 与 `wireguard.exe /installtunnelservice`、客户端 connect/disconnect 真机行为。
4. **真实游戏**：Meltdown Crew 或其它合法无 DRM 游戏的 prepared/source CrewPack 打包 → 另一台机器导入 → 启动；真实大包耗时/磁盘；GBE 与 OnlineFix/StubDRM 残留、DRM 的关系（计划不内置绕过）。
5. **服务端公网部署**：Docker 镜像构建/运行、Compose、Caddy 自动 HTTPS、systemd、防火墙、`CREW_TRUST_PROXY=true`/`CREW_ADMIN_ALLOW_CIDRS` 实测、备份恢复演练、长时/WAL 并发、多实例限制（单实例设计）。
6. **客户端**：`tauri build`/NSIS/MSI 打包、release LTO、sidecar 分发 CLI、窗口内逐项未点过的 UI（原生文件框、源目录导入表单、VPN 页全部按钮、设置保存、弹窗确认、管理页、退出登录）、组件 DOM 测试、非 Chromium 内核、Linux/macOS；一次未复现的启动按钮卡顿。
7. **其它**：`go test -race`、`tauri dev`、`docker build`、Caddy/systemd 实跑；2FA、审计日志、修改自己密码接口、消息清理任务未实现（Phase 1/2）；平台聊天进游戏内未实现（用户确认为后续，本期仅架构预留）；`/admin` 白名单拒绝为纯文本。

## 6. 遗留问题 / 需要你决定或注意的事

- **你的服务器系统/域名/管理员密码策略**尚未提供具体值；按 Linux + Caddy + env 引导管理员实现。上线前请设置 `CREW_ADMIN_PASSWORD`（强密码）、`CREW_ADMIN_ALLOW_CIDRS`、`CREW_TRUST_PROXY=true`、`CREW_VPN_ENDPOINT`/`CREW_VPN_SERVER_PUBLIC_KEY`。
- **GBE 载荷管理**：目前用 `scripts/fetch-gbe.ps1` 或手工解压 release，`crew-compat --gbe-dir` / 客户端设置 gbeDir / 默认 `%LOCALAPPDATA%/CrewPlatform/gbe/2026_09_27`；客户端暂无一键「更新 GBE 载荷」界面（P1 可加）。
- **VPN peer → wg0.conf 同步**：平台管理元数据与生成客户端配置；真正生效需管理员把 `[Peer]` 写入 `wg0.conf` 并重载（`deploy/wireguard/README.md` 有步骤，无自动脚本）。
- **GP 偏差**：crew-compat/CrewPack Builder 用 Go（计划书写 Rust CLI）；如需严格 Rust 版可后置重写（接口不变）。
- **管理后台「上传 manifest」**：实现为粘贴 JSON 文本；要文件上传按钮可加（小改）。
- **2FA / 改自己密码 / 审计 / 消息清理 / 好友/私聊/邀请卡片 / 自动更新 / 签名 / 多版本**：未做（PHASE0 备忘录 Phase 1/2 列了拆分）。
- **客户端私钥**：`<库>/vpn/keys.json` 明文保存 WireGuard 私钥（仅本机；README 已提示）；如需更强保护可后续用 Windows DPAPI 加密。
- **crew-compat 备份**：只校验备份存在、不存原文件哈希（已披露）；如担心备份被替换可后续加哈希。
- **`/admin` 白名单拒绝**是纯文本 403（API 是 JSON）；不影响安全，仅一致性。
- 一次客户端「启动游戏」按钮长时间「正在启动…」未复现（已记录），若你验收遇到请反馈。
- 本轮未修改/未复制真实 `D:\mystream\Meltdown Crew`；也未使用 TDTD 的 `td.exe`/`tdtd/` 文件。

## 7. 复跑方式

```powershell
cd D:\AgentProject\steamlike
. .\scripts\env.ps1
pwsh -File scripts\smoke.ps1                  # 92 checks：build/vet/test + CLI 端到端 + 服务端 REST
go test ./... -count=1                        # 全量 Go 测试
# 客户端：
cd client; npm test; npm run build; cd src-tauri; $env:CARGO_TARGET_DIR='..\target\dev'; cargo check
# 真实 GBE 载荷（如本机已下载）：
pwsh -File scripts\fetch-gbe.ps1
```

更多见 README、`docs/PHASE0_DECISION_MEMO.md`、`docs/QA_REPORT.md`、`docs/VERIFICATION_CHECKLIST.md`。

---

## 8. v2 变更（2026-12-31 02:30 左右，用户追加需求；仍保持"真实环境未验证"的诚实口径）

用户原话要点：小字介绍去掉、改鼠标停留 3 秒出现介绍；保持画面简洁；账号密码登录也支持公私钥登录；游戏目录默认放客户端安装目录里、尽量减少配置项；VPN 直接自动连服务器 `106.54.223.171`；之后给一键服务端；GBE 账号名同步聊天显示名、可随时设置；游戏库改块列表、添加游戏界面放右上角加号；所有改服务器的地方删掉；8080 被 llama.cpp 占用；**最终流程：管理员在客户端添加游戏 → 本地有可玩游戏 + 生成分发包 + 游戏信息自动传服务器 → 其他人拿到分发包拖进客户端就能直接玩，无需其他设置**。

### 8.1 实现内容（团队：server-dev task-5、compat-dev task-6、client-dev task-7、lead 负责契约/一键服务端/打包/集成；均已完成）

- **服务端（v2）**：默认端口 `18080`（避开 8080）；`CREW_VPN_ENDPOINT` 默认 `106.54.223.171:51820`；Ed25519 挑战-响应公钥登录（`POST /api/v1/auth/key/challenge`、`POST /api/v1/auth/key/login`，签名原文精确 `crew-key-login-v1\n<username>\n<challengeId>\n<nonce>`，challenge 一次性/120s/绑定用户名、限流）；`GET/PATCH /api/v1/me`（含 `publicKey`、改名实时影响聊天历史 senderName 与 WS 在线成员并广播 presence）；`PUT /api/v1/me/public-key`；管理端用户增加 `publicKey/hasPublicKey`、建号可选公钥、`POST /api/v1/admin/users/:id/public-key`；`users.public_key` 旧库幂等迁移；WireGuard 自动同步（`CREW_WG_AUTO_SYNC=1` 时启动/创建/撤销 peer 后重写 `wg0.conf` 的 `[Peer]` 段并 `wg syncconf`，失败只 warning）；内嵌 Web 管理页：登录/管理说明改 3 秒 `data-tip` 悬浮提示、用户公钥列 + 设置/清除、我的显示名。deploy/server 默认端口与 VPN 地址同步。
- **crew-compat（v2）**：新增 `crew-compat set-account --game-dir <dir> --account-name <name> [--json]`（只改 `steam_settings/configs.user.ini` 的 `[user::general] account_name` 与 state.options.accountName/updatedAt，保留其它键/节，原子写；错误码 `not_installed` / `invalid_account_name` / `io_error`）。
- **客户端（v2，大改）**：
  - 删除全部说明性小字/顶栏/副标题/脚注；新增 `InfoTip`（悬停/聚焦连续 3000ms 显示、移出即隐藏；不再用原生 title）。
  - 删除所有服务器地址入口；`lib/api.ts` 默认 `http://106.54.223.171:18080`（构建期 `VITE_CREW_SERVER_URL`、桌面端运行时 `CREW_SERVER_URL` 仅用于本地联调）；不再读写 `crew.server`。
  - 便携路径：`installDir`=exe 目录；`Games/`（游戏库）、`data/`（settings.json + auth-key.json，不可写回退 `%APPDATA%`）、`vpn/`（keys.json + <peerId>.conf）、`dist/`（分发包）、`gbe/<release>/`（GBE 载荷，回退 `%LOCALAPPDATA%`）。
  - 登录页：密码 / 密钥登录切换；Tauri 新命令 `auth_key_status/generate/import/sign_challenge`（ed25519-dalek；`get_runtime_config`）；`challenge_invalid` 自动重试一次；纯 Web 提示仅桌面可用。
  - 设置页只保留：显示名（保存→PATCH /me→更新 session→`sync_gbe_account_name` 遍历已安装 GBE 游戏调 `crew-compat set-account`）、语言、覆盖层、登录密钥卡片（显示/复制/绑定 PUT /me/public-key/重新生成/导入私钥/清除）；退出登录在侧栏。
  - 游戏库：卡片网格（标题/版本/徽标 source·prepared·GBE 状态·运行中·平台版本/发布失败 + 启动主按钮 + 校验/修复或安装/卸载/打开目录/删除/管理员发布图标按钮，全部 3s tooltip）；右上角清单图标 + 「+」；「+」模态支持 CrewPack zip / 源游戏目录（自动扫描推断 title/gameId/exe）。
  - **拖放即玩**：Tauri `onDragDropEvent` 全局接文件（遮罩「松手导入」）；zip → `resolve_drop_paths` → `library_import_crewpack`（verify → inspect → 边车 SHA 校验 → extract → 自动 `crew-compat install --overlay=true --mode steamclient --account-name <当前显示名>`（已有 `.crewcompat`/`steam_settings` 时 `--force`）→ verify）；目录 → 打开添加模态预填；未登录提示先登录；失败保留游戏可点修复。
  - **管理员添加并发布**：`admin_add_game`（`crewpack build --mode source --installed=false --gbe-release 2026_09_27` 到 `<installDir>/dist/<gameId>-<version>.crewpack.zip`(+.sha256) → 导入库 → 自动 steamclient GBE 安装（当前显示名）→ verify → 返回 PublishInfo）→ 前端 `upsertCatalog`（POST `/api/v1/admin/catalog`，409/slug 已存在则 PUT）自动上传游戏信息；失败保留「发布到服务器」重试与卡片「发布失败」徽标；卡片显示分发包路径 + 复制/打开文件夹；管理员可「重新上传」或「重新生成分发包并发布」（仅打包 manifest.files 列出的原始文件，校验校验和，不含注入的 GBE/steam_settings）。
  - VPN 页：无可编辑端点；进页自动一次（复用/生成密钥 → POST /v1/vpn/peers → GET config → 写 `<installDir>/vpn/<peerId>.conf` → 有 WireGuard 且未连接则自动 connect）；大状态卡 + 连接/断开 + 复制/导出/撤销重置图标（3s tooltip）；未安装 WireGuard 时明确提示。
  - 其它新命令：`scan_source_dir`、`admin_publish_info`、`vpn_read_conf`、`vpn_remove_conf`、`open_install_subdir`、`resolve_drop_paths`；删除 `open_external_url`、`AdminView`、`get_default_paths`。
- **一键服务端**：`deploy/oneclick/install-server.sh`（Linux root：安装 crewserver 到 /opt + systemd、生成 /etc/crewserver.env（随机/指定管理员密码、0.0.0.0:18080、WG 公钥等）、WireGuard 密钥与 wg0.conf、ip_forward、ufw/firewalld 放行、打印地址/账号/WG 公钥；可重复运行保留密码/密钥/DB；`--skip-wireguard` 等参数）；`docs/ONE_CLICK_SERVER.md`。已 `bash -n` 语法检查；**未在真实 Linux 服务器执行**。
- **打包脚本**：`scripts/fetch-gbe.ps1` 默认目标改为 `bin\gbe\2026_09_27`；新增 `scripts/package-client.ps1`（组装 `dist\CrewPlatform\`：exe×3 + `gbe/2026_09_27` + README.txt，`-Zip` 生成 `dist\CrewPlatform.zip`，实测 59.4 MB）。

### 8.2 v2 已验证（2026-12-31 02:00–02:25，本机）

1. Go：`go build ./...`、`go vet ./...` 通过；`go test ./... -count=1` 全绿（internal/server 64 顶层 + 22 子测试，新增 16 个 keylogin + 6 个 WG 假脚本同步测试 + 旧库迁移测试；internal/compat 新增 set-account 5 个测试含 16 例表驱动；cmd/crew-compat 新增 CLI 测试；无 skip）。`go test -race` 仍因无 gcc/cgo 未运行。
2. 服务端真实进程（端口 18080，旧 `data/crew.db` 自动迁移）：lead 用独立 Node Ed25519 脚本（crypto.generateKeyPairSync/sign）跑 v2 API 冒烟 **39/39 通过**（无注册、/me 5 字段、未知用户 challenge 同样 200 防枚举、建号带公钥/非法公钥 400、挑战登录 200、坏签名 401 invalid_key_credentials、单次挑战/重放 401 challenge_invalid、member 403、PATCH 显示名后消息 senderName 与新历史均更新、PUT 公钥清除/设置/非法、清除后密钥登录 401、密码登录仍可用、管理端 publicKey/hasPublicKey、admin 设置公钥 + admin 密钥登录、禁用用户密钥登录 403、vpn/info 默认 endpoint `106.54.223.171:51820`、catalog POST/PUT 与启用后读取、DELETE 204）。
3. Web UI（lead 用 playwright-core + Edge 159 独立复核）**17/17 通过**：登录页无旧脚注/小字/注册入口；tooltip 600ms 未显示、3.0s 后显示、含解释文案、移出即隐藏；管理员登录；管理页有公钥输入框、用户表含「公钥」列、我的显示名输入；无长段说明文字；管理页 tooltip 3s 显示；通过 Web UI 改显示名并被 `/api/v1/me` 读到、改回成功；无未捕获页面异常。截图 `.tools/e2e/shots/web-v2-*.png`。server-dev 另有无头 Edge E2E 14 步与 Node v2 冒烟 62 断言通过。
4. crew-compat：lead 用真实 GBE release 载荷（`bin\gbe\2026_09_27`，由 `scripts/fetch-gbe.ps1` 重新下载校验）对夹具游戏：source 包 `crewpack build --mode source` → extract → `install --overlay=true --mode steamclient --account-name OldName` → `set-account --account-name "新名字 Alice"` → `configs.user.ini` 变为 `account_name=新名字 Alice` + `language=schinese`、`verify` ok、`launch-info` 仍 loader；空名 `invalid_account_name` exit 2。
5. 客户端（client-dev 实测 + lead 复核）：`npm run typecheck`、`npm run build` 通过（CSS 37.40 kB / JS 225.05 kB）；`npm test` **98 passed / 6 skipped**（lead 复跑一致）；`cargo check` 0 warning；`cargo build --features custom-protocol` 通过（最终 exe 14,776,320 B，已复制 `bin\crew-platform.exe`）；用最终 exe + 真实 `bin\gbe\2026_09_27` 跑 `CREW_CLIENT_SELFTEST=1` → **SELFTEST_OK**（lead 复跑通过；覆盖便携路径/设置/运行时配置/Ed25519 生成·拒绝覆盖·导入·签名原文·验签/VPN 密钥·配置·旧 keys 兼容/scan_source_dir/源目录导入自动 steamclient→verify→launch-info→launch 假 exe 清晰报错→`sync_gbe_account_name` 成功且改写 configs.user.ini→uninstall→regular→重复拒绝→`admin_add_game` 生成 dist zip + sha 边车 + 自动 GBE + publish_info(false/true 重建只含原始 5 文件无注入文件) + 拖放解析 + 清理）。
6. 客户端联调（client-dev，自建 v2 server 18081）：`server.integration.test.ts` **6/6 passed**（v1 全部 + PATCH 显示名+聊天 senderName、PUT 公钥、WebCrypto Ed25519 挑战登录、challenge 重放/错签名/未知用户/坏公钥、admin publicKey 字段、`upsertCatalog` POST→409→PUT、清理）。
7. 真实 Tauri 窗口（client-dev，Win32 自动化 + 截图，9 张在 `client/docs/screenshots/`）：新登录页 → 生成登录密钥（data/auth-key.json 落盘）→ 绑定公钥后**窗口内密钥登录成功** → 聊天 → 游戏库空态 → 「+」添加游戏（自动扫描填 sample-game/title/gameId/exe）→ 「添加并发布」成功（分发包生成 + 导入 + 自动安装 GBE + 校验通过 + 服务器 catalog 实测出现 1 条）→ 卡片（徽标/分发包路径/启动+图标）→ VPN 页自动注册 peer 并写 `vpn/<id>.conf`（未装 WireGuard 的状态卡）→ 设置页四块 → 正常关闭重启后会话自动恢复。
8. 打包/一键脚本：`scripts/fetch-gbe.ps1` 默认目标 `bin\gbe\2026_09_27` 实测；`scripts/package-client.ps1 -Zip` 实测生成 `dist\CrewPlatform\` 与 `dist\CrewPlatform.zip`（59.4 MB）；`deploy/oneclick/install-server.sh` `bash -n` 通过。
9. 回归：`scripts/smoke.ps1` 仍通过 `SMOKE OK: 92 checks`；旧服务端测试/管理器逻辑未被破坏；Linux 交叉编译 `bin\crewserver-linux-amd64` 已重建（11.39 MB）。

### 8.3 v2 仍未验证（详见 VERIFICATION_CHECKLIST 文末 v2 追加项）

- 一键服务端 `install-server.sh` **未在真实 Linux 服务器运行**（本机无 Linux/root/Docker）；`wg syncconf` 自动同步仅用假 `wg`/`wg-quick` 脚本测试，真实 WireGuard 未联调；一键脚本的防火墙/云安全组/HTTPS 未验证。
- 真实客户端窗口内的**操作系统级拖放**（从资源管理器拖 zip 到窗口）未人工/自动化实测（selftest 覆盖了 `resolve_drop_paths` + 导入全链路；Tauri `onDragDropEvent` 接线仅有代码/单测）；`tauri build`/NSIS/release 打包未验证。
- 真实游戏（非夹具）的「添加并发布 → 另一台机器拖入 → 启动」全流程未验证（夹具 sample-game 的假 exe 只能验证到「启动失败清晰报错」）；真实 GBE loader/overlay/联机仍未验证（同 v1 清单）。
- 真实 WireGuard for Windows 自动连接/断开/撤销重置/复制导出按钮、真实 UAC 行为未验证。
- 真实 Linux 上 `wg syncconf`、`wg-quick strip`、ip_forward、防火墙放行未验证；cloud 安全组放行需手动。
- 客户端窗口内未逐项点击的按钮（校验/修复/安装/卸载/删除/重新上传/重新生成、平台清单弹层、设置保存显示名+同步的完整整窗流程、登录密钥重新生成/绑定/清除、退出登录）；强杀进程可能导致 localStorage 未落盘而需重登（正常关窗不受影响）；无组件级 DOM 测试；仅 Windows/Chromium WebView2。
- HTTP 明文 + IP 直连的安全风险未解决（建议尽快上域名 + HTTPS）；2FA 等仍未做。
- `go test -race` 未运行；Docker/Caddy/systemd 仍未实跑；QAA 报告（docs/QA_REPORT.md）覆盖的是 v1，v2 复核见本节与 lead 的 API/Web 冒烟结果。

---

## 9. v3 变更（2026-12-31 03:05，用户追加：Windows Server、内置 VPN、启动游戏自动 VPN；仍保持"真机未验证"口径）

用户原话要点：**服务器实际是 Windows Server**；**VPN 改成内置的，不要让他能额外安装**；**VPN 做成启动游戏就自动启用的那种，朋友把游戏拖进去就能玩；也保留手动启动**。

### 9.1 实现内容（server-dev task-8、client-dev task-9、lead 负责契约/Windows 一键脚本/打包/内置 WireGuard 二进制/文档；均完成）

- **服务端（Windows WireGuard 支持）**：
  - `crewserver keygen` 子命令：输出一行 JSON `{"privateKey","publicKey"}`（X25519，标准 base64 44 字符带 `=`，按 WireGuard clamp；只读不写文件/不开 DB）；`help/-h/--help`；未知子命令 exit 2。
  - WG 自动同步新增 `CREW_WG_SYNC_MODE=auto|wg|service`（默认 auto：Windows→service，其它→wg；非法值启动报错）与 `CREW_WG_WIREGUARD_EXE`（解析顺序：显式 → `<crewserver.exe 目录>\wireguard\wireguard.exe` → `C:\Program Files\WireGuard\wireguard.exe` → PATH）。service 模式在重写 `wg0.conf` 后执行 `wireguard.exe /uninstalltunnelservice <iface>`（失败仅 DEBUG）→ `wireguard.exe /installtunnelservice <configPath>`（失败仅 WARN）；API 不受影响；wg 模式（Linux）未改。测试：新增 12 个 Test（keygen 2、service 模式 7（假 wireguard.cmd）、main 3），旧测试适配；`go test ./... -count=1` 全绿（cmd/crewserver + internal/server 顶层 76 PASS + 22 子测试，0 skip）；重建 `bin\crewserver.exe`（12,070,400 B）与 `bin\crewserver-linux-amd64`（11,964,576 B）。真实进程冒烟：默认 auto→service，假 wireguard 记录到 uninstall+install 参数、配置正确重写、失败仅 WARN 且 healthz/登录正常。
- **客户端（v3）**：
  - 内置 WireGuard：`lookup_wireguard` 顺序 `<installDir>\wireguard\wireguard.exe` → Program Files → PATH；`WireguardStatus.source`；删除全部「请先安装 WireGuard」提示，缺失时仅报「内置 WireGuard 组件缺失（客户端包不完整）」。内置组件来自官方 WireGuard for Windows（`wireguard.exe` v1.1 Product=WireGuard；由 lead 从 npm `the-wireguard-effect` 内附官方分发提取到 `bin\wireguard\`，含 wintun.dll 与 license/notice）。
  - UAC 提权：直连等待 3s（超时 kill 未提权进程）→ 1.5s 轮询未起来 → `powershell Start-Process -Verb RunAs -Wait` 弹一次 UAC → 轮询 `WireGuardTunnel$<peerId>`（UAC 等待上限 120s）；错误码 `vpn_elevation_cancelled`/`vpn_elevation_failed`/`vpn_connect_failed`/`vpn_disconnect_failed`，前端 `friendlyVpnError` 去前缀显示；PS 引号转义有单测。断开同构。
  - 启动游戏自动 VPN：`lib/vpnSession.ts`（`startGameWithVpn`/`startGameIgnoringVpn`/`settleExitedGames`）+ `lib/vpnFlow.ts`（`findConnectedPeer`/`ensureVpnConnected`）；LibraryView「启动」：已连接→直接启动（autoStarted=false）；未连接→自动准备（复用/生成密钥→复用或新建 peer→取配置→写 conf→vpn_connect）→启动（autoStarted=true）；失败→模态「VPN 连接失败（原因）。仍然启动游戏？」[取消/仍然启动]；`game_launch` 失败且本次自动连→回滚断开；App 级 2 秒轮询 `runningGames()`：退出且 autoStarted=true → 若隧道仍在则 `vpn_disconnect` + toast「游戏已退出，VPN 已断开」；手动连接/未用 VPN 的不断开；手动断开后下次启动再自动连。VPN 页手动连接/断开/复制/导出/撤销重置保留；VpnView 文案改内置语义并新增 WireGuard 来源行。
  - loader 模式真实游戏退出检测：`game.rs` loader 启动后用 `tasklist /FI "IMAGENAME eq <launch.executable 文件名>"` 每 350ms 轮询（排除 loader PID）；看到→以游戏进程存在为准（loader 先退不影响）；游戏进程消失→清除；20s 内从未看到→回退 loader 生命周期。`LaunchResult`/`RunningGame` 新增 `gameExe/gamePid/loaderPid/monitor`（向后兼容；loader 模式观察到游戏后 `RunningGame.pid` 为游戏 PID、`loaderPid` 为 loader PID）。
  - 测试/构建：`npm run typecheck`/`npm run build` 通过；`npm test` **128 passed**（+6 skipped；新增 vpnSession 18 + vpnFlow 12）；`cargo test` 1 passed；`cargo check` 0 warning；`cargo build --features custom-protocol` 通过；`bin\crew-platform.exe` 更新（14,882,304 B @ 03:02:11）；`CREW_CLIENT_SELFTEST=1` → **SELFTEST_OK**（lead 复跑通过：bundled WireGuard 优先、缺失提示、无「请安装」文案、缺失服务端公钥 warning、auto GBE prepare、loader+sleepy 真实小 exe 的 `monitor=process`/游戏退出后清除）；真实窗口（非管理员，client-dev）：添加并发布成功→点启动→自动准备 VPN（写 conf、缺服务端公钥 toast）→直连失败进入 UAC（安全桌面无法自动化，结束其 PowerShell 子进程模拟取消）→ 确认框「VPN 连接失败（…）。仍然启动游戏？」→ 仍然启动 → loader 拉起 sleepy（tasklist 实测）→ 退出后卡片恢复可启动（autoStarted=false 未断开）。
- **Windows Server 一键服务端（lead）**：`deploy/oneclick/install-server.ps1`（管理员：装到 `C:\CrewPlatform\server`、复制内置 wireguard、生成/保留管理员密码与 WG 服务端密钥（`crewserver keygen`）、写 `wg0.conf`/`crewserver.env`/`run-crewserver.cmd`/`stop`/`restart`、`wireguard.exe /installtunnelservice` 装隧道服务 `WireGuardTunnel$wg0`、计划任务 `CrewPlatformServer`（ONSTART/SYSTEM/HIGHEST）、防火墙 TCP 18080 + UDP 51820 + `10.66.0.0/24` 入站、`netsh forwarding` + `IPEnableRouter`、健康检查与摘要输出；幂等保留密码/密钥/peer；`-SkipWireGuard/-SkipTunnel/-SkipFirewall/-SkipTask` 调试开关）；`uninstall-server.ps1`；`scripts/package-server.ps1 -Zip`（`dist\ServerOneclick\` + `ServerOneclick.zip` 8.5 MB，含 crewserver.exe + wireguard.exe 等）；`docs/ONE_CLICK_SERVER.md` 重写（Windows Server 为主 + Linux 备选）。已做 PowerShell 语法检查与本地 `-SkipTask -SkipFirewall -SkipTunnel` 冒烟：成功生成 env / wg0.conf（含由 keygen 生成的私钥与公钥写入 env）/ run/stop/restart cmd。
- **打包（lead）**：`scripts/package-client.ps1` 现把 `bin\wireguard\` 打进 `dist\CrewPlatform\wireguard\`（并校验存在；新增 `-SkipWireGuard`）；重跑 `-Zip` 得到 `dist\CrewPlatform.zip` 62.9 MB（含 gbe + wireguard）。

### 9.2 v3 已验证（2026-12-31 02:45–03:05，本机）

1. Go：`go vet ./...` 过；`go test ./... -count=1` 全绿（含 v3 新增 12 Test；internal/server 76 顶层 + 22 子测试，0 skip）。
2. `crewserver keygen`：输出单行 JSON、44 字符带 `=`、32 字节、clamp 位正确、两次不同、Node crypto 独立 X25519 由私钥推导公钥一致（server-dev 验证）；lead 直接运行核对长度。
3. WG service 模式真实进程（server-dev）：默认 auto→service；假 `wireguard.cmd` 记录 `/uninstalltunnelservice wg0` + `/installtunnelservice <conf>`；旧 [Peer] 清零、建 peer 后出现 `[Peer]`/`# user=… peer=…`/`AllowedIPs = 10.66.0.2/32`；安装失败仅 WARN 且 API 正常。
4. `install-server.ps1`：语法 OK；`-SkipTask -SkipFirewall -SkipWireGuard` 与 `-SkipTask -SkipFirewall -SkipTunnel` 两次本地冒烟成功（生成文件、README 摘要、wg0.conf 私钥、env 中公钥 + `CREW_WG_SYNC_MODE=service` 等）；`uninstall-server.ps1` 语法 OK。**未执行真实计划任务/防火墙/WireGuard 隧道服务**（非管理员、且不在服务器上）。
5. `package-server.ps1 -Zip`：`dist\ServerOneclick\`（install/uninstall 脚本、crewserver.exe 11.5MB、wireguard\ 含 wireguard.exe/wintun.dll/licenses/NOTICE、README.txt）与 `dist\ServerOneclick.zip` 8.5 MB 生成成功。
6. 客户端：`npm test` 128 passed（lead 复跑）；selftest `SELFTEST_OK`（lead 复跑，见 9.1）；client-dev 真实窗口验证（见 9.1）；`bin\crew-platform.exe` 已更新且 `dist\CrewPlatform.zip`（62.9 MB）已用最新 exe + wireguard 重新打包。
7. 演示环境（lead）：停旧进程、清 `data\`/客户端运行数据，用新 `bin\crewserver.exe` 在 127.0.0.1:18080 重新启动（全新 DB，admin/Crew-Admin-2026）；用 `dist\CrewPlatform\crew-platform.exe`（打包产物）加 `CREW_SERVER_URL=http://127.0.0.1:18080` 启动并截图确认新登录页（已清 WebView 旧会话，无残留 toast）。

### 9.3 v3 仍未验证（重点；见 VERIFICATION_CHECKLIST H 节）

- **Windows Server 一键脚本未在 106.54.223.171 真机运行**：内置 `wireguard.exe /installtunnelservice` 建 `WireGuardTunnel$wg0`、计划任务开机自启、防火墙规则、IP 转发/`IPEnableRouter`、云安全组放行、云服务器上 WireGuard 隧道与 peer 互通（尤其 Windows 作为 hub 的 peer↔peer 转发）均未实测。
- **客户端真实 VPN 隧道/UAC 成功路径未验证**（最大缺口）：非管理员会话且 UAC 安全桌面无法自动化。已验证 UAC 触发、取消/失败 → 确认框、不连 VPN 启动；**未验证** UAC 点「是」后 `Start-Process -Wait` 成功、`/installtunnelservice` 真建 `WireGuardTunnel$<peerId>` RUNNING、自动连接成功→启动、退出后真正自动断开+toast、手动连接启动不断开、VPN 页进入自动连接、撤销重置/复制/导出按钮、断开时 UAC 取消分支。建议在管理员会话验收自动与手动流程各一次（管理员运行客户端可免 UAC）。
- **真实游戏**（非夹具）的添加并发布→朋友拖入→启动→经 VPN 联机仍未验证；真实 GBE loader/overlay 同 v1。
- 内置 `wireguard.exe` 是官方 WireGuard for Windows v1.1（从 npm 包内附官方分发提取，非直接来自 wireguard.com——本机访问 download.wireguard.com 超时）；`wintun.dll` 随包附带；许可/来源已放置 `NOTICE.txt` 与 LICENSE 文件；其真实建隧道行为未在本机执行。
- `go test -race` 未运行；真实 OS 拖放、tauri build/release、Docker/Caddy/systemd、Linux 一键脚本真实运行仍未验证（沿用 v1/v2）。

### 9.4 真机部署问题修复记录（2026-12-31 13:50–13:56）

1. 用户在 Windows Server 运行 `install-server.ps1` 报大量 PowerShell 解析错误（中文乱码、引号断行）：原因是脚本是 **UTF-8 无 BOM**，Windows PowerShell 5.1 按 ANIS/GBK 解析中文。修复：`install-server.ps1`/`uninstall-server.ps1` 改存 UTF-8 **带 BOM**；`package-server.ps1` 打包时强制 BOM；用 Windows PowerShell 5.1 解析器校验 + 5.1 实跑 `-SkipTask -SkipFirewall -SkipTunnel` 本地演练通过（commit 223e389）。解析失败不会执行任何安装动作。
2. 用户反馈「服务端的 VPN 似乎没有内置」，确认 `C:\CrewPlatform\server` 下没有 `wireguard\` 文件夹：旧版脚本只从同目录 `wireguard\` 复制，若只把 `install-server.ps1`+`crewserver.exe` 拷到服务器（没带 `wireguard\` 文件夹）脚本会在 WireGuard 步骤报错退出，VPN 不会配置。修复（本次）：**把 WireGuard 载荷（wireguard.exe + wintun.dll + licenses，zip 3.4MB → base64 4.6MB）内嵌进 install-server.ps1**（`scripts/package-server.ps1` 打包时自动注入；同目录若存在 `wireguard\` 则优先使用它，否则从脚本内嵌载荷解压）。这样服务器上只需要 `install-server.ps1` + `crewserver.exe` 两个文件。已验证：新 `dist\ServerOneclick.zip`（16.9MB）内 `install-server.ps1`（4.59MB）带 UTF-8 BOM，Windows PowerShell 5.1 解析 OK（0.4s）；在只放这两个文件的干净目录用 Windows PowerShell 5.1 实跑（`-SkipTask -SkipFirewall -SkipTunnel`）→ 打印「已安装内置 WireGuard（脚本内嵌载荷）：...\server\wireguard\wireguard.exe」，解压出的 wireguard.exe 与 wintun.dll SHA-256 与 `bin\wireguard\` 一致，生成的 `crewserver.env` 含 `CREW_VPN_SERVER_PUBLIC_KEY`/`CREW_WG_AUTO_SYNC=1`/`CREW_WG_SYNC_MODE=service`/`CREW_WG_CONFIG`/`CREW_WG_WIREGUARD_EXE`。同步更新 ONE_CLICK_SERVER.md 常见问题。真实隧道服务/WireGuard 运行时行为仍待服务器真机确认（H 节）。

### 9.5 服务器真机第二次运行与 v3.1 修复（2026-12-31 03:03 → 2027-01-01 03:25）

真机现象（用户截图/输出）：
- 第二次运行（03:03，脚本 02:58/03:0x）：`已安装内置 WireGuard（同目录组件）`、生成 WG 密钥、IP 转发/防火墙成功；但 `[warn] 安装 WireGuard 隧道服务失败: ... The specified service does not exist as an installed service.` 与 `[warn] 计划任务/启动失败: 错误: 系统找不到指定的文件。` → 健康检查失败。
- 第三次运行（03:11，脚本含管理器/计划任务修复）：出现 WireGuard GUI 窗口 + 错误弹窗 `The specified service does not exist as an installed service.`。

根因（查证 wireguard-windows 源码 main.go / manager/install.go / tunnel/service.go）：
1. **WireGuard 管理器服务缺失**：干净 Windows 上 `/installtunnelservice` 会直接经 SCM 打开/创建 `WireGuardTunnel$<name>` 并 `Start`（不依赖 manager IPC），但先决条件是 `WireGuardManager` 已安装：`wireguard.exe /installmanagerservice` 创建 `WireGuardManager` 服务（指向该 wireguard.exe 绝对路径 + `/managerservice`，开机自启）并启动；manager 启动会在登录会话中拉起 WireGuard GUI（正常现象）；`/installmanagerservice` 的 CLI 进程等 UI 出现后退出。`/uninstallmanagerservice` 可卸载。
2. **弹窗来自对不存在隧道的 `/uninstalltunnelservice`**：wireguard.exe 是 GUI 子系统，CLI 出错 `fatal(err)` 弹模态 MessageBox；旧脚本/旧服务端同步在安装前无条件 `/uninstalltunnelservice wg0`，在服务不存在（1060）或已停止时弹框；在 SYSTEM/session 0 后台还可能导致进程阻塞（服务端 `exec.Command` 无超时会卡住 `wgMu`）。
3. **schtasks 引号问题**：`schtasks /Create /TR "cmd.exe /c \"...\""` 在 Windows PowerShell 5.1 下内嵌引号被拆坏 → “系统找不到指定的文件”。改用 ScheduledTasks 模块 cmdlet。
4. **用户重跑后「密码不正确」**：lead 在回复中从低分辨率截图**转抄管理员密码错误**（实际密码以服务器 `C:\CrewPlatform\server\crewserver.env` 的 `CREW_ADMIN_PASSWORD` 为准，或删除 `data\crew.db` 后用 `-AdminPassword` 重跑重置）。属沟通失误，非程序缺陷；已在回复中说明读取/重置方法。

修复与验证（本段）：
- **install-server.ps1**：先确保 `WireGuardManager` Running（`Start-Process wireguard.exe /installmanagerservice` → 轮询 20s）再装隧道；清理旧隧道改用 `sc.exe stop` + `sc.exe delete`（仅当 `Get-Service WireGuardTunnel$wg0` 存在；不调用 `/uninstalltunnelservice`、不弹框）+ 轮询消失；计划任务改用 `New-ScheduledTaskAction/Trigger/Principal/Settings`（`-ExecutionTimeLimit ([TimeSpan]::Zero)` → PT0S，无超时）+ `Register-ScheduledTask` + `Start-ScheduledTask`，失败回退 `schtasks /TR <runCmd>`；健康检查抽成 `Wait-CrewHealth`；摘要新增「WireGuard 隧道服务：已运行/未运行」；`-SkipTunnel` 调试开关。在 Windows PowerShell 5.1 验证：语法 OK、ScheduledTasks 参数构造 OK、干净目录内嵌 WireGuard 解压/env 生成 OK。`docs/ONE_CLICK_SERVER.md` 更新脚本说明/日常管理/常见问题。
- **服务端 v3.1（server-dev task-11）**：`internal/server/wgsync.go` service 模式不再调用 `/uninstalltunnelservice`，改为 `sc.exe query WireGuardTunnel$<iface>` → 存在则 `sc.exe stop`（忽略失败）→ `sc.exe delete`（忽略失败）→ 轮询 query（400ms、上限 10s）直到消失 → `wireguard.exe /installtunnelservice <conf>`；全部外部命令加 context 超时（sc 每次 10s、install 45s、Cmd.WaitDelay 2s），超时 kill 并 WARN；失败只 WARN/DEBUG 不影响 API；wg 模式（Linux）未改；新增测试缝（未导出 `wgScExe`/时长），用测试二进制自充当假 `sc.exe`（TestMain）验证调用序列/stop-delete 失败/轮询超时/三类命令超时与恢复。`go test ./... -count=1` 全绿（cmd/crewserver + internal/server 顶层 78 PASS + 22 子测试，0 skip）；重建 `bin\crewserver.exe`（12,079,616 B）、`bin\crewserver-linux-amd64`（11,972,768 B）。真实二进制冒烟（真实 sc.exe 的 1060 分支 + 假 wireguard.cmd）：服务不存在时只调一次 `/installtunnelservice <conf>`（无 uninstall/stop/delete）；install 失败只 WARN 且 API 正常。
- **客户端 v3.1（client-dev task-10）**：`src-tauri/src/vpn.rs` 在 `vpn_connect` 前确保 `WireGuardManager`：已 Running → 原流程；否则先直连 `sc start`/`wireguard.exe /installmanagerservice`（管理员运行客户端时生效），不成功则**一次 UAC 合并脚本**（写成 UTF-8 BOM 的临时 .ps1，经 `Start-Process powershell -Verb RunAs -PassThru -Wait` 提权）：`/installmanagerservice` → 等 `WireGuardManager` Running（≤30s）→ 仅当隧道服务存在才 `/uninstalltunnelservice <peer>`（避免对不存在服务弹框）→ `/installtunnelservice <conf>` → 回传退出码；失败错误码 `vpn_manager_install_failed:` / 保留 `vpn_elevation_*` / `vpn_connect_failed:`；`vpn_disconnect` 隧道存在但管理器未运行 → `vpn_manager_missing:`；无隧道 → 直接成功不碰管理器；`wireguard_status` 新增 `managerActive`，状态文案说明首次连接会自动安装管理器；前端 `friendlyVpnError` 增加 `manager_install_failed|manager_missing` 前缀处理。6 个 Rust 单测（引号转义/提权脚本内容与顺序/退出码）+ `npm test` 128 passed；`cargo build --features custom-protocol` 通过；`bin\crew-platform.exe` 更新（14,906,368 B @ 03:13:44）；`CREW_CLIENT_SELFTEST=1` → SELFTEST_OK（含 managerActive 观测、无隧道 disconnect no-op、状态文案；selftest 不调用任何会改系统服务的 wireguard 参数）。README 两份更新。
- **打包（lead）**：`dist\ServerOneclick.zip` 重新打包（含新 `install-server.ps1`（内嵌 WG、manager、sc 清理、ScheduledTasks、BOM）+ 新 `crewserver.exe` + `wireguard\`；03:25 左右）；`dist\CrewPlatform.zip` 重新打包（62.9 MB，含 v3.1 客户端 exe + wireguard + gbe；03:14）。

**仍未在真机验证（需用户在 106.54.223.171 确认）**：真实 `wireguard.exe /installmanagerservice` 注册/启动 WireGuardManager 并成功 `WireGuardTunnel$wg0` Running；真实 `sc.exe stop/delete` + 轮询 + install 的运行时同步；ScheduledTasks 注册/启动/重启后自启；客户端在干净电脑上的管理器自动安装/UAC 合并脚本/真实隧道连通与断开。另：真实密码需以服务器 env 为准（lead 转抄错误已说明）。

### 9.6 重跑脚本遇到「wireguard.exe 正由另一进程使用」（2027-01-01 16:32）

用户第四次在服务器运行新脚本（整包解压到 ServerOneclick，含 `wireguard\` 文件夹）：`[crew] 已安装 C:\CrewPlatform\server\crewserver.exe` 后，`Copy-Item $wgSrc $wgDstExe -Force`（内嵌脚本第 1347 行）报 `文件"C:\CrewPlatform\server\wireguard\wireguard.exe"正由另一进程使用，因此该进程无法访问此文件` —— 上一次运行（03:11）已装好并启动 `WireGuardManager`（及/或隧道服务/GUI 进程），正占用已安装的 `C:\CrewPlatform\server\wireguard\wireguard.exe`；重跑脚本又试图用同目录 `wireguard\` 源文件覆盖它，Copy-Item 抛出终止错误导致脚本中断（env/任务等后续步骤未执行）。**也说明服务器的 WireGuardManager 已成功安装并在运行（好消息）**。**修复**：脚本复制 WireGuard 时：源与目标同路径 → 跳过；目标已存在但被占用（Copy-Item 失败）→ `[warn] 保留现有已安装版本` 并继续；其余 wintun/license 文件逐个 try/catch；内嵌载荷解压同样对被占用且已存在的文件保留现有版本。已用 Windows PowerShell 5.1 + 锁定目标 wireguard.exe（FileStream 独占）本地模拟验证：输出 `[warn] 目标 wireguard.exe 正在被 WireGuard 服务占用，保留现有已安装版本` 后正常继续，生成 env/wg0.conf/管理脚本。重建 `dist\ServerOneclick.zip`（11.9 MB，16:32）；更新 ONE_CLICK_SERVER.md 常见问题；提交 3c63470。

### 9.7 服务器第五次运行（16:37）：平台已启动；WireGuard 隧道仍未起来 + 两处脚本 bug 修复

用户第五次运行按 16:32 zip（`install-server.ps1` 含 in-use 容错）的输出：
- `[crew] 已安装 crewserver.exe`；`[warn] 目标 wireguard.exe 正在被 WireGuard 服务占用，保留现有已安装版本…`（in-use 容错生效）；`已生成 WireGuard 服务端密钥，公钥: bXw/…`；`WireGuard 管理器服务已在运行（WireGuardManager）`（真机确认管理器安装/运行成功！）；`安装 WireGuard 隧道服务…` 后 **`[warn] WireGuard 隧道服务未确认运行（WireGuardTunnel$wg0）`**；防火墙/转发 OK；`[warn] 计划任务/启动失败: 错误: 没有找到进程 "crewserver.exe"` → `[crew] 已通过 schtasks 回退注册并启动计划任务 CrewPlatformServer`；健康检查通过 → **`Crew Platform 服务端已启动`**（平台已在跑）。
- **Bug A（key 重用失效）**：重跑时 `已生成 WireGuard 服务端密钥` 而不是保留——原代码查 env 用的键名写成 `CREW_WG_SERVER_PUBLIC_KEY`（实际写入 env 的是 `CREW_VPN_SERVER_PUBLIC_KEY`），导致 pub 取不到 → 重新 keygen（会作废已发客户端配置；目前还没有客户端）。修复：改用 `CREW_VPN_SERVER_PUBLIC_KEY`，并打印 `已保留现有 WireGuard 服务端密钥（公钥: …）`。本地 PS5.1 二次运行验证：第二次输出「已保留…」且公钥/管理员密码与第一次一致。
- **Bug B（ScheduledTasks 路径被打断）**：`& taskkill /IM crewserver.exe /F 2>$null | Out-Null` 在没有 crewserver 进程时往 stderr 写「错误: 没有找到进程…」，PS5.1 + `$ErrorActionPreference='Stop'` 把它变成终止错误 → 外层 catch → 回退 `schtasks /Create /TR <runCmd>`（成功注册并启动，所以平台能起来）。修复：改用 `Start-Process taskkill.exe -ArgumentList '/IM','crewserver.exe','/F' -WindowStyle Hidden -Wait -ErrorAction SilentlyContinue`，不再打断 ScheduledTasks 正常路径。
- **隧道仍未说明原因**：管理器 Running；`/installtunnelservice C:\CrewPlatform\server\wg0.conf` 后 15s 内 `WireGuardTunnel$wg0` 未 Running。可能：wireguard.exe 自身失败弹框（npm 版为未签名构建「未签名版本，禁用自动更新」，其内嵌 WireGuardNT 驱动可能无法在 Server 加载）、服务已建但启动失败、或耗时>15s。脚本改进：`Start-Process -PassThru` 捕获退出码；轮询延长到 20s；失败时 warn 附带「wireguard.exe 退出码/仍在运行(可能弹框)；服务存在但状态 X/不存在」，提示手动 `/installtunnelservice` 并反馈弹框文字。已请用户：手动运行 `wireguard.exe /installtunnelservice "C:\CrewPlatform\server\wg0.conf"`（观察是否弹窗/文字）、`Get-Service 'WireGuardTunnel$wg0'`、`sc query 'WireGuardTunnel$wg0'`、系统事件日志查 WireGuard/SCM 记录，把结果/弹窗发我以定位（若为驱动签名/加载类错误，下一步改用官方签名的 WireGuard for Windows——可让服务器自己试访问 download.wireguard.com；客户端侧同理需换签名版或改为用户态方案）。
- 重建 `dist\ServerOneclick.zip`（11.9 MB，16:38），提交 `ed1c86c`；`dist\CrewPlatform.zip`（03:14 的 v3.1 客户端）不变。**服务端真机已确认：manager 服务安装/运行 OK；平台计划任务（schtasks 回退）/健康检查 OK；隧道启动待诊断。**

### 9.8 隧道启动失败根因（2027-01-01 16:40 用户诊断）：wg0.conf 被重跑脚本写坏

用户按 16:40 诊断命令给出：
- `sc query "WireGuardTunnel$wg0"`：`STATE 1 STOPPED`，`WIN32_EXIT_CODE: 1066 (0x42a)`，`SERVICE_EXIT_CODE: 2 (0x2)`；
- 事件日志：`Service Control Manager 7024: WireGuard Tunnel: wg0 服务由于下列服务特定错误而终止: 系统找不到指定的文件。`；`7045` 显示服务文件名为 `C:\CrewPlatform\server\wireguard\wireguard.exe /tunnelservice C:\CrewPlatform\server\wg0.conf`；`7036` 停止；16:35 也有同样 7024。
- 对照 wireguard-windows 源码 `services/errors.go`：服务特定错误码 **2 = ErrorLoadConfiguration（Unable to load configuration from path）**；即隧道服务启动时**加载 wg0.conf 失败**（不是驱动签名/未签名问题）。`7024` 的“系统找不到指定的文件”只是 SCM 把服务特定码 2 当 Win32 错误 2 显示的文字。

**根因**：install-server.ps1 写 wg0.conf 时，重跑保留 `[Peer]` 段用的是 `$oldWgConf.IndexOf('[Peer]')` 全文查找；而脚本自己的头部注释 `# Generated by ...; [Peer] sections are maintained by crewserver ...` 里就包含 `[Peer]` 字样！于是**每次重跑**都把旧配置从注释里的 `[Peer]` 起整段拼到新 `[Interface]` 后面：生成两个 `[Interface]` + 旧注释尾巴的非法 `wg0.conf`（本地复现：第一行后出现 `[Peer] sections are maintained...` + 第二个 `[Interface]`）。首次生成（03:03）是正常的；**03:11 的重跑开始就写坏了**，所以之后一直 ErrorLoadConfiguration。`crewserver` 的 `renderWireGuardServerConfig` 是逐行判断 `trimmed == "[Peer]"`，不会修掉重复的 `[Interface]`（它会原样保留 base），因此错误一直保留。**说明之前的「驱动签名」猜测排除。**
- **修复**：
  1. 头部注释去掉方括号：`# Generated by Crew Platform one-click server install. Peer sections are maintained by crewserver (CREW_WG_AUTO_SYNC).`
  2. 保留 peer 改为**逐行查找恰好等于 `[Peer]` 的行**，从该行起到结尾收集（忽略注释中的 `[Peer]`、不接受 `[peer]` 错拼；`crewserver` 写出的 peer 段以 `[Peer]` 开头且位于文件末尾）。旧的损坏文件在本步会被自动重建修复：仍从第一处 `PrivateKey =` 取回私钥、从第一处真正的 `[Peer]` 行保留真实 peer，重新生成唯一 `[Interface]` 的新配置。
  3. 写完后自检 `[Interface]` 段数必须为 1，否则 warn。
- **验证**（Windows PowerShell 5.1，本地）：模拟服务器现状（两个 `[Interface]` + 旧注释尾巴 + 一个真实 `[Peer]` alice）运行新脚本 → 生成 `[# new header]/[Interface]/Address/ListenPort/PrivateKey/[Peer]` 唯一 Interface + 保留 alice peer + 私钥与 env 公钥一致；输出 `已保留现有 WireGuard 服务端密钥`，无 warn。py。
- 重建 `dist\ServerOneclick.zip`（11.9 MB，2027-01-01 17:0x，含 9.7+9.8 全部修复）；`dist\CrewPlatform.zip` 不变。**下一步：用户在服务器用新 zip 的 install-server.ps1 重跑 → 预期 `WireGuard 隧道服务已运行：WireGuardTunnel$wg0`；真机隧道/peer/客户端联机仍待验证。**

### 9.9 远程直连服务器修复并真机验证（2027-01-01 16:42–17:00）

用户授权通过远程管理在服务器上直接修复并验证（管理员凭据与远程管理细节不公开）。`.tools/` 下为 gitignored 的临时辅助脚本，未入库。

**远程确认根因**：`C:\CrewPlatform\server\wg0.conf` 已有 **4 个重复的 `[Interface]` 段** + 旧注释碎片（完全符合 9.8 的 `IndexOf('[Peer]')` 注释子串 bug）；`WireGuardTunnel$wg0` 仍 STOPPED。另发现服务器当前 `crewserver.exe` 是 **12/31 03:05 的旧版（18,079,744 B，无 v3.1 的 sc/timeout 加固）**，之前几次只更新了脚本、没换 exe。

**远程执行**（上传 + 运行）：
1. 上传 `dist\ServerOneclick\install-server.ps1`（v11，16:47 构建，内嵌 WG + 9.6–9.8 修复 + step 0 停旧任务/杀旧 crewserver 释放文件锁）与 `dist\ServerOneclick\crewserver.exe`（12,079,616 B，v3.1 加固版）到 `C:\Users\Administrator\Desktop\ServerOneclick\`（SHA-256 校验一致）。
2. 远程运行 `install-server.ps1`（远程 PowerShell，输出正常）：
   - `已安装 C:\CrewPlatform\server\crewserver.exe`（停旧后覆盖成功；服务端 exe hash 变为 `016DFDC26149427FE7D77F5DE9C62BE8E070FB38460A9E1891FB67F6C3F5511B`，与桌面副本一致）
   - `[warn] 目标 wireguard.exe 正在被 WireGuard 服务占用，保留现有已安装版本`（预期、旧 in-use 容错生效）
   - `已保留现有 WireGuard 服务端密钥（公钥: bxw/GLc9JBQl6DiW0zJcv4LJXLh4yzdAyln9MBXdblw=）`（key 保留修复生效；此前每次重跑都会换 key）
   - `WireGuard 管理器服务已在运行（WireGuardManager）`
   - **`WireGuard 隧道服务已运行：WireGuardTunnel$wg0`**（wg0.conf 自动重建修复后首次成功！）
   - `已开启 IP 转发` / 防火墙 3 条规则重新放行
   - `已注册并启动计划任务 CrewPlatformServer`（**ScheduledTasks 正常路径成功**，不再走 schtasks 回退）
   - `Crew Platform 服务端已启动`；摘要 `WireGuard 隧道服务 : 已运行（WireGuardTunnel$wg0）`；healthz `{"status":"ok"}`。
3. 远程状态核对：`WireGuardManager` Running、`WireGuardTunnel$wg0` Running；`wg0.conf` 只有一个 `[Interface]`（修复生效，无注释碎片）；任务 `Trigger=Boot, Action=cmd.exe /c "C:\CrewPlatform\server\run-crewserver.cmd", WorkingDir=C:\CrewPlatform\server, User=SYSTEM, RunLevel=Highest, ExecutionTimeLimit=PT0S, RestartCount=3, MultipleInstances=IgnoreNew, RunOnlyIfIdle=False, DisallowStartIfOnBatteries=False`，State=Running；`schtasks /Query` exit 0；`crewserver` pid 6512 从 16:49:36 运行；监听 TCP 18080 (0.0.0.0/[::]) 与 UDP 51820（pid 11072=隧道服务）；防火墙规则 3 条 Enabled。
4. **真实 API 运行时 peer 同步验证**（本机 Python requests 访问 `http://106.54.223.171:18080`，admin 密码从服务器 env 读取，不打印）：
   - `POST /api/v1/auth/login` → 200 `{token, expiresAt, user}`（也验证了管理员密码/env 完全正确；密码为 20 位，lead 之前从截图抄错）。
   - `POST /api/v1/vpn/peers`（随机 32 字节合法公钥，label=crew-e2e-test）→ 201，`allowedIp=10.66.0.2`；4 s 后：`wg0.conf` 出现 `[Peer]/PublicKey=<测试公钥>/AllowedIPs=10.66.0.2/32`；`WireGuardTunnel$wg0` 仍 **Running**；日志 `WireGuard 自动同步完成（service 模式） reason=peer-create`，**无 WARN**（真实 `sc.exe stop/delete`+轮询+`wireguard.exe /installtunnelservice` 全流程成功）。
   - `DELETE /api/v1/vpn/peers/{id}` → 204；4 s 后：`wg0.conf` 的 `[Peer]` 数=0；隧道仍 Running；日志 `reason=peer-revoke`，无 WARN。测试 peer 已清理（服务器无残留 peer）。
5. **IP 转发修复**：`Get-NetIPInterface -AddressFamily IPv4` 发现 wg0/以太网等接口 Forwarding 全部 Disabled（`IPEnableRouter=1` 需重启才生效，netsh global 不会立即使接口转发）。已远程 `Set-NetIPInterface -Forwarding Enabled`（wg0 与以太网立即 Enabled）；并更新 `install-server.ps1` 第 8 步加入按接口立即启用转发（`Get-NetIPInterface -AddressFamily IPv4 | ForEach { Set-NetIPInterface -InterfaceIndex ... -Forwarding Enabled }`），重建 v12（16:5x，11.9 MB）并再次上传到服务器桌面（hash OK）。**VPN 内两台客户端经服务器互访所需的转发现在立即生效且持久（wg0 接口转发随 `Set-NetIPInterface` 写入注册表）。**

**状态**：服务器端一键安装、管理服务、隧道服务、计划任务、健康检查、真实 peer 增删同步、防火墙、转发 —— **全部真机验证通过**。服务端 WG 公钥 `bxw/GLc9JBQl6DiW0zJcv4LJXLh4yzdAyln9MBXdblw=`，WG 端点 `106.54.223.171:51820`，平台 `http://106.54.223.171:18080/`，管理员 `admin`（密码在服务器 `crewserver.env` 的 `CREW_ADMIN_PASSWORD`）。服务器桌面的 `ServerOneclick\` 已是最新 `install-server.ps1`(v12 内嵌) + `crewserver.exe`(v3.1)；`C:\CrewPlatform\server\` 为最新运行状态。

**仍未验证（客户端侧）**：干净客户端首次连接（自动装 WireGuardManager + 合并 UAC 脚本）→ 隧道 Running 并真正握手（`wg show`/ping 10.66.0.1）；两台客户端 VPN 内互 ping/游戏联机；客户端自动断开；服务器重启后自启（H9）；真实游戏拖入→启动→联机。**安全提醒**：部署时请使用强管理员密码，并把远程管理端口（如 WinRM 5985）限制为只对可信来源开放。

### 9.10 客户端真机首次测试：管理器自动安装成功；暴露「Tunnel name is not valid」（v3.2 修复）

用户在本机（开发机，之前无 WireGuard 服务）运行 `dist\CrewPlatform\crew-platform.exe`（v3.1 客户端）点「启动」后，客户端弹出 WireGuard 错误框 **`Tunnel name is not valid`**（16:56 截图）。检查本机发现：`WireGuardManager` 服务已存在且 Running，PathName = `D:\AgentProject\steamlike\dist\CrewPlatform\wireguard\wireguard.exe /managerservice` —— **说明 v3.1 客户端的「首次连接自动安装 WireGuardManager」在干净机器上真实验证成功**（管理器路径/服务均为客户端自动创建；路径在 dist 下也说明用户是从 `dist\CrewPlatform` 运行客户端、且 `package-client.ps1` 因服务占用该 wireguard.exe 而无法删除旧目录）。次生问题：`package-client.ps1` 的 `Remove-Item Dist\CrewPlatform` 被占用文件拒绝 → 已改为**先在新 staging 目录组装 + 打 zip，再 robocopy 覆盖 dist 目录（占用文件保留并 warn）**；`dist\CrewPlatform.zip` 内 exe 已是新构建（hash 校验一致），`dist\CrewPlatform\` 因正在运行的客户端/服务锁定仍是旧 exe（需关闭客户端后重跑或解压新 zip）。

**根因**：客户端把服务端发放的 36 字符 UUID（peerId）直接用作 WireGuard 配置文件名与隧道名（`<peerId>.conf`、`WireGuardTunnel$<peerId>`、`/uninstalltunnelservice <peerId>`）；wireguard-windows 的 `conf.TunnelNameIsValid` 只允许 `^[a-zA-Z0-9_=+.-]{1,32}$`（且禁止 Windows 保留设备名），36 > 32 → `/installtunnelservice` 在 `conf.NameFromPath` 阶段报 "Tunnel name is not valid"（MessageBox，来自管理器已启动后的直连/UAC 调用）。服务器端不受影响（接口名 `wg0` 3 字符）。

**修复（v3.2，client/src-tauri/src/vpn.rs）**：新增 `wg_tunnel_name(peer_id)`：已是合法隧道名（≤32、字母数字/_=+.-、非保留名、不以 . 开头/结尾）→ 原样；否则去连字符（UUID `550e8400-e29b-41d4-a716-446655440000` → `550e8400e29b41d4a716446655440000` 32 位）；仍超长 → 取前 32 个合法字符；空 → `crew`；Windows 保留名（CON/PRN/AUX/NUL/COM1-9/LPT1-9，按 '.' 前 stem 大小写不敏感）→ 前缀 `wg-`。`conf_path`（`vpn/<tunnelName>.conf`）、`tunnel_service_name`（`WireGuardTunnel$<tunnelName>`）、`build_manager_tunnel_script` 的 `/uninstalltunnelservice <tunnelName>`、`connect()` 的 stale 清理参数、`disconnect()` 的 `/uninstalltunnelservice` 参数、`wireguard_status.tunnelName` 与提示文案、导出文件名均改用该隧道名；`selftest-peer` 等合法短 id 不变（selftest 期望仍为 `selftest-peer.conf`）。新增 2 个 Rust 单测（UUID 映射/保留名/截断；UUID 的提权脚本断言），`cargo test` 8 passed；`cargo build --features custom-protocol` → `bin\crew-platform.exe` 14,916,608 B @ 16:59:44；`CREW_CLIENT_SELFTEST=1` → SELFTEST_OK（并观测到本机 `managerActive=true`）；重新打包 `dist\CrewPlatform.zip`（62.9 MB，17:01，exe hash 与新构建一致）。文档：client/README.md、client/src-tauri/README.md、CONTRACT §8.7。
- **尚未验证**：v3.2 修复后本机客户端真正「一次 UAC → 隧道 `WireGuardTunnel$550e8400…` Running → 握手成功」；断开。用户在客户端里需关闭旧客户端进程后使用新 zip / 新 exe（旧 `dist\CrewPlatform\crew-platform.exe` 被占用未更新；zip 是新的）。**旧的 `<uuid>.conf` 可能留在 vpn 目录，无害。**
