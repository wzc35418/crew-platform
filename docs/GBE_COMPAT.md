# crew-compat（GBE 安装器）行为说明与状态格式

状态：**已实现并有自动化测试**（`internal/compat`、`cmd/crew-compat`；见 `docs/CONTRACT.md` 第 4 节）。
**诚实声明**：

- 上游 `gbe_fork release-2026_09_27` 的 `emu-win-release-vs22.7z` 已由 lead 解压核对（SHA-256 `300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85`，解压目录 `.tools/research/gbe-win-release-vs22/release/`），本安装器的 `release/` 默认映射与 `ColdClientLoader.ini` 字段依据该结构与上游 README 编写。
- 自动化测试**只使用合成夹具**（`testdata/gbe/fixture-gbe-2026_09_27/`，纯文本假 DLL/EXE/字体，不是真实 GBE 二进制）。开发时另用**真实 release 载荷**对夹具游戏的副本做过 `install → verify → --force regular → verify → uninstall` 的手动冒烟（见 §12），**没有在任何真实游戏上运行过 GBE/overlay/loader**。
- overlay 在上游仍是 experimental 功能（README：`enable_experimental_overlay=1`、Shift+Tab、“use at your own risk”），且只在 `steamclient_experimental`（steamclient 模式）里可用；`regular/` 只有 `steam_api64.dll` 替换版。
- 本工具不修改/不覆盖游戏原始 exe，不复制 TDTD 的 `td.exe`/`tdtd/`，不内置任何 DRM 绕过。

## 1. 安装模式

| 模式 | 做什么 | 启动方式 | overlay |
| --- | --- | --- | --- |
| `regular` | 把载荷的 `regular/x64/steam_api64.dll`（及可选 `regular/x86/steam_api.dll`）覆盖到 `<gameDir>/steam_api64.dll`（原文件备份到 `.crewcompat/backup/`）；不生成 loader ini | 直接启动 manifest 的 `launch.executable`（`launchVia=direct`） | 配置里仍可写 `enable_experimental_overlay`，但 regular DLL 不会启用 overlay（无效） |
| `steamclient` | 复制 `steamclient_experimental/` 的 `steamclient.dll`、`steamclient64.dll`、`GameOverlayRenderer*.dll`、`steamclient_loader_x64.exe`（+ 可选 x86 loader / `extra_dlls/`）到 `<gameDir>/`；**不覆盖原 `steam_api64.dll`/`steam_api.dll`**；生成 `<gameDir>/ColdClientLoader.ini` | 运行 `<gameDir>/steamclient_loader_x64.exe`，由 loader 按 `ColdClientLoader.ini` 启动游戏（`launchVia=loader`） | 可用（`configs.overlay.ini` 中 `enable_experimental_overlay=1` + `key_combo=shift + tab`） |

模式选择（`--mode auto|regular|steamclient`，默认 `auto`）：

- `auto`：`overlay=true` 且载荷的 `steamclient` 模式**可用**（已声明且必需文件齐全）→ `steamclient`；否则载荷的 `regular` 模式可用 → `regular`；都不可用 → `gbe_payload_invalid`（错误信息列出每个模式缺什么/未声明）。
  - 注意：载荷声明了 steamclient 但缺必需文件时，`auto` 会**回退到 regular**（不会报错）；需要严格失败请显式 `--mode steamclient`。`--mode steamclient`/`regular` 要求该模式已声明且必需文件齐全，否则 `gbe_payload_invalid`。
- `steamclient` 模式**必须传 `--manifest`**（`ColdClientLoader.ini` 的 `Exe`/`ExeRunDir`/`ExeCommandLine` 与 launch-info 需要 `launch.executable`/`workingDir`/`args`）；`auto` 在无 manifest 且 `overlay=true` 并选中 steamclient 时报 `manifest_required`。`regular` 模式可无 manifest（此时 `--appid` 必填；launch-info 的 direct `executable` 为空，由客户端回退 manifest）。
- `--inject-extra`：仅 `steamclient` 模式且载荷确有 `extra_dlls`（`role=extra` 或 `to` 位于 `extra_dlls/` 下）时生效：把这些文件复制到 `<gameDir>/extra_dlls/` 并把 `DllsToInjectFolder=extra_dlls` 写入 `ColdClientLoader.ini`。载荷没有 extra 文件时该选项被忽略（state 中 `options.injectExtra=false`）。`extra_dlls/steamclient_extra_*.dll` 是上游实验性 StubDRM 内存补丁，**默认不启用**，是否可用取决于游戏（本项目不含/不提供 DRM 绕过）。
- `experimental/`（LAN-only/CPY 的替换版）**不做默认映射**；需要时可用 `gbe.json` 自定义映射。

## 2. 载荷来源与解析

解析顺序（`--gbe-dir` / 环境变量 `CREW_GBE_DIR` / 默认路径）：

1. `--gbe-dir <dir>`（CLI 显式）；否则环境变量 `CREW_GBE_DIR`；
2. 否则 `%LOCALAPPDATA%/CrewPlatform/gbe/<release>`；
3. 否则 `<crew-compat.exe 所在目录>/gbe/<release>`；
4. 都不存在 → `gbe_dir_not_found`（消息里列出尝试过的路径）。
   - 未指定 release 时默认 `2026_09_27`（`DefaultGBERelease`）。

release 取值优先级：`--gbe-release`（显式覆盖）→ `gbe.json.release` → 载荷目录名末尾的 `YYYY_MM_DD`（如 `fixture-gbe-2026_09_27`）→ `2026_09_27`。显式 `--gbe-release` 与 `gbe.json.release` 不同**不报错**：显式值覆盖（用于管理员重命名/重打包 release）。

`gbeSource`：`gbe.json` 有 `"fixture": true` 或 `source` 文本包含 `fixture` → `fixture`；否则 `upstream`；无 `gbe.json` → `upstream`。

### 2.1 无 `gbe.json`：上游 `release/` 默认映射

`--gbe-dir` 可以直接指向解压后的 `release/` 目录（即包含 `regular/` 与 `steamclient_experimental/` 的目录）：

| 模式 | from | to | role | required |
| --- | --- | --- | --- | --- |
| regular | `regular/x64/steam_api64.dll` | `steam_api64.dll` | `steam-api-emu` | true |
| steamclient | `steamclient_experimental/steamclient.dll` | `steamclient.dll` | `steamclient-emu` | true |
| steamclient | `steamclient_experimental/steamclient64.dll` | `steamclient64.dll` | `steamclient-emu` | true |
| steamclient | `steamclient_experimental/GameOverlayRenderer.dll` | `GameOverlayRenderer.dll` | `overlay` | true |
| steamclient | `steamclient_experimental/GameOverlayRenderer64.dll` | `GameOverlayRenderer64.dll` | `overlay` | true |
| steamclient | `steamclient_experimental/steamclient_loader_x64.exe` | `steamclient_loader_x64.exe` | `loader` | true |
| steamclient | `steamclient_experimental/steamclient_loader_x86.exe` | `steamclient_loader_x86.exe` | `loader-x86` | false |
| steamclient | `steamclient_experimental/extra_dlls/steamclient_extra_x64.dll` | `extra_dlls/steamclient_extra_x64.dll` | `extra` | false |
| steamclient | `steamclient_experimental/extra_dlls/steamclient_extra_x86.dll` | `extra_dlls/steamclient_extra_x86.dll` | `extra` | false |

- 目录存在性决定模式是否声明：有 `regular/` → regular 模式；有 `steamclient_experimental/` → steamclient 模式；两者都没有且无 `gbe.json` → `gbe_payload_invalid`。
- 默认 regular 映射只复制 `regular/x64/steam_api64.dll`（与契约 4.2 示例一致）；`regular/x86/steam_api.dll` 不在默认映射中，需要时可在自定义 `gbe.json` 里加一个 `role: "steam-api-emu-32", required: false` 的条目（测试夹具的 `gbe.json` 就是这样做的）。
- 无 `gbe.json` 时没有字体配置（默认 `Font_Override=` 留空）。
- 必需文件缺失在**选择该模式时**报 `gbe_payload_invalid`（`auto` 则按 §1 规则回退/报错）。

### 2.2 `gbe.json` 描述文件（自定义扁平/任意布局）

```json
{
  "release": "2026_09_27",
  "source": "upstream gbe_fork release-2026_09_27 或 fixture（测试夹具，非真实 GBE）",
  "fixture": true,
  "modes": {
    "regular": [
      { "from": "release/regular/x64/steam_api64.dll", "to": "steam_api64.dll", "role": "steam-api-emu", "required": true }
    ],
    "steamclient": [
      { "from": "release/steamclient_experimental/steamclient.dll", "to": "steamclient.dll", "role": "steamclient-emu", "required": true },
      { "from": "release/steamclient_experimental/steamclient64.dll", "to": "steamclient64.dll", "role": "steamclient-emu", "required": true },
      { "from": "release/steamclient_experimental/GameOverlayRenderer.dll", "to": "GameOverlayRenderer.dll", "role": "overlay", "required": true },
      { "from": "release/steamclient_experimental/GameOverlayRenderer64.dll", "to": "GameOverlayRenderer64.dll", "role": "overlay", "required": true },
      { "from": "release/steamclient_experimental/steamclient_loader_x64.exe", "to": "steamclient_loader_x64.exe", "role": "loader", "required": true }
    ]
  },
  "fonts": ["fonts/*"]
}
```

字段：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `release` | 否 | 非空时必须匹配 `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` |
| `source` | 否 | 文本；含 `fixture`（不区分大小写）→ `gbeSource=fixture` |
| `fixture` | 否 | 布尔；显式覆盖 `gbeSource`（`true`→`fixture`，`false`→`upstream`） |
| `modes` | 是 | 键只能是 `regular`/`steamclient`；值是非空数组（空数组视为未声明；全部为空 → `gbe_payload_invalid`）。未知键报错 |
| `modes.<m>[].from` | 是 | 载荷目录内的相对路径（安全路径规则同 CrewPack：`/` 分隔、无 `..`/`.`、无反斜杠/冒号/保留名等）；必须是普通文件（符号链接不算） |
| `modes.<m>[].to` | 是 | 安装到游戏目录内的相对路径；安全路径规则；不得以 `steam_settings/` 或 `.crewcompat/` 开头；同模式内大小写不敏感唯一 |
| `modes.<m>[].role` | 否 | 角色标签（见下表）；缺省 `payload` |
| `modes.<m>[].required` | 否 | **缺省 true**；`false` 表示可选，文件不存在时跳过 |
| `fonts` | 否 | 字体 glob（相对载荷目录，如 `fonts/*`）；匹配到的普通文件按 basename 复制到 `steam_settings/fonts/`；重复 basename 报错；允许无匹配 |

`gbe.json` 本身 ≤1 MiB；非法 JSON/未知模式键/非法条目 → `gbe_payload_invalid`。文件缺失只在**选择该模式**时报错（`required:true` 缺失 → 该模式不可用并列出缺失项；`required:false` 缺失静默跳过）。

额外约束（`gbe_payload_invalid`）：

- `steamclient` 模式的条目**不允许** `to` 为 `steam_api64.dll` 或 `steam_api.dll`（不区分大小写）——steamclient 模式必须保留原 Steam API DLL。
- `steamclient` 模式必须至少有一个 `role=loader` 的条目（决定 `<gameDir>` 下要启动的 loader 文件名；`--inject-extra` 不会移除 loader）。
- 安装时若某条目的 `to` 等于 manifest 的 `launch.executable`（不区分大小写）→ `target_is_executable`（见 §8）。
- `steamclient` 模式不允许载荷条目 `to=ColdClientLoader.ini`（该文件由安装器生成）。

## 3. `steam_settings/` 生成内容

全部 LF、UTF-8 无 BOM。字体（载荷 `fonts` glob 命中的文件）总是复制到 `steam_settings/fonts/`（与 overlay 开关无关）。`Font_Override` = `--font` 的 basename（若给出）否则第一个 `.ttf`/`.otf` 字体名，否则空。

`steam_settings/steam_appid.txt`

```
4824220
```

`steam_settings/configs.main.ini`

```ini
[main::general]
matchmaking_server_list_actual_type=0

[main::connectivity]
disable_lan_only=0
disable_networking=0
offline=0
listen_port=47584
```

`steam_settings/configs.user.ini`

```ini
[user::general]
account_name=Player
language=schinese
```

> `account_name` 可在安装后随时用 `crew-compat set-account` 修改（见 §7）：只重写该键并保留文件其它键/节/注释；state 的 `options.accountName` 同步更新。

`steam_settings/configs.app.ini`（仅注释，**不写** `unlock_all=1`，不改变行为）

```ini
# Generated by crew-compat.
# Minimal app config: no options are set, no behaviour is changed here.
# DLC unlocking options are deliberately not written (see docs/GBE_COMPAT.md).
```

`steam_settings/configs.overlay.ini`

```ini
[overlay::general]
enable_experimental_overlay=1
disable_achievement_progress=1

[overlay::hotkeys]
key_combo=shift + tab

[overlay::appearance]
Font_Override=CrewCJKFixture.ttf
```

（`--overlay=false` 时第一项为 `0`；`Font_Override=` 可留空。）

`steam_settings/supported_languages.txt`（默认 `schinese`、`english`，可 `--supported-languages a,b` 覆盖）

```
schinese
english
```

`steam_settings/auto_accept_invite.txt`：仅 `--auto-accept-invite` 时生成，空文件（上游说明：空文件 = 自动接受任何人邀请，且仅 experimental 构建启用）。

选项校验（`option_invalid`）：`--account-name` 去首尾空白后 1..64 字符、无控制字符（允许中间空格，如 `Crew Tester`）；`--language` 匹配 `^[a-z][a-z0-9_]{1,31}$` 且必须在支持语言列表内（不在则报错，提示用 `--supported-languages` 添加）；`--supported-languages` 逗号分隔、每项合法、不重复、至少 1 个；`--listen-port` 1..65535（0/缺省 = 47584）；`--font` 取 basename、≤128 字节、无控制字符。

## 4. `steamclient` 模式的 `ColdClientLoader.ini`

生成在 `<gameDir>/ColdClientLoader.ini`（LF；字段按契约 4.3-5）：

```ini
[SteamClient]
Exe=DemoGame\Binaries\Win64\DemoGame-Win64-Shipping.exe
ExeRunDir=.
ExeCommandLine=
AppId=4824220
SteamClientDll=steamclient.dll
SteamClient64Dll=steamclient64.dll

[Injection]
ForceInjectSteamClient=1
ForceInjectGameOverlayRenderer=1
DllsToInjectFolder=
IgnoreInjectionError=1
IgnoreLoaderArchDifference=0

[Persistence]
Mode=0

[Debug]
ResumeByDebugger=0
```

- `Exe`：manifest `launch.executable`（相对 gameDir，`/` 一律换成 `\`；大小写不敏感解析后的实际大小写）。
- `ExeRunDir`：manifest `launch.workingDir`，空/`.` 写 `.`；否则同样换成 `\`。
- `ExeCommandLine`：`launch.args` 用空格连接；为空或含空格/制表符/双引号时加双引号，内部 `"` 转义为 `\"`（例：`-windowed "hello world" "say \"hi\""`）。
- `AppId`：最终 AppID（`--appid` 覆盖优先）。
- `DllsToInjectFolder`：仅 `--inject-extra` 且确有 extra 文件时为 `extra_dlls`，否则留空。
- 若安装前已存在 `ColdClientLoader.ini`，会先备份到 `.crewcompat/backup/ColdClientLoader.ini`，卸载时恢复。
- `steamclient_loader_x86.exe`（可选）只复制，不用于启动（launcher 固定用 `steamclient_loader_x64.exe`，即角色 `loader` 的 `to`；本项目的游戏都是 win64）。

## 5. 安装流程（`install`）与事务语义

1. 校验：`gameDir` 是目录（`game_dir_invalid`）；`--manifest` 合法（`manifest_invalid`）且 `launch.executable` 在 gameDir 中存在（按段大小写不敏感解析，`launch_executable_missing`）；`--appid`（`appid_invalid`）；选项（`option_invalid`）；`--mode`；载荷与模式（`gbe_dir_not_found` / `gbe_payload_invalid` / `manifest_required`）；目标保护（`target_is_executable`）。
   - 这一步全部发生在**任何写盘之前**；失败时游戏目录不变。
2. 现有安装检查（`<gameDir>/.crewcompat`）：
   - 无 `.crewcompat` → 全新安装；
   - 有 `.crewcompat` 且有 `state.json`：读取并校验 state；若 state 损坏 → `state_invalid`（**拒绝覆盖**，即使 `--force`；避免丢失备份，需人工检查 `.crewcompat`）；若 state 有效且 `verifyState` 无问题且未 `--force` → `already_installed`；否则（`--force` 或当前安装已损坏）→ 先按 state 完整卸载（恢复原文件/原 `steam_settings`、删除安装文件、删除 `.crewcompat`），再全新安装。**模式切换（regular ↔ steamclient）就是通过 `--force` 完成的。**
   - 有 `.crewcompat` 但没有 `state.json` → `compat_dir_conflict`（拒绝操作，需人工清理）。
3. 全新安装：
   - 预检查每个目标：已存在则必须是普通文件（目录/符号链接 → `target_conflict`）；备份路径必须不存在（否则 `backup_conflict`）；`steam_settings` 已存在时必须是目录/普通文件（符号链接 → `target_conflict`），且 `.crewcompat/backup/steam_settings` 不存在。
   - 在 `<gameDir>/.crewcompat/stage/` 里先生成完整的新文件树（载荷文件复制并重算 SHA-256 与载荷记录比对，防止安装期间载荷被换；`steam_settings/`；`ColdClientLoader.ini`；字体），再提交。
   - 提交：对每个要安装的文件（载荷文件 + steamclient 的 `ColdClientLoader.ini`）：若 `<gameDir>/<rel>` 已存在 → `rename` 到 `.crewcompat/backup/<rel>`（**移动即备份**，不重复复制）；再 `rename` 暂存文件到目标。`steam_settings` 若原本存在 → 整体 `rename` 到 `.crewcompat/backup/steam_settings`，再把生成的 `steam_settings/` 放进去。最后原子写入 `.crewcompat/state.json`。
   - 任何一步失败：按相反顺序回滚（删掉已放置的新文件、把备份移回原位、恢复旧 `steam_settings`、删除本次新建的空目录、删除本次创建的 `.crewcompat`、删除暂存目录），游戏目录回到安装前状态。
   - 记录的 `createdDirs`：为安装目标而新建的目录（如 `extra_dlls`）；卸载时若为空会一并删除，保证目录树回到快照。
4. 备份只发生一次：`backupPath` 永远指向安装前的原始文件；repair/force 都不会用已安装的载荷覆盖备份。备份条目在 state 中记录 `backedUp:true` 与 `backupPath`；原本不存在的文件 `backedUp:false`、`backupPath:""`。

## 6. `state.json`（`<gameDir>/.crewcompat/state.json`）

```json
{
  "schemaVersion": 1,
  "gameId": "demo-game",
  "title": "Demo Game",
  "appId": 4824220,
  "gbeRelease": "2026_09_27",
  "gbeSource": "fixture",
  "gbeDir": "D:\\AgentProject\\steamlike\\testdata\\gbe\\fixture-gbe-2026_09_27",
  "installedAt": "2026-12-30T02:50:00Z",
  "updatedAt": "2026-12-30T02:50:00Z",
  "mode": "steamclient",
  "launchVia": "loader",
  "loader": "steamclient_loader_x64.exe",
  "coldClientIni": true,
  "options": {
    "overlay": true,
    "accountName": "Player",
    "language": "schinese",
    "listenPort": 47584,
    "supportedLanguages": ["schinese", "english"],
    "font": "CrewCJKFixture.ttf"
  },
  "steamSettingsExisted": false,
  "files": [
    {
      "path": "steamclient64.dll",
      "role": "steamclient-emu",
      "backedUp": false,
      "backupPath": "",
      "size": 123,
      "sha256": "<64hex>"
    },
    {
      "path": "ColdClientLoader.ini",
      "role": "coldclient-ini",
      "backedUp": false,
      "backupPath": "",
      "size": 321,
      "sha256": "<64hex>"
    }
  ],
  "configFiles": [
    "steam_settings/fonts/CrewCJKFixture.ttf",
    "steam_settings/steam_appid.txt",
    "steam_settings/configs.main.ini",
    "steam_settings/configs.user.ini",
    "steam_settings/configs.app.ini",
    "steam_settings/configs.overlay.ini",
    "steam_settings/supported_languages.txt",
    "ColdClientLoader.ini"
  ],
  "launchExecutable": "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
  "launchWorkingDir": ".",
  "createdDirs": []
}
```

| 字段 | 说明 |
| --- | --- |
| `schemaVersion` | 固定 1；其它值视为无效 state |
| `gameId` / `title` | 取自 `--manifest`；无 manifest 时为空串 |
| `appId` | 最终 AppID（>0） |
| `gbeRelease` / `gbeSource` / `gbeDir` | 载荷 release、`fixture`/`upstream`、载荷目录绝对路径 |
| `installedAt` / `updatedAt` | UTC RFC3339；repair 保持 `installedAt` 不变，只更新 `updatedAt` |
| `mode` | `regular` 或 `steamclient` |
| `launchVia` | `regular` → `direct`；`steamclient` → `loader` |
| `loader` | `steamclient`：loader 可执行文件名（通常是 `steamclient_loader_x64.exe`）；`regular`：空串 |
| `coldClientIni` | 是否生成了 `ColdClientLoader.ini`（`steamclient` 为 true） |
| `options` | 见下；`font` 是实际写入的 `Font_Override`（可空，省略）；`autoAcceptInvite`、`injectExtra` 仅在 true 时出现（`omitempty`） |
| `steamSettingsExisted` | 安装前是否已有 `steam_settings`（卸载时据此恢复或删除） |
| `files[]` | 所有安装到 gameDir 的文件（载荷文件 + `steamclient` 模式的 `ColdClientLoader.ini`，后者 `role="coldclient-ini"`）：`path` 相对 gameDir、`role`、`backedUp`、`backupPath`（`.crewcompat/backup/<path>` 或空）、`size`、`sha256`（安装内容的哈希） |
| `configFiles[]` | 生成的配置文件（`steam_settings/...` 与 `ColdClientLoader.ini`），verify 检查其存在 |
| `launchExecutable` / `launchWorkingDir` / `launchArgs` | 扩展字段（`omitempty`）：记录 manifest 的 launch 信息（相对 gameDir）；`launch-info` 在 `launchVia=direct` 且无 manifest 时使用；`steamclient` 模式用于重新生成 `ColdClientLoader.ini` |
| `createdDirs[]` | 扩展字段（`omitempty`）：安装器为安装目标新建的目录（相对 gameDir）；卸载时若为空则删除 |

state 由 `readStateFile` 严格校验后才被 `verify`/`repair`/`uninstall`/`launch-info`/`install` 使用：JSON 合法、`schemaVersion==1`、`mode`/`launchVia`/`loader`/`coldClientIni` 自洽、`steamclient` 模式的 `files` 必须含 loader 条目与 `ColdClientLoader.ini` 条目且 `configFiles` 含 `ColdClientLoader.ini`、所有路径通过 CrewPack 安全路径规则且不落在 `steam_settings/`/`.crewcompat/`（文件）、`backupPath` 必须等于推导值（不信任 state 里的任意路径）、哈希为 64 位小写 hex、选项合法（端口、语言列表、账号名）、`injectExtra=true` 时必须有 extra 文件条目。

## 7. 命令

所有命令：成功退出 0；失败退出 2；**失败一律在 stderr 输出** `{"ok":false,"error":"<code>","message":"..."}`。`--json` 时成功输出单行 JSON；否则输出人类可读文本（`verify` 例外，见下）。错误码见 §9。

**参数顺序**：所有子命令的 flags 可任意排列（`--json`、`--overlay=true|false` 等放在 `--game-dir <dir>`、`--manifest`、`--gbe-dir` 之前或之后都等价，例如 `status --game-dir <dir> --json` 与 `status --json --game-dir <dir>` 输出相同；`install --game-dir <dir> --manifest <m> --json` 与 `install --json --manifest <m> --game-dir <dir>` 结果相同）。子命令**不接受位置参数**：多余的裸参数（无论出现在 flags 之前、之间还是之后）报 `usage` 错误、退出码 2。实现见 `cmd/crew-compat/main.go` 的 `splitFlagArgs`/`parseFlags`（先分离 flag token 及其值再交给 `flag.FlagSet`）；两种顺序由 `cmd/crew-compat/main_test.go` 对全部子命令（install/verify/repair/uninstall/status/launch-info/set-account）覆盖。

### `install`

```
crew-compat install --game-dir <dir> [--manifest <crewpack.json>] [--appid <n>]
                    [--account-name <name>] [--language schinese]
                    [--overlay=true|false] [--mode auto|regular|steamclient]
                    [--listen-port 47584] [--gbe-dir <dir>] [--gbe-release <r>]
                    [--font <file.ttf>] [--inject-extra] [--auto-accept-invite]
                    [--supported-languages schinese,english] [--force] [--json]
```

成功（`--json`）：

```json
{"ok":true,"gameDir":"...","gameId":"demo-game","appId":4824220,"gbeRelease":"2026_09_27","gbeSource":"fixture","mode":"steamclient","launchVia":"loader","overlay":true,"reinstalled":false,"files":["steamclient.dll", "..."],"configFiles":["steam_settings/fonts/CrewCJKFixture.ttf", "...", "ColdClientLoader.ini"]}
```

`--force` 或对损坏安装重装时 `reinstalled:true`。

### `verify --game-dir <dir> [--json]`

检查 state、所有 `files` 存在且大小/SHA-256 匹配、备份存在、`configFiles` 存在、`steam_settings` 关键项、`steamclient` 模式下 `ColdClientLoader.ini` 字段。输出 `{"ok":<bool>,"issues":[...]}`（`--json` 单行；非 `--json` 打印缩进文本/`OK: installation verified`）；**只要 `ok=false` 就退出 2**（结果仍打印在 stdout）。未安装（无 `state.json`）→ `{"ok":false,"issues":["state_missing"]}` 退出 2。state 损坏 → `{"ok":false,"issues":["state_invalid: ..."]}` 退出 2。

issues 字符串前缀（稳定前缀，后面附详情）：

| 前缀 | 含义 |
| --- | --- |
| `state_missing` | 无 `state.json` |
| `state_invalid: ...` | state JSON/结构/路径校验失败 |
| `file_missing: <rel>` / `file_not_regular: <rel>` / `file_unreadable: <rel>` | 安装文件缺失/类型不对/读失败 |
| `file_size_mismatch: <rel> (...)` / `file_hash_mismatch: <rel> (...)` | 安装文件大小/哈希与 state 不符（载荷被替换/篡改） |
| `backup_missing: <rel>` | 应有备份但 `.crewcompat/backup/<rel>` 不存在（`steam_settings` 备份显示为 `backup_missing: steam_settings`） |
| `config_file_missing: <rel>` | `configFiles` 中的文件或应生成的 `steam_settings` 关键文件缺失 |
| `config_invalid: steam_settings/<file>: ...` | INI/文本关键项缺失或值不符（appid、listen_port、offline、account_name、language、overlay 开关、key_combo、Font_Override、supported_languages） |
| `coldclient_ini_missing: ColdClientLoader.ini` | steamclient 模式缺 loader ini |
| `coldclient_ini_invalid: [Section] Key: expected ..., got ...` | loader ini 字段缺失/值不符（`Exe`/`ExeRunDir`/`ExeCommandLine`/`AppId`/`SteamClientDll`/`SteamClient64Dll`/`ForceInjectSteamClient`/`ForceInjectGameOverlayRenderer`/`DllsToInjectFolder`/`IgnoreInjectionError`/`IgnoreLoaderArchDifference`/`[Persistence] Mode`/`[Debug] ResumeByDebugger`） |

注意：verify 不校验 `steam_settings/configs.app.ini` 的内容（它只是注释）也不校验额外用户自定义文件（例如用户自行放入 `steam_settings/fonts/` 的字体、额外 configs 节）；`Font_Override` 只有在 state 记录了非空 `options.font` 时才要求值完全相等，否则只要求键存在（允许用户手工换字体）。`verify` 只读，不修复任何东西。

### `repair --game-dir <dir> [--gbe-dir <dir>] [--json]`

用 state 记录的选项、模式、launch 信息与载荷重新生成并覆盖安装文件；载荷目录优先 `--gbe-dir`，否则 state 的 `gbeDir`（若仍存在），否则按 state 的 release 走默认解析。**不使用也不接受 `--force`（没有意义）**；不改 mode（要换模式用 `install --force`）。

- 先完成全部校验与暂存（`.crewcompat/stage-<rand>/`），再提交；提交过程带回滚（`.crewcompat/rollback-<rand>/`）：任何失败都恢复原安装文件、旧 `steam_settings`、旧 `state.json`，不留下新备份（对“旧 state 未跟踪的新增文件”在失败时会把备份移回原位）。
- **保留原备份**：state 已记录的 `backedUp` 条目直接沿用，不重新备份；若某备份文件丢失 → `backup_missing`（不继续）。若新载荷多出旧 state 没有的文件且目标已存在，会按首次安装规则备份（若备份路径已存在 → `backup_conflict`）。
- 新载荷不再包含的旧安装文件（例如关掉 `--inject-extra` 后的 `extra_dlls/*`）：有备份的恢复原文件并删除备份，没有备份的删除。
- 重新生成全部 `steam_settings`（用户对生成配置的手工修改会被覆盖；`steam_settings` 中用户额外放的旧文件会随整目录替换消失——需要保留请放到备份之外自行管理）。
- 成功输出（`--json`）：`{"ok":true,"gameDir":"...","mode":"steamclient","launchVia":"loader","gbeRelease":"2026_09_27","files":[...],"configFiles":[...]}`。（当前客户端会尝试读取 `restored`/`removed`，缺失时按空数组处理；repair 不输出这两个字段。）

### `uninstall --game-dir <dir> [--json]`

- 预检查：所有 `backedUp` 文件的备份存在（否则 `backup_missing`，不做任何修改）；`steamSettingsExisted` 时 `backup/steam_settings` 存在；目标不是目录（`target_conflict`）。
- 对每个 `files`：`backedUp` → 用备份原子覆盖回原文件（`restored`）；否则删除当前安装文件（`removed`）。
- `steam_settings`：先删除当前生成的目录；若 `steamSettingsExisted` → 复制备份整棵树回去（`restored` 含 `steam_settings`），否则 `removed` 含 `steam_settings`。
- 删除 `createdDirs` 中为空的目录；最后删除整个 `.crewcompat/`。
- 备份在恢复时是**复制**而非移动：若中途失败，state 与备份仍在，重新运行 `uninstall` 即可（幂等）。
- 输出 `{"ok":true,"restored":[...],"removed":[...]}`。
- 未安装（无 `state.json` 且无 `.crewcompat`）→ `not_installed`；有 `.crewcompat` 无 `state.json` → `compat_dir_conflict`；state 损坏 → `state_invalid`（不猜测恢复）。

### `status --game-dir <dir> [--json]`

摘要：`{"ok":true,"installed":true,"gameId":"demo-game","title":"Demo Game","gbeRelease":"2026_09_27","overlay":true,"appId":4824220,"mode":"steamclient","launchVia":"loader","issues":[]}`。

- 未安装（无 `state.json`，且无 `.crewcompat`）→ `{"ok":true,"installed":false,"gameId":"","gbeRelease":"","appId":0,"mode":"","launchVia":"direct","issues":[]}`（`overlay`/`title` 省略）。
- 有 `.crewcompat` 无 `state.json` → `installed:false`，`issues:["state_missing"]`。
- state 损坏 → `installed:false`，`issues:["state_invalid: ..."]`。
- state 有效但安装损坏 → `installed:true`、`issues` 为 verify issues（客户端据此显示“可修复”）。退出码始终 0（除非参数/目录错误）。

### `launch-info --game-dir <dir> [--json]`

- 未安装（无 `state.json`）：`{"ok":true,"installed":false,"launchVia":"direct"}`（不输出 `executable`/`workingDir`/`args`；客户端回退 manifest）。
- `state.json` 存在但损坏 → `state_invalid`（退出 2；客户端据此报错，不会误启动）。
- `launchVia=loader`：`{"ok":true,"installed":true,"launchVia":"loader","executable":"steamclient_loader_x64.exe","workingDir":".","args":[]}`。
- `launchVia=direct`：`executable` 为 state 记录的 manifest `launch.executable`（实际大小写）；无 manifest 时为空串（字段仍输出 `""`，客户端回退 manifest）；`workingDir` 为记录的 workingDir（默认 `.`）；`args` 为记录的 args（`[]`）。**注意**：launch-info 不读取 manifest 文件本身（不接收 `--manifest`），direct 信息完全来自 state。

### `set-account --game-dir <dir> --account-name <name> [--json]`

修改已安装 GBE 的账号名（`steam_settings/configs.user.ini` 的 `[user::general] account_name`）并同步 state（v2 新增，见 CONTRACT §8.2）。

- 前提：`<gameDir>/.crewcompat/state.json` 存在且有效；**不存在或无效（JSON 损坏/结构非法/`schemaVersion` 不支持）都报 `not_installed`**（exit 2），不改动任何文件。`--game-dir` 不存在/不是目录仍报 `game_dir_invalid`。
- 名字校验：先 `TrimSpace`（首尾空白，含换行/制表符，会被去掉），trim 后必须 1..64 个 Unicode 字符、不含 CR/LF 及控制字符（`< 0x20`、`0x7f`），否则 `invalid_account_name`（exit 2）。校验顺序：gameDir → state → 名字 → 配置文件；缺 `--account-name` 等同空串 → `invalid_account_name`；缺 `--game-dir` → `usage`。
- 重写 `configs.user.ini`：
  - 只改 `[user::general]` 节内 `account_name` 键的行（`account_name = old` 这类带空格写法规范化为 `account_name=<新名>`；同节内重复的 `account_name` 行全部改写为同一值）；
  - 该节没有 `account_name` 键时，在该节正文末尾（最后一个非空行之后）插入 `account_name=<新名>`；
  - 整个文件没有 `[user::general]` 节时，在文件末尾追加 `[user::general]\naccount_name=<新名>\n`（与已有内容空一行分隔；此时其它校验如 `language` 可能缺失，verify 会报告，可用 `repair` 重新生成并保留 state 中的新账号名）；
  - 其它所有键、节、注释、空行原样保留；注释行（`#`/`;` 开头）里的 `account_name` 不改；其它节里的 `account_name` 不改；
  - 输出统一为 **UTF-8 无 BOM、LF 行尾**（原文件 CRLF/CR 被归一化，BOM 被去掉）；文件末尾保证一个 `\n`；
  - `steam_settings` 不是真实目录（符号链接/缺失）或 `configs.user.ini` 不是普通文件（缺失/目录/符号链接）→ `io_error`（提示先 `repair`）；不会创建缺失文件。
- 同步 state：仅改 `options.accountName` 与 `updatedAt`；其余字段、`files`、备份、游戏文件、其它配置不变。写入顺序：先原子写 `configs.user.ini`（同目录临时文件 + rename），再原子写 `state.json`；state 写失败时回滚 `configs.user.ini` 并返回 `io_error`。
- 成功后 `verify` 仍应通过（`account_name` 与 state 一致）；`uninstall`/`repair`/`launch-info` 行为不变（repair 用 state 中的新账号名重新生成配置）。
- 输出：`--json` → `{"ok":true,"gameDir":"<--game-dir 原样>","accountName":"<trim 后的名字>"}`；非 `--json` → `Account name for <dir> set to "<name>"`。失败走通用 stderr JSON（`not_installed`/`invalid_account_name`/`game_dir_invalid`/`io_error`/`usage`）。

示例：

```powershell
bin\crew-compat.exe set-account --game-dir .tools\smoke\game\game --account-name "Crew Tester" --json
# {"ok":true,"gameDir":".tools\\smoke\\game\\game","accountName":"Crew Tester"}
bin\crew-compat.exe set-account --json --account-name "Crew Tester" --game-dir .tools\smoke\game\game
```

## 8. 安全与边界

- **绝不修改游戏 exe**：`gbe.json` 的 `to` 等于 manifest `launch.executable`（不区分大小写）→ `target_is_executable`，安装前即拒绝；`uninstall`/`repair` 只处理 state 中记录的文件，不触碰 exe（除非旧安装的 state 本身记录了它——正常安装不会）。没有 manifest 时无法知道 exe 路径，这一保护自然缺失（`regular` 模式无 manifest 仍然只会写 `gbe.json` 指定的文件）。
- `gbe.json` 的 `to` 不能落在 `steam_settings/`、`.crewcompat/`；`steamclient` 模式不能覆盖 `steam_api64.dll`/`steam_api.dll`；state 中的路径在 uninstall/repair 前重新按安全规则校验；备份路径由 state 的 `path` 推导（不信任 `backupPath` 字段，但要求二者一致）。
- `steam_settings` 目标若是符号链接 → 拒绝（`target_conflict`）；普通目标若是目录/符号链接 → 拒绝；`uninstall` 恢复时若目标被换成符号链接，会先删除链接本身再恢复。
- 不执行任何载荷文件；`steamclient_loader_x64.exe` 只在客户端启动游戏时由客户端执行，安装器本身从不运行它。
- 不复制 TDTD 文件（`td.exe`、`tdtd/`、`www.tdtd.club.ini` 等）：载荷只来自 `--gbe-dir`/`CREW_GBE_DIR`/默认 GBE 目录与 `gbe.json`。

## 9. 错误码

| code | 场景 |
| --- | --- |
| `already_installed` | 已安装且 state 完好且未 `--force` |
| `not_installed` | 无 state.json 且无 `.crewcompat`（uninstall/repair）；`set-account` 在无 `state.json` 或 state 无效（损坏/结构非法/`schemaVersion` 不支持）时也报此码 |
| `state_invalid` | state 损坏/结构非法/路径非法；install 遇损坏 state 也拒绝覆盖 |
| `compat_dir_conflict` | 有 `.crewcompat` 无 `state.json` |
| `game_dir_invalid` | `--game-dir` 缺失/不存在/不是目录 |
| `manifest_invalid` | `--manifest` 读取/解析/校验失败 |
| `manifest_required` | steamclient 模式（或 auto 选中它）没有 `--manifest` |
| `launch_executable_missing` | manifest 的 `launch.executable` 不在 gameDir（大小写不敏感）或不是普通文件 |
| `appid_invalid` | 无 manifest 且未给 `--appid`，或 `--appid` 非法/为 0 |
| `option_invalid` | `--mode`/`--language`/`--listen-port`/`--account-name`/`--font`/`--supported-languages`/`--gbe-release` 非法（install/repair/uninstall 等；`set-account` 的账号名校验用 `invalid_account_name`） |
| `invalid_account_name` | `set-account` 的 `--account-name` trim 后为空/超过 64 字符/含 CR/LF 或控制字符（exit 2，不修改任何文件） |
| `gbe_dir_not_found` | 载荷目录不存在（显式/环境/默认路径都找不到） |
| `gbe_payload_invalid` | 无 `gbe.json` 且非上游 release 结构；`gbe.json` 非法；必需文件缺失；条目路径/目标非法；steamclient 约束不符；无 loader、无可用模式；安装中载荷文件被替换 |
| `target_conflict` | 目标已存在且不是普通文件（目录/符号链接）；`steam_settings` 为符号链接；目标成为目录 |
| `target_is_executable` | 载荷条目试图覆盖 manifest 的 `launch.executable` |
| `backup_conflict` | 目标已存在但备份路径已存在（修复时旧 state 未跟踪的陈旧备份） |
| `backup_missing` | state 记录应有备份但文件不存在（verify 报告 issue；repair/uninstall 报错） |
| `io_error` | 其它文件系统错误（含复制/rename 失败；已尽量回滚） |
| `usage` | CLI 参数错误（只由 CLI 产生） |

## 10. 限制与未验证项

- **未在真实游戏上运行**：`install → verify → repair → uninstall`、overlay（Shift+Tab）、`steamclient_loader_x64.exe` 实际启动游戏、WireGuard LAN 联机，均未真机验证。真实 release 的载荷只做过对夹具游戏副本的文件级冒烟（§12）。
- **overlay**：上游 README 称只在 experimental 构建启用、可能崩溃；本项目只负责写 `configs.overlay.ini`（`enable_experimental_overlay=1`、`key_combo=shift + tab`）。`regular` 模式下该配置无效。
- **`steam_interfaces.txt`**：上游 README 说 `regular` 模式需要 `generate_interfaces` 生成 `steam_interfaces.txt` 放进 `steam_settings`，而 `steamclient` 模式**不需要**；本安装器两种模式都**不生成** `steam_interfaces.txt`（`generate_interfaces` 是上游独立工具，未集成）。regular 模式遇到需要接口列表的游戏时可能需要手工补（未验证）。
- **`steam_settings` 其他上游文件**（`items.json`、`achievements.json`、`depots.txt`、`controller/` 等）未生成；`gbe.json` 只描述了 DLL/loader/字体。
- **32 位**：`loader` 固定用角色 `loader` 的条目（默认 `steamclient_loader_x64.exe`）；`steamclient_loader_x86.exe` 仅复制不用于启动；`regular` 默认映射只安装 `regular/x64/steam_api64.dll`（x86 的 `regular/x86/steam_api.dll` 不在默认映射中，需要 x86 支持时用 `gbe.json` 自定义），本平台只支持 win64 启动链。
- **`experimental/`（LAN-only/CPY）**、`steam_old_lib/Steam.dll`、`tools/lobby_connect`、`experimental` 自编译构建均未纳入默认映射。
- **备份完整性**：只校验备份文件存在（不另存备份哈希）；若备份被替换，verify 不会发现（原文件哈希未记录在 state 中）。正常流程下备份只由安装器移动/复制产生。
- **`--font`** 不会从载荷外复制字体文件；`Font_Override` 可指向 `steam_settings/fonts/` 中不存在的名字（上游会回退默认字体或全局字体目录），verify 只检查键/值一致。
- **`state.json` 兼容**：只支持 `schemaVersion=1`；无迁移逻辑。
- **`set-account`**：只重写 `configs.user.ini` 的 `account_name`；账号名按 INI 原样写入（名字里的 `=`、`#`、`;`、`[` 等不转义，上游解析器是否按同一规则读取未在真实 GBE/真实游戏验证）；修改后 GBE 是否需要重启游戏/客户端才生效未验证（上游 FAQ 称改 `steam_settings` 即生效）；名字首尾的换行/空白会被 trim 掉（中间含换行/控制字符才报错）。
- **真实 release 文件名/布局变化**：默认映射硬编码了 `release-2026_09_27` 的文件名；上游换版本若改名/增减文件，需要更新映射或用 `gbe.json` 覆盖。
- 夹具 `testdata/gbe/fixture-gbe-2026_09_27/` 全部是占位文本（`README.md` 与 `gbe.json` 中明确标注“测试夹具，不是真实 GBE 二进制”）。

## 11. 测试（`internal/compat`）

夹具：`testdata/crewpack/sample-game/` + `testdata/gbe/fixture-gbe-2026_09_27/`（`release/regular/x64`、`release/regular/x86`、`release/steamclient_experimental/...`、`fonts/CrewCJKFixture.ttf`、`gbe.json`）。测试**不依赖** `.tools/` 中的真实 release。

覆盖（`go test ./internal/compat/... -count=1`）：

- **steamclient 往返**：auto+overlay=true 选 steamclient → 原 `steam_api64.dll` 与 exe 未改 → 载荷逐字节复制、`ColdClientLoader.ini` 字段、全部 `steam_settings` 精确内容、字体复制、state 字段 → verify → 篡改载荷/overlay 配置/`ColdClientLoader.ini` 的 verify 报告与 repair 修复 → 重复 repair 幂等（`installedAt` 不变）→ uninstall 后与初始**文件+目录**快照完全一致。
- **regular 模式**：替换 `steam_api64.dll` 并备份原文件；可选 `steam_api.dll` 安装；无 steamclient 文件/`ColdClientLoader.ini`；overlay=false 配置；launch-info direct；删备份后 verify 报 `backup_missing`、repair/uninstall 拒绝；载荷缺失的 failed repair 不改动安装。
- **模式切换**：regular → steamclient（`--force`）：原 `steam_api64.dll` 恢复且不再备份、x86 文件移除、ColdClientLoader.ini 出现、launch-info 变 loader；再切回 regular；最终 uninstall 与初始快照一致。
- **overlay/选项**：overlay 开关（force 重装）、自定义 account/language/listen-port/supported-languages/auto-accept-invite/font 的精确配置；非法选项（语言不在列表、端口越界、非法模式、控制字符账号）解析前拒绝且安装不变。
- **原 `steam_settings` 存在**：整体备份、重新生成、repair 不碰备份、uninstall 精确恢复。
- **预存目标**：已有 `steamclient64.dll`/`ColdClientLoader.ini`/loader/`extra_dlls/user_extra.dll` 时备份与卸载恢复（用户文件保留）。
- **`--inject-extra`**：复制两个 extra DLL、`DllsToInjectFolder=extra_dlls`、repair 保持、卸载删除 `extra_dlls`；默认不安装、`DllsToInjectFolder` 留空；载荷无 extra 时选项归一化为 false。
- **无 `gbe.json` 默认映射**：从 `release/` 目录安装 steamclient（release 默认 `2026_09_27`、`gbeSource=upstream`、无字体）、`--force` regular、卸载快照。
- **载荷缺文件**：steamclient 必需文件缺失 → 显式模式报 `gbe_payload_invalid` 并点名文件；auto 回退 regular；两模式都不可用报错；可选文件缺失跳过。
- **`gbe.json` 校验**：非法 JSON、空/未知模式、坏 release、非法 from/to（`..`、绝对、反斜杠、冒号、保留名、`steam_settings/`、`.crewcompat/`、重复目标）、steamclient 覆盖 `steam_api*.dll`、非法 fonts glob、无 loader、缺必需文件 vs `required:false`。
- **载荷解析**：`--gbe-dir`/`CREW_GBE_DIR`/`LOCALAPPDATA` 默认/`<exeDir>/gbe/<release>` 回退、都找不到报 `gbe_dir_not_found`；`--gbe-release` 覆盖与非法值；目录名日期推断。
- **禁止覆盖 exe**：steamclient/regular 载荷把 `to` 指向 `launch.executable`（含大小写变体）→ `target_is_executable`，游戏目录不变。
- **state 损坏**：非法 JSON、`schemaVersion=2`、路径穿越 `../`（uninstall 拒绝且不触碰目录外文件）、缺少 `ColdClientLoader.ini` 条目 → verify `state_invalid`、status/launch-info/repair/uninstall/install（含 `--force`）全部拒绝；缺 `state.json` 仅剩 `.crewcompat` 的 `state_missing`/`compat_dir_conflict` 行为。
- **重复安装/幂等**：健康安装再次 install → `already_installed` 且不变；`--force` → `reinstalled:true`；损坏安装（删文件）无 `--force` → 自动重装并 `reinstalled:true`；干净目录 uninstall → `not_installed`、verify `state_missing`、status/launch-info 未安装形态。
- **launch-info**：loader / direct（含大小写不敏感的 manifest exe 与 args/workingDir）/ 无 manifest 的 direct（`executable:""`）/ 未安装仅 3 个字段；status 全字段及 JSON 键。
- **配置生成单元测试**：`renderSteamSettings`、`renderColdClientLoader`、`quoteWindowsArg`、`parseINI`、`selectFontOverride`、`resolveFontName`。
- **`set-account`（`internal/compat/account_test.go`）**：安装后改名（名字首尾带空格被 trim）→ `configs.user.ini` 精确内容（`account_name=…`、`language` 保留、LF、无 BOM）与 state `options.accountName`/`updatedAt` 同步（把 `updatedAt` 先置旧值再断言刷新；`installedAt` 不变；其余 state 字段 `DeepEqual`）、除 `configs.user.ini` 与 `state.json` 外**全部文件哈希/目录不变**、verify 仍 OK、launch-info/status 不变、改名后 uninstall 仍恢复原状；regular 模式下备份 `steam_api64.dll`、已安装 DLL 与游戏文件字节不变；自定义 `configs.user.ini`（BOM+CRLF、注释、额外键 `ip_country`、更多节 `[user::saves]`/`[custom]`、其它节的 `account_name`）→ 精确期望输出且 verify OK；`[user::general]` 缺 `account_name` → 插在该节末尾；完全没有 `[user::general]` → 追加新节（verify 报 `language` 缺失但不再报 `account_name`，`repair` 后保留新账号名且 verify OK）；`rewriteAccountName` 表驱动 16 例（重复键、注释、`=` 值、空文件、无尾换行、节头空白保留等）；错误：未安装/仅有 `.crewcompat` 无 state/state 损坏/`schemaVersion=2` → `not_installed` 且不改文件；非法名（空、纯空白、含中间 CR/LF、NUL、`\x01`、`\x7f`、65 字符、65 字符带空白）→ `invalid_account_name` 且配置/state 字节不变；1 与 64 字符边界通过；`configs.user.ini` 缺失/是目录、`steam_settings` 缺失 → `io_error` 且 state 不变（`repair` 后可继续改名）；gameDir 缺失/是文件 → `game_dir_invalid`。
- **夹具声明**：`gbe.json` 的 `fixture:true`/`source` 含 `fixture`+`NOT A REAL`、README 含“不是真实 GBE”、所有 `.dll/.exe/.ttf` 夹具包含 `TEST FIXTURE`/`NOT A REAL` 标记。

CLI 测试（`go test ./cmd/crew-compat/ -count=1`，见 §7 的“参数顺序”）：

- **全部子命令两种 flag 顺序**：`install`（`--game-dir` 在首/中/尾，`--json` 在首/中/尾，`--manifest`/`--gbe-dir` 任意位置，`--account-name "Crew Tester"` 值含空格）、`verify`、`status`、`launch-info`、`repair`、`uninstall` 的两种顺序都退出 0 且 JSON 输出一致（`verify` 两种顺序相同；`status`/`launch-info` 字节级一致）；覆盖 steamclient 安装 → verify/status/launch-info/repair → uninstall → regular 重装 → steamclient `--force` 重装 → uninstall。
- **位置参数拒绝**：`status`/`verify`/`launch-info`/`uninstall`/`repair`/`install` 混入多余裸参数（在 flags 前/中/后）→ `usage` JSON、退出 2；未知 flag、缺值、`--appid abc`、`--listen-port notanint`、`--overlay=maybe` → 退出 2。
- **未安装/干净目录**：`verify` 两种顺序都输出 `{"ok":false,"issues":["state_missing"]}` 且退出 2；`status` 显示 `installed:false`；`launch-info` 两序输出 `{"ok":true,"installed":false,"launchVia":"direct"}`；`uninstall`/`repair` 报 `not_installed`；不存在的 gameDir 两序都报 `game_dir_invalid`；`--help` 退出 0。
- **`set-account` CLI**：未安装两序均 `not_installed` exit 2 且不创建 `steam_settings`；安装后三种 flags 顺序（`--game-dir … --account-name … --json`、`--json --account-name … --game-dir …`、`--account-name … --game-dir … --json`）及 `--flag=value` 形式都退出 0 且输出 `{"ok":true,"gameDir":…,"accountName":…}`，同时断言 `configs.user.ini` 与 state 一致；trim、人类可读输出；改后 verify 两序仍 `{"ok":true,"issues":[]}`、launch-info 仍 loader；非法名（空/空白/65 字符/中间 CR、LF、`\x01`、`\x7f`）→ `invalid_account_name` exit 2 且配置/state 字节不变；缺 `--account-name` → `invalid_account_name`；缺 `--game-dir`/多余位置参数/未知 flag/缺 flag 值 → `usage`；不存在的 gameDir 两序 → `game_dir_invalid`；改名后 uninstall 正常、之后再 `set-account` 两序均 `not_installed`；`--help` 列出 `set-account`。

## 12. 真实 release 冒烟（手动，非自动化测试）

在 `.tools/smoke/`（已 gitignore）用真实 `release/` 目录（无 `gbe.json` 默认映射）对夹具游戏副本执行过：

- `install --gbe-dir .tools/research/gbe-win-release-vs22/release --mode auto --overlay=true` → `mode=steamclient`、`launchVia=loader`、`gbeSource=upstream`、`gbeRelease=2026_09_27`；复制 6 个 steamclient 文件 + `ColdClientLoader.ini` + `steam_settings`；原 `steam_api64.dll` 哈希不变。加 `--inject-extra` 时另复制 `extra_dlls/steamclient_extra_x64.dll`、`steamclient_extra_x86.dll` 且 `ColdClientLoader.ini` 的 `DllsToInjectFolder=extra_dlls`。
- `verify` → `{"ok":true,"issues":[]}`；`status`、`launch-info` 正常。
- `install --force --mode regular --overlay=false` → 原 `steam_api64.dll` 替换为真实 `regular/x64/steam_api64.dll`（哈希一致）、状态 `files=["steam_api64.dll"]`、verify OK、launch-info direct。
- `uninstall` → 游戏目录逐文件哈希与安装前快照一致（无残留 `.crewcompat`/`steam_settings`/`extra_dlls`）。

**未验证**：真实 DLL/loader 在真实游戏中的运行、overlay 显示与快捷键、联机、杀毒软件对上游 DLL 的反应。真实 release 载荷未复制进仓库（`.tools/` 已被 `.gitignore` 忽略）。
