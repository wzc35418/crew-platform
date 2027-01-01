# 真机验证清单（Phase 0 / 交付前必做）

> 说明：2026-12-30 夜间这轮自动化开发**没有在真实环境跑过 GBE 游戏或联机**：已在开发机上用合成夹具完成自动化测试，并且**下载解压了官方 `release-2026_09_27`（`emu-win-release-vs22.7z`）做了文件级核对，也用真实 release 载荷对夹具游戏副本跑了 `crew-compat` 的 install/verify/launch-info/uninstall 文件级往返与 `ColdClientLoader.ini`/`steam_settings` 生成**；但**没有**在真实游戏里启动 loader、打开 overlay（Shift+Tab）、邀请/联机；本机没有 WireGuard 客户端/服务端、没有启动真实游戏（Meltdown Crew 未改动）、没有第二台机器、没有公网服务器、没有 Docker。以下项目必须在真机/真实环境逐项验证，验证结果再回填到 `docs/PROGRESS_LOG.md` 与 `docs/PHASE0_DECISION_MEMO.md`。
>
> 每项请记录：日期、机器/系统、命令或操作、实际输出/现象、结论（通过/失败/部分）。**没有实际跑过的，不要写「已验证」。**

## A. 上游 gbe_fork 构建与覆盖层（最大不确定项）

- [ ] A1. 在可访问 GitHub release 资产的机器上下载 `release-2026_09_27` 的 `emu-win-release-vs22.7z`（或 vs26），记录 SHA-256 并解压；列出目录与文件清单（DLL/EXE/工具/`steam_settings.EXAMPLE`）。
- [ ] A2. 确认官方 release 是否包含 overlay 相关文件；对照 README.release.md 的说明（“at the moment this feature is only enabled in the experimental builds”）。若 release 不含：找到/获取 experimental 构建，或按上游源码构建带 overlay 的版本（记录分支、commit、构建命令、产物哈希）。
- [ ] A3. 根据实际解压后的文件清单编写 `gbe.json`（`install`/`optional` 映射真实文件名），放入 GBE 载荷目录；用 `crew-compat install --gbe-dir <该目录>` 安装到一个**合法拥有、无 DRM、无反作弊**的测试游戏副本。
- [ ] A4. 启动游戏：确认无 `[Error]`/崩溃；确认进程加载了 `steamclient64.dll`、`GameOverlayRenderer64.dll`（如提供）与 GBE 的 `steam_api64.dll`；确认原游戏 exe 未被修改。
- [ ] A5. 游戏内按 **Shift+Tab**：overlay 是否打开；好友邀请/接受/通知、邀请提示音是否正常；`auto_accept_invite.txt` 是否按预期工作；中文字体是否正常显示（如需要，将中文字体放入 `steam_settings/fonts/` 并在 `configs.overlay.ini` 的 `Font_Override` 指定）；记录崩溃/兼容性问题。
- [ ] A6. 记录 GBE `listen_port`（默认 47584）在游戏进程里的实际监听情况（`Get-NetUDPEndpoint` / `netstat -ano`），Windows 防火墙放行游戏 exe。
- [ ] A7. 验证 `crew-compat uninstall` 后原 `steam_api64.dll` 等被正确恢复、游戏可回到原启动方式（若原本是 OnlineFix/Steam 模式，按游戏原备份恢复）。
- [ ] A8. 核对许可证：保留 GBE 的 LICENSE/CREDITS/来源（LGPL-3.0），不要用 TDTD 的 `td.exe` / `tdtd/` 文件替代上游。

## B. CrewPack v1 真机流程（prepared / source）

- [ ] B1. prepared：管理员在本地准备机用真实游戏（已装好 GBE、试玩通过）运行 `crewpack build --mode prepared --installed=true ...`，把 zip 与 `.sha256` 发给另一台机器；对方客户端导入 → 校验 → 启动游戏成功。
- [ ] B2. source：用原始游戏目录打 `--mode source --installed=false` 包，另一台机器导入 → 客户端提示安装 GBE → 启动成功。
- [ ] B3. 源目录导入（不打 zip）：在客户端选择游戏目录、填 title/gameId/version/exe/AppId → 入库 → 安装 GBE → 启动成功。
- [ ] B4. 篡改/损坏测试：改 zip 里一个字节或 manifest 哈希 → 导入应失败并给出清晰原因，不落盘半成品。
- [ ] B5. 在管理后台登记该游戏的 manifest 与 `packageSha256`，客户端显示平台登记版本与本地版本的关系（至少可见）。
- [ ] B6. 真实游戏体积很大时记录导入/校验耗时与磁盘占用（确认 `ExtractArchive` 的临时目录+原子 rename 不额外占用过多空间）。

## C. WireGuard VPN 与 GBE 联机

- [ ] C1. 按 `deploy/wireguard/README.md` 在 Linux 服务器启用 WireGuard；`wg show` 有 peer。
- [ ] C2. 两台远程 Windows 客户端：各自在客户端生成密钥对 → 提交公钥 → 管理员把 peer 写入 `wg0.conf` 并重载 → 两台机器分别导入配置/连接 → `ping 10.66.0.1` 与互相 `ping` 对方 10.66.0.x 成功。
- [ ] C3. 在两端 VPN 都连接的情况下，用 GBE 启动测试游戏，验证游戏内大厅/邀请发现（Shift+Tab overlay 邀请对方、接受邀请、进入同一局）。
- [ ] C4. 若 C3 失败：记录 GBE 是否依赖二层广播（查看日志/抓包），评估 ZeroTier / OpenVPN TAP（二层）或同物理局域网，并更新 Phase 0 备忘录。
- [ ] C5. 禁用账号：管理后台禁用后，另一台机器确认 API 401/403、VPN peer 被撤销（元数据层）；同时按 README 从 `wg0.conf` 删除 peer 并重载，确认已连接客户端掉线。
- [ ] C6. 记录 VPN 下的延迟/丢包与游戏可玩性（网速/延迟对 GBE P2P 或大厅的影响）。

## D. 服务端公网部署与安全

- [ ] D1. 按 `docs/DEPLOYMENT.md` 在真实 Linux 服务器用 Docker Compose + Caddy + HTTPS 部署；`https://域名/` 能打开登录页且证书有效。
- [ ] D2. 逐项核对 `docs/DEPLOYMENT.md` 第 8 节公网暴露清单（无注册、8080 不暴露、管理接口 403/白名单、限流 429、非 admin 403）。
- [ ] D3. 用两台客户端 + 浏览器登录同一账号，确认聊天历史、WebSocket 实时消息、在线人数正常；重复连接不重复计在线。
- [ ] D4. 重启 crewserver 后：数据库数据保留、登录 token 仍有效（除非过期）、客户端自动重连聊天。
- [ ] D5. 备份与恢复演练：`sqlite3 ... ".backup"` 备份 → 停服替换 → 启动 → 数据完整。
- [ ] D6. 检查日志不含密码/token 明文；服务器端口扫描只看到 22/443/51820 等预期端口。

## E. 客户端桌面壳（Tauri）

- [ ] E1. `cd client\src-tauri; cargo build` 通过，运行生成的 exe：窗口正常出现、标题/图标正确、无控制台报错。
- [ ] E2. 在真实 Tauri 窗口中走一遍：设置服务器地址 → 登录 → 聊天（收发、在线人数、断线重连）→ 游戏库（导入 CrewPack、源目录导入、GBE 安装/校验/修复/卸载、启动、运行状态）→ VPN（生成密钥对、提交、取配置、写 .conf、导出、连接/断开提示）。
- [ ] E3. 打包：`cargo tauri build`（或等价命令）生成安装包/免安装 exe（NSIS/WiX 需额外工具；记录实际产物与缺失依赖）。确认安装包能带上 `crewpack.exe` 与 `crew-compat.exe`（或说明手动放置方式）。
- [ ] E4. 断网启动已安装游戏：聊天/VPN 不可用，但本地库「启动」仍可用。
- [ ] E5. 真实 WireGuard for Windows 安装后：客户端一键连接/断开是否成功（需管理员权限时提示/提权方式记录）。

## F. 其他确认为后续的需求（本期不做，勿当已实现）

- [ ] F1. 平台聊天/好友进入游戏内（用户确认为「以后也要」，本期只做了架构预留；如后续要做，需在 `docs/PHASE0_DECISION_MEMO.md` 的 Phase 2+ 里拆任务）。
- [ ] F2. 2FA、好友/私聊/群聊、未读/已读、表情/图片、邀请卡片、客户端自动更新、崩溃日志、签名、多游戏包版本/增量、NAT 检测/中转等（见计划书「后续版本」）。

## G. v2 追加验证项（2026-12-31 改版：密钥登录/极简界面/拖放即玩/一键服务端）

> v2 已在本机自动化验证：Ed25519 公钥登录 API（Node 独立实现交叉验签，39 项断言）、Web 管理页（17 项 + server-dev 14 步浏览器 E2E）、`crew-compat set-account`（夹具 + 真实 release 载荷）、客户端 `npm test` 98、selftest `SELFTEST_OK`、真实 Tauri 窗口（密钥登录、添加并发布、卡片、VPN 自动准备、设置页，截图 `client/docs/screenshots/`）、`scripts/package-client.ps1 -Zip`。以下为**仍需你在真机/真服务器确认**的项：

- [ ] G1. **一键服务端真机**：在 106.54.223.171（Linux）上把 `deploy/oneclick/install-server.sh` 与最新 `bin\crewserver-linux-amd64` 放同目录，`sudo bash install-server.sh --admin-password '...'` 运行；确认 systemd `crewserver` active、`/healthz` ok、`wg show` 有 wg0、云安全组放行 TCP 18080 + UDP 51820；用浏览器 `http://106.54.223.171:18080/` 登录、建成员。脚本在 Debian/Ubuntu 之外的发行版（CentOS 等）需确认 dnf/yum 分支与防火墙（未实跑）。
- [ ] G2. **公钥登录真机（客户端）**：客户端「密钥登录」→ 生成密钥 → 复制公钥 → 管理员在 Web 管理页给该用户「设置公钥」→ 客户端「使用本机密钥登录」成功；重启客户端后仍可密钥登录；清除公钥后密钥登录失败而密码登录可用。
- [ ] G3. **拖放即玩（真实窗口 + 真实游戏）**：管理员用真实游戏目录「+ → 源游戏目录 → 添加并发布」，得到 `dist\<gameId>-<version>.crewpack.zip`，并确认服务器 `/api/v1/catalog` 已自动出现该游戏；把 zip 发给另一台机器朋友，**在登录状态下从资源管理器把 zip 拖进客户端窗口** → 自动导入 + 装 GBE（账号名为其显示名）→ 点启动 → 进入游戏。验证 OS 级拖放事件（`onDragDropEvent`）确实触发；未登录拖入提示先登录。
- [ ] G4. **重新发布**：卡片上「重新生成分发包并发布」与「重新上传」按钮效果；分发包中不含 `.crewcompat`/`steam_settings`/GBE 注入文件；服务器 catalog 更新为最新哈希。
- [ ] G5. **显示名同步**：客户端设置改显示名 → 聊天历史/新消息名字更新、WS 在线成员更新、库里所有已安装 GBE 的 `steam_settings/configs.user.ini` 中 `account_name` 同步更新（含真实游戏）；再次启动游戏生效（GBE 是否需重启、特殊字符是否正常显示）。
- [ ] G6. **VPN 自动连接真机**：用户客户端安装 WireGuard for Windows 后进入 VPN 页：自动注册 peer、写 `vpn\<peerId>.conf`、自动创建隧道并连接成功（或用管理员权限运行）；断开/复位/复制/导出按钮；服务端 `wg show` 看到 peer（自动同步生效）；看到 `vpn/...conf` 中 Endpoint 为 `106.54.223.171:51820` 且 PublicKey 为服务端真实公钥（一键脚本已写入）。两台机器过 VPN 后 GBE 联机（同 C 节）。
- [ ] G7. **界面**：真实窗口的 3 秒悬浮提示（鼠标停留 3 秒显示、移开消失）；页面无说明性小字；登录页/设置页无服务器地址；游戏库为卡片网格、右上角「+」可用；`+` 模态 zip/源目录两种方式；原生文件选择框/目录选择框在真实窗口可用。
- [ ] G8. **客户端打包**：`scripts\package-client.ps1 -Zip` 产出的 `dist\CrewPlatform.zip` 在另一台机器解压运行 → 无需额外配置登录/拖入游戏/启动；`tauri build`/NSIS/release 打包（未验证）；多显示器/缩放下的界面。
- [ ] G9. **安全**：HTTPS 反代（如有域名）后 `CREW_TRUST_PROXY=true`、18080 不直连；`CREW_ADMIN_ALLOW_CIDRS` 真机验证；管理员密码已改为强密码；`/etc/crewserver.env` 600；WireGuard 服务端私钥权限；**HTTP 明文 IP 直连的窃听风险**（当前一键脚本形态）——建议尽快加域名+HTTPS。
- [ ] G10. **其它**：`go test -race`（需 gcc/cgo 或 Linux CI）、Docker 构建/运行、非 Chromium 内核 WebView、`go vet` 之外的静态检查；`v1 QA` 报告里的真实环境项（A–F）继续有效，v2 不改变「真实游戏/GBe overlay/联机未验证」的结论。

## H. v3 追加验证项（2026-12-31 03:00：Windows Server 一键服务端 / 内置 VPN / 启动游戏自动 VPN）

> v3 已在本机自动化验证：`crewserver keygen`（Node crypto 独立 X25519 推导验证）、WG service 模式（假 `wireguard.cmd` 记录参数/配置/失败降级；真实 crewserver.exe 进程冒烟）、`install-server.ps1`（语法检查 + `-SkipTask -SkipFirewall -SkipTunnel` 本地生成 env/run 脚本/wg0.conf 冒烟）、`package-server.ps1 -Zip`（`dist\ServerOneclick.zip` 8.5 MB）、`package-client.ps1 -Zip`（含 `wireguard\`，更新后在 60 MB 左右）；客户端部分见 v3 报告（内置 WireGuard 路径解析/UAC 提权/自动 VPN 状态机单测/selftest）。以下为**真机/真服务器仍需确认**的项：

- [ ] H1. **Windows Server 一键脚本真机**：把 `dist\ServerOneclick.zip` 传到 106.54.223.171 解压，管理员 PowerShell 运行 `.\install-server.ps1 -AdminPassword '强密码'`；确认：`curl http://127.0.0.1:18080/healthz` ok、计划任务 `CrewPlatformServer` 存在且运行、`Get-Service 'WireGuardTunnel$wg0'` 为 Running、`C:\CrewPlatform\server\wg0.conf` 有服务端私钥、`crewserver.env` 中 `CREW_VPN_SERVER_PUBLIC_KEY` 非空、防火墙规则已建（TCP 18080/UDP 51820/10.66.0.0/24）。**注意**：WireGuard 隧道服务安装、计划任务、防火墙、IP 转发均未在真实 Windows Server 执行过。
- [ ] H2. **云安全组放行**：腾讯云控制台安全组入站放行 TCP 18080 与 UDP 51820；外网浏览器打开 `http://106.54.223.171:18080/` 登录成功；客户端（不带 `CREW_SERVER_URL` 覆盖）能登录。
- [ ] H3. **WireGuard 服务端真机行为**：客户端注册 peer 后，服务器端确认 `wg0.conf` 自动出现 `[Peer]`、`WireGuardTunnel$wg0` 服务被重启且运行、客户端 VPN 状态为已连接并能 ping 服务器 `10.66.0.1`；注册两个客户端后互 ping `10.66.0.x`（需要 IP 转发/防火墙生效，见 ONE_CLICK_SERVER 说明；若不通请看 `Get-NetIPInterface` 转发、`IPEnableRouter`、防火墙与是否需重启服务器）。
- [ ] H4. **客户端内置 WireGuard 免安装**：在没有安装 WireGuard 的 Windows 机器上解压 `dist\CrewPlatform.zip`，直接运行客户端 → 点游戏「启动」→ 弹一次 UAC → 自动建隧道并连上；VPN 页显示已连接；**不再出现「请安装 WireGuard」提示**。
- [ ] H5. **UAC 提权**：普通用户（非管理员）首次点启动时 UAC 弹出、点「是」后自动连上；点「否」/取消时出现清晰错误且不崩溃（是否继续启动游戏的确认框正常）；已管理员运行时无 UAC。
- [ ] H6. **启动游戏自动 VPN**：点「启动」自动连 VPN → 游戏启动；游戏退出后 VPN 自动断开（状态回到未连接，toast 提示）；手动连接后的 VPN 在游戏退出后**保持连接**；手动断开后再次启动游戏会重新自动连接；VPN 连接失败时确认框「仍然启动/取消」工作正常；`game_running`/运行中徽标在 loader 模式下准确（loader 退出后仍显示运行中直到真实游戏退出）。
- [ ] H7. **真实游戏联机**：朋友拖入分发包 → 点启动（自动 VPN）→ 两台机器进入同一游戏房间联机（GBE LAN/Steam 模拟），验证「拖进去就能玩」；真实游戏/GBE loader/overlay 仍未验证（沿用 G3/G6）。
- [ ] H8. **手动保留**：VPN 页手动连接/断开、复制/导出配置、撤销重置；游戏卡片的校验/修复/安装/卸载/删除/重新发布按钮在 v3 构建中仍可用。
- [ ] H9. **Windows Server 计划任务重启**：重启服务器后 `CrewPlatformServer` 自动启动、crewserver 正常监听；`WireGuardTunnel$wg0` 服务自动启动（WireGuard 服务为开机自启）；数据与管理员密码保留。
- [ ] H10. **打包/许可**：`dist\CrewPlatform.zip` 内 `wireguard\` 完整（wireguard.exe、wintun.dll、NOTICE/LICENSE）；`dist\ServerOneclick.zip` 内同样；`install-server.ps1` 在已安装过的情况下重复运行保留管理员密码与 WG 密钥/peer；卸载脚本 `uninstall-server.ps1` 工作正常。
- [ ] H11. **安全**：强管理员密码；`crewserver.env` 与 `wg0.conf` 的 ACL；HTTP 明文风险（尽快 HTTPS）；Windows 防火墙未误拦 RDP/WinRM 等。
- [ ] H12. **v3.1 真机修复项（2027-01-01 03:25，待用户在服务器/干净客户端确认）**：
  - `WireGuardManager` 管理器服务先于隧道安装（`install-server.ps1` 与客户端 `vpn_connect` 均已改）：干净 Windows 上不再报 `The specified service does not exist as an installed service.`；`Get-Service WireGuardManager` 为 Running，且 `WireGuardTunnel$wg0` / `WireGuardTunnel$<peerId>` 为 Running。注意 WireGuard GUI 窗口/托盘会被管理器自动拉起，属正常现象。
  - 不再出现 `wireguard.exe` 的模态错误弹窗：脚本与服务端均改为 `sc.exe stop/delete`（仅在服务存在时）而不调用 `/uninstalltunnelservice`；客户端合并提权脚本也仅在隧道服务存在时才 uninstall。若仍见弹窗，请记录是脚本步骤还是客户端动作触发。
  - 服务端后台同步 peer（创建/撤销/禁用用户）在隧道存在时：`logs\crewserver.log` 应无 WARN，`wg0.conf` 的 `[Peer]` 更新，`WireGuardTunnel$wg0` 重新 Running；隧道缺失时也能自愈（不会卡死）。
  - 计划任务由 ScheduledTasks 注册：`Get-ScheduledTask -TaskName CrewPlatformServer`、`schtasks /Query /TN CrewPlatformServer` 可见；重启服务器后自动启动；`stop-crewserver.cmd`/`restart-crewserver.cmd` 可用。
  - 管理员密码以 `C:\CrewPlatform\server\crewserver.env` 的 `CREW_ADMIN_PASSWORD` 为准；如需换密码：停任务+停 crewserver → 删 `data\crew.db*`（全新期）→ 以 `-AdminPassword '新密码'` 重跑 `install-server.ps1`（或编辑 env 后重跑脚本以重写 run-crewserver.cmd）。
  - 客户端干净机验收：`dist\CrewPlatform.zip` 解压 → 登录 → 点启动 → 非管理员只弹**一次** UAC（合并脚本）→ 隧道 Running；管理员运行客户端则无 UAC；退出游戏自动断开；断开时若管理器缺失有可读错误。
  - **wg0.conf 完整性/重跑保留（2027-01-01 17:0x 修复）**：重跑 `install-server.ps1` 后 `Get-Content C:\CrewPlatform\server\wg0.conf` 必须**恰好一个 `[Interface]`**、无 `[Peer] sections are maintained` 之类注释碎片；`Get-Service 'WireGuardTunnel$wg0'` 为 Running；`sc query 'WireGuardTunnel$wg0'` 不再出现 `SERVICE_EXIT_CODE 2`；`Get-Content crewserver.env | Select-String 'VPN_SERVER_PUBLIC_KEY|ADMIN_PASSWORD'` 在重跑前后不变；已注册的 `[Peer]` 段保留。
- [x] H13. **服务器端远程实测（2027-01-01 17:00，通过远程管理在 106.54.223.171 上确认）**：
  - [x] `install-server.ps1`（v12）在真机跑通：`WireGuardManager` Running、`WireGuardTunnel$wg0` **Running**、wg0.conf 唯一 `[Interface]`、密钥保留（公钥 `bxw/GLc9JBQl6DiW0zJcv4LJXLh4yzdAyln9MBXdblw=`）、防火墙 3 条 Enabled、计划任务经 `Register-ScheduledTask` 注册成功（Boot/SYSTEM/Highest/WorkingDir/PT0S/Restart 3）。
  - [x] 服务端版本：`crewserver.exe` = v3.1 加固版（12,079,616 B，sha256 `016DFDC2…5511B`）；TCP 18080、UDP 51820 监听；`/healthz` 200。
  - [x] 真实 peer 同步：API 创建 peer → `wg0.conf` 出现 `[Peer]` 且隧道保持 Running，日志 `WireGuard 自动同步完成（service 模式） reason=peer-create` 无 WARN；删除 peer → `[Peer]` 清零、隧道仍 Running、`reason=peer-revoke` 无 WARN；测试 peer 已清理。
  - [x] 管理员登录（API）成功（密码 20 位，以 `crewserver.env` 的 `CREW_ADMIN_PASSWORD` 为准）；浏览器页面可访问。
  - [x] IP 转发：`wg0`、以太网接口 Forwarding=Enabled（已远程启用；脚本 v12 已加入按接口立即启用；原 `IPEnableRouter=1` 需重启才生效）。
  - [ ] 仍待：**服务器重启后自启**（H9）、**两台客户端通过 VPN 互 ping/游戏联机**、客户端侧全部项（H4/H5/H6/H7）。验收完建议修改服务器管理员密码，并把远程管理端口（如 WinRM 5985）限制为只对可信来源开放。
- [x] H14. **客户端真机首次测试（2027-01-01 17:00，v3.1→v3.2）**：
  - [x] 干净机器（开发机此前无 WireGuard 服务）上客户端首次连接自动安装 `WireGuardManager` **真实成功**（服务 PathName 指向 `dist\CrewPlatform\wireguard\wireguard.exe /managerservice`、Running；v3.1 管理器自动安装路径得到真机验证）。
  - [x] 发现并修复：`/installtunnelservice` 弹 **"Tunnel name is not valid"** —— peerId（36 字符 UUID）> wireguard 隧道名 32 字符上限；v3.2 以 `wg_tunnel_name()` 派生合法隧道名（UUID → 32 位十六进制；保留名加前缀；超长截断），配置文件名/服务名/`/uninstalltunnelservice` 参数/status 全部改用；Rust 8 单测 + SELFTEST_OK + 新 `dist\CrewPlatform.zip`（17:01）。
  - [ ] 仍待：v3.2 新客户端真机连接（UAC 一次 → 隧道 Running → ping 10.66.0.1 / 与服务器握手）、断开、游戏退出自动断开、toast。
