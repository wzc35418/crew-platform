# CrewPack v1 规范与实现说明

状态：**已实现并有自动化测试**（`internal/crewpack`、`cmd/crewpack`；见 `docs/CONTRACT.md` 第 3 节）。
本文档描述格式、安全规则、限制、Go API、CLI 与实现细节；与契约不一致之处以 `docs/CONTRACT.md` 为准，本文档末尾列出实现补充/裁量点。

> 本文档不涉及 GBE 安装器（`crew-compat`、`steam_settings/`、`ColdClientLoader.ini`），那部分见 `docs/GBE_COMPAT.md`。

## 1. 归档布局

CrewPack v1 是一个普通 zip 文件，顶层**只允许**：

```
crewpack.json            # 清单（唯一，必须在根、必须是普通文件）
game/...                 # 游戏文件（全部以 game/ 开头，清单 files[].path 与实际条目一一对应）
game/<subdir>/           # 可选的空目录条目（见 §4）
```

- 不允许其它顶层文件/目录（`README.txt`、`manifest.json` 等一律 `unexpected_entry`）。
- 不允许 `crewpack.json` 出现在 `game/` 以外的其它路径；`game/crewpack.json` 只是普通游戏文件。
- zip 里不应包含 `game/` 下的 `.crewcompat`（`crew-compat` 的状态/备份目录）——构建时自动跳过，校验时不禁止但实际安装器会拒绝目标目录冲突；不要打进包。
- 归档内条目顺序：`Build` 写入时固定为 `crewpack.json` 在前，随后按 `files[].path` 字节序升序；校验不要求顺序。
- 构建时所有条目使用 deflate、固定时间戳 `1980-01-01T00:00:00Z`；`createdAt` 相同且文件内容相同的两次构建产生**完全相同的 zip 字节**与 SHA-256（可复现构建；`createdAt` 默认取当前 UTC 时间，秒级）。
- 归档本身不含签名/加密；整包哈希由分发者另附：`<file>.sha256` 内容为 `<64hex>  <zip basename>\n`（`crewpack build` 自动写同目录 `<out>.sha256`；`crewpack inspect` 输出 `archiveSha256`）。

`crewpack.json` 示例：

```json
{
  "formatVersion": 1,
  "gameId": "demo-game",
  "title": "Demo Game",
  "version": "1.0.0",
  "mode": "prepared",
  "platform": "win64",
  "steamAppId": 4824220,
  "launch": {
    "executable": "DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe",
    "workingDir": ".",
    "args": []
  },
  "compatibility": { "type": "gbe", "installed": true, "gbeRelease": "2026_09_27" },
  "files": [
    { "path": "game/DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe", "size": 123, "sha256": "<64hex>" }
  ],
  "notes": "synthetic fixture",
  "createdAt": "2026-12-30T00:00:00Z",
  "generator": "crewpack/0.1.0"
}
```

## 2. 字段（`internal/crewpack.Manifest`）

| JSON 键 | 类型 | 约束 | 说明 |
| --- | --- | --- | --- |
| `formatVersion` | int | 必须为 `1` | 格式版本 |
| `gameId` | string | `^[a-z0-9][a-z0-9._-]{1,63}$`（2..64 字符） | 游戏标识；服务端清单要求 `slug==gameId` |
| `title` | string | 1..120 个 Unicode 字符；首尾无空白；不含控制字符 | 显示名 |
| `version` | string | `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$` | 版本串（如 `Build.27416116`） |
| `mode` | string | `prepared` 或 `source` | `prepared`：包内已含 GBE 安装结果；`source`：仅游戏文件，由客户端安装 GBE |
| `platform` | string | 固定 `win64` | 平台 |
| `steamAppId` | uint32 | 1..4294967295 | Steam AppID |
| `launch.executable` | string | 必填；相对 `game/`、用 `/` 的路径；必须存在于 `files`（精确匹配 `game/<exe>`） | 启动 exe；构建时按大小写不敏感匹配并写成磁盘上的实际大小写 |
| `launch.workingDir` | string | 缺省/空 = `"."`；否则为相对 `game/` 的安全路径，且 `game/<workingDir>/` 下至少有一个文件 | 工作目录 |
| `launch.args` | string[] | 可为 `null`（归一化为 `[]`）；每项 ≤8192 字节、不含 NUL | 启动参数 |
| `compatibility.type` | string | `""` 或 `"gbe"` | 兼容层类型（构建器固定写 `gbe`） |
| `compatibility.installed` | bool | `mode=source` 时必须为 `false`；`mode=prepared` 不做强制（客户端不强制） | 是否已预置 GBE |
| `compatibility.gbeRelease` | string | 可选；`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` | GBE 版本；构建默认 `2026_09_27` |
| `files[].path` | string | 必须以 `game/` 开头；通过 §3 全部路径规则；大小写不敏感唯一；不得与另一文件构成“文件同时是父目录”冲突 | 文件清单；`crewpack.json` 本身不在其中 |
| `files[].size` | int64 | ≥0；必须等于归档条目实际解压大小 | 字节数 |
| `files[].sha256` | string | 64 位**小写** hex；必须等于内容 SHA-256 | 内容哈希 |
| `notes` | string | 可选；1..4096 字符；UTF-8；不允许 NUL（允许换行） | 备注 |
| `createdAt` | string | 可选；RFC3339；非空时必须可解析 | 创建时间（UTC） |
| `generator` | string | 可选；≤128 字节、无控制字符；默认 `crewpack/0.1.0` | 生成器标识 |

JSON 解析：必须是单个 JSON **对象**（`{...}`），拒绝尾随内容、类型错误；未知的额外字段被忽略（向前兼容）。`files` 必须非空；`launch.executable` 必须在 `files` 中（精确 `game/<exe>`）。

## 3. 路径安全规则

适用于：zip 条目名、`crewpack.json` 的 `files[].path`（去掉 `game/` 后同样检查）、`launch.executable` / `launch.workingDir`（相对 `game/`）、`crew-compat` 中 `gbe.json` 的 `from`/`to`、字体文件名、state 中的路径。

路径必须是 `/` 分隔的相对路径（**不允许反斜杠**）。逐项拒绝：

| 规则 | 示例（拒绝） | 说明 |
| --- | --- | --- |
| 绝对路径 | `/etc/x`、`C:/x`、`C:x`（盘符/相对驱动器） | 同时拒绝 `:`（ADS） |
| `..` 段 | `game/../x`、`../x` | — |
| `.` 段 | `game/./x` | 归档/清单路径中不允许；仅 `launch.workingDir` 的整个值 `"."` 合法 |
| 空段 | `game//x`、前导/结尾 `/`、`game/`（作为文件） | — |
| 反斜杠 | `game\a` | 一律要求 `/` |
| `:` | `game/a:b` | 盘符 / NTFS ADS |
| 结尾 `.` 或空格 | `game/a.`、`game/a ` | Windows 会静默去尾 |
| Windows 保留名 | `CON`、`PRN`、`AUX`、`NUL`、`COM1`..`COM9`、`LPT1`..`LPT9`（任意扩展名、任意大小写、如 `con.txt`、`LPT9.tar.gz`） | 比较第一个 `.` 之前的部分（去尾空格、忽略大小写） |
| Windows 非法字符 | `< > " \| ? *` | 这些字符在 Windows 上无法作为文件名；一并拒绝 |
| 控制字符 / NUL / 非法 UTF-8 | `game/a\x00b`、`\x01`、非 UTF-8 字节 | 拒绝 |
| 过长 | 路径（zip 条目全路径，含 `game/`）> 240 字节 | `Limits.MaxPathLength` |
| 过深 | 段数 > 32（`game/a/b/...` 中 `game` 计 1 段） | `Limits.MaxDepth` |

其它结构规则：

- **大小写不敏感重复**：同一归档中任意两个条目（文件或目录）小写归一化后路径相同 → `duplicate_entry`（如 `game/a.txt` 与 `game/A.TXT`）。
- **文件/目录冲突**：同一路径不能既是文件又是目录（`game/a` 文件 + `game/a` 目录；`game/a` 文件 + `game/a/b` 文件）→ `path_conflict`。
- **非常规条目**：符号链接（zip 外部属性 `S_IFLNK`）、硬链接/设备/命名管道/socket/其它 `ModeType` 条目 → `unsupported_entry`。**不跟随、不解引用任何链接**。
- **目录条目**：允许（如 `game/`、`game/sub/`），但必须为空（解压大小 0，无数据）；带数据的目录条目拒绝；目录条目必须有结尾 `/`（外部属性为目录但名字无 `/` 也拒绝）。解压时会创建这些空目录。
- **加密 zip**：任一条目带加密标志（general purpose bit 0 或 0x40）→ `encrypted_entry`。任何加密归档整体拒绝。
- **压缩方法**：只允许 store(0) 与 deflate(8)；其它 → `unsupported_entry`。
- **zip CRC/大小**：`archive/zip` 读到的实际字节数与头声明不符、CRC 错误都会被拒绝（`checksum_mismatch` / `invalid_archive`）；清单里的 `size`/`sha256` 再独立核对一次。

## 4. 限制（`Limits`，默认值按契约）

| 字段 | 默认 | 含义 |
| --- | --- | --- |
| `MaxEntries` | 200000 | zip 条目总数（文件+目录+`crewpack.json`） |
| `MaxFileBytes` | 64 GiB（`64<<30`） | 单条目解压后大小上限 |
| `MaxTotalBytes` | 256 GiB（`256<<30`） | 全部条目解压后总大小上限 |
| `MaxPathLength` | 240 | 路径字节数上限（zip 条目全路径含 `game/`） |
| `MaxDepth` | 32 | 路径段数上限 |

- 任意字段 ≤0 时按默认值处理（`Limits{}.WithDefaults() == DefaultLimits()`）；可以只覆盖一个字段（如 `Limits{MaxEntries: 5}`）。
- **单文件压缩比**：`UncompressedSize > 10 MiB` 且 `UncompressedSize/CompressedSize > 1000` → `limit_exceeded`（zip bomb）；`CompressedSize == 0` 且解压大小 > 0 同样拒绝。
- **总压缩比**：`总解压大小 / 总压缩大小 > 200` → `limit_exceeded`。注意：多个各自小于 10 MiB 的高压缩文件也会被总量规则拒绝（测试覆盖）。
- 限制在**读取数据前**先用头声明值检查，并在流式读取时再次受限（`archive/zip` 自身保证实际读取不超过声明大小）；`crewpack.json` 读取上限额外为 `min(64 MiB, MaxFileBytes)`。
- 这些默认值是“防误操作/基础 zip bomb”阈值，不是防恶意资源消耗的绝对保证：一个 200000 条目、64 GiB 的合法上限归档仍可能耗尽磁盘/时间。

## 5. 校验（`VerifyArchive`，只读、不写盘）

顺序：

1. 打开 zip；条目数 ≤ `MaxEntries`。
2. 逐条目校验：名称/路径规则 → 条目类型 → 加密 → 压缩方法 → 大小与压缩比上限；登记重复/冲突；统计总大小/总压缩比。
3. 根 `crewpack.json` 必须存在且唯一、为普通文件；读取、解析、`ValidateManifest`。
4. `launch.executable`/`workingDir` 合法性已在 manifest 校验中检查。
5. 清单 `files[]` 与归档 `game/` 实际文件**逐一对应**：清单有而归档无 → `missing_file`；归档有而清单无 → `unexpected_file`；大小不符 → `size_mismatch`。
6. 逐文件流式计算 SHA-256 与清单比对 → 不符 `checksum_mismatch`。
7. 全部通过才返回 manifest。

错误码（`crewpack.CodeOf(err)` / CLI `error` 字段）：

| code | 场景 |
| --- | --- |
| `invalid_argument` | 参数/路径错误（gameDir 不存在、outZip 为空、exclude 非法等） |
| `invalid_manifest` | crewpack.json 字段非法 / JSON 非法 |
| `unsafe_path` | 路径违反 §3 规则（含超长/过深） |
| `unsupported_entry` | 符号链接/设备/管道/非常规目录条目/不支持压缩方法 |
| `encrypted_entry` | 加密条目 |
| `duplicate_entry` | 重复路径（大小写不敏感）、重复的 crewpack.json |
| `path_conflict` | 文件与目录同名、文件作为父目录 |
| `unexpected_entry` | 顶层出现 `crewpack.json`/`game/...` 以外条目 |
| `limit_exceeded` | 条目数/单文件/总量/压缩比超限 |
| `invalid_archive` | 不是 zip、CRC/截断/结构损坏、缺少 crewpack.json |
| `checksum_mismatch` | 清单 SHA-256 与内容不符、zip CRC 错误 |
| `missing_file` | 清单列出但归档/解压结果缺失 |
| `unexpected_file` | 归档存在未列入清单的 `game/` 文件 |
| `size_mismatch` | 清单 size 与实际大小不符 |
| `executable_missing` | 构建时 `--exe` 不在游戏目录 |
| `dest_exists` | 解压目标已存在且未 `--replace` |
| `file_changed` | 构建期间源文件被改动（扫描后内容变化） |
| `io_error` | 其它文件系统错误 |

## 6. 解压（`ExtractArchive` / `ExtractWithManifest`）

1. 解析 `destDir`：目标已存在且 `replace=false` → `dest_exists`（**不改动任何东西**）；`replace=true` 时先记住旧目录，等新树完全就绪后再替换。
2. 在 `destDir` 的父目录下创建 `<dest>.partial-<8 字节随机 hex>` 临时目录（必要时先创建父目录）。
3. 在临时目录内按 §5 同款规则完成全部结构/安全/限制校验，并把 `crewpack.json`、`game/...` 写进去（空目录条目会创建为空目录；文件权限 0644，不保留可执行位；不跟随任何链接；每个目标路径再做一次 `Rel` 越界防护）。
4. `ExtractWithManifest` 额外从**磁盘读回**解压出的 `crewpack.json` 与 `game/` 全部文件，逐一重算大小/SHA-256、确认文件集合与 manifest 完全一致、`launch.executable` 存在（`ExtractArchive` 在内存中已做同样的哈希比对，但不做落盘复读）。
5. 任何失败：删除临时目录，目标目录不存在/保持原样。
6. 提交：若 `dest` 已存在（仅 `replace=true`），先 `rename(dest, <dest>.old-<rand>)`，再 `rename(temp, dest)`；成功则删除旧目录；若第二次 rename 失败会尝试把旧目录改回来并报错。
7. 只做数据解压：**不执行**任何包内脚本/程序，不保留 PUA 元数据，不写注册表/环境变量。

CLI `crewpack extract` 使用 `ExtractWithManifest`（最严格）；`dest` 下的布局即 `<dest>/crewpack.json` + `<dest>/game/...`（客户端据此调用 `crew-compat --game-dir <dest>/game --manifest <dest>/crewpack.json`）。

## 7. Go API（`internal/crewpack`）

契约 3.3 列出的类型/函数全部实现，签名一致：

```go
type Manifest struct { FormatVersion int; GameID, Title, Version, Mode, Platform string; SteamAppID uint32; Launch Launch; Compatibility Compatibility; Files []FileEntry; Notes, CreatedAt, Generator string }
type Launch struct { Executable, WorkingDir string; Args []string }
type Compatibility struct { Type string; Installed bool; GbeRelease string }
type FileEntry struct { Path string; Size int64; SHA256 string }
type Limits struct { MaxEntries int; MaxFileBytes int64; MaxTotalBytes int64; MaxPathLength int; MaxDepth int }
func DefaultLimits() Limits
func ValidateManifest(m *Manifest) error
func ManifestFromDir(gameDir string, opts BuildOptions) (*Manifest, error)
type BuildOptions struct { GameID, Title, Version, Mode, AppID, Executable, WorkingDir string; Args []string; Notes, GbeRelease string; Generator string; Exclude []string }
func Build(opts BuildOptions, gameDir, outZip string) (archiveSHA256 string, manifest *Manifest, err error)
func InspectArchive(zipPath string) (*Manifest, string, error)
func VerifyArchive(zipPath string, l Limits) (*Manifest, error)
func CollectFiles(zipPath string) ([]string, error)
func ExtractArchive(zipPath, destDir string, l Limits, replace bool) (*Manifest, error)
func ExtractWithManifest(zipPath, destDir string, l Limits, replace bool) (*Manifest, error)
```

实现扩展（非契约必需，供 `crew-compat`/CLI/测试使用）：

- `BuildOptions.Installed *bool`：覆盖默认 `compatibility.installed`（prepared→true，source→false）；`BuildOptions.CreatedAt string`：固定 `createdAt` 以做可复现构建；`BuildOptions.Mode == ""` 视为 `prepared`；`AppID` 为空/非法报 `invalid_argument`。
- `Build` 的 `AppID` 是十进制字符串；`Installed`/`CreatedAt` 为 nil/空时用默认值。
- `ManifestFromDir`：`gameDir` 为游戏根；递归扫描（跳过任意层级的 `.crewcompat` 目录段和 `Exclude` 匹配项）；符号链接/非常规文件 → `unsupported_entry`；空文件也收录；`files` 按 `Path` 升序。`Exclude`：`/` 分隔的 glob（`path.Match`；不含 `/` 的模式同时匹配 basename）或以目录前缀匹配（无通配符时匹配该路径及其子树）；含 `..` 拒绝。
- `ManifestFromDir` 的 `Executable`/`WorkingDir` 按大小写不敏感匹配并改写为实际大小写；`WorkingDir` 非 `.` 时必须存在于扫描结果中；`Executable` 找不到 → `executable_missing`。
- `ReadManifestFile(path)`：读取+校验磁盘上的 `crewpack.json`（`crew-compat --manifest` 与测试使用）。
- `ValidateSafePath(p)`：按默认限制校验一个相对 `/` 路径（`crew-compat` 校验 `gbe.json` 的 `from`/`to` 与字体名复用同一规则）。
- `WriteChecksumFile(zipPath, archiveSHA)`：写 `<zipPath>.sha256`（`<sha>  <basename>\n`）。
- `Error{Code, Message, Err}`、`CodeOf(err)`、`AsError(err)`、`Code*` 常量；所有库错误都可通过 `CodeOf` 取到稳定 code。
- `CollectFiles` 返回归档中所有**非目录**条目原始名称（按归档顺序，含 `crewpack.json`），仅用于诊断，不做安全校验。
- `InspectArchive` 只定位并校验根 `crewpack.json` + 计算归档 SHA-256，不做完整安全/哈希校验（完整校验用 `VerifyArchive`）。
- `ManifestFromDir` 不写 `.sha256`；`Build` 只写 zip（CLI 负责写 `.sha256`）。`Build` 先写同目录临时文件再 rename，失败不会留下半个 zip。

## 8. CLI `crewpack`（`cmd/crewpack`，`bin/crewpack.exe`）

退出码：`0` 成功；`2` 失败（含 usage 错误），失败一律在 **stderr** 输出单行 JSON `{"ok":false,"error":"<code>","message":"..."}`，不 panic；`-h/--help/help` 打印用法到 stdout 退出 0。

**参数顺序（flags 与位置参数可任意前后排列）**：所有子命令同时接受 flags 在前或在后——`inspect <zip> --json` 与 `inspect --json <zip>`、`verify <zip> --json` 与 `verify --json <zip>`、`extract <zip> --dest <dir> --json` 与 `extract --dest <dir> --json <zip>`（`--dest`/`--replace`/`--json` 任意穿插）都等价；`build` 的 flags 可任意排列，且 `--arg` 的值为 `-windowed` 这类带前导 `-` 的 token 时也会被当作 `--arg` 的值；`--` 之后的 token 全部视为位置参数。实现：`cmd/crewpack/main.go` 的 `parseFlags` 先把 flag token（及需要值的 flag 的值）与位置参数分离，再交给 `flag.FlagSet` 解析（Go 标准 `flag` 会在第一个位置参数处停止，不能直接 parse）；多余位置参数/未知 flag → `usage` 错误退出 2。两种顺序由 `cmd/crewpack/main_test.go` 覆盖（inspect/verify/extract 各两种顺序 + 错误两种顺序）。

### 8.1 `build`

```
crewpack build --game-dir <dir> --id <gameId> --title <t> --version <v>
               --mode prepared|source --appid <n> --exe <相对 exe>
               [--workdir <dir>] [--arg <a>]... [--notes <s>] [--gbe-release <r>]
               [--installed=true|false] [--out <file.zip>] [--generator <name>]
```

- 必填：`--game-dir --id --title --version --mode --appid --exe`（缺任一 → usage 错误退出 2）。
- `--out` 缺省为当前目录 `<gameId>-<version>.crewpack.zip`；自动创建输出目录。
- 成功 stdout（单行 JSON，无论是否 `--json`）：

```json
{"ok":true,"archive":"D:\\...\\demo-game-1.0.0.crewpack.zip","archiveSha256":"<64hex>","fileCount":5,"totalBytes":1012,"checksumFile":"D:\\...\\demo-game-1.0.0.crewpack.zip.sha256"}
```

- `--installed` 可写 `--installed=true` / `--installed=false` / 裸 `--installed`（=true）；缺省按 mode。

### 8.2 `inspect <zip> [--json]`

打印 `{"archiveSha256":"<64hex>","manifest":{...}}`；默认缩进多行，`--json` 单行。只做清单解析与归档哈希。

### 8.3 `verify <zip> [--json]`

全量校验（§5）。成功退出 0，stdout 打印 `{"ok":true,"archiveSha256":"...","manifest":{...}}`（默认缩进；`--json` 单行）。失败退出 2，stderr 错误 JSON。

### 8.4 `extract <zip> --dest <dir> [--replace] [--json]`

严格解压（`ExtractWithManifest`）。成功 stdout：

```json
{"ok":true,"dest":"D:\\...\\game","archiveSha256":"<64hex>","fileCount":5,"totalBytes":1012,"manifest":{...}}
```

默认缩进；`--json` 单行。失败退出 2（`dest_exists`、`unsafe_path`、`checksum_mismatch` 等），不留下临时目录。

> 位置参数与选项顺序：`verify foo.zip --json` 与 `verify --json foo.zip` 都支持（见本节开头的“参数顺序”说明）；`extract` 的 `--dest` 需要带值，同样可以出现在 `<zip>` 前后。

### 8.5 示例

```powershell
bin\crewpack.exe build --game-dir testdata\crewpack\sample-game --id demo-game --title "Demo Game" `
  --version 1.0.0 --mode prepared --appid 4824220 `
  --exe DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe --out .tools\smoke\demo.crewpack.zip
bin\crewpack.exe inspect .tools\smoke\demo.crewpack.zip --json
bin\crewpack.exe verify .tools\smoke\demo.crewpack.zip --json
bin\crewpack.exe extract .tools\smoke\demo.crewpack.zip --dest .tools\smoke\game --json
bin\crewpack.exe extract .tools\smoke\demo.crewpack.zip --dest .tools\smoke\game --json   # -> dest_exists, exit 2
bin\crewpack.exe extract .tools\smoke\demo.crewpack.zip --dest .tools\smoke\game --replace --json
```

## 9. 测试与夹具

- 夹具：`testdata/crewpack/sample-game/`（文本假游戏：`DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe` 假二进制文本、原始 `steam_api64.dll`、`content/readme.txt`、`DemoGame/Content/...`）。所有文件都是占位文本，只作为数据读写，不会被任何工具执行。
- 测试（`go test ./internal/crewpack/... -count=1`，覆盖）：
  - 构建/`inspect`/`verify`/解压往返、可复现构建、zip 条目顺序、`.sha256` 格式；
  - `ValidateManifest` 表驱动（字段/路径/重复/冲突/备注/时间等 50+ 用例）；
  - 动态生成恶意/畸形 zip：zip slip（`../`、绝对路径、盘符、反斜杠、`:`、空段、`.` 段、保留名、尾点/空格、NUL、超长、超深、其它顶层目录）、符号链接（绝对/相对目标）、设备/管道条目、目录条目带数据（go zip writer 不允许写目录数据，代码路径仍在 `checkZipEntry` 中处理）、无 `/` 的目录条目、加密标志（patch 通用标志位）、重复路径（精确/大小写不敏感/重复 `crewpack.json`）、文件-目录冲突（文件遮蔽目录/文件作为父目录）、缺少/多余/大小/哈希不符、`launch.executable` 不在 files、非法 manifest JSON、非 zip 文件、坏 CRC（store 条目翻转字节）、空目录条目允许、自定义限额（条目数/单文件/总量/路径长度/深度）、单文件与总量 zip bomb（16 MiB 与 4×1 MiB 零填充）、`--replace` 语义（失败不破坏旧目标、成功清掉旧文件）、失败清理（父目录无 `.partial-*`/`.old-*` 残留、无越界文件写出）；
  - 夹具本身：`testdata/gbe` 的假文件含 `TEST FIXTURE / NOT A REAL` 标记（见 `internal/compat` 测试）。
- CLI 测试（`go test ./cmd/crewpack/ -count=1`）：`build` 反序 flags 且 `--arg -windowed` 的值被正确消费；`inspect`/`verify`/`extract` 的**位置参数在前/在后两种顺序**输出一致（`--dest`/`--replace`/`--json` 任意穿插、`--` 终止 flag 解析）；坏归档在两种顺序下都退出 2 并在 stderr 输出同一 `invalid_archive` JSON；多余位置参数/未知 flag/缺值 → `usage` 错误。

## 10. 实现裁量/与契约文字的补充说明

- 契约 §3.2 中“`.` 段以外的非法段”：实现选择**拒绝** zip 条目与清单路径中的 `.` 段（规范化路径不允许冗余 `.`），只允许 `launch.workingDir` 的整个值 `"."`。理由：避免 `game/./x` 与 `game/x` 的归一化歧义/重复绕过。
- 额外拒绝 Windows 非法字符 `< > " | ? *` 与所有 C0 控制字符（契约只明写 NUL）；这是更严格的方向，不会接受契约允许的正常路径。
- `compatibility.installed=false` + `mode=prepared` 合法（契约“不强制”）；`mode=source` + `installed=true` 视为清单非法（`invalid_manifest`）。
- `launch.executable` 在清单中要求**精确**匹配 `game/<exe>`；大小写不敏感解析发生在 `Build`/`ManifestFromDir`（写入磁盘实际大小写）。`crew-compat` 安装时还会再次按大小写不敏感在 gameDir 里找 exe。
- `Generator` 默认 `crewpack/0.1.0`、`GbeRelease` 默认 `2026_09_27`（与 `GET /api/v1/meta` 一致）。
- 扩展字段 `BuildOptions.Installed` / `CreatedAt` 与 `ReadManifestFile`/`WriteChecksumFile`/`ValidateSafePath`/`Error` 为库级补充，不改变契约列出的任何签名。
- 服务端对 `manifestJson` 的校验（契约 2.3）由 server-dev 独立实现，不依赖本包；两者规则一致（`gameId`/`mode`/`platform`/`launch.executable`/`files[].path` 前缀与 sha256）。

## 11. 未验证/限制

- 未在 >200000 条目或 >64 GiB 的真实超大包上测试；限制逻辑用缩小限额与 16 MiB/4 MiB 动态 zip 测试覆盖。
- 未测试跨卷/网络共享路径的原子 rename 行为（依赖同目录同卷 rename；Windows 本地 NTFS 已通过测试）。
- 不校验数字签名/Authenticode；归档完整性只靠 SHA-256 清单与整包 `.sha256`。
- Windows 上无法在普通文件系统里创建大小写仅不同的同名文件，因此大小写不敏感重复检测通过动态 zip 条目测试。
