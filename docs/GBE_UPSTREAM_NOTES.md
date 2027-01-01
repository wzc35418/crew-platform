# gbe_fork 上游资料笔记（2026-12-30 研究）

本文件记录本机调研得到的 **gbe_fork 上游事实**，供 `crew-compat` 与 Phase 0 决策参考。标注「已读到源码/文档」的内容有出处；标注「未验证」的内容没有真机跑过。

## 1. 仓库与版本

- 仓库：<https://github.com/Detanup01/gbe_fork>（Goldberg Emulator fork，LGPL-3.0）。默认分支 `dev`。
- 最新 release（截至 2026-12-30 查询 GitHub API）：`release-2026_09_27`（发布于 2026-09-27）。资产：
  - `emu-win-release-vs22.7z` / `emu-win-release-vs26.7z`（各约 12.8 MB）
  - `emu-win-debug-vs22.7z` / `emu-win-debug-vs26.7z`（约 76-78 MB）
  - `emu-linux-release.tar.bz2`、`emu-linux-debug.tar.bz2` 等
  - 另有两个 `migrate_gse-win*.7z` 工具包
- **发布资产获取**：`github.com/.../releases/download/...` 在本机直连返回 401 未授权页面（curl 与 GitHub API asset 端点均如此）；后经 `https://ghproxy.net/` 镜像成功下载 `emu-win-release-vs22.7z`（13,455,496 字节，SHA-256 `300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85`，与 GitHub API 报告的资产大小一致），已用 bsdtar 解压核对（解压目录 `.tools/research/gbe-win-release-vs22/release/`，不入库）。**真实 release 的内部结构见第 2.0 节。**

## 2. 上游目录与配置格式（已读上游 README/示例配置）

来源：
- `post_build/README.release.md`（<https://github.com/Detanup01/gbe_fork/blob/dev/post_build/README.release.md>）
- `post_build/steam_settings.EXAMPLE/` 下的示例 ini（已拉到 `.tools/research/gbe-examples/`，不入库）

### 2.0 真实 release-2026_09_27（vs22 包）解压结构（已核对）

顶层目录为 `release/`：

| 路径 | 大小 | 说明 |
| --- | --- | --- |
| `release/regular/x64/steam_api64.dll` | 11,431,336 | 常规版：直接替换游戏的 `steam_api64.dll` |
| `release/regular/x86/steam_api.dll` | 9,192,360 | 常规版 x86 |
| `release/experimental/x64/steam_api64.dll` | 22,777,768 | experimental：LAN-only 屏蔽 + CPY 支持（README.experimental.md） |
| `release/experimental/x64/steamclient64.dll` | 111,016 | experimental 配套 |
| `release/experimental/x86/steam_api.dll` + `steamclient.dll` | 19,997,096 / 92,072 | 同上 x86 |
| `release/steamclient_experimental/steamclient.dll` | 19,845,544 | steamclient 模式（experimental 版）后端 |
| `release/steamclient_experimental/steamclient64.dll` | 22,596,008 | steamclient 模式 x64 后端（**overlay 所在**） |
| `release/steamclient_experimental/GameOverlayRenderer.dll` | 1,928,104 | overlay 渲染器（x86） |
| `release/steamclient_experimental/GameOverlayRenderer64.dll` | 1,946,536 | overlay 渲染器（x64） |
| `release/steamclient_experimental/steamclient_loader_x64.exe` | 351,656 | ColdClientLoader 改进版 loader（x64） |
| `release/steamclient_experimental/steamclient_loader_x86.exe` | 286,632 | 同上 x86 |
| `release/steamclient_experimental/ColdClientLoader.ini` | 2,554 | loader 配置模板 |
| `release/steamclient_experimental/extra_dlls/steamclient_extra_x64.dll` | 304,040 | 实验性 StubDRM 内存补丁（可注入） |
| `release/steamclient_experimental/extra_dlls/steamclient_extra_x86.dll` | 251,816 | 同上 x86 |
| `release/steam_settings.EXAMPLE/` | - | 上游配置示例（含 configs.*.EXAMPLE.ini、fonts、sounds 等） |
| `release/tools/generate_interfaces/generate_interfaces_x64.exe` / `_x86.exe` | 290,728 / 240,040 | 生成 `steam_interfaces.txt`（regular 模式用） |
| `release/tools/lobby_connect/lobby_connect_x64.exe` / `_x86.exe` | 11,043,240 / 8,868,776 | 独立的大厅连接工具 |
| `release/CHANGELOG.md`、`CREDITS.md`、`README.release.md`、`experimental/README.experimental.md`、`steam_old_lib/Steam.dll` | - | 文档/许可与旧库 |

结论（**已由解压内容确认**）：

- **overlay（`enable_experimental_overlay=1` + Shift+Tab + GameOverlayRenderer）只在 `steamclient_experimental/` 这套 steamclient 模式（loader 启动）里**；`regular/` 只有 `steam_api(64).dll`，`experimental/` 是 LAN-only 替换版。
- `steamclient_experimental/README.experimental_steamclient.md` 的要求：把这套文件放到游戏目录，**保留原 `steam_api(64).dll`**；配置（`steam_settings/`）放在 `steamclient(64).dll` 旁（即游戏目录）；用 `steamclient_loader_x64.exe`（或 x86）启动；`ColdClientLoader.ini` 指定 `Exe`/`ExeRunDir`/`ExeCommandLine`/`AppId`/`SteamClientDll`/`SteamClient64Dll` 及注入项。
- `extra_dlls/steamclient_extra_x64.dll` 仅用于实验性 StubDRM 内存补丁（inject），不是 overlay 必需；`DllsToInjectFolder` 默认空。
- 真实 release 中**没有** TDTD 的 `td.exe` / `www.tdtd.club.ini` / `tdtd/`；TDTD 是另一套打包。

**仍未验证**：真实游戏里用 loader 启动、overlay 是否能开、邀请/接受/通知是否工作、中文显示、是否崩溃；需要在真机按 `docs/VERIFICATION_CHECKLIST.md` A 节执行。

关键事实：

1. **游戏侧目录名是 `steam_settings/`**（不是 TDTD 改版的 `tdtd/`）。GBE 的 `configs.*.ini`、`steam_appid.txt`、`supported_languages.txt`、`fonts/` 都在 `steam_settings/` 里，放在模拟器 DLL 旁边。
2. 上游 release README 的「How to use」：把游戏里的 `steam_api(64).dll` 替换为 emu 的 DLL；用工具生成 `steam_settings` 文件夹；需要 `steam_interfaces.txt`（由 `generate_interfaces` 生成，放入 `steam_settings`）；把示例 `configs.xxx.EXAMPLE.ini` 复制进 `steam_settings` 并去掉 `.EXAMPLE` 后缀；只保留需要的选项。
3. 全局配置目录（联机时自动生成）：`%appdata%\GSE Saves\`（Windows），其中可放 `configs.main.ini`、`configs.user.ini`、`configs.app.ini`、`configs.overlay.ini` 等；本地 `steam_settings/` 内的配置始终覆盖全局配置。
4. `steam_appid.txt` 查找顺序：`steam_settings/steam_appid.txt` → 游戏运行目录 → `steam_api` DLL 旁边；也可用环境变量 `SteamAppId`/`SteamGameId`。上游推荐总是写 `steam_settings/steam_appid.txt`。
5. `configs.user.ini` 的 `[user::general]`：`account_name`（默认 `gse orca`）、`language`（必须出现在 `supported_languages.txt`，否则忽略）、`account_steamid` 等；`[user::saves]` 有 `local_save_path`、`saves_folder_name`。
6. `configs.overlay.ini` 相关节/键（示例文件原文）：
   - `[overlay::general] enable_experimental_overlay=0`（**1=启用实验性覆盖层，可能崩溃**）、`disable_achievement_notification`、`disable_friend_notification`、`disable_achievement_progress`、`hook_delay_sec`、`renderer_detector_timeout_sec` 等
   - `[overlay::hotkeys] key_combo=shift + tab`（默认值；`screenshot_combo=f12`）
   - `[overlay::appearance] Font_Override=...`（字体先找 `steam_settings/fonts`，再找全局 `GSE Settings/settings/fonts`）、`Font_Size=20.0`、通知/背景颜色与位置等
7. `configs.main.ini` 相关键（示例文件原文）：
   - `[main::general] matchmaking_server_list_actual_type=0`
   - `[main::connectivity] disable_lan_only=0`、`disable_networking=0`、`listen_port=47584`（默认端口）、`offline=0`
   - `[main::misc] enable_steam_preowned_ids=0` 等
8. `configs.app.ini` 相关键：`[app::dlcs] unlock_all=0`、`[app::paths]`、`[app::cloud_save::general]` 等。
9. **覆盖层（Overlay）**：README.release.md 第 272-286 行明确写：
   - “**Note: at the moment this feature is only enabled in the experimental builds**”
   - “**It's a highly experimental feature, use at your own risk**”
   - 通过修改 `configs.overlay.ini` 设置 `enable_experimental_overlay=1` 启用，`SHIFT-TAB` 打开；基于第三方 [Ingame Overlay](https://github.com/Nemirtingas/ingame_overlay)。
   - 邀请提示音（`overlay_friend_notification.wav`）、成就提示音等“目前仅 Windows experimental builds 启用”。
   - `auto_accept_invite.txt`（放在 `steam_settings`）：“at the moment this feature is only enabled in the experimental builds”；空文件=接受任何人邀请；列 SteamID64 则仅自动接受列表内好友的邀请。
   - 上游 release 的更新日志（release-2026_09_27）含 “Fix overlay lobby invites ignoring the lobby ID”，但 README 仍称 overlay 只在 experimental builds 启用。
   - `post_build/README.experimental.md` 描述的是 **experimental 构建的 LAN-only 网络屏蔽 + CPY 兼容 + 内存加载 DLL**，与 overlay 说明不是同一份文档。`post_build/README.experimental_steamclient.md` 介绍 `steamclient_experimental`（ColdClientLoader 注入）。
10. `package_win.bat`（上游打包脚本）显示 release 包会带：`steam_settings.EXAMPLE/`、`README.release.md`、`CHANGELOG.md`、`CREDITS.md`、experimental 子目录（`README.experimental.md`）、`steamclient_experimental/`（ColdClientLoader 示例与 `ColdClientLoader.ini`）、`tools/generate_interfaces`、`tools/lobby_connect` 等。**具体 DLL/EXE 清单由构建产物决定**，本机未拿到官方 7z，清单需在真机解压核对。
11. `ColdClientLoader` 文档（`post_build/win/ColdClientLoader.EXAMPLE/README.md`）：需修改 `ColdClientLoader.ini` 指向 `extra_dlls`；`load_order.txt` 强制 DLL 注入顺序。`steamclient_experimental` 是注入/冷启动路线；普通用法仍是把 `steam_api(64).dll` 换成 emu DLL。
12. README 还提醒：不要同一台机器同时用同一个 appid 跑多个 steam 游戏（网络会冲突）；Windows 构建有自签名假证书，可能触发杀毒误报；**不要**把假证书装进证书库。

## 3. 与 TDTD 改版的差异（为什么不能用 `tdtd/`）

- TDTD 包（用户本地 `局域网联机工具备份.zip`）用根目录 `td.exe` + `www.tdtd.club.ini` + `tdtd/` 目录 + `steamclient_extra_x64.dll`；其 `tdtd/configs.overlay.ini` 里的键名/节名（如 `[main::connectivity]` 下混放）与本笔记的上游示例**不完全一致**。
- 本项目只使用上游 gbe_fork：配置目录固定为 `steam_settings/`，键名以本笔记第 2 节的上游示例为准。`crew-compat` 不复制 TDTD 的 `td.exe`，也不生成 `tdtd/`。

## 4. 本机未验证 / 需要真机确认的事项（Phase 0）

1. 官方 release 资产（`emu-win-release-vs22.7z`）已解压核对（见 §2.0）：overlay 相关 DLL（`GameOverlayRenderer(64).dll`）与 `steamclient_experimental` 存在，README 称 overlay 仅 experimental 构建启用。**仍需在真实游戏里用该套文件按 Shift+Tab 实测**（是否打开、是否崩溃、邀请/通知/中文字体）；若要对比自编译/experimental 构建也在此项记录。
2. `steam_interfaces.txt` 是否所有游戏都需要；`generate_interfaces` 的用法。
3. GBE 的 LAN 发现/大厅邀请是否依赖二层广播；在三层 WireGuard VPN（10.x 子网）下能否互相发现（README.experimental 说 “VPN LAN as long as you use standard LAN ips 10.x.x.x, 192.168.x.x” 是 LAN-only experimental 构建的说明，仍需实测）。
4. 真实游戏（Meltdown Crew，AppId 4824220，Unreal 游戏，启动链 `MeltdownCrew\Binaries\Win64\MeltdownCrew-Win64-Shipping.exe`，原包带 OnlineFix/StubDRM）与上游 GBE 的兼容性（计划明确只支持合法拥有、无 DRM 的游戏，不内置 DRM 绕过）。
5. 中文字体显示：overlay 示例默认字体为 Roboto；中文显示需将可用的中文字体放进 `steam_settings/fonts/` 并设置 `Font_Override`（需实测）。
6. `crew-compat` 已支持直接以解压后的上游 `release/` 目录作为 `--gbe-dir`（无 `gbe.json` 时按 §2.0 的真实结构默认映射：`regular/x64/steam_api64.dll` 与 `steamclient_experimental/*`），也支持 `gbe.json` 自定义（见 docs/CONTRACT.md 第 4 节）。**已用真实 release `release-2026_09_27` 载荷对夹具游戏副本做过文件级往返**（install→verify→launch-info→uninstall 快照还原，见 `docs/GBE_COMPAT.md` §12）；**尚未在真实游戏上启动/注入/联机验证**。
