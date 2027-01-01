# Phase 0 决策备忘录

- 日期：2026-12-30（夜间自动化开发轮次，02:20–03:40 左右，Asia/Shanghai）
- 输入：`SteamLike平台_项目计划书.md` v0.5、用户确认的决定（见下）、本轮实际开发与测试结果
- 结论一句话：**按计划书的自建轻量方案，MVP 的代码与自动化测试骨架已基本完成并可本机运行；真实 gbe_fork overlay、WireGuard 真机联机、真实游戏启动与公网部署尚未验证，不能当作「已通过 Phase 0」。** 需要你在真机按 `docs/VERIFICATION_CHECKLIST.md` 逐项验收。

---

## 1. 用户确认的决定（本轮开工前）

| 问题 | 决定 |
| --- | --- |
| VPN 选型 | 先做 **WireGuard**（平台管理 peer 元数据 + 生成客户端配置；客户端 MVP 导出 `.conf` / 调用本机 WireGuard 客户端，不内嵌 wireguard-go） |
| 服务端游戏清单 | **保留**轻量清单（游戏名/版本/manifest 字段/整包 SHA-256/分发说明；不存游戏文件） |
| 管理员添加游戏 | **后台粘贴 manifest + 哈希**（管理页表单；本期没有文件上传控件） |
| 游戏内覆盖层 | MVP 用 **GBE 自带 experimental overlay**（Shift+Tab）；**以后也要平台聊天进游戏内** → 本期只做架构预留，不实现 |
| 试点游戏/测试数据 | **先用合成测试夹具**开发；如有必要可把真实 Meltdown Crew 复制进工作区（**本轮未复制、未修改**真实游戏目录） |
| 构建工具链 | 允许将 Go / Rust 便携工具链下载到工作区（已装 `.tools/go` Go 1.27.5、`.tools/cargo` Rust 1.101.0） |
| 会话权限 | 用户把本会话切到「完全权限」；审批禁用；只写 `D:\AgentProject\steamlike` 内文件 |

未在提问中列出、由本轮做出的假设（已写入 `docs/CONTRACT.md`，可按你的想法改）：
- 服务端默认部署目标：Linux x64 + Docker Compose + Caddy HTTPS；管理后台保护 = admin 角色 + 可选 `CREW_ADMIN_ALLOW_CIDRS` IP 白名单；**2FA 未实现**。
- 引导管理员：环境变量提供用户名/密码；未设密码则随机生成并只打印一次。
- 客户端默认库目录 `%LOCALAPPDATA%/CrewPlatform/Games`。
- `crew-compat` 与 CrewPack Builder 用 **Go** 实现（计划书表格写的是 Rust CLI；Go 单二进制、共享 CrewPack 库、便于测试，客户端以子进程调用）。这是对计划书技术选型的一处偏差，功能契约不变；若坚持 Rust 实现需要重写这两个 CLI（不影响服务端/客户端接口）。
- 管理后台的「上传 manifest」实现为**粘贴 JSON 文本**；如需要上传 `.json` 文件按钮，属小改动（Phase 1）。

---

## 2. 本轮交付物清单

| 交付物 | 位置 | 状态（本机自动化验证） |
| --- | --- | --- |
| Go 服务端（REST + WS + SQLite + 引导管理员 + 无注册 + 登录/消息限流 + 清单 + VPN peer + 管理接口） | `cmd/crewserver`、`internal/server` | 构建/测试通过（详见 §4） |
| 嵌入式 Web 聊天/管理页（原生 JS/CSS，无构建） | `server/web`（`go:embed`） | 服务端测试 + 浏览器 E2E（Edge headless）通过 |
| 服务端部署样例 | `deploy/server/`（Dockerfile、compose、Caddyfile.example、systemd、.env.example） | 文件已生成、Linux 交叉编译通过；**未在 Docker/Caddy/systemd 上实际运行** |
| CrewPack v1 库 + `crewpack` CLI（build/inspect/verify/extract，安全解压） | `internal/crewpack`、`cmd/crewpack`，规范 `docs/CREWPACK_SPEC.md` | 测试通过（恶意 zip/路径穿越/炸弹/重复名等）；夹具 + 真实 GBE 文件级冒烟通过 |
| `crew-compat` GBE 安装器（install/verify/repair/uninstall/status/launch-info；regular + steamclient 两种模式） | `internal/compat`、`cmd/crew-compat`，说明 `docs/GBE_COMPAT.md` | 测试通过；夹具与真实 `release-2026_09_27` 载荷的文件级往返通过 |
| Tauri 2 + React + TS 客户端（登录/聊天/游戏库/GBE 状态与操作/启动/VPN 配置/设置/管理只读） | `client/`，说明 `client/README.md` | 前端 71 单测 + 类型检查/构建通过；Rust `cargo check`、`cargo build --features custom-protocol` 通过；无窗口自测与真实 Tauri 窗口（截图）通过 |
| 合成测试夹具 | `testdata/crewpack/sample-game`、`testdata/gbe/fixture-gbe-2026_09_27` | 已入库（明确标注为夹具，不是真实 GBE） |
| 上游资料与部署/验证文档 | `docs/GBE_UPSTREAM_NOTES.md`、`docs/CONTRACT.md`、`docs/DEPLOYMENT.md`、`docs/VERIFICATION_CHECKLIST.md`、`docs/PROGRESS_LOG.md` | 已写；真机步骤未执行 |
| 工具脚本 | `scripts/env.ps1`（加载便携 Go/Rust/缓存）、`scripts/fetch-gbe.ps1`（下载+校验+解压上游 GBE 到载荷目录） | `fetch-gbe.ps1` 已实际运行成功（经 ghproxy.net 镜像，SHA-256 校验通过） |
| 独立 QA 报告与冒烟脚本 | `docs/QA_REPORT.md`、`scripts/smoke.ps1` | 见 QA 报告（本轮末生成） |

---

## 3. 关键发现：gbe_fork `release-2026_09_27` 的真实结构（已解压核对）

- 已成功取得官方 `emu-win-release-vs22.7z`（13,455,496 字节，SHA-256 `300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85`；本机 GitHub 直连下载 401，经 `ghproxy.net` 镜像下载成功）并解压核对：
  - **`regular/x64/steam_api64.dll`**：常规替换版（只替换 `steam_api64.dll`）。
  - **`experimental/x64/steam_api64.dll` + `steamclient64.dll`**：experimental（LAN-only 屏蔽 + CPY 特性），**不是** overlay 版。
  - **`steamclient_experimental/`**：`steamclient.dll`、`steamclient64.dll`、`GameOverlayRenderer.dll`、`GameOverlayRenderer64.dll`、`steamclient_loader_x64.exe`/`_x86.exe`、`ColdClientLoader.ini`、`extra_dlls/steamclient_extra_x64.dll` 等 —— **overlay 与 Shift+Tab 只在这一套 steamclient 模式（ColdClientLoader）里**；README 称把配置 `steam_settings/` 放在 `steamclient(64).dll` 旁、保留原 `steam_api(64).dll`、用 loader 启动。
  - `tools/generate_interfaces`、`tools/lobby_connect`、`steam_settings.EXAMPLE/`、`steam_old_lib/Steam.dll`、文档/CREDITS 等。
- 上游配置目录是 `steam_settings/`（不是 TDTD 的 `tdtd/`）：`steam_appid.txt`、`configs.main.ini`（`[main::connectivity] disable_lan_only=0/disable_networking=0/offline=0/listen_port=47584`）、`configs.user.ini`（`account_name`/`language`）、`configs.overlay.ini`（`[overlay::general] enable_experimental_overlay=1`、`[overlay::hotkeys] key_combo=shift + tab`）、`supported_languages.txt`、`fonts/`。
- 对该发现的落地：
  1. `crew-compat` 实现两种安装模式：`regular`（覆盖 `steam_api64.dll`、备份原文件、直接启动游戏 exe）与 `steamclient`（拷贝 steamclient/GameOverlayRenderer/loader，保留原 `steam_api64.dll`，生成 `ColdClientLoader.ini`，经 loader 启动）；`--overlay=true` 默认选 steamclient。
  2. 客户端 `game_launch` 先调用 `crew-compat launch-info`：`launchVia=loader` → 启动 `steamclient_loader_x64.exe`；`direct` → 按 manifest 启动。
  3. 文档 `docs/GBE_UPSTREAM_NOTES.md` 记录完整文件清单与出处，供 Phase 1 真机核对。
- **仍需真机确认**：真实游戏里 loader 注入是否正常、overlay 是否打开（Shift+Tab）、邀请/接受/通知/中文显示、是否崩溃、是否与 OnlineFix/StubDRM 残留冲突、LAN 发现是否依赖二层广播（见 VERIFICATION_CHECKLIST A、C 节）。

---

## 4. 本轮实际验证与未验证（摘要；最终以 `docs/PROGRESS_LOG.md` 与 `docs/QA_REPORT.md` 为准）

**已验证（本机 Windows 11/10 开发机，Chromium Edge 159、真实进程）**

1. Go：`go build ./...`、`go vet ./...` 通过；`go test ./... -count=1`：`internal/server`、`internal/crewpack`、`internal/compat`、`cmd/crewpack`、`cmd/crew-compat` 全 ok（无 skip）。`go test -race` 因本机无 gcc/cgo 未运行。
2. 服务端：`crewserver.exe` 真实进程冒烟（独立 DB/端口）：`/healthz`、无注册（404）、登录/me、聊天 POST/列表、管理建号、清单（合法+非法 manifest）、VPN peer（两种公钥编码/幂等/配置文本/撤销）、禁用用户→token 失效+peer 撤销、非管理员访问管理接口 403；服务端自带及 QA 的浏览器 E2E 覆盖 Web UI 登录/聊天/管理/XSS 文本化。
3. CrewPack：`crewpack` CLI 真实进程：build → verify → inspect → extract → 二次 extract 拒绝 → `--replace` 成功；恶意 zip 用例（zip slip、绝对路径、保留名、ADS、重复名、符号链接、炸弹、坏哈希等）在单元测试中被拒；参数 flags 与 zip 位置参数可任意先后（两种顺序输出一致，已实测）。
4. crew-compat：夹具载荷与**真实上游 release 载荷**（`--gbe-dir .tools/research/gbe-win-release-vs22/release`，文件级）在夹具游戏上：`install --overlay=true` → mode=steamclient/launchVia=loader、原 steam_api64.dll 哈希不变、生成 ColdClientLoader.ini 与 steam_settings（overlay=1、shift+tab、listen_port=47584 等）；`verify` ok；`launch-info` 返回 loader；`uninstall` 后目录回到初始快照；`--mode regular` 替换 steam_api64.dll 并备份，`uninstall` 恢复原文件；`repair`、篡改后 verify 报问题等测试通过。
5. 客户端：`npm test` 71 passed（5 文件；联调文件 5 skipped）；`npm run build` 通过；`cargo check` 通过；`cargo build --features custom-protocol` 通过（debug exe 约 14 MB）；`CREW_CLIENT_SELFTEST=1` 无窗口端到端 SELFTEST_OK；真实 Tauri 窗口（独立 exe + 真实 crewserver + 真实 bin CLI + 夹具）登录→聊天（WS 在线/历史）→游戏库经 IPC 显示 GBE 状态（steamclient/loader）→校验→启动夹具假 exe 得到清晰中文错误；重启会话恢复；截图在 `client/docs/screenshots/`。客户端与服务端真实 API 联调测试 5/5 通过。
6. `scripts/fetch-gbe.ps1` 实测：官方直连失败 → 镜像成功 → SHA-256 校验通过 → 解压平铺到目标目录 → 必备文件检查通过。

**未验证（必须真机/真实环境确认，详见 `docs/VERIFICATION_CHECKLIST.md`）**

- 真实游戏（如 Meltdown Crew）中用上游 GBE `steamclient` 模式启动、Shift+Tab overlay、好友邀请/接受/通知/提示音/中文字体、被检测/崩溃、`auto_accept_invite.txt` 行为。
- WireGuard 服务端与两台 Windows 客户端互通、VPN 下 GBE 大厅/邀请联机、是否需要二层方案（ZeroTier/OpenVPN TAP）。
- 真实公网 Linux 服务器上的 Docker 构建/运行、Caddy 自动 HTTPS、systemd、防火墙、`CREW_ADMIN_ALLOW_CIDRS` 实际生效、备份恢复演练。
- 真实游戏打包 prepared/source CrewPack 并在另一台机器导入启动；真实大包性能/磁盘占用。
- 客户端 `tauri build` / NSIS 安装包 / release（LTO）构建；窗口内逐项点击的 UI（原生文件选择框、源目录导入表单、VPN 页全部按钮、设置保存、弹窗确认、管理页、退出登录）；`tauri dev`；非 Chromium 内核。
- `go test -race`；Docker/Compose 实际构建；Caddyfile/systemd 实际运行；真实 WireGuard for Windows 的 `/installtunnelservice` 与 UAC 行为。
- 真实 GBE release 的 `regular` 模式需要的 `steam_interfaces.txt`（`generate_interfaces` 未集成）；载荷中 `/experimental`（LAN-only/CPY）、`steam_old_lib`、`tools` 未纳入默认安装映射。

---

## 5. 服务端游戏清单：保留（定稿）

- 保留 `game_catalog` 轻量清单；管理员在 Web 后台粘贴 `manifestJson`（CrewPack `crewpack.json` 全文）与 `packageSha256`（整包 SHA-256）、`slug`（必须与 manifest 的 `gameId` 一致）、`title`、`latestVersion`、`distributionNote`。
- 服务端校验 manifest 基本结构（formatVersion=1、mode prepared/source、platform win64、gameId/title/version、launch.executable、files[].path 以 `game/` 开头且 sha256 为 64 hex）；也允许只登记名字/版本/哈希（manifest 留空）。
- 服务端**不存储游戏包、无上传/下载游戏接口**。

## 6. CrewPack v1：格式定稿

- 布局：zip 顶层 `crewpack.json` + `game/...`；`crewpack.json` 字段与校验规则见 `docs/CREWPACK_SPEC.md`（与本备忘录同日定稿）；整包 SHA-256 写入同目录 `<name>.sha256`（`64hex  <filename>`）或后台 `packageSha256`。
- 安全：拒绝路径穿越/绝对路径/盘符/反斜杠/ADS/保留名/符号链接等非常规条目/加密 zip/重复名/文件-目录冲突；限制条目数、单文件与总量大小、压缩比；解压到临时目录校验后原子落位；不执行包内脚本。
- CLI：`crewpack build|inspect|verify|extract`；flags 与位置参数顺序任意（已实现并测试）。

## 7. 试点游戏

- 计划书提到的 **Meltdown Crew**（AppId 4824220；Unreal 启动链 `MeltdownCrew\Binaries\Win64\MeltdownCrew-Win64-Shipping.exe`；本机 `D:\mystream\Meltdown Crew\Meltdown Crew` 现有包带 OnlineFix/StubDRM 相关文件，`局域网联机工具备份.zip` 是 TDTD 改版）**仅作只读参考**，本轮未复制、未修改、未启动。
- 注意：计划书要求只支持「合法拥有、能无 DRM 启动」的游戏且不内置 DRM 绕过；上游 GBE 与 OnlineFix/StubDRM 残留的兼容性未知；试点前请确认使用合法无 DRM 的测试版本，且不要混用 TDTD 的 `td.exe`/`tdtd/`。
- 本轮自动化全部使用合成夹具 `testdata/crewpack/sample-game` 与 `testdata/gbe/fixture-gbe-2026_09_27`（假 exe/DLL）。

## 8. Phase 1 任务拆分建议（按优先级）

**P0 — 真机闭环（必须先做，决定方案是否成立）**
1. 在能下载 GitHub release 的机器执行 `scripts/fetch-gbe.ps1`，核对 release 文件清单；用一份**合法无 DRM**的测试游戏副本按 VERIFICATION_CHECKLIST A 节验证 `crew-compat install --overlay=true` → 经 loader 启动 → Shift+Tab overlay → 两台机器邀请/接受/通知/中文显示；记录崩溃/兼容性。
2. 按 `deploy/wireguard/README.md` 搭 WireGuard 服务端 + 两台客户端，验证 GBE 联机；若大厅发现依赖二层广播，记录并评估 ZeroTier/OpenVPN TAP。
3. 真实游戏 `crewpack build`（prepared 与 source）→ 另一台机器客户端导入 → 启动成功；确认大包耗时。
4. 决定试点游戏与最终 GBE 构建（release 的 steamclient_experimental 还是自编译带 overlay 的版本）。

**P1 — MVP 上线补齐**
- 真实 Linux 服务器部署（Docker+Caddy+HTTPS+WireGuard+防火墙+备份），核对公网暴露清单。
- 管理后台：2FA（TOTP）、操作审计日志、管理员修改自己的密码、catalog 的 manifest 文件上传按钮（可选）、IP 白名单实测。
- 客户端：`tauri build`/NSIS 打包与随包分发 `crewpack.exe`/`crew-compat.exe`（sidecar 或安装脚本）、窗口内逐项 UI 验证、WireGuard 连接/断开的真机验证与 UAC 提示、GBE 载荷管理界面（目前需设置 gbeDir 或默认目录）。
- 服务端：`go test -race`（需 gcc 或 Linux CI）、Docker 构建 CI、`steam_interfaces.txt` 支持（regular 模式按需集成 `generate_interfaces`）。
- VPN：`vpn_peers` → `wg0.conf` 的手工同步脚本或管理端导出（当前需管理员手工写入并重载 WireGuard）。

**P2 — 后续版本（计划书「后续版本」+ 用户确认的「平台聊天进游戏内」）**
- 平台聊天/好友进游戏内：单独立项评估第二层 overlay 或修改 GBE overlay（本轮只在架构上保留：聊天走独立 WebSocket/HTTP，与 GBE overlay 解耦）。
- 好友/私聊/群聊、未读/已读、表情/图片、邀请卡片、好友正在玩加入。
- 客户端自动更新、崩溃日志、安装包签名；多版本/增量更新/签名校验；NAT 检测与中转；语音。

## 9. 风险与待确认项

| 风险/待确认 | 说明与建议 |
| --- | --- |
| GBE overlay 仅 experimental 构建 | 已确认 overlay 在 `steamclient_experimental` 中；实际稳定性未知 → P0 真机测试；保留 GBE 大厅/`lobby_connect`/`auto_accept_invite.txt` 兜底 |
| 三层 VPN 下 GBE 大厅可能不发现 | 需两台机器实测；备选二层 VPN（ZeroTier/OpenVPN TAP）或同局域网；当前不做二层实现 |
| 游戏含 OnlineFix/StubDRM | 计划书禁止内置 DRM 绕过；上游 GBE 的 `extra_dlls/steamclient_extra_x64.dll` 只是可选的实验性 StubDRM 内存补丁（默认不启用），使用前请自行确认合规性；试点优先用无 DRM 版本 |
| 真实 GBE 载荷管理 | 当前答案：用 `scripts/fetch-gbe.ps1` 或手工解压 release，`crew-compat --gbe-dir` / 客户端设置 gbeDir / 默认 `%LOCALAPPDATA%/CrewPlatform/gbe/2026_09_27`；客户端暂无一键「更新 GBE 载荷」界面 |
| 公网安全 | 2FA 未实现；务必设置 `CREW_ADMIN_ALLOW_CIDRS`（仅 VPN/家用 IP）、HTTPS、强密码、限制 8080 暴露；WireGuard peer 撤销是元数据层，需同步 `wg0.conf` 生效 |
| 管理/部署未真机验证 | Docker/Caddy/systemd 未运行；首次上线按 VERIFICATION_CHECKLIST D 节逐项核对 |
| 技术选型偏差 | crew-compat/CrewPack Builder 用 Go 而非计划书的 Rust CLI；如需严格 Rust 实现可后置重写（接口不变） |
| 管理用户名/密码/域名/服务器系统 | 未确认具体值；按默认（Linux + Caddy + 环境变量引导管理员）实现；请上线时替换 |
| 2FA、修改自己密码、审计日志、消息清理、好友等功能 | 未实现（列入 P1/P2） |

## 10. 复跑与验收命令（摘要）

```powershell
cd D:\AgentProject\steamlike
. .\scripts\env.ps1
go build ./...; go vet ./...; go test ./... -count=1
# 或一键冒烟（QA 提供）：pwsh -File scripts\smoke.ps1
# 服务端：
go build -o bin\crewserver.exe ./cmd\crewserver
$env:CREW_ADMIN_USER='admin'; $env:CREW_ADMIN_PASSWORD='ChangeMe-Admin-2026'; .\bin\crewserver.exe
# 工具：
go build -o bin\crewpack.exe ./cmd\crewpack; go build -o bin\crew-compat.exe ./cmd\crew-compat
# 客户端：
cd client; npm install; npm test; npm run build; cd src-tauri; cargo build --features custom-protocol
```

真机验收步骤见 [VERIFICATION_CHECKLIST.md](VERIFICATION_CHECKLIST.md)；本轮进度与未验证清单见 [PROGRESS_LOG.md](PROGRESS_LOG.md)；独立 QA 结论见 [QA_REPORT.md](QA_REPORT.md)。

---

## 11. v2 补充（2026-12-31，用户追加需求后的变更）

> 详细实现与验证记录见 `docs/PROGRESS_LOG.md` 第 8 节与 `docs/CONTRACT.md` 第 8 节；未验证项见 `docs/VERIFICATION_CHECKLIST.md` G 节。以下只记与 Phase 0 决策相关的变化：

- **最终用户体验已定为「管理员客户端添加并发布 → 朋友拖入分发包即玩」**：管理员在客户端游戏库右上角「+」添加源游戏目录 → 客户端自动打包 source 模式分发包到 `<客户端目录>\dist\`、安装 GBE（steamclient 模式）、自动上传游戏信息（manifest + 整包 SHA-256）到服务端游戏清单；朋友把 zip 拖进客户端窗口即可自动校验/导入/安装 GBE（账号名 = 其聊天显示名）并直接启动。客户端与分发包都不需要任何服务器/路径配置。
- **服务器地址内置**：客户端默认 `http://106.54.223.171:18080`（HTTP 明文 IP），界面无修改入口；`VITE_CREW_SERVER_URL`（构建期）与 `CREW_SERVER_URL`（桌面端运行时）仅用于本地联调。**风险**：明文传输密码/token；上线后建议尽快域名 + HTTPS 反代（Caddy）并关闭 18080 公网直连。一键服务端脚本已提供：`deploy/oneclick/install-server.sh`（Linux root；crewserver systemd + WireGuard 密钥/wg0 + 自动 peer 同步 + 防火墙 + 管理员密码），见 `docs/ONE_CLICK_SERVER.md`；**未在真实 Linux 服务器执行过**。
- **端口**：crewserver 默认从 8080 改为 **18080**（8080 被用户设备上的 llama.cpp 占用）；`CREW_VPN_ENDPOINT` 默认 `106.54.223.171:51820`。
- **公钥登录**：Ed25519 挑战-响应（`/api/v1/auth/key/challenge` → `/api/v1/auth/key/login`）；客户端生成/保存登录密钥（`<客户端目录>\data\auth-key.json`），可在设置里绑定本机公钥或由管理员在 Web 后台绑定/清除；密码登录保留。Web 端仍为密码登录（管理员可设/清用户公钥）。
- **GBE 账号名 = 聊天显示名**：客户端设置里改显示名 → 服务端 `PATCH /api/v1/me`（聊天历史/在线成员同步）+ 对本机所有已安装 GBE 的游戏调用新命令 `crew-compat set-account` 更新 `steam_settings/configs.user.ini`；随时可改。
- **便携目录**：游戏库 `<客户端目录>\Games`、数据/设置/登录密钥 `<客户端目录>\data`、VPN `<客户端目录>\vpn`、分发包 `<客户端目录>\dist`、GBE 载荷 `<客户端目录>\gbe\2026_09_27`（回退 `%LOCALAPPDATA%\CrewPlatform\gbe`）；界面只保留显示名/语言/覆盖层/登录密钥/退出登录。
- **界面**：说明性小字全部移除，需要解释的控件改为悬停 3 秒才显示的自定义 tooltip（客户端与 Web 管理页一致）；游戏库为卡片网格；添加游戏在右上角「+」。
- **技术选型偏差依旧**：`crew-compat`、`crewpack` 仍为 Go 实现（计划书写 Rust CLI）；`crew-compat` 只负责 GBE 文件/配置/状态，不执行游戏。
- **仍未验证（不因 v2 改变）**：真实游戏启动/loader 注入/overlay（Shift+Tab）/邀请联机；真实 WireGuard 两机互通与 `wg syncconf`；真实 Linux 服务器上的一键脚本/Docker/Caddy；真实 OS 级拖放；`tauri build`/安装包；2FA、HTTPS。

---

## 12. v3 补充（2026-12-31 03:05，用户追加需求后的变更）

> 详细实现与验证记录见 `docs/PROGRESS_LOG.md` 第 9 节、`docs/CONTRACT.md` 第 8.6 节；真机验证项见 `docs/VERIFICATION_CHECKLIST.md` H 节。

- **服务器是 Windows Server**：新增 Windows 一键服务端：`deploy/oneclick/install-server.ps1` + `uninstall-server.ps1` + `scripts/package-server.ps1 -Zip`（`dist\ServerOneclick.zip`，含 `crewserver.exe`、脚本与**内置** WireGuard for Windows）。脚本安装到 `C:\CrewPlatform\server`、用内置 `wireguard.exe /installtunnelservice` 建隧道服务、注册计划任务开机自启、放行防火墙 TCP 18080/UDP 51820、开启 IP 转发并生成管理员密码/WG 密钥。Linux 脚本保留为备选。
- **服务端新增**：`crewserver keygen` 子命令（生成 WireGuard 密钥）；WG 自动同步新增 `CREW_WG_SYNC_MODE=auto|wg|service`（Windows→service：重写 `wg0.conf` 后 `wireguard.exe /uninstalltunnelservice` → `/installtunnelservice`；Linux→wg 原样）与 `CREW_WG_WIREGUARD_EXE`。
- **VPN 内置（客户端不再需要用户安装 WireGuard）**：官方 WireGuard for Windows `wireguard.exe` v1.1（+ wintun.dll + licenses/NOTICE，来自 npm `the-wireguard-effect` 内附官方分发）已放入 `bin\wireguard\`，由 `package-client.ps1` 打进 `dist\CrewPlatform\wireguard\` 并随客户端安装目录分发；`vpn.rs` 优先使用它；非管理员首次连接通过 `powershell Start-Process -Verb RunAs` 弹一次 UAC 提权（直连失败时）；错误文案/状态均为内置语义，不再提示「请安装 WireGuard」。
- **启动游戏自动 VPN**：点游戏「启动」时自动准备并连接 VPN（复用/新建 peer、写配置、连接），成功后再启动游戏；游戏退出后若隧道是本次自动连接的则自动断开并提示；手动连接的 VPN 退出后保持；VPN 连接失败时提供「仍然启动/取消」确认框；VPN 页手动连接/断开/复制/导出/撤销重置保留。loader 启动模式改为以真实游戏进程（`launch.executable` 文件名，`tasklist` 轮询）判定运行/退出（loader 先退出不算退出；20s 未见游戏进程才回退），使自动断开时机准确。
- **仍未验证**：真实 Windows Server 上的一键脚本（计划任务/防火墙/WireGuard 隧道服务/IP 转发/peer↔peer 互通）；客户端 UAC 点「是」后的真实建隧道与自动连接/自动断开全链路（UAC 安全桌面无法自动化）；真实游戏联机；真实 OS 级拖放；真实 Linux 脚本与 `wg syncconf`；`go test -race`。详见 VERIFICATION_CHECKLIST H。
