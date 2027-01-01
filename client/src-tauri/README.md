# Crew Platform — Tauri 2 桌面壳（`client/src-tauri`）— v3.1

Rust 侧全部本地能力：便携路径、设置、登录密钥（Ed25519）、游戏库、CrewPack 导入/构建、GBE 编排（crew-compat）、游戏启动与运行检测、内置 WireGuard（官方组件查找 + `WireGuardManager` 服务自动安装 + UAC 提权）/VPN 密钥与配置、管理员分发包、无窗口自测。契约依据：[docs/CONTRACT.md](../../docs/CONTRACT.md) §2 / §4 / §5 与 **§8（v2 §8.3 + v3 §8.6，冲突处以 §8 为准）**。前端调用方式见 [../README.md](../README.md)。

## 模块

| 文件 | 职责 |
| --- | --- |
| `src/main.rs` | Tauri 入口；`CREW_CLIENT_SELFTEST=1` 时改为运行 `selftest::run()`；注册 35 个 `#[tauri::command(async)]` 命令（v3 未新增命令） |
| `src/settings.rs` | 便携路径（`install_dir`/`library_dir`/`data_dir`/`vpn_dir`/`dist_dir`/`gbe_root`/`vpn_export_dir`/`bundled_wireguard_exe`/`default_wireguard_exe`）、`Settings{language, overlay}` 读写、`resolve_gbe_payload()`、`runtime_config()`（`CREW_SERVER_URL`）、`auth_key_path` |
| `src/binaries.rs` | `resolve_binary`（exe 同目录 → exe 目录/bin → 上级 bin → PATH）、`hidden_command`（Windows CREATE_NO_WINDOW）、`run_cli`、`parse_json_output`、`cli_error_text/code` |
| `src/auth.rs` | Ed25519 登录密钥：`status`/`generate(force)`/`import`/`sign_challenge`/`verify`；`signing_message` = `crew-key-login-v1\n<username>\n<challengeId>\n<nonce>`；`<dataDir>/auth-key.json` |
| `src/library.rs` | 库列表/导入/源目录导入/删除/打开目录、`scan_source_dir`、`resolve_drop_paths`、`admin_add_game`、`admin_publish_info`、manifest 校验、SHA-256 校验（`sha2`） |
| `src/compat.rs` | `crew-compat` 编排：状态/verify/install/repair/uninstall/launch-info、`sync_gbe_account_name`（`set-account`）、GBE 载荷解析与 `--overlay/--mode/--account-name/--gbe-dir/--gbe-release/--force` 参数 |
| `src/game.rs` | `game_launch`（先 `launch-info` 决定 loader/direct）、`game_running`、运行登记与监视线程：**loader 模式按 manifest `launch.executable` 进程名判定运行/退出（`tasklist` 轮询，loader 先退出不影响）**；20 秒内未见游戏进程才回退 loader 子进程生命周期；direct 模式仍以子进程为准 |
| `src/vpn.rs` | WireGuard 密钥对（x25519-dalek + 标准 Base64）、`keys.json` 存取（兼容旧 `<library>/vpn/keys.json`）、`write_config`（替换 `REPLACE_WITH_CLIENT_PRIVATE_KEY`、写 `<vpnDir>/<peerId>.conf`、可选导出到 `Documents/CrewPlatform/vpn`）、`read_conf`、`remove_conf`、`wireguard_status`（`sc.exe query WireGuardTunnel$<peerId>` + `WireGuardManager`）、**内置组件查找 `bundled → programfiles → PATH`**、**`connect`：先确保 `WireGuardManager` 服务已安装且 RUNNING（直接 `/installmanagerservice`，失败则一次 UAC 合并脚本：安装管理器 → 等 Running → 条件清理旧隧道 → `/installtunnelservice`；管理器已运行则走原直连→UAC 重试流程；轮询服务状态）、`disconnect`（需管理器 Running，否则 `vpn_manager_missing:`）** |
| `src/selftest.rs` | `CREW_CLIENT_SELFTEST=1` 的无窗口端到端自测（见下） |
| `testdata/sleepy-game.exe`（+`.rs`） | 自测用真实小 exe：无参休眠约 2.5 秒后退出；自测把它替换进夹具源目录的游戏 exe，用于验证 loader 模式游戏进程检测（`client/**` 内，不是产品文件） |

依赖：`tauri 2`、`tauri-build 2`、`serde`、`serde_json`、`base64 0.22`、`x25519-dalek 2`（static_secrets）、`ed25519-dalek 2`、`sha2 0.10`、`rand 0.8`、`rfd 0.15`（default-features=false，原生选文件/目录框）。

## 构建

```powershell
. D:\AgentProject\steamlike\scripts\env.ps1
cd D:\AgentProject\steamlike\client\src-tauri
$env:CARGO_TARGET_DIR = 'D:\AgentProject\steamlike\client\src-tauri\target\dev'  # 可选；保持与其他模块的 .tools/target 互不阻塞
cargo check
cargo build --features custom-protocol   # 独立 exe：内嵌 ../dist（需先在 client/ 执行 npm run build）
# 产物：target\dev\debug\crew-platform.exe（调试，约 14.8 MB）
cargo build                              # dev 模式：加载 build.devUrl = http://localhost:5173（需 npm run dev）
```

**`custom-protocol` feature 很关键**（`Cargo.toml` 定义 `custom-protocol = ["tauri/custom-protocol"]`）：Tauri 2 的 dev 判定是「`tauri` crate 未启用 `custom-protocol`」。不带该 feature 的 `cargo build` 不嵌入资源、请求 `http://localhost:5173`；带 `--features custom-protocol` 才把 `../dist` 嵌入并通过自定义协议加载。`npm run desktop:build`（`tauri build`，release + NSIS）**未在本环境运行/验证**；`cargo build --release --features custom-protocol` 未构建（LTO 耗时）。发布布局：把 `crew-platform.exe` 放到 `bin\`（与 `crewpack.exe`、`crew-compat.exe`、`gbe\2026_09_27\` 同层）。

`tauri.conf.json` 要点：`productName "Crew Platform"`、`identifier "com.crewplatform.client"`、窗口 1280×800（最小 1024×640）、`withGlobalTauri: true`、`dragDropEnabled: true`、CSP `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self' ipc: http://ipc.localhost http://*:* https://*:* ws://*:* wss://*:*`（注意端口通配 `:*`，否则 `:18080` 等非默认端口会被 CSP 拦截）。capabilities：`core:default`（含 `core:event:default`，拖放事件监听需要）。

## 便携路径（契约 §8.3）

`install_dir()` = 当前 exe 所在目录（`CREW_INSTALL_DIR` 仅供自测覆盖）。

| 路径 | 位置 | 回退 / 说明 |
| --- | --- | --- |
| 游戏库 | `<installDir>/Games/<gameId>/{crewpack.json, game/}` | 无设置项 |
| 数据目录 | `<installDir>/data`（`settings.json`、`auth-key.json`） | 不可写（创建/写探测失败）→ `%APPDATA%/CrewPlatform/client`（非 Windows：`$XDG_CONFIG_HOME/crewplatform-client` 或 `~/.config/crewplatform-client`） |
| VPN | `<installDir>/vpn/{keys.json, <peerId>.conf}` | 读取时兼容旧 `<library>/vpn/keys.json`；新写入落新位置 |
| 分发包 | `<installDir>/dist/<gameId>-<version>.crewpack.zip`（+ `.sha256`） | 由 `admin_add_game` / `admin_publish_info(rebuild=true)` 生成 |
| VPN 导出 | `Documents/CrewPlatform/vpn/<peerId>.conf` | 固定位置，无设置项 |
| GBE 载荷 | `<installDir>/gbe/<release>`（默认 `2026_09_27`） | → `<installDir>/gbe/` 最新子目录 → `%LOCALAPPDATA%/CrewPlatform/gbe/<release>` → 同目录最新子目录；`CREW_GBE_DIR` 可显式覆盖（自测/开发） |
| `crewpack.exe` / `crew-compat.exe` | exe 同目录 → `<exeDir>/bin/` → 各级上级目录的 `bin/`（最多 8 层）→ PATH | 找不到时中文错误列出已尝试路径 |
| `wireguard.exe`（v3） | **`<installDir>/wireguard/wireguard.exe`（内置，优先）** → `%ProgramFiles%/WireGuard/wireguard.exe` → PATH（非 Windows `/usr/bin/wg`） | 状态返回 `source: "bundled"\|"programfiles"\|"path"\|null`；全部缺失时报「内置 WireGuard 组件缺失（客户端包不完整）」，不再出现「请先安装 WireGuard」。隧道名仍为 `WireGuardTunnel$<peerId>`，conf 仍为 `<installDir>/vpn/<peerId>.conf`，密钥/配置格式不变 |

`settings.json`（`<dataDir>/settings.json`）：`{"language":"schinese","overlay":true}`。只有这两个字段；旧 v1 文件中的 `serverUrl/libraryDir/...` 被 serde 忽略；损坏时备份为 `settings.json.corrupt-<ms>` 并回退默认。

`auth-key.json`：`{"version":1,"algorithm":"ed25519","privateKey":"<base64 32B>","publicKey":"<base64 44c>","createdAtMs":...}`；Unix 写 0600（尽力而为），Windows 无 ACL 处理。公钥始终由私钥派生（不信任文件里的 publicKey）。

## Tauri 命令（35 个）

全部为 `#[tauri::command(async)]`；JS 侧 camelCase 参数自动映射 Rust snake_case；返回/错误均为 `serde(rename_all="camelCase")` / 中文 `Err(String)`。

### 设置/运行时/对话框
| 命令 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `get_settings` | — | `Settings` | `{language, overlay}`；缺省 `{schinese, true}` |
| `save_settings` | `settings: Settings` | `Settings` | 校验/归一：language trim 1..32，空→schinese；写 `<dataDir>/settings.json`（临时文件+rename） |
| `get_runtime_config` | — | `{serverUrl: string\|null}` | 读 `CREW_SERVER_URL`：trim、无 scheme 补 `http://`、去尾斜杠；空/未设 → null |
| `dialog_pick_file` | `title?`, `extensions?` | `string\|null` | rfd 原生打开文件（主线程外运行） |
| `dialog_pick_directory` | `title?` | `string\|null` | rfd 选择目录 |

### 登录密钥（Ed25519）
| 命令 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `auth_key_status` | — | `{hasKey, publicKey, algorithm:"ed25519"}` | 公钥由私钥派生；无密钥 → `hasKey:false, publicKey:""` |
| `auth_key_generate` | `force?: boolean` | `{publicKey, algorithm}` | 已存在且 `force!=true` → `Err("已存在登录密钥（key_exists）…")`；`force=true` 替换 |
| `auth_key_import` | `privateKey: string` | `{publicKey, algorithm}` | 标准/无填充 Base64 32 字节；非法 → `Err("私钥格式不正确：…")` |
| `auth_key_sign_challenge` | `username, challengeId, nonce` | `{signature}` | 对 `crew-key-login-v1\n<username>\n<challengeId>\n<nonce>` 的 UTF-8 字节做 Ed25519 签名，标准 Base64（88 字符）；无密钥 → `Err("本机还没有登录密钥（key_missing）…")`；参数空白/为空报错 |

### 游戏库 / 管理员
| 命令 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `library_list` | — | `LibraryGame[]` | 扫描 `<Games>/*`（跳过 `.` 开头/非法 gameId/无 manifest 且无 game 的目录）；每项含 `compat`（实时 `verify`）、`distZipPath`（dist zip 存在时） |
| `library_import_crewpack` | `zipPath`, `accountName?` | `ImportOutcome` | verify → inspect（校验 manifest）→ `.sha256` 边车比对（若存在）→ 目标不存在检查 → extract → 回读 manifest → **自动 GBE prepare**（overlay=true/steamclient/`--force` 若包内已有 `.crewcompat` 或 `steam_settings`/`--account-name <accountName>`）→ verify；GBE 失败不撤销导入，进 `warning` |
| `library_import_source` | `request: SourceImportRequest` | `ImportOutcome` | 校验字段 → `crewpack build --mode source --installed=false --gbe-release 2026_09_27 … --out <Games>/.tmp/<gameId>-<ts>.crewpack.zip` → 走上面的导入（自动 GBE，steamclient）→ 删除临时 zip/边车/.tmp |
| `library_remove` | `gameId` | — | 运行中拒绝；删除整个 `<Games>/<gameId>` |
| `library_open_dir` | `gameId, sub?` | — | `sub=""` 打开游戏根目录；`"game"` 打开 game/；用 explorer/open/xdg-open |
| `open_install_subdir` | `sub: "dist"\|"vpn"\|"data"\|"games"` | — | 创建并打开对应便携子目录（未知值报错） |
| `scan_source_dir` | `dir` | `SourceScan` | 递归（深度≤6，最多 400 个 exe）收集 `.exe`，按启发式打分（`shipping`/`binaries/win64` 加分；`steamclient_loader*`/`unins*`/`setup*`/`vcredist*`/`easyanticheat` 等减分）；返回 `{suggestedExe, exeCandidates(≤8), title(目录名), gameId(slug 化)}` |
| `resolve_drop_paths` | `paths: string[]` | `DropTarget\|null` | 第一个目录 → `dir`；否则第一个 `.zip` 文件 → `zip`；否则第一个文件 → `other`；全无效 → `null` |
| `admin_add_game` | `request: AdminAddGameRequest` | `AdminAddGameResult` | 见下「管理员添加」 |
| `admin_publish_info` | `gameId, rebuild?: boolean` | `PublishInfo` | `rebuild=false`：复用现有 dist zip（`crewpack inspect --json` 取 archiveSha256；缺 zip 报错）；`rebuild=true`：见下「重新生成」 |
| `sync_gbe_account_name` | `name` | `{updated: string[], failed: {gameId,error}[]}` | 校验 name（trim 1..64、无 CR/LF/控制字符）；遍历库内存在 `game/.crewcompat/state.json` 的游戏，逐个 `crew-compat set-account --game-dir … --account-name <name> --json`；不支持该子命令的旧 CLI 归入 `failed` 并在 error 中说明 |

`SourceImportRequest`：`{sourceDir, title, gameId, version, exe, appId, workingDir?, args?, notes?, accountName?}`；`AdminAddGameRequest` 同构。
`LibraryGame`：`{gameId, title, version, mode, platform, steamAppId, executable, workingDir, args, notes, rootDir, gameDir, distZipPath, manifestOk, compat}`。

**管理员添加（`admin_add_game`）**：
1. 校验 `gameId` 必须同时满足平台 slug 规则 `[a-z0-9][a-z0-9-]{1,47}`（`validate_slug`）、`title 1..120`、`version`、`exe`（相对路径）、`appId>0`；目标库目录已存在则报错。
2. `crewpack build --game-dir <sourceDir> … --mode source --installed=false --gbe-release 2026_09_27 --out <installDir>/dist/<gameId>-<version>.crewpack.zip`（覆盖同名旧 zip；crewpack 自动写 `.sha256`）。
3. `inspect` 该 zip 得到 manifest（校验用），随后 `import_zip_locked` 导入并**自动准备 GBE**（steamclient、当前 `account_name`、包内已有 GBE 文件时 `--force`）、verify。
4. 返回 `PublishInfo` 字段 + `{game, messages, warning}`；`manifestJson` 为库内 `crewpack.json` 原文。
5. 不访问网络（上传由前端 `POST /api/v1/admin/catalog` / 失败回退 PUT 完成）。

**重新生成（`admin_publish_info(gameId, rebuild=true)`）**：读取库内 `crewpack.json` 的 `files`（`game/…` 路径 + sha256）；逐文件读取 `<Games>/<gameId>/<path>`，校验 SHA-256 与 manifest 一致后复制到 `<dataDir>/republish-<gameId>-<ts>/<去掉 game/ 前缀>`；任一文件缺失或哈希不一致（例如 regular 模式替换了 `steam_api64.dll`）→ 报错并提示先卸载/修复 GBE；随后用同一个 `crewpack build` 重建 dist zip；**GBE 注入文件（`.crewcompat/`、`steam_settings/`、`steamclient_loader*`、`ColdClientLoader.ini` 等不在 manifest files 中）不会被打进分发包**（自测用 `crewpack inspect` 断言文件列表完全等于 manifest files）。返回新的 `archiveSha256`/`manifestJson`。

### GBE（crew-compat）
| 命令 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `compat_status` | `gameId` | `CompatStatus` | 读 `.crewcompat/state.json` + `crew-compat verify --game-dir <gameDir> --json`。`state`: `installed`（state 存在且 verify 通过）/ `needs_repair`（state 存在但 verify 失败 / state 不可解析 / 找不到 crew-compat）/ `not_installed`；`mode`、`launchVia` 取自 state.json；`overlay` 取自 state.options；`message` 为中文状态描述（含模式与启动方式） |
| `compat_install` | `gameId, options?: CompatOptions` | `CompatActionResult` | 参数见下 |
| `compat_repair` | `gameId` | `CompatActionResult` | `repair --game-dir <gameDir> [--gbe-dir <resolved>] --json` |
| `compat_verify` | `gameId` | `VerifyResult` | `verify --game-dir <gameDir> --json` → `{ok, issues, raw}`；verify 失败时返回 `Err("校验失败：…")`（`issues` 在 `compute_status`/成功路径里解析） |
| `compat_uninstall` | `gameId` | `CompatActionResult` | `uninstall --game-dir <gameDir> --json` → `{message, raw, restored, removed}` |
| `compat_launch_info` | `gameId` | `LaunchInfo` | `launch-info --game-dir <gameDir> --json` → `{ok, installed, launchVia, executable, workingDir, args}`；失败带中文前缀 |
| `game_launch` | `gameId, force?: boolean` | `LaunchResult` | 校验 manifest；运行中拒绝；**必先调 `launch_info`**：`launchVia=loader` → `<gameDir>/steamclient_loader_x64.exe`，cwd `<gameDir>`，args `[]`；`direct` → launch-info 的 exe/workingDir/args（为空时回退 manifest）；`force=false` 且状态非 installed → 拒绝并提示；`std::process::Command`（不经 shell）。返回 `{gameId,pid,startedAtMs,exe,cwd,launchVia,launchedExe}` + **v3 新增** `gameExe`（manifest `launch.executable` 文件名）、`gamePid`（loader 模式启动瞬间为 null，被监视线程观察到后填游戏 PID）、`monitor`（`process` / `loader` / `direct`）。**loader 模式**：启动后由监视线程每 350 ms `tasklist /FI "IMAGENAME eq <gameExe>" /NH /FO CSV` 查找游戏进程（排除 loader PID）：看到 → 记录 `gamePid`、`monitor=process`，运行状态以该进程是否存在为准（loader 先退出不影响）；游戏进程消失 → 清除；**20 秒内始终没看到游戏进程** → 回退 loader 子进程生命周期（`monitor=loader`；loader 已退出则清除，否则等 loader 退出）。**direct 模式**：仍以子进程 `wait()` 为准（`gamePid=子进程 PID`，`monitor=direct`）。启动失败 → `Err("启动进程失败（<exe>）：<系统错误>…")` |
| `game_running` | — | `RunningGame[]` | 仅本客户端启动且仍存活/被监视的游戏。`{gameId, pid, startedAtMs, exe, launchVia}` + **v3 新增** `gamePid`、`loaderPid`、`gameExe`、`monitor`；`pid` 为有效 PID（游戏 PID 已知时为游戏 PID，否则为启动的进程 PID；`loaderPid` 始终是 loader 子进程 PID） |

`CompatOptions`：`{accountName?, language?, overlay?, mode?: "auto"|"regular"|"steamclient", listenPort?, force?, appId?}`。
`compat_install` 实际命令行：`install --game-dir <gameDir> --manifest <crewpack.json> [--appid <appId>] --account-name <accountName|"Player"> --language <options.language|settings.language|schinese> --overlay=<overlay> --mode <steamclient|regular|auto> --listen-port <options.listenPort|47584> [--gbe-dir <resolvedPayloadDir>] [--gbe-release <resolvedRelease>] [--force] --json`。
- `overlay` 缺省取 `settings.overlay`（默认 true）；`mode` 缺省 `overlay ? steamclient : regular`；显式 `mode` 优先（`auto` 交给 crew-compat）。
- `account_name` 只来自调用方（前端始终传当前显示名），不再有账号名设置。
- `--gbe-dir` 取 `resolve_gbe_payload()`；找不到时不传 `--gbe-dir`，改传 `--gbe-release`（manifest 的 `compatibility.gbeRelease` 或 `2026_09_27`）让 crew-compat 按自己的默认路径查找。`--gbe-release` 与 `--gbe-dir` 一起传时用解析出的目录名。

`CompatStatus`：`{gameId, installed, statePresent, verifyOk, gbeRelease, overlay, appId, mode, launchVia, issues, state, binaryFound, message}`。

### VPN
| 命令 | 参数 | 返回 | 说明 |
| --- | --- | --- | --- |
| `vpn_generate_keypair` | — | `{privateKey, publicKey}` | x25519-dalek `StaticSecret`（OsRng 32B）→ 标准 Base64（44 字符）；存入 `<vpnDir>/keys.json`（按公钥索引；旧 `<library>/vpn/keys.json` 可读） |
| `vpn_get_private_key` | `publicKey` | `string\|null` | 按公钥查私钥（padding 不敏感） |
| `vpn_write_config` | `peerId, privateKey, configText, exportToDocuments?: boolean` | `{libraryPath, exportPath, warnings}` | 校验 peerId `[A-Za-z0-9_-]{1,64}`、私钥为标准 Base64 32 字节、配置含 `[Interface]`；替换 `REPLACE_WITH_CLIENT_PRIVATE_KEY` 写 `<vpnDir>/<peerId>.conf`（0600 尽力）；缺占位符/缺 `REPLACE_WITH_SERVER_PUBLIC_KEY` 给 warnings；`exportToDocuments=true` 另写 `Documents/CrewPlatform/vpn/<peerId>.conf` |
| `vpn_read_conf` | `peerId` | `string\|null` | 读回渲染后的 `.conf`（含私钥；供「复制配置」） |
| `vpn_remove_conf` | `peerId` | `boolean` | 删除 `<vpnDir>/<peerId>.conf`（存在→true） |
| `vpn_wireguard_status` | `peerId?` | `WireguardStatus` | `{installed, exePath, source, managerActive, tunnelName, tunnelActive, serviceExists, message}`；**v3**：`source` 为 `"bundled"`（`<installDir>/wireguard/wireguard.exe`）、`"programfiles"`、`"path"` 或 `null`；**v3.1**：`managerActive` = `WireGuardManager` 服务是否 RUNNING；`peerId` 给定时 `sc.exe query WireGuardTunnel$<peerId>`（服务存在/`RUNNING`/`正在运行` 判定）；未安装/`peerId` 为空时的文案不再提「请先安装 WireGuard」（就绪 →「内置 WireGuard 组件就绪（…）」；缺失 →「内置 WireGuard 组件缺失（客户端包不完整）。未找到 <安装目录>\wireguard\wireguard.exe。请重新下载并解压完整的 Crew Platform 客户端包。」）；管理器未运行且无隧道时的状态 →「VPN 未连接（首次连接会自动安装 WireGuard 管理器服务，并在需要时请求管理员授权（UAC）。）」 |
| `vpn_connect` | `peerId` | `WireguardActionResult` | 需已存在的 `<vpnDir>/<peerId>.conf`；已在运行直接返回。**v3.1 先确保 `WireGuardManager` 存在且 RUNNING**：已运行 → 直接进入隧道步骤（无额外 UAC）；否则直接 `sc start`（若服务存在但停止）→ 直接 `/installmanagerservice`（`DIRECT_WAIT_MS=3000`，管理员会话下有效）→ 轮询管理器至 Running（直接成功最多 `MANAGER_DIRECT_WAIT_MS=15000`；被结束/非 0 时仅再等 1.5 s 即转提权，避免非管理员久等）；**仍不行 → 一次 UAC 合并脚本**（`MANAGER_SCRIPT_WAIT_SECS=30` 内等管理器 Running → 仅当隧道服务存在才 `/uninstalltunnelservice` → `/installtunnelservice <conf>`，退出码=最后一步）。之后：清理残留服务（best-effort，直连 3 s）→ 直连 `/installtunnelservice <conf>` → 轮询 1.5 s；仍未运行 → **一次 UAC 提权重试**（管理器仍在时 `run_wireguard_elevated`；管理器消失则再走合并脚本）→ 轮询服务（提权进程已退出 ≤10 s，仍在等 UAC ≤6 s）。成功 → `{message:"VPN 已连接（隧道 <peerId>）。", tunnelActive:true}`。失败返回中文 `Err`：`vpn_elevation_cancelled: 已取消管理员授权（UAC），VPN 操作未完成。`（PowerShell 输出含 canceled/cancelled/取消）／`vpn_elevation_failed: …`／`vpn_manager_install_failed: 未能启动 WireGuard 管理器服务（WireGuardManager，退出码 N）…`（UAC 结束但管理器仍非 Running）／`vpn_connect_failed: 等待管理员授权（UAC）超时…`／`vpn_connect_failed: 未能启动 VPN 隧道 <peerId>…`（附 WireGuard 输出） |
| `vpn_disconnect` | `peerId` | `WireguardActionResult` | 无该服务 → 直接成功（「VPN 未连接（隧道 <peerId> 未在运行）。」）；**v3.1**：隧道存在但 `WireGuardManager` 未运行 → `vpn_manager_missing: 未找到正在运行的 WireGuard 管理器服务（WireGuardManager）…`（不安装管理器）；否则 `/uninstalltunnelservice` 直连 3 s → 轮询 1.5 s 服务消失则成功；否则一次 UAC 提权重试 → 轮询 ≤10 s/6 s。失败：`vpn_elevation_cancelled: …`／`vpn_elevation_failed: …`／`vpn_disconnect_failed: 未能移除 VPN 隧道服务 …` |

**内置 WireGuard、管理器服务与 UAC 提权（v3 / v3.1，`vpn.rs`）**

- `lookup_wireguard()`：`settings::bundled_wireguard_exe()`（`<installDir>/wireguard/wireguard.exe`，非 Windows 为 `wireguard/wg`）→ `settings::default_wireguard_exe()`（`%ProgramFiles%/WireGuard/wireguard.exe` / `/usr/bin/wg`）→ `PATH`。`WG_MISSING_MSG = "内置 WireGuard 组件缺失（客户端包不完整）"` 仅在三处全缺时出现。
- **为什么需要管理器（v3.1）**：官方 wireguard-windows 在干净 Windows 上直接 `/installtunnelservice` 会失败并报 “The specified service does not exist as an installed service.”——隧道服务 `WireGuardTunnel$<name>` 由 `WireGuardManager` 服务创建（该服务由 `/installmanagerservice` 注册，指向所执行的 wireguard.exe，自动启动；驱动/适配器由 wireguard.exe 内嵌资源在隧道启动时安装）。因此 `connect` 先 `sc.exe query WireGuardManager`：
  - 已 RUNNING → 走原流程（无额外 UAC）。
  - 不存在/未运行 → `ensure_manager_direct()`：服务存在但停止先直连 `sc start WireGuardManager`；否则直连 `wireguard.exe /installmanagerservice`（3 s 超时 kill——管理员会话下直接成功并轮询至 Running，最多 15 s；非管理员被结束/非 0 则只再等 1.5 s）。
  - 直接没成功 → `run_script_elevated()`：把 `build_manager_tunnel_script()` 生成的脚本以 **UTF-8 BOM** 写入 `%TEMP%\crew-wg-elevated-<pid>-<ms>.ps1`，外层 PowerShell 执行 `Start-Process -FilePath <powershell.exe> -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-File','<tmp>' -Verb RunAs -PassThru -Wait; exit $p.ExitCode`（**只弹一次 UAC**；结束即删除临时文件）。脚本内容：`& $wg '/installmanagerservice'` → 最多等 30 s 直到 `Get-Service WireGuardManager` 的 `Status -eq 'Running'` → `Start-Sleep 500ms` → **仅当 `Get-Service WireGuardTunnel$<peer>` 存在才** `/uninstalltunnelservice <peer>`（避免对不存在的隧道调用时 WireGuard 弹出自己的错误框阻塞脚本）→ `/installtunnelservice <conf>` → `exit $LASTEXITCODE`。所有路径/peer 用 PowerShell 单引号字面量（`ps_quote`）。
- 直连：`run_wireguard(exe, args, wait_ms)` 用 `binaries::hidden_command`（无窗口）spawn；超过 `wait_ms` 仍未退出则 **kill 并 wait**（未提权时 WireGuard 会停在自己的错误框上；它没有管理员权限不可能改变服务），返回 `exited:false` 以触发提权。
- 单命令提权：`run_wireguard_elevated(exe, args, wait_ms)` 仍用于「管理器已运行、仅需提权安装/卸载隧道」：外层 `powershell.exe -NoProfile -NonInteractive -Command "$ErrorActionPreference='Stop'; $p = Start-Process -FilePath '<exe>' -ArgumentList '<a1>','<a2>' -Verb RunAs -PassThru -Wait; exit $p.ExitCode"`（由 `build_elevated_start_script()` 生成）。
- 提权脚本退出码分类（`run_powershell_outer()`）：0 → 成功（随后仍以服务状态为准）；非 0 且输出含 `canceled`/`cancelled`/`取消` → `vpn_elevation_cancelled: …`；其他非 0 → `vpn_elevation_failed: 管理员授权执行 WireGuard 失败（退出码 N）：<输出>`；`wait_ms`（`ELEVATE_WAIT_MS=120000`）内未结束（UAC 提示仍悬挂）→ 返回 `exited:false`，由调用方再轮询服务并最终报「等待管理员授权（UAC）超时」。
- `ensure_manager_direct()` / `connect` 的判定：提权脚本结束后：管理器 Running 且隧道 Running → 成功；未退出（UAC 挂起）→ `vpn_connect_failed: 等待管理员授权（UAC）超时…`；退出但管理器未 Running → `vpn_manager_install_failed: …`（文案提示关闭 WireGuard 自己的提示框并以管理员重试）；管理器 Running 但隧道服务存在未运行/不存在 → 原有 `vpn_connect_failed:` 两类。
- 错误码前缀由前端 `friendlyVpnError()` 去掉后再展示（`vpn_elevation_cancelled|connect_failed|disconnect_failed|elevation_failed|manager_install_failed|manager_missing`）。
- Windows 上 `#[cfg(all(test, windows))] mod elevation_script_tests` 有 8 个单测：`ps_quote` 转义；`manager_install_args()`=`["/installmanagerservice"]` / `MANAGER_SERVICE` / 隧道名；`wg_tunnel_name` 的 UUID→32 位/保留名/截断映射；`build_elevated_start_script` 的文件/参数引号、空白包 `"`、`-PassThru -Wait`/`exit $p.ExitCode`、拒绝含 `"` 的参数；`build_manager_tunnel_script` 步骤顺序（installmanagerservice → 等 Running → 条件卸载 → installtunnelservice → exit）、`AddSeconds(30)`、路径含空格/单引号转义、UUID peer 的隧道名断言。**脚本在 UAC 点「是」后的真实执行、v3.2 修复后的首次连接成功路径均未实测**（见下「已知限制」）。
- **v3.2 隧道名修复（「Tunnel name is not valid」）**：wireguard-windows 的隧道名（= 配置文件文件名去掉 `.conf`）必须匹配 `^[a-zA-Z0-9_=+.-]{1,32}$` 且不能是 Windows 保留设备名（`conf.TunnelNameIsValid`，见官方 `conf/name.go`）。此前客户端直接把 peerId（服务端发放的 36 字符 UUID）当作隧道名/配置文件名，本机真机点「启动」时 `wireguard.exe /installtunnelservice` 弹 **"Tunnel name is not valid"**。现在新增 `wg_tunnel_name(peer_id)`：合法短 id 原样（`selftest-peer`、`peer-1` 不变）；否则去连字符（UUID `550e8400-e29b-41d4-a716-446655440000` → `550e8400e29b41d4a716446655440000`，32 位）；仍超长则截取前 32 个合法字符；Windows 保留名（CON/PRN/AUX/NUL/COM1-9/LPT1-9）加 `wg-` 前缀。`conf_path`、`tunnel_service_name`、提权脚本的 `/uninstalltunnelservice <tunnelName>`、`/installtunnelservice <conf>`、`wireguard_status.tunnelName` 均使用该名字。`elevation_script_tests` 增至 8 个（含 UUID 映射/保留名/截断与 UUID 提权脚本断言）。
- 密钥/配置格式与 `vpn/` 目录不变；旧版本按 `<peerId>.conf` 写过的文件会留在 vpn 目录（无害，可手动删除）。

端点/服务器公钥/子网等由前端从 `GET /api/v1/vpn/info` 读取；Rust 不保存端点，也不访问网络。`open_external_url` 已删除。

## 游戏库导入细节

- 目标：`<installDir>/Games/<gameId>`（`crewpack.json` + `game/`）。gameId 必须匹配 `^[a-z0-9][a-z0-9._-]{1,63}$`（管理员发布用更严的 slug 规则，见上）。
- `crewpack.exe` 参数顺序（Go flag 要求 flags 在位置参数前）：`verify --json <zip>`、`inspect --json <zip>`、`extract --dest <dir> --json <zip>`、`build --game-dir … --out <zip>`。
- `.sha256` 边车（`<zip>.sha256`，格式 `<64hex>  <文件名>`）存在时与 `inspect` 的 `archiveSha256` 比对，不一致报错（中文）。
- 导入前目标目录必须不存在（否则「已存在：请先删除旧版本」）。
- 源目录导入校验：`sourceDir` 为目录；title 1..120；gameId 规则；version `^[a-z0-9][a-z0-9._+-]{0,63}$`；exe 为相对路径（`/` 分隔，无 `..`、盘符、反斜杠）；workingDir 相对路径或 `.`；appId 1..4294967295。
- 一次 `library_import_*` 的 `ImportOutcome.messages` 示例：`已导入「X」到 …`、`已自动准备 GBE：GBE 安装完成（2026_09_27）`、`GBE 校验通过，可以直接启动`；`warning` 非空表示导入成功但 GBE 未就绪（如缺载荷、安装失败、verify 未过），消息会提示点「修复 GBE」。

## 无窗口自测（`CREW_CLIENT_SELFTEST=1`）

运行：构建 exe 后设 `CREW_CLIENT_SELFTEST=1` 直接执行；最后一行 `SELFTEST_OK`（退出码 0）或 `SELFTEST_FAILED (n)`（退出码 1）。全部操作在 `%TEMP%\crew-client-selftest`（`CREW_SELFTEST_ROOT` 可改）内：重定向 `APPDATA/LOCALAPPDATA/USERPROFILE/HOME`，并设置 `CREW_INSTALL_DIR=<root>\install`（因此不会在 exe 旁产生 data/Games/vpn/dist）。

| 环境变量 | 作用 |
| --- | --- |
| `CREW_SELFTEST_SOURCE` | 源游戏目录（默认向上查找 `testdata/crewpack/sample-game`） |
| `CREW_SELFTEST_EXE` | 启动 exe 相对路径（默认 `DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe`） |
| `CREW_SELFTEST_APPID` | AppID（默认 480） |
| `CREW_SELFTEST_GBE_DIR` | GBE 载荷目录（默认向上查找 `bin/gbe/<最新>` 优先，其次 `testdata/gbe/<最新>`；设置后以 `CREW_GBE_DIR` 传给载荷解析） |
| `CREW_SELFTEST_ZIP` | 额外导入一个 zip（带边车）并删除 |
| `CREW_SELFTEST_WIREGUARD`（v3） | 内置 `wireguard.exe` 来源（默认向上查找 `bin/wireguard/wireguard.exe` 或 `<上级>/wireguard/wireguard.exe`）；自测会复制到 `<installDir>/wireguard/wireguard.exe` 验证 bundled 优先，再临时移走验证缺失分支并恢复 |
| `CREW_SELFTEST_SLEEPY`（v3） | 真实休眠小 exe（默认向上查找 `client/src-tauri/testdata/sleepy-game.exe` 或 `<上级>/testdata/sleepy-game.exe`）；复制进夹具源目录替换游戏 exe |
| `CREW_SELFTEST_CREWPACK` / `CREW_SELFTEST_COMPAT` | 预留（当前不使用：CLI 由 exe 位置自动定位） |

自测内容（与 `client/README.md`「已验证结果」一致）：便携路径与设置（含旧格式容忍）、`CREW_SERVER_URL` 运行时配置、Ed25519 密钥（生成/拒绝覆盖/导入/签名原文/验签/强制替换/无密钥错误）、VPN 密钥/配置（密钥对/私钥查找/配置写入替换/导出/告警/非法输入/remove_conf/read_conf/旧 keys.json 兼容）、**内置 WireGuard（v3/v3.1）**（bundled 优先且 `source="bundled"`、状态文案不含「请先安装」、缺失 →「内置 WireGuard 组件缺失（客户端包不完整）」且 connect/disconnect 报同样中文错误、恢复后回到 bundled；**v3.1：打印 `managerActive` 观测值；无隧道时 `disconnect` 为安全 no-op；管理器未运行且无隧道时状态文案含「管理器」；自测从不调用 `/installmanagerservice` 或 `/installtunnelservice`、不安装/启动任何系统服务、不触发 UAC**——仅在系统也无 WireGuard 时验证缺失分支，否则 `[skip]`）、`scan_source_dir`、源目录导入全流程（自测把夹具复制到 `<root>/source/sample-game` 并用 sleepy exe 替换游戏 exe：自动 steamclient GBE → verify → launch-info → **`game_launch` loader 模式 + 监视线程：`launchVia=loader`/`gameExe`/`monitor=process`，真实 loader 拉起 sleepy 进程，loader 先退出后运行状态仍在、`gamePid` 被观测到，游戏退出（约 3.5–4.1 s）后清除** → sync_gbe_account_name → uninstall → regular 安装 → direct launch-info → 重复导入拒绝 → list）、`admin_add_game`（dist zip + sha 边车 + 自动 GBE + manifestJson + distZipPath）、`admin_publish_info(false/true)`（复用 / 仅原始文件重建，inspect 断言不含 GBE 注入文件）、zip 导入与篡改边车拒绝、`resolve_drop_paths`、`open_install_subdir` 校验、删除/清理。若 `CREW_SELFTEST_SLEEPY` 缺失（或源目录没有 `CREW_SELFTEST_EXE` 对应文件），游戏进程断言打印 `[skip]` 并等待 20 秒 loader 回退分支；若 `crew-compat.exe` 尚未提供 `set-account`，对应检查打印 `[skip]` 而非失败（当前 `bin/crew-compat.exe` 已支持，检查为 `[ok]`）。

## 已知限制（Rust 侧）

- **真实 WireGuard 隧道 / 管理器安装 / UAC 成功路径未验证**（v3/v3.1 最大缺口）：当前 Windows 会话非管理员；`/installmanagerservice`、`/installtunnelservice`、`/uninstalltunnelservice` 需要管理员/UAC，而 UAC 安全桌面无法自动化。已验证：内置组件查找与 `source`、缺失文案/错误、配置写入、`vpn_connect` 触发 UAC 弹窗后失败（通过结束 PowerShell 子进程模拟）→ 返回 `vpn_elevation_failed` 类错误、6 个提权脚本构造单测（见上）、自测的安全分支（无隧道 disconnect no-op、管理器状态文案、不触达系统服务）。**v3.1 未验证（重点）**：干净机器上 `/installmanagerservice` 真正注册并启动 `WireGuardManager`（`sc query` 观测到 RUNNING）、`build_manager_tunnel_script` 在 UAC 点「是」后的真实执行（UTF-8 BOM 临时 `.ps1` 被 Windows PowerShell 5.1 正确执行、`Start-Process -PassThru -Wait` 的 `$p.ExitCode` 回传、`Get-Service` 检查与等待逻辑、含空格/CJK 路径）、一次 UAC 合并脚本成功后隧道 RUNNING、`vpn_manager_install_failed:` 在真实失败下触发、管理器已运行后直连 `/installtunnelservice` 仍需 UAC 的路径、管理员会话全直连无 UAC、`vpn_manager_missing:` 分支（管理器缺失而隧道存在）。**v3 未验证（遗留）**：UAC 点「是」后 `Start-Process -Wait` 成功返回、服务进入 RUNNING、`sc query` 对真实 `WireGuardTunnel$<peerId>` 的识别、`/uninstalltunnelservice` 成功删除、自动断开成功、`wintun.dll` 驱动安装（内置组件里已有 `wintun.dll`，但未实际建隧道）。
- **UAC 取消判定**：`canceled`/`cancelled`/`取消` 子串匹配依赖 PowerShell 本地化输出；若未命中会把取消显示为 `vpn_elevation_failed`（仍走同一失败确认框，仅文案/错误码不同）。v3.1 合并脚本的取消同样落在这里（外层 `Start-Process -Verb RunAs` 抛错 → 外/内 PowerShell 非 0 输出）。
- **非管理员的直连尝试**：`run_wireguard` 超时（3 s）会 kill 启动的 `wireguard.exe`；未提权时该进程可能短暂显示 WireGuard 自身的权限错误框。v3.1 首次连接会依次直连 `sc start`（若管理器已安装但停止）/`/installmanagerservice`（各 3 s）再弹 UAC。以管理员身份运行客户端可避免。`connect` 在管理器未运行时最多弹一次 UAC（合并脚本），管理器已运行时至多一次（隧道）；`disconnect` 至多一次；`ELEVATE_WAIT_MS=120000` 等待用户点 UAC；若用户一直不点，服务轮询超时后返回 `vpn_*_failed`（UAC 提示可能仍在屏幕上，点取消/关闭即可）。提权内运行的 `wireguard.exe` 若失败可能弹出它自己的错误框：合并脚本会等用户关闭后才退出（受 120 s 等待上限约束），错误码提示用户先关闭 WireGuard 提示框。
- **管理器服务依赖（v3.1）**：`vpn_connect` 假定 `/installmanagerservice` 在当前官方 wireguard-windows 版本下的行为（注册 `WireGuardManager`、自动启动、已存在时重装/启动）；`vpn_disconnect` 假定管理器 Running 时 `/uninstalltunnelservice` 能移除隧道。若用户机器上管理器服务被禁用/策略阻止，会得到 `vpn_manager_install_failed:` 类错误。
- **游戏进程检测（loader 模式）**：按 manifest `launch.executable` 的**文件名**用 `tasklist /FI "IMAGENAME eq <name>" /NH /FO CSV` 轮询（350 ms，无新增依赖）；排除 loader PID。限制：若真实游戏进程名与 manifest 文件名不一致（如启动器换名/注入到别的进程），20 秒内看不到 → 回退 loader 生命周期（`monitor=loader`）并把 loader 子进程当游戏（旧行为）；`tasklist` 不可用/被安全软件拦截时同样回退；非 Windows 直接回退。同名多进程会取第一个非 loader PID（若同时跑两个同名游戏，可能相互干扰）。20 秒回退分支本次未在 selftest 实际等待（selftest 用 sleepy 走进程分支；原始假 exe 的 20 秒分支由逻辑与 `[skip]` 路径覆盖）。direct 模式不受影响（仍 `child.wait()`）。
- 真实商业游戏启动/注入/覆盖层/联机未验证（真实 `steamclient_loader_x64.exe` + 真实 GBE 载荷 + `sleepy-game.exe` 真实小 exe 已验证 loader 拉起进程、loader 先退出依然运行、进程结束清除；窗口与 selftest 均观察到 `DemoGame-Win64-Shipping.exe`）。sleepy 是控制台程序，窗口验证时短暂出现终端窗口（真实游戏不会）。
- `auth-key.json` 在 Windows 上无 ACL 限制（仅普通文件），Unix 写 0600 尽力而为；`vpn/keys.json`、`vpn/*.conf` 同样。
- `admin_add_game` 的 `gameId` 必须是 slug 形式（小写字母/数字/连字符、≤48 位），否则报错（平台 catalog 的 slug 规则限制）；普通成员源目录导入仍接受 `[a-z0-9][a-z0-9._-]{1,63}`。
- `resolve_drop_paths` 只看路径本身（是否目录/是否 `.zip`），不做内容预检；内容校验在导入时进行。
- 未在 `cargo build --release` 下构建（`panic = "abort"`、`lto = true`、`opt-level = "s"`、`strip = true` 已配置，未实测）。
- Linux/macOS 分支（`xdg-open`/`open`、`/usr/bin/wg`、`XDG_CONFIG_HOME`、无 `tasklist` → 回退、无 UAC → `vpn_elevation_failed`、`ps_quote` 仅在 Windows 编译测试）未构建/测试。
