# Crew Platform 内部契约（v1，2026-12-30）

本文件是各模块并行开发的唯一接口依据。任何偏离先在本文件改，再改代码。

## 0. 总原则与已确认决定

- 纯私有、自用、不公开、**无任何自助注册**；账号只能由管理员创建。
- 服务端**不保存/不传输游戏文件**，只存账号、会话、聊天、游戏清单（manifest + 哈希）、VPN peer 元数据。
- 游戏分发走管理员外部渠道（CrewPack zip）。客户端本地导入、校验、安装 GBE、启动。
- GBE 使用 **gbe_fork 上游**（LGPL-3.0），不用 TDTD 的 `td.exe` / `tdtd/` 改版目录。
- 游戏内覆盖层：MVP 使用 gbe_fork 自带 experimental overlay（`steam_settings/configs.overlay.ini` 中 `enable_experimental_overlay=1`，Shift+Tab）；**后续**若需要平台聊天进游戏内，在架构上预留（独立模块/协议），本期不实现。
- VPN：**先做 WireGuard**（服务端 peer 元数据管理 + 生成客户端 `.conf`；客户端 MVP 导出配置/调用本机 WireGuard 客户端，不内嵌 wireguard-go）。
- 服务端游戏清单：保留轻量清单，管理员在 Web 后台粘贴/上传 manifest + 整包 SHA-256。客户端导入后也可上报（可选）。
- 试点：先用**合成测试夹具**开发；真实游戏目录（`D:\mystream\Meltdown Crew\Meltdown Crew`）只做只读参考，不修改、不复制进工作区。
- 管理后台保护：管理员角色 + HTTPS（反代）+ 可选 `CREW_ADMIN_ALLOW_CIDRS` IP 白名单；密码 bcrypt；登录限流。2FA 暂不做，写入 Phase 1 待办。
- 默认部署目标：Linux x64 + Docker Compose + Caddy HTTPS；本机 Windows 只做开发与自动化测试。

## 1. 仓库布局与构建

```
D:\AgentProject\steamlike\
  go.mod / go.sum                 # 单一 Go module: github.com/steamlike/crew-platform (go 1.27)
  scripts/env.ps1                 # 加载 .tools 下的便携 Go / Rust / Node 缓存环境
  scripts/*.ps1                   # 辅助脚本（构建、冒烟测试、发布）
  cmd/crewserver/                 # 服务端入口（server-dev）
  cmd/crew-compat/                # GBE 安装器 CLI（compat-dev）
  cmd/crewpack/                   # CrewPack Builder/校验 CLI（compat-dev）
  internal/server/...             # 服务端实现（server-dev）
  internal/crewpack/...           # CrewPack 库（compat-dev）
  internal/compat/...             # crew-compat 库（compat-dev）
  server/web/                     # 嵌入式 Web UI 静态资源（server-dev，go:embed）
  client/                         # Tauri 2 + React 客户端（client-dev）
  deploy/                         # Dockerfile / compose / Caddy / systemd / wireguard 说明（lead）
  testdata/                       # 合成夹具（compat-dev 负责 testdata/crewpack、testdata/gbe）
  docs/                           # 契约、规范、决策备忘录、部署、进度
  bin/                            # 构建产物（gitignore）
  .tools/                         # 便携工具链与缓存（gitignore；已装好 Go 1.27.5 / Rust 1.101.0）
```

构建环境（每次新 shell 先加载）：

```powershell
. D:\AgentProject\steamlike\scripts\env.ps1
go build ./...            # 或 go build -o bin/crewserver.exe ./cmd/crewserver
go test ./...
```

- Go 依赖已预取：`github.com/gorilla/websocket v1.5.3`、`modernc.org/sqlite v1.64.0`（纯 Go，无 CGO）、`golang.org/x/crypto v0.62.0`（bcrypt）、`github.com/google/uuid v1.6.0`。**不要引入新的第三方 Go 依赖**（除非先告诉 lead 并写进本文件）。
- Rust 在 `.tools\cargo\bin`（rustup home `.tools\rustup`），`CARGO_TARGET_DIR=.tools/target`。MSVC Build Tools 2026 已装，linker 可用；WebView2 Runtime 已装。CRATES 下载可用 crates.io。
- Node v24.19.0、npm 11.17.0、pnpm（corepack）；`NPM_CONFIG_CACHE=.tools/npm-cache`。npm registry 可达。
- 网络注意：`go.dev` / `raw.githubusercontent.com` / GitHub release 资产下载在本机可能失败；`goproxy.cn`、`api.github.com`、`github.com`、`registry.npmjs.org`、`crates.io` 可用。Go 代理已设为 `https://goproxy.cn,direct`。
- 所有生成物/缓存放工作区内（`.tools/`、`bin/`、`data/`），不写系统目录。

## 2. 服务端契约（server-dev）

二进制：`bin/crewserver.exe`（Linux 同为 `crewserver`）。

### 2.1 环境变量与启动

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `CREW_LISTEN` | `127.0.0.1:18080`（v2 起；原 8080） | HTTP 监听地址（8080 常被其它软件如 llama.cpp 占用；生产放 Caddy 后） |
| `CREW_DB` | `data/crew.db` | SQLite 文件（modernc.org/sqlite，WAL，foreign_keys） |
| `CREW_DATA_DIR` | `data` | 数据目录（DB 默认位置） |
| `CREW_ADMIN_USER` | 空 | 首次启动无用户时的引导管理员用户名（默认 `admin`） |
| `CREW_ADMIN_PASSWORD` | 空 | 引导管理员密码；未设置则随机生成并**仅打印一次**到 stdout 日志 |
| `CREW_ADMIN_ALLOW_CIDRS` | 空 | 非空时 `/api/v1/admin/*` 与 `/admin*` 只允许这些来源 CIDR（逗号分隔，支持 `X-Forwarded-For` 仅当 `CREW_TRUST_PROXY=1`） |
| `CREW_TRUST_PROXY` | `false` | 信任 `X-Forwarded-For` 的首个地址（仅反代后开启） |
| `CREW_VPN_ENDPOINT` | `106.54.223.171:51820`（v2 起） | WireGuard 服务端 endpoint（写入客户端配置） |
| `CREW_VPN_SERVER_PUBLIC_KEY` | 空 | WireGuard 服务端公钥（写入客户端配置；为空则配置中留占位注释） |
| `CREW_VPN_SUBNET` | `10.66.0.0/24` | VPN 子网；服务器地址取 `.1`，peer 从 `.2` 起分配 |
| `CREW_VPN_DNS` | `10.66.0.1` | 客户端 DNS |
| `CREW_LOG_LEVEL` | `info` | `debug/info/warn/error` |

- 首次启动：自动建表 + 建默认频道 `general` + 若无用户则创建引导管理员（用户名/来源记录到日志；设置了 `CREW_ADMIN_PASSWORD` 时密码不入日志，未设置时随机生成的密码只打印一次）。**没有任何注册端点**（`/register`、`/signup` 等一律 404）。
- 监听本地默认 `127.0.0.1:18080`（v2 起；原 8080）；日志为结构化文本（时间/级别/消息）；常规日志不打印密码或 token 明文。**唯一例外**：首次启动未设置 `CREW_ADMIN_PASSWORD` 时随机生成的引导管理员密码会在启动日志中打印**一次**（供管理员复制登录，登录后请尽快重置）。
- 反向代理部署（Caddy/Nginx）后必须设置 `CREW_TRUST_PROXY=true`，且**不要**让客户端直连 18080：否则所有请求的来源 IP 都被看作代理地址，登录限流与 `CREW_ADMIN_ALLOW_CIDRS` 会按同一个 IP 计算（白名单判断失效，且他人可用错误密码按用户名触发 5 分钟锁定）。

### 2.2 鉴权

- 登录：`POST /api/v1/auth/login` body `{"username","password"}` → 200：
  `{"token":"<opaque>","expiresAt":"RFC3339","user":{"id":"...","username":"...","displayName":"...","role":"admin|member"}}`
- Token：32 字节随机数 base64url，DB 只存 `sha256(token)`；默认 30 天过期；`Authorization: Bearer <token>`。
- 登出：`POST /api/v1/auth/logout`（auth）删除当前会话 → 204。
- 失败：401 `{"error":"invalid_credentials","message":"用户名或密码错误"}`；禁用账号 403 `{"error":"account_disabled",...}`；限流 429 `{"error":"rate_limited","message":...,"retryAfterSec":N}`。
- 登录限流：内存计数器，按 `username|clientIP`，10 分钟内 5 次失败 → 锁 5 分钟（写进 `docs/CONTRACT.md` 的测试用常量：失败 5 次后第 6 次即使密码正确也 429）。
- 管理接口额外校验 `role=admin`，非管理员 403 `{"error":"forbidden"}`。
- 所有 `/api/v1/*`（除 `auth/login` 和 `GET /healthz`）必须登录；缺失/无效 token → 401 `{"error":"unauthorized"}`。
- CORS（Tauri webview 需要）：允许任意 Origin 的 `Authorization, Content-Type`；`Access-Control-Allow-Origin: *`；OPTIONS 预检 204。

### 2.3 REST API（`/api/v1`，JSON；错误体统一为 `{"error":"code","message":"..."}`）

- `GET /healthz`（无鉴权）→ `{"status":"ok"}`（不暴露版本/内部信息）。
- `GET /api/v1/me`（auth）→ user 对象。
- `GET /api/v1/meta`（auth）→ `{"serverVersion":"0.1.0","gbeRelease":"2026_09_27","chatMaxLength":2000,"features":["chat","catalog","vpn"]}`。
- 聊天：
  - `GET /api/v1/chat/channels`（auth）→ `{"channels":[{"id":"general","name":"general","description":"全局频道"}]}`。
  - `GET /api/v1/chat/messages?channel=general&before=<messageId>&limit=50`（auth；limit 1..100 默认 50；`before` 可选，返回比它更早的消息）→ `{"messages":[Message...],"hasMore":bool}`，按时间正序返回（旧的在前）。
  - `POST /api/v1/chat/messages` body `{"channel":"general","content":"..."}`（auth）→ 201 `Message`；content 去除首尾空白后长度 1..2000；频道不存在 404 `channel_not_found`；每用户每分钟最多 30 条（超过 429 `rate_limited`）。
  - `Message = {"id":"<uuid>","channelId":"general","senderId":"<userId>","senderName":"<displayName or username>","content":"...","createdAt":"RFC3339"}`。
- WebSocket：`GET /api/v1/ws?token=<token>`（也接受子协议 `bearer.<token>`），仅已登录用户。
  - 连接后服务器发：`{"type":"hello","online":[{"userId","username","displayName"}],"onlineCount":N}`。
  - 广播 `{"type":"presence","online":[...],"onlineCount":N}`（上线/下线/登录/登出变化时，给所有在线连接）。
  - 广播 `{"type":"message","message":Message}`（HTTP POST 或 WS 发送的新消息都广播给所有在线连接）。
  - 客户端可发：`{"type":"chat","channel":"general","content":"..."}`（与 POST 相同的校验/落库/广播；错误回 `{"type":"error","error":"...","message":"..."}`）；`{"type":"ping"}` → `{"type":"pong"}`。
  - 心跳：服务器每 30s ping；客户端超时 60s 断开；慢消费者断开而不是阻塞广播。
  - 在线状态在内存维护（user_id → 连接集合），重复连接只算一次在线。
- 游戏清单（所有登录用户可读）：
  - `GET /api/v1/catalog` → `{"games":[{slug,title,description,latestVersion,packageSha256,manifestJson,distributionNote,updatedAt}]}`（`manifestJson` 原样返回字符串，客户端自行解析）。
  - `GET /api/v1/catalog/{slug}` → 单个对象；不存在 404。
- VPN（登录用户）：
  - `GET /api/v1/vpn/info` → `{"enabled":bool,"server":{"endpoint","publicKey","dns","subnet","serverAddress"},"peers":[{id,label,publicKey,allowedIp,address,enabled,revoked,createdAt}]}`（只返回自己的 peer）。
  - `POST /api/v1/vpn/peers` body `{"publicKey":"<base64 WG 公钥>","label":"..."}` → 201 peer；公钥格式：32 字节标准 base64（44 字符，以 `=` 结尾）或 43 字符无填充，两种都接受；非法 400。同一用户已有未撤销 peer 时：默认允许最多 3 个，超过 409 `too_many_peers`；同一用户重复提交相同公钥返回已有 peer（200）。
  - `DELETE /api/v1/vpn/peers/{id}`（仅本人）→ 204（标记 revoked，`enabled=0`，`revokedAt` 记录）。
  - `GET /api/v1/vpn/config?peerId=<id>`（仅本人、未撤销）→ 200 `text/plain` WireGuard 客户端配置：
    ```
    [Interface]
    PrivateKey = <REPLACE_WITH_CLIENT_PRIVATE_KEY>
    Address = <allowedIp>/32
    DNS = <dns>

    [Peer]
    PublicKey = <server public key or REPLACE_WITH_SERVER_PUBLIC_KEY>
    Endpoint = <endpoint>
    AllowedIPs = <subnet>
    PersistentKeepalive = 25
    ```
    服务端**不存客户端私钥**（客户端本地生成密钥对后只提交公钥）。peer 不存在/不属于本人 404。
  - 禁用用户或降级? 禁用时：撤销其所有 peer + 删除其会话 + 断开 WS。
- 管理接口（admin）：
  - 用户：`GET /api/v1/admin/users` → `{"users":[{id,username,displayName,role,disabled,createdAt,lastLoginAt}]}`；`POST /api/v1/admin/users` body `{"username","displayName","password","role"}` → 201 user；`POST /api/v1/admin/users/{id}/disable` / `/enable` → 200 user；`POST /api/v1/admin/users/{id}/reset-password` body `{"password"}` → 204；`POST /api/v1/admin/users/{id}/role` body `{"role":"admin|member"}` → 200 user。不能禁用/降级最后一个 admin（400 `last_admin`）。
    - username 规则：`[a-z0-9][a-z0-9._-]{2,31}`；密码最少 10 个字符；displayName 1..64。
  - 频道：`GET /api/v1/admin/channels`、`POST /api/v1/admin/channels` body `{"id","name","description"}`（id `[a-z0-9][a-z0-9_-]{1,31}`，可选则 name 当 id）。
  - 清单：`POST /api/v1/admin/catalog` body `{slug,title,description,latestVersion,packageSha256,manifestJson,distributionNote}` → 201；`PUT /api/v1/admin/catalog/{slug}` 同 body → 200；`DELETE /api/v1/admin/catalog/{slug}` → 204。
    - 校验：slug `[a-z0-9][a-z0-9-]{1,47}`；title 1..120；`packageSha256` 空或 64 位小写 hex；`manifestJson` 空或合法 JSON 且 `formatVersion==1`、`mode in {"prepared","source"}`、`platform=="win64"`、`gameId`、`title`、`version`、`launch.executable` 非空、`files` 为数组（每项 `path` 以 `game/` 开头且 `sha256` 64 hex）；不合法 400 `invalid_manifest`。当 manifest 存在时 `slug` 为空可取 manifest 的 `gameId`，且要求 `slug==gameId`（不匹配 400 `gameid_mismatch`）。
  - VPN peer 管理：`GET /api/v1/admin/vpn/peers` → 全部 peer（含 userId/username）；`POST /api/v1/admin/vpn/peers/{id}/revoke` → 200；`POST /api/v1/admin/vpn/peers/revoke-all` → 200 `{"revoked":N}`（可带 `userId`）。
  - 管理公告/概览不需要。

### 2.4 数据模型（SQLite）

```sql
users(id TEXT PK, username TEXT UNIQUE NOT NULL, display_name TEXT NOT NULL, password_hash TEXT NOT NULL,
      role TEXT NOT NULL CHECK(role IN ('admin','member')), disabled INTEGER NOT NULL DEFAULT 0,
      created_at TEXT NOT NULL, last_login_at TEXT)
sessions(token_hash TEXT PK, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
         created_at TEXT NOT NULL, expires_at TEXT NOT NULL)
channels(id TEXT PK, name TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL)
messages(id TEXT PK, channel_id TEXT NOT NULL REFERENCES channels(id), sender_id TEXT NOT NULL REFERENCES users(id),
         content TEXT NOT NULL, created_at TEXT NOT NULL, deleted_at TEXT)
game_catalog(slug TEXT PK, title TEXT NOT NULL, description TEXT NOT NULL DEFAULT '', latest_version TEXT NOT NULL DEFAULT '',
             manifest_json TEXT NOT NULL DEFAULT '', package_sha256 TEXT NOT NULL DEFAULT '',
             distribution_note TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL)
vpn_peers(id TEXT PK, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, public_key TEXT NOT NULL,
          allowed_ip TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1,
          created_at TEXT NOT NULL, revoked_at TEXT)
```
时间统一 UTC RFC3339（`Z`）。频道默认 `general`。所有 SQL 用参数化查询；`messages.content` 作为纯文本输出（Web 端必须转义/用 textContent）。

### 2.5 Web 页面（嵌入 `server/web/`）

- `GET /` 返回单页应用（`index.html` + `app.js` + `style.css`，`go:embed`，无构建步骤，原生 JS/CSS）。**无任何注册入口**。
- 登录页（用户名/密码）→ 进入聊天：频道列表（general）、消息历史（向上加载）、WebSocket 实时消息、在线人数、退出登录。
- 管理员登录后额外显示「管理」页：用户管理（创建/禁用/启用/重置密码/角色）、游戏清单（表单：slug/title/description/latestVersion/packageSha256/manifestJson 粘贴框/distributionNote，列表可删除）、VPN peers（列表/撤销）、频道管理（列表/创建）。
- 安全：所有动态文本用 `textContent`（不用 innerHTML 拼用户内容）；token 存 `sessionStorage`（关标签即失效）；`/api/v1/admin/*` 走同一 token；静态资源加 `Cache-Control: no-cache` 与基础安全头（`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`）。页面文案中文为主。
- 提供 `/admin` 路径也返回同一 SPA（前端按角色显示管理页）。

### 2.6 测试（必须自动化，`go test ./internal/server/...`）

至少覆盖：
1. 无注册端点（`/register`、`/signup`、`POST /api/v1/auth/register` 均 404/405 且不建用户）。
2. 引导管理员创建 + 登录；错误密码 401；禁用账号 403；登出后 token 失效。
3. 管理建号/禁用/重置密码/角色；不能移除最后一个 admin；member 访问管理接口 403。
4. 登录限流（5 次失败后 429，即使密码正确；等待窗口用可注入时钟测试，避免真等待）。
5. 聊天：POST 校验（空/超长 400）、历史分页（before/limit/hasMore）、WS：token 鉴权失败、hello/presence/message 广播、两客户端在线数。
6. 清单 CRUD + manifest 校验失败用例（坏 JSON、缺字段、sha 非 64hex、slug 不匹配）。
7. VPN：提交公钥（两种编码）、重复提交幂等、超上限 409、配置文本生成、撤销、禁用用户联动撤销、他人 peer 404。
8. 路由 404/405、CORS 预检、`/healthz`。
9. Web 静态页包含登录表单且不含注册入口。

### 2.7 deploy（server-dev 负责 `deploy/server/`）

- `Dockerfile`（多阶段：golang 构建 → 精简运行镜像，`CGO_ENABLED=0`，`/data` 卷，非 root 用户）。
- `docker-compose.yml`（server 服务，挂载 `./data:/data`，env 示例；wireguard 说明放 `deploy/wireguard/`）。
- `deploy/server/Caddyfile.example`：域名 HTTPS 反代到 `crewserver:8080`，只转发业务端口。
- `deploy/server/crewserver.service`：systemd 单元示例（可选）。

## 3. CrewPack v1（compat-dev）

### 3.1 格式

zip 顶层：`crewpack.json` + `game/...`。`crewpack.json`：

```json
{
  "formatVersion": 1,
  "gameId": "meltdown-crew",
  "title": "Meltdown Crew",
  "version": "Build.27416116",
  "mode": "prepared",
  "platform": "win64",
  "steamAppId": 4824220,
  "launch": { "executable": "MeltdownCrew/Binaries/Win64/MeltdownCrew-Win64-Shipping.exe", "workingDir": ".", "args": [] },
  "compatibility": { "type": "gbe", "installed": true, "gbeRelease": "2026_09_27" },
  "files": [ { "path": "game/...", "size": 123, "sha256": "<64hex>" } ],
  "notes": "可选",
  "createdAt": "2026-12-30T00:00:00Z",
  "generator": "crewpack/0.1.0"
}
```

- `gameId`：`[a-z0-9][a-z0-9._-]{1,63}`；`version`：`[A-Za-z0-9][A-Za-z0-9._+-]{0,63}`；`title` 1..120；`platform` 固定 `win64`；`mode`：`prepared`（`compatibility.installed` 应为 true，但客户端不强制）|`source`（`installed=false`）；`steamAppId` 正整数（1..2^32-1）。
- `launch.executable`：相对 `game/` 根目录的路径（用 `/`），必须是 `game/` 下存在的文件；`workingDir` 相对 `game/`，默认 `.`；`args` 字符串数组。
- `files[].path` 一律以 `game/` 开头，使用 `/` 分隔；`crewpack.json` 本身不在 files 里。
- 整包 SHA-256：由分发者另附（`<name>.crewpack.zip.sha256` 文件或后台 `packageSha256`），格式 `64hex  <filename>`；`crewpack inspect` 输出 `archiveSha256`。

### 3.2 安全规则（校验与解压必须实现并有测试）

- 拒绝：绝对路径（`/`、`\`、盘符 `C:`）、`..` 路径段、空段、`.` 段以外的非法段、反斜杠（一律要求 `/`）、`:`（ADS）、结尾 `.`/空格、Windows 保留名（CON/PRN/AUX/NUL/COM1-9/LPT1-9，忽略扩展名与大小写）、NUL 字节、路径总长 >240、深度 >32。
- 拒绝符号链接/硬链接/设备文件/目录项（允许目录条目本身，但必须为空或按其下文件处理；不允许指向外部的链接），拒绝加密 zip，拒绝 zip 内重复路径（大小写不敏感比较），拒绝文件与目录同名冲突。
- 限制（可配置，默认值）：条目数 ≤ 200000；单文件解压后 ≤ 64 GiB；总解压 ≤ 256 GiB；单文件压缩比 > 1000 且大小 > 10 MiB 时拒绝（zip bomb），总压缩比 > 200 拒绝。
- 校验：`crewpack.json` 字段合法性；`files` 覆盖 `game/` 下所有文件且无遗漏、无多余（与 zip 实际条目逐一对应），`size`/`sha256` 完全匹配；`launch.executable` 存在。
- 解压流程：解到目标父目录下的临时目录（`<dest>.partial-<rand>`）→ 校验 → 原子 rename 到目标；目标已存在则失败（除非调用方 `Replace=true`，此时旧的改名为 `<dest>.old-<rand>` 后成功再删/保留策略由调用方决定）。任何失败清理临时目录。
- 仅做数据解压，不执行包内任何脚本。

### 3.3 Go API（`internal/crewpack`）

```go
type Manifest struct { FormatVersion int; GameID, Title, Version, Mode, Platform string; SteamAppID uint32; Launch Launch; Compatibility Compatibility; Files []FileEntry; Notes, CreatedAt, Generator string }
type Launch struct { Executable, WorkingDir string; Args []string }
type Compatibility struct { Type string; Installed bool; GbeRelease string }
type FileEntry struct { Path string; Size int64; SHA256 string }
type Limits struct { MaxEntries int; MaxFileBytes int64; MaxTotalBytes int64; MaxPathLength int; MaxDepth int }
func DefaultLimits() Limits
func ValidateManifest(m *Manifest) error                 // 字段级校验（错误含路径/字段名）
func ManifestFromDir(gameDir string, opts BuildOptions) (*Manifest, error)  // 扫描目录生成 files+size+sha256（跳过 .crewcompat；排序稳定）
type BuildOptions struct { GameID, Title, Version, Mode, AppID, Executable, WorkingDir string; Args []string; Notes, GbeRelease string; Generator string; Exclude []string }
func Build(opts BuildOptions, gameDir, outZip string) (archiveSHA256 string, manifest *Manifest, err error) // 写 zip（defalte 或 store 由内容决定；稳定顺序：manifest 第一，其余按路径排序）
func InspectArchive(zipPath string) (*Manifest, string /*archiveSha256*/, error)
func VerifyArchive(zipPath string, l Limits) (*Manifest, error)   // 结构+安全+哈希 全量校验（不写盘）
func CollectFiles(zipPath string) ([]string, error)               // 仅用于测试/诊断
func ExtractArchive(zipPath, destDir string, l Limits, replace bool) (*Manifest, error) // 安全解压+校验+原子落位；返回 manifest
func ExtractWithManifest(zipPath, destDir string, l Limits, replace bool) (*Manifest, error) // 同上但验证 crewpack.json 与 files 一致
```

### 3.4 CLI `crewpack`（`cmd/crewpack`，`bin/crewpack.exe`）

- `crewpack build --game-dir <dir> --id <gameId> --title <t> --version <v> --mode prepared|source --appid <n> --exe <rel exe> [--workdir .] [--arg <a>]... [--notes <s>] [--gbe-release <r>] [--installed=true|false] [--out <file.zip>] [--generator crewpack/0.1.0]`
  → 写出 zip + 同目录 `<name>.sha256`；stdout 打印 JSON `{ok:true,archive,archiveSha256,fileCount,totalBytes}`；失败 stderr JSON `{ok:false,error,message}`、退出码 2。
- `crewpack inspect <zip> [--json]` → 打印 manifest 与 archiveSha256（默认缩进 JSON）。
- `crewpack verify <zip> [--json]` → 通过退出 0；失败退出 2 并打印错误。
- `crewpack extract <zip> --dest <dir> [--replace] [--json]` → 解压并打印结果 JSON。
- 所有命令失败错误必须说明原因（路径/字段/限制），不得 panic。
- CLI 参数顺序：flags 与位置参数 `<zip>` 可任意前后排列（两种顺序等价），例如 `crewpack inspect <zip> --json` 与 `crewpack inspect --json <zip>`、`crewpack extract <zip> --dest <dir> --json` 与 `crewpack extract --dest <dir> --json <zip>` 都必须可用（`build` 的 flags 同样可任意排列；`--arg` 的值可含前导 `-`）。

### 3.5 合成夹具（testdata）

- `testdata/crewpack/sample-game/`：小型假游戏目录（如 `DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe` 假二进制（文本或最小 PE 均可，仅数据）、`steam_api64.dll` 用可辨识的小文件、`steam_api64.dll` 原始备份场景、`content/readme.txt` 等）。
- 测试内动态生成恶意 zip（zip slip、符号链接、重复名、超限、坏哈希）验证拒绝。不要把恶意 zip 当静态文件提交（测试里生成即可）。
- `testdata/gbe/fixture-gbe-2026_09_27/`：模拟上游 release 的载荷（`steam_api64.dll`、`steamclient64.dll`、`GameOverlayRenderer64.dll`、`steamclient.dll` 等假文件 + `gbe.json` 描述），仅用于安装器测试，**标明是夹具不是真实 GBE 二进制**。

## 4. crew-compat（compat-dev）

二进制 `bin/crew-compat.exe`。**不修改/不覆盖游戏原始 exe**；按模式安装 GBE 文件 + `steam_settings/` 配置 + 状态目录 `.crewcompat/`。

### 4.1 上游 release 真实结构（已下载解压核对，2026-12-30）

官方 `release-2026_09_27` 的 `emu-win-release-vs22.7z`（13,455,496 字节，SHA-256 `300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85`；本机经 ghproxy.net 镜像取得并解压）顶层为 `release/`：

```
release/regular/x64/steam_api64.dll                   (11,431,336 B)
release/regular/x86/steam_api.dll                     ( 9,192,360 B)
release/experimental/x64/steam_api64.dll              (22,777,768 B) + steamclient64.dll (111,016 B)
release/experimental/x86/steam_api.dll                (19,997,096 B) + steamclient.dll   ( 92,072 B)
release/steamclient_experimental/steamclient.dll        (19,845,544 B)
release/steamclient_experimental/steamclient64.dll      (22,596,008 B)
release/steamclient_experimental/GameOverlayRenderer.dll  ( 1,928,104 B)
release/steamclient_experimental/GameOverlayRenderer64.dll( 1,946,536 B)
release/steamclient_experimental/steamclient_loader_x64.exe (351,656 B) / x86 (286,632 B)
release/steamclient_experimental/ColdClientLoader.ini
release/steamclient_experimental/extra_dlls/steamclient_extra_x64.dll (304,040 B) 等
release/steam_settings.EXAMPLE/...
release/tools/generate_interfaces/generate_interfaces_x64.exe / x86
release/tools/lobby_connect/lobby_connect_x64.exe / x86
release/CHANGELOG.md, CREDITS.md, README.release.md, experimental/README.experimental.md, steam_old_lib/Steam.dll
```

关键事实（来自官方 README + 解压内容）：
- **overlay（`enable_experimental_overlay=1`、Shift+Tab、GameOverlayRenderer）只在 `steamclient_experimental/` 这套 steamclient 模式（ColdClientLoader）里**；`regular/` 只有 `steam_api(64).dll` 替换版；`experimental/` 是 LAN-only/CPY 的替换版。
- `steamclient_experimental/README.experimental_steamclient.md`：把 `steamclient.dll`、`steamclient64.dll`、`ColdClientLoader.ini`、`steamclient_loader.exe`（release 中为 `steamclient_loader_x64.exe`/`_x86.exe`）复制到游戏目录；强烈建议同时放 `GameOverlayRenderer.dll`/`GameOverlayRenderer64.dll`；**保留原 `steam_api(64).dll`**；所有 emu 配置（`steam_settings/`）放在 `steamclient(64).dll` 旁边（即游戏目录）；`ColdClientLoader.ini` 配置 `Exe`、`ExeRunDir`、`ExeCommandLine`、`AppId`、`SteamClientDll`/`SteamClient64Dll`、`ForceInjectSteamClient`、`ForceInjectGameOverlayRenderer`、`DllsToInjectFolder`、`IgnoreInjectionError`、`IgnoreLoaderArchDifference`、`[Persistence] Mode=0`、`[Debug] ResumeByDebugger=0`。
- `extra_dlls/steamclient_extra_x64.dll` 是实验性 StubDRM 内存补丁 DLL（可注入，非必需）。
- 因此 `crew-compat` 需要两种**安装模式**：
  - `regular`：把 `regular/x64/steam_api64.dll` 覆盖到 `<gameDir>/steam_api64.dll`（备份原文件）；直接启动游戏 exe。
  - `steamclient`（overlay 需要）：复制 `steamclient_experimental/` 的 `steamclient64.dll`、`steamclient.dll`（x86 可选）、`GameOverlayRenderer64.dll`、`GameOverlayRenderer.dll`、`steamclient_loader_x64.exe`（可选 `steamclient_loader_x86.exe`、`extra_dlls/` 到 `<gameDir>/extra_dlls/`）到 `<gameDir>/`；**不覆盖**游戏原 `steam_api64.dll`；生成 `<gameDir>/ColdClientLoader.ini`；启动时运行 `steamclient_loader_x64.exe`（而不是游戏 exe）。
- 以上路径/事实来自解压的真实 release 目录与 README；**尚未在真实游戏上运行验证**（见 VERIFICATION_CHECKLIST A 节）。

### 4.2 GBE 载荷来源与 gbe.json

- `--gbe-dir <dir>` 或环境 `CREW_GBE_DIR`；默认 `%LOCALAPPDATA%/CrewPlatform/gbe/<gbeRelease>`（找不到时回退 `<exe目录>/gbe/<gbeRelease>`）。
- 载荷目录可以直接是**解压后的上游 `release/` 目录**（含 `regular/`、`steamclient_experimental/`），也可是自定义扁平布局，用 `gbe.json` 描述：
  ```json
  {
    "release": "2026_09_27",
    "source": "upstream gbe_fork release-2026_09_27 | fixture（测试夹具，非真实 GBE）",
    "modes": {
      "regular": [
        {"from": "regular/x64/steam_api64.dll", "to": "steam_api64.dll", "role": "steam-api-emu", "required": true}
      ],
      "steamclient": [
        {"from": "steamclient_experimental/steamclient.dll", "to": "steamclient.dll", "role": "steamclient-emu", "required": true},
        {"from": "steamclient_experimental/steamclient64.dll", "to": "steamclient64.dll", "role": "steamclient-emu", "required": true},
        {"from": "steamclient_experimental/GameOverlayRenderer.dll", "to": "GameOverlayRenderer.dll", "role": "overlay", "required": true},
        {"from": "steamclient_experimental/GameOverlayRenderer64.dll", "to": "GameOverlayRenderer64.dll", "role": "overlay", "required": true},
        {"from": "steamclient_experimental/steamclient_loader_x64.exe", "to": "steamclient_loader_x64.exe", "role": "loader", "required": true},
        {"from": "steamclient_experimental/steamclient_loader_x86.exe", "to": "steamclient_loader_x86.exe", "role": "loader-x86", "required": false},
        {"from": "steamclient_experimental/extra_dlls/steamclient_extra_x64.dll", "to": "extra_dlls/steamclient_extra_x64.dll", "role": "extra", "required": false},
        {"from": "steamclient_experimental/extra_dlls/steamclient_extra_x86.dll", "to": "extra_dlls/steamclient_extra_x86.dll", "role": "extra", "required": false}
      ]
    },
    "fonts": ["fonts/*"]
  }
  ```
  - 无 `gbe.json` 时按上游 `release/` 结构默认映射（如上）；若既没有 `regular/` 也没有 `steamclient_experimental/` 且没有 `gbe.json` → 报错 `gbe_payload_invalid`。`required` 文件缺失报错；可选文件缺失跳过。
  - 记录载荷文件 sha256 到 state，便于 verify 发现载荷被替换。
- 测试夹具 `testdata/gbe/fixture-gbe-2026_09_27/` 按同一 `release/regular/...` + `release/steamclient_experimental/...` 结构放小假文件 + `gbe.json`（标明 fixture）。

### 4.3 安装内容与行为

1. 参数校验：gameDir 是目录；若传 `--manifest` 则 manifest 合法且 `launch.executable` 存在（大小写不敏感匹配后按实际文件名）；`--appid` 可覆盖 `steamAppId`；`--mode` 取值 `auto|regular|steamclient`（默认 auto：`overlay=true` 且载荷支持 steamclient → steamclient；否则载荷支持 regular → regular；否则报错）；`--gbe-release` 默认取载荷的 release（`gbe.json.release` 或 `2026_09_27`）。
2. 备份：任何将被覆盖的已有文件，首次备份到 `<gameDir>/.crewcompat/backup/<relative>`（记录 `backedUp:true`）；不存在则 `backedUp:false`。`steam_settings/` 若安装前已存在：整体移动到 `.crewcompat/backup/steam_settings`（`steamSettingsExisted:true`）后重新生成；卸载时恢复。`ColdClientLoader.ini` 若已存在同样备份。
3. 复制载荷文件（按所选模式）到 gameDir，写入 sha256。
   - `steamclient` 模式：不动游戏原 `steam_api64.dll` / `steam_api.dll`；若存在旧 `regular` 安装残留（state 曾安装过），按 state 恢复原文件后再按新模式写入。
   - `regular` 模式：覆盖 `steam_api64.dll`（备份原文件）。
4. 生成 `<gameDir>/steam_settings/`（LF、UTF-8 无 BOM）：
   - `steam_appid.txt`：`<appid>\n`
   - `configs.main.ini`：[main::general] `matchmaking_server_list_actual_type=0`；[main::connectivity] `disable_lan_only=0`、`disable_networking=0`、`offline=0`、`listen_port=47584`
   - `configs.user.ini`：[user::general] `account_name=<accountName>`、`language=<language>`
   - `configs.app.ini`：最小生成（注释即可；不写 `unlock_all=1`）
   - `configs.overlay.ini`：[overlay::general] `enable_experimental_overlay=1`（关覆盖层时 0）、`disable_achievement_progress=1`；[overlay::hotkeys] `key_combo=shift + tab`；[overlay::appearance] `Font_Override=<字体文件名或留空>`
   - `supported_languages.txt`：`schinese\nenglish\n`（可参数覆盖）
   - `--auto-accept-invite` 传入时生成空 `auto_accept_invite.txt`（默认不生成）
   - 载荷/`--font` 提供字体时复制到 `steam_settings/fonts/` 并写 `Font_Override`。
5. `steamclient` 模式额外生成 `<gameDir>/ColdClientLoader.ini`（无 BOM、LF/CRLF 均可）：
   ```ini
   [SteamClient]
   Exe=<manifest.launch.executable 相对 gameDir，用 \ 分隔>
   ExeRunDir=<manifest.launch.workingDir，默认 .；非空且非 . 时同样相对 gameDir>
   ExeCommandLine=<manifest.launch.args 以空格连接，含空格时加引号>
   AppId=<appid>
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
   - `DllsToInjectFolder` 默认留空；传 `--inject-extra` 且载荷带 extra_dlls 时复制到 `<gameDir>/extra_dlls/` 并填 `extra_dlls`（默认不启用；StubDRM 补丁按游戏实际情况决定）。
6. 写 `<gameDir>/.crewcompat/state.json`：
   ```json
   { "schemaVersion":1, "gameId":"...", "title":"...", "appId":4824220, "gbeRelease":"2026_09_27",
     "gbeSource":"fixture|upstream", "gbeDir":"...", "installedAt":"...", "updatedAt":"...",
     "mode":"regular|steamclient", "launchVia":"direct|loader", "loader":"steamclient_loader_x64.exe",
     "coldClientIni":true,
     "options":{"overlay":true,"accountName":"Player","language":"schinese","listenPort":47584,"supportedLanguages":["schinese","english"]},
     "steamSettingsExisted":false,
     "files":[{"path":"steam_api64.dll","role":"steam-api-emu","backedUp":true,"backupPath":".crewcompat/backup/steam_api64.dll","size":123,"sha256":"..."}],
     "configFiles":["steam_settings/steam_appid.txt", "...", "ColdClientLoader.ini"] }
   ```
7. 命令行（支持 `--json`；成功退出 0，失败退出 2，错误输出 `{ok:false,error,message}`）：
   - `crew-compat install --game-dir <dir> [--manifest <crewpack.json>] [--appid <n>] [--account-name <name>] [--language schinese] [--overlay=true|false] [--mode auto|regular|steamclient] [--listen-port 47584] [--gbe-dir <dir>] [--gbe-release <r>] [--font <file.ttf>] [--inject-extra] [--force] [--json]`
   - `crew-compat verify --game-dir <dir> [--json]` → 检查 state、文件存在且哈希匹配、configs 关键项齐全（含 ColdClientLoader.ini 在 steamclient 模式存在且字段正确）；输出 `{ok,issues:[...]}`。
   - `crew-compat repair --game-dir <dir> [--gbe-dir <dir>] [--json]` → 用 state 的选项+载荷重新安装（保留备份，不重新备份已存在备份）；失败不影响现有安装（先写临时目录再替换配置）。
   - `crew-compat uninstall --game-dir <dir> [--json]` → 恢复备份（覆盖回原文件）、删除无备份的已安装文件、恢复/删除 `steam_settings`（依 `steamSettingsExisted`）、删除 `.crewcompat/`；输出 `{ok,restored:[...],removed:[...]}`。
   - `crew-compat status --game-dir <dir> [--json]` → 摘要 `{installed,gameId,gbeRelease,overlay,appId,mode,launchVia,issues}`。
   - `crew-compat launch-info --game-dir <dir> [--json]` → `{ok, installed, launchVia:"direct"|"loader", executable:<相对 gameDir>, workingDir:<相对 gameDir 或 ".">, args:[...]}`；未安装时仅返回 `{ok:true, installed:false, launchVia:"direct"}`（客户端按 manifest 的 launch 启动）；已安装时：`launchVia=loader` → `executable="steamclient_loader_x64.exe"`、`workingDir="."`、`args=[]`；`launchVia=direct` → 按 manifest（无 manifest 则用 state 里记录的原 launch 信息，若 state 未记录则 `executable=""` 由客户端回退 manifest）。
   - `crew-compat set-account --game-dir <dir> --account-name <name> [--json]`（v2 新增，见 §8.2）→ 要求 `state.json` 存在且有效（否则 `not_installed`）；名字 trim 后 1..64 字符、无 CR/LF/控制字符（否则 `invalid_account_name`）；只重写 `steam_settings/configs.user.ini` 的 `[user::general] account_name` 并保留其它键/节（UTF-8 无 BOM、LF），同步 state `options.accountName`/`updatedAt`；输出 `{"ok":true,"gameDir":"...","accountName":"..."}`。
   - `install` 已安装且 `state` 完好时默认报错 `already_installed`（除非 `--force`）。
   - CLI 参数顺序：所有 `crew-compat` 子命令的 flags 可任意排列（例如 `status --game-dir <dir> --json` 与 `status --json --game-dir <dir>` 等价，`install` 的 `--game-dir`/`--manifest`/`--gbe-dir`/`--json` 也可任意先后）；子命令不接受位置参数（多余的裸参数报 `usage` 错误，退出码 2）。
8. 测试（`go test ./internal/compat/...` 与 `./internal/crewpack/...`）：夹具游戏 + 夹具 GBE（按上游 `release/regular/...` + `release/steamclient_experimental/...` 布局）；覆盖 install/verify/repair/uninstall 全流程、备份/恢复原 `steam_api64.dll`、原 `steam_settings` 恢复、overlay 开关、`--gbe-dir` 缺文件报错、坏 state 的 verify 报告、幂等/重复安装错误、卸载后游戏目录回到初始快照（逐文件哈希对比）；并断言：steamclient 模式保留原 `steam_api64.dll` 未改、生成 `ColdClientLoader.ini` 关键字段、`launch-info` 返回 loader；regular 模式替换并备份 `steam_api64.dll`；regular→steamclient 切换状态正确。真实 release 载荷的验证不依赖 `.tools` 中文件（测试必须能在干净 clone 上运行）。

## 5. 客户端契约（client-dev，Tauri 2 + React + TS + Vite）

位置 `client/`。桌面壳：Tauri 2（`src-tauri/`）；前端：React 18 + TypeScript + Vite（`src/`）。**不引入大型 UI 库**；原生 CSS。界面中文。

### 5.1 功能页面

1. 设置/登录：服务器地址（默认 `http://127.0.0.1:8080`）、用户名、密码 → 登录（`POST /api/v1/auth/login`），token 与用户信息存 localStorage（`crew.session`），服务器地址存 `crew.server`。无注册链接。
2. 聊天：连接 `ws://<host>/api/v1/ws?token=<token>`，显示在线人数/成员、历史消息（`GET /api/v1/chat/messages`）、发送消息（WS 或 POST）、断线自动重连（退避 1..30s）。注意 `http→ws`、`https→wss`。
3. 游戏库（本地，Tauri 命令，经桥接层调用）：列出已导入游戏（本地库目录默认 `%LOCALAPPDATA%/CrewPlatform/Games`，可设置）；导入 CrewPack zip（调用 `crewpack.exe extract`（或 `verify` + `extract`）到 `<library>/<gameId>/`，再读取 `crewpack.json`；若 `mode=source` 或用户点「安装 GBE」→ 调用 `crew-compat.exe install --game-dir <library>/<gameId>/game --manifest <library>/<gameId>/crewpack.json --appid ... --account-name ... --language ... --overlay ... --json`）；状态显示（已安装/未安装/可修复）；按钮：安装/修复/校验/卸载 GBE、启动、删除（删除前确认，可仅删除非 prepared 的自导入? MVP：直接删目录并提示）、打开目录；源游戏目录导入：选目录 → 让用户填 title/gameId/version/exe/AppId → 调用 `crewpack.exe build` 生成临时 zip 或直接生成 manifest 并放入库 → 安装 GBE。
   - 启动：调用 `crew-compat.exe launch-info --game-dir <...>/game --json` 决定启动方式（`launchVia=loader` → 启动 `<gameDir>/steamclient_loader_x64.exe`，工作目录 game 目录；`launchVia=direct` → 按 manifest 的 `launch.executable`/`workingDir`/`args` 启动 `game/<exe>`）；若 `crew-compat verify` 未通过 → 提示修复；记录运行中状态（游戏 ID/进程 PID/启动时间），进程退出后恢复状态；**离线可启动**（不依赖服务器）。若 `crewpack.exe`/`crew-compat.exe` 找不到或 `launch-info` 失败，明确中文报错。
4. VPN：显示 WireGuard 状态/说明（未安装 WireGuard 时提示安装）；生成客户端密钥对（Rust 端 `x25519-dalek` + base64；或 `wg genkey` 若存在——二选一，建议 Rust 实现），`POST /api/v1/vpn/peers` 提交公钥，`GET /api/v1/vpn/config?peerId=` 取配置，把配置中的 `REPLACE_WITH_CLIENT_PRIVATE_KEY` 替换为本地私钥后写入库目录 `vpn/<peerId>.conf`；按钮「导出 WireGuard 配置」（写到 `Documents/CrewPlatform/vpn/` 或库目录）与「一键连接」（若本机有 `C:\Program Files\WireGuard\wireguard.exe`：以管理员方式不可行时尝试 `wireguard.exe /installtunnelservice <conf>` 并捕获错误/提示以管理员运行；MVP 可以只做导出 + 状态检测服务 `WireGuardTunnel$<name>`）；断开 `wireguard.exe /uninstalltunnelservice <name>`。缺失时给出清晰中文提示。
5. 管理（可选页面，角色 admin 时显示）：用户管理/清单查看（只读列表即可；可跳转 Web 管理员页面）。MVP 优先聊天+库+VPN+设置。

### 5.2 桥接层（关键，保证纯 Web 预览也能跑）

- `src/lib/bridge.ts`：检测 `window.__TAURI__`（Tauri 2 默认注入 `window.__TAURI__` 需开启 `app.withGlobalTauri=true`）→ 用 `invoke`；否则返回明确的「仅桌面客户端可用」错误，聊天/登录仍纯 Web 可用。
- Tauri 命令（Rust，`#[tauri::command]`）：`get_settings` / `save_settings`、`library_list`、`library_import_crewpack`、`library_import_source`、`library_remove`、`compat_status`、`compat_install`、`compat_repair`、`compat_verify`、`compat_uninstall`、`compat_launch_info`、`game_launch`、`game_running`、`vpn_generate_keypair`、`vpn_write_config(peerId, privateKey, configText)`、`vpn_wireguard_status`、`vpn_connect(peerId)`、`vpn_disconnect(peerId)`（VPN 注册/取配置由前端 fetch 调 REST）。**GBE 安装模式**：`compat_install` 支持 `overlay`（默认 true）→ 传给 crew-compat `--mode steamclient`（overlay 需要）；`overlay=false` 时用 `--mode regular`；`game_launch` 必须用 `compat_launch_info` 的 `launchVia/executable/workingDir/args`。具体签名自行定义并写进 `client/src-tauri/README.md`。
- 二进制定位：`crewpack.exe` / `crew-compat.exe` 查找顺序：设置里的路径 → 与客户端 exe 同目录 → `../../bin/`（开发时）→ PATH。找不到时中文错误提示。
- `tauri.conf.json`：`productName: "Crew Platform"`, `identifier: "com.crewplatform.client"`, `app.windows[0]` 标题 "Crew Platform" 1280x800，`app.withGlobalTauri: true`，`build.frontendDist: "../dist"`, `build.devUrl: "http://localhost:5173"`。CSP 允许 `connect-src http://* https://* ws://* wss://*`（或 `csp: null`），`assetProtocol` 不需要。
- Rust 依赖尽量少：`tauri = "2"`、`tauri-build = "2"`、`serde`、`serde_json`、`x25519-dalek`（如需）、`base64`、`rand`；可在 `src-tauri/Cargo.toml` 用 crates.io。构建：`cargo build`（`cd client/src-tauri`，注意设置 `CARGO_TARGET_DIR` 由 env.ps1 提供；或用项目内默认 target 也可）——若 `cargo build` 不可行，至少 `cargo check` 通过并记录原因。
- 前端构建：`cd client && npm install && npm run build`（产出 `client/dist`）；`npm run typecheck`（`tsc --noEmit`）。
- 测试：至少 `npm run build` + 若可加 `vitest` 对 `lib/api.ts`（用 mock fetch）与消息渲染做单测；不做也不行，报告中说明。

### 5.3 其他

- 不实现：自动更新、崩溃日志、好友系统、游戏邀请卡片、平台聊天进游戏内（已确认为后续）、2FA UI。
- 客户端不得向服务器上传游戏文件；manifest 上报仅可选（本期不做上传游戏文件）。

## 6. 文档分工

- lead：`README.md`、`docs/CONTRACT.md`（本文件）、`docs/PHASE0_DECISION_MEMO.md`、`docs/DEPLOYMENT.md`、`docs/VERIFICATION_CHECKLIST.md`、`docs/PROGRESS_LOG.md`、`docs/GBE_UPSTREAM_NOTES.md`（lead 已有研究资料）。
- compat-dev：`docs/CREWPACK_SPEC.md`（与第 3 节一致，可补实现细节）、`docs/GBE_COMPAT.md`（安装器行为、state 格式、限制）。
- server-dev：`deploy/server/` 内文件 + `server/README.md`（可选）。
- client-dev：`client/README.md`（运行/构建说明、桥接命令表、已知未验证项）。

## 7. 验证与诚实原则

- 没有真实运行过的，不得写成已验证。真实 GBE 二进制/overlay/WireGuard 真机/真实游戏启动在今晚环境里若无法执行，一律列入 `docs/PROGRESS_LOG.md` 的「未验证」。
- 每个模块交付时报告：做了什么、怎么跑、测试命令与结果、未验证/已知问题。

---

## 8. v2 变更（2026-12-31，用户追加需求；优先级高于前文冲突处）

用户原话要点：界面小字介绍去掉、改鼠标停留 3 秒出现介绍，画面简洁；账号密码登录也支持公私钥登录；游戏目录默认放在客户端安装目录里、尽量减少配置项；VPN 直接自动连我的服务器 `106.54.223.171`；之后要一键服务端；GBE 账号名同步聊天显示名、可随时设置；游戏库做成块列表，添加游戏界面放右上角加号；所有改服务器的地方删掉；8080 被 llama.cpp 占用；最终流程：**管理员在客户端添加游戏 → 本地有可玩游戏 + 生成分发包 + 游戏信息自动传服务器 → 其他人拿到分发包拖进客户端就能直接玩，无需其他设置**。

### 8.1 服务端

- 默认端口：`CREW_LISTEN` 默认改为 `127.0.0.1:18080`（避开 8080；所有代码/测试/部署样例/文档中的默认 8080 改成 18080）。`CREW_VPN_ENDPOINT` 默认改为 `106.54.223.171:51820`。
- WireGuard 自动同步（供一键服务端使用，默认关闭）：
  - 新环境变量：`CREW_WG_AUTO_SYNC`（bool，默认 false）、`CREW_WG_INTERFACE`（默认 `wg0`）、`CREW_WG_CONFIG`（默认 `/etc/wireguard/<iface>.conf`）。
  - 启用时：服务启动、peer 创建、peer 撤销（用户自撤/管理员撤销/全部撤销/禁用用户联动撤销）后，执行同步：读取 `CREW_WG_CONFIG`，保留 `[Interface]` 等非 `[Peer]` 内容（去掉已有全部 `[Peer]` 段），追加由 DB 中 `enabled=1 且 revoked_at IS NULL` 的 peers 生成的 `[Peer]` 段（`PublicKey = <key>`、`AllowedIPs = <ip>/32`，可带 `# user=<username> peer=<id>` 注释），原子写回；然后执行 `wg-quick strip <iface>` 取得 stripped 配置写到临时文件，执行 `wg syncconf <iface> <temp>`。命令不存在/执行失败只记录 warning 日志，不影响 API 成功；同步用互斥锁串行。测试用假 `wg`/`wg-quick` 脚本（PATH 前置）断言调用参数与配置文件内容。
  - 说明：这要求 crewserver 以 root 或具备 `CAP_NET_ADMIN` 运行；仅 Linux 生效，Windows 下启用会 warning。
- 公钥登录（Ed25519，挑战-响应）：
  - 数据：`users.public_key TEXT NOT NULL DEFAULT ''`（标准 base64 编码的 32 字节 Ed25519 公钥，44 字符带 `=`；接受无填充 43 字符输入，存储统一为带填充标准 base64）。启动时对旧库做 `ALTER TABLE` 迁移（列不存在才加）。
  - 校验：公钥必须能 base64 解码为恰好 32 字节，否则 400 `invalid_public_key`。显示名（displayName）仍为 1..64。
  - `GET /api/v1/me` → `{id,username,displayName,role,publicKey}`（`publicKey` 未设置时为 `""`）。
  - `PATCH /api/v1/me`（auth）body `{"displayName":"..."}` → 200 同 `/me` 结构；校验同管理端显示名校验（trim，1..64，拒绝控制字符）；更新后聊天历史 senderName 自动使用新名字（messages 查询 JOIN users 已满足），并更新 WS 在线表内该用户显示名并广播 `presence`。
  - `PUT /api/v1/me/public-key`（auth）body `{"publicKey":"...|"}` → 200 `{"publicKey":"..."}`；空串=清除；非法 400 `invalid_public_key`。
  - `POST /api/v1/auth/key/challenge`（无鉴权）body `{"username":"..."}` → 200 `{"challengeId":"<uuid>","nonce":"<std base64 32 随机字节>","expiresAt":"<RFC3339>","algorithm":"ed25519"}`；有效期 120 秒；用户名格式不合法 400 `invalid_request`；**不因用户不存在而报错**（防枚举）；按 IP 10 次/10 分钟限流（429 `rate_limited`）。挑战一次性使用（登录尝试后无论成败都删除）；内存表上限约 10000，过期淘汰。
  - `POST /api/v1/auth/key/login`（无鉴权）body `{"username":"...","challengeId":"...","signature":"<base64 64 字节>"}` → 200 与密码登录相同 `{token,expiresAt,user:{id,username,displayName,role}}`（更新 lastLoginAt）。**签名原文（UTF-8 字节，精确）**：`"crew-key-login-v1\n" + username + "\n" + challengeId + "\n" + nonce`（nonce 为 challenge 返回的原样字符串，即带填充 base64）。错误：challenge 未知/已用/过期 → 401 `challenge_invalid`；用户不存在、未设置公钥或验签失败 → 401 `invalid_key_credentials`；账号禁用 → 403 `account_disabled`；失败按 `username|IP` 10 次/10 分钟限流 → 429 `rate_limited` + `retryAfterSec`；请求体/字段格式错误 → 400 `invalid_request`。成功/失败均删除该 challenge。
  - 管理端：`AdminUser` 增加 `publicKey`（string）与 `hasPublicKey`（bool）；`GET /api/v1/admin/users` 返回；`POST /api/v1/admin/users` 可选字段 `publicKey`（空/缺省为未设置）；新增 `POST /api/v1/admin/users/{id}/public-key` body `{"publicKey":"..."|""}` → 200 AdminUser（设置/清除）；非法 400 `invalid_public_key`。登录响应的 `user` 仍只有 id/username/displayName/role 四个字段。
  - 测试：密码登录、挑战登录成功、签名原文错误、未知用户/无公钥/坏签名、错误/重复 challenge、过期（可注入时钟）、禁用账号、限流、`/me` 字段、PATCH 显示名 + 聊天 senderName 变化、PUT 公钥、admin 设置/清除公钥、建号带公钥、旧库迁移、WG 自动同步（假 wg 脚本 + 配置内容断言）、默认端口。
- 内嵌 Web 管理页（`server/web/`）：
  - 登录页去掉脚注/小字类说明；需要说明之处用 **鼠标停留 3 秒** 才出现的 tooltip（自定义 JS：mouseenter 延迟 3000ms 显示，mouseleave 隐藏；`data-tip` 属性）。加号/信息图标可用。
  - 管理页用户：创建表单增加可选「公钥」输入框；用户行显示「已绑定公钥/未绑定」并提供「设置公钥 / 清除公钥」操作（调用新 API）；调用 `PATCH /api/v1/me` 修改自己显示名的入口可选。
  - 其它页面的说明性小字用 3 秒 tooltip 取代（保持功能可见）。

### 8.2 crew-compat

- 新增子命令：`crew-compat set-account --game-dir <dir> --account-name <name> [--json]`
  - 前提：`<gameDir>/.crewcompat/state.json` 存在且有效（否则 `not_installed`，exit 2）。
  - 校验名字：trim 后 1..64 字符、不含 CR/LF 及控制字符（否则 `invalid_account_name`，exit 2）。
  - 重写 `<gameDir>/steam_settings/configs.user.ini` 的 `[user::general]` 下 `account_name=<name>`（保留其它键/节，UTF-8 无 BOM、LF）；更新 state `options.accountName` 与 `updatedAt`（其它字段不动）；不触碰游戏文件与备份。
  - 输出 `{"ok":true,"gameDir":"...","accountName":"..."}`；`--json` 失败规范同其它命令。测试：安装后改账号名→configs 与 state 同步且 verify 仍 ok；未安装报错；非法名报错；保留其它自定义键。
- 文档同步更新 `docs/GBE_COMPAT.md`（命令表/示例/错误码）与 `docs/CONTRACT.md` 第 4 节相关行（仅必要处）。

### 8.3 客户端（`client/`，本版重点）

通用：
- **界面精简 + 3 秒 tooltip**：删除所有说明性小字（页面副标题 `VIEW_META.sub`、topbar-sub、登录页脚注/字段 hint、各页段落说明、侧栏 badge 说明文本等）。需要解释的地方改为自定义 `InfoTip` 组件：悬停连续 3000ms 后在元素旁显示 tooltip（离焦/移出即隐藏；`aria-label`/`title` 不显示即时原生提示；可用 `data-tip` + CSS）。错误 Notice、功能状态（在线人数、连接状态、校验结果、运行中、计数）等必要信息保留，力求简洁。
- **服务器地址全部移除**：登录页不再有服务器地址/测试连接/实际请求；设置页删除服务器区块；顶栏删除 `server-pill`（host）与"正在验证会话…"文字；不再读写 `localStorage["crew.server"]`（可清理旧值）。`lib/api.ts`：`DEFAULT_SERVER_URL = (import.meta.env.VITE_CREW_SERVER_URL as string | undefined)?.trim() || 'http://106.54.223.171:18080'`；App 启动时：桌面端调用 Tauri `get_runtime_config` → `{serverUrl: string|null}`（Rust 返回环境变量 `CREW_SERVER_URL` 的规范化值，未设置则 null；仅用于本地开发/测试覆盖），非空则用它，否则 `DEFAULT_SERVER_URL`。Web 预览用默认值。`Settings` 结构删除 serverUrl。
- **便携路径（Rust）**：`install_dir()` = 当前可执行文件目录。`libraryDir` = `<installDir>/Games`；`dataDir` = `<installDir>/data`（settings.json、auth-key.json；目录不可写时回退 `%APPDATA%/CrewPlatform/client/`）；`vpnDir` = `<installDir>/vpn`（keys.json、`<peerId>.conf`；旧 `<library>/vpn/keys.json` 存在时可迁移/兼容读取）；GBE 载荷解析顺序：显式设置（已无 UI）→ `<installDir>/gbe/<release>`（release 默认 `2026_09_27`，若该目录没有则取 `<installDir>/gbe/` 下唯一/最新的子目录）→ `%LOCALAPPDATA%/CrewPlatform/gbe/<release>` 兼容。`crewpack.exe`/`crew-compat.exe` 查找：exe 同目录 → exe 目录下 `bin/` → 上级 `bin/` → PATH。
- **设置页精简为**：显示名（同步聊天 + GBE 账号名，见下）；语言（默认 schinese）与覆盖层开关（默认开）；登录密钥卡片；退出登录（侧栏保留）。删除库目录、二进制路径、GBE 目录、VPN 导出目录、WireGuard 路径、"填入默认/重新读取"等配置项与说明。
- **显示名同步**：设置页编辑显示名 → 保存：`PATCH /api/v1/me {displayName}` → 成功更新 `localStorage["crew.session"]` 的用户显示名（同步 App 状态）→ 桌面端调用 Tauri `sync_gbe_account_name({name})`：遍历库内存在 `.crewcompat/state.json` 的游戏，对每个调用 `crew-compat set-account --game-dir <gameDir> --account-name <name> --json`，返回 `{updated:[gameId...],failed:[{gameId,error}...]}`；toast 汇总。新安装/导入游戏时 `--account-name` 一律使用当前登录用户的显示名（不设独立配置项）。
- **登录页**：顶部/中央 `密码登录 | 密钥登录` 切换。
  - 密码登录：用户名 + 密码 + 登录（保留显示/隐藏、回车提交、错误 Notice/限流提示）。
  - 密钥登录：用户名 + 本机密钥状态（已生成则显示短公钥指纹与"使用本机密钥登录"；未生成则显示"生成登录密钥"按钮）；生成后显示公钥 + 复制按钮（3s tooltip 说明：把公钥绑定到账号：已登录时在设置里绑定，或请管理员在 Web 后台绑定）。登录流程：`POST /api/v1/auth/key/challenge {username}` → Tauri `auth_key_sign_challenge({username, challengeId, nonce})` → `POST /api/v1/auth/key/login {username, challengeId, signature}`；遇到 `challenge_invalid` 自动重取 challenge 重试一次。纯 Web 预览下密钥模式提示「仅桌面客户端可用」（不要求 Web 实现签名）。
  - 无注册入口、无脚注小字；说明改为 3s tooltip（如品牌旁 ⓘ：私有平台/账号由管理员创建）。
- **Tauri 新命令**（Rust）：
  - `get_runtime_config` → `{serverUrl: string|null}`（读 `CREW_SERVER_URL`，trim；空→null）。
  - `auth_key_status` → `{hasKey: boolean, publicKey: string, algorithm: "ed25519"}`（私钥存 `<dataDir>/auth-key.json`，0600 尽力而为；公钥由私钥派生）。
  - `auth_key_generate` → `{publicKey}`（已存在则覆盖？—— 生成新密钥会替换本机旧密钥：`auth_key_generate({force?})` 默认存在则返回错误 `key_exists`；设置里"重新生成密钥"传 force=true）。
  - `auth_key_import({privateKey})`（base64 32 字节，校验后保存）与 `auth_key_export` 可选。
  - `auth_key_sign_challenge({username, challengeId, nonce})` → `{signature}`（Ed25519 对精确原文签名，base64 标准编码）。
  - `sync_gbe_account_name({name})` → 上述。
  - 其余既有命令按新路径/新设置适配；`compat_install` 的 `--account-name` 由前端传当前显示名。
  - 依赖增加 `ed25519-dalek`（版本 2.x）与 `rand`/`base64`（已在）。
- **游戏库（LibraryView）**：
  - **块列表**：卡片网格（响应式，2–4 列），每卡：标题、版本、徽标（prepared/source、GBE 状态：已安装/可修复/未安装/未找到 CLI、运行中）、主按钮「启动」、紧凑图标按钮：校验、修复/安装（按状态）、卸载、打开目录、删除、管理员可见「生成分发包并发布」；每个图标按钮/徽标用 3s tooltip 说明。卡片显示服务器登记版本（若该 gameId 在 `/api/v1/catalog` 中，显示"平台 vX"徽标，与本地版本不一致时提示可 hover）。删除/卸载等保留确认弹窗（简洁）。
  - **右上角加号**：页面标题行右侧一个「+」图标按钮（3s tooltip「添加游戏」），点击打开「添加游戏」模态，内含两种来源的切换：
    1. CrewPack 分发包：原生选择 zip（或输入路径）+ 提示"也可以直接把 zip 拖进窗口" + 导入按钮。
    2. 源游戏目录：选择目录按钮 + 最少字段：title、gameId、version（默认 1.0.0）、AppId、启动 exe（支持"从目录自动推断"：扫描目录内 `.exe` 建议，先让用户确认/可手填，工作目录默认 `.`；args 可选折叠可省略）。管理员创建时按钮文案「添加并发布」（见下）；普通成员手动使用 + 时只做本地导入（源目录导入 + 自动 GBE 安装，不上传）。
  - 移除页面中旧的内联导入面板、旧的"服务器游戏清单"大区块与说明性小字；平台清单改为头部一个小图标按钮，点击弹层显示 `/api/v1/catalog` 列表（标题/版本/SHA 可复制/描述/分发说明）。
  - **拖放导入**：整个客户端窗口支持把文件拖入：接住 Tauri 原生 drag-drop（`onDragDropEvent`；`dragDropEnabled` 需保持 true），显示"松手导入"遮罩；松开时若为 `.zip` 文件 → 走自动导入流程（见下）；若为目录 → 打开添加游戏模态并预填源目录。未登录时提示先登录。
  - **自动导入 → 直接能玩**：`importAndPrepare(zipPath)`（前端组合命令）：`crewpack verify --json` → 读 manifest → 库中已存在同 gameId 则报错并提示 → `crewpack extract --dest <library>/<gameId> --json`（含 verify 通过后）→ 回读 crewpack.json → 自动准备 GBE：`crew-compat install --game-dir <lib>/<gameId>/game --manifest <lib>/<gameId>/crewpack.json --overlay=true --mode steamclient --account-name <当前用户显示名> --gbe-dir <resolvedGbeDir> --force?`（若目标已存在 `.crewcompat` 或 `steam_settings` 用 `--force` 以应用当前用户账号名；新导入不需要 force）→ `crew-compat verify` → 刷新列表。GBE 载荷缺失或安装失败：保留已导入游戏、状态显示"可修复/未安装"并给出明确中文错误（toast + 卡片徽标），可点"修复"重试。成功后 toast「已导入并准备就绪」。
  - **管理员添加游戏 → 可玩 + 分发包 + 自动上传**（客户端内一站式）：
    - 新 Tauri 命令（建议）：`admin_add_game({request})`，前端在管理员于 + 模态的源目录表单提交时调用；内部依次：
      1. `crewpack build --game-dir <源目录> --mode source --installed=false --gbe-release 2026_09_27 --id/--title/--version/--appid/--exe/--workdir/--arg... --out <installDir>/dist/<gameId>-<version>.crewpack.zip`（确保 `dist/` 存在；生成 `.sha256` 边车）；
      2. 把该 zip 导入本地库 `<library>/<gameId>`（extract + 回读 manifest）；
      3. 自动 `crew-compat install --game-dir <lib>/<gameId>/game --manifest <lib>/<gameId>/crewpack.json --overlay=true --mode steamclient --account-name <当前显示名> --gbe-dir <resolved> --json` → verify；
      4. 返回 `{gameId, zipPath, archiveSha256, manifestJson, title, version, downloaded?}` 给前端；**然后前端**（持 token）调用 `POST /api/v1/admin/catalog`，若返回 409/`slug_taken`（或先 GET 判断已存在）则 `PUT /api/v1/admin/catalog/{slug}`，body：`{slug:gameId, title, description:"", latestVersion:version, packageSha256:archiveSha256, manifestJson, distributionNote:"把分发包拖入 Crew Platform 客户端即可导入并开始游戏"}`；成功→toast「已上传游戏信息」；失败→toast 错误，并保留"发布到服务器"重试按钮（卡片图标/操作），因为分发包和本地可玩游戏已生成。
    - 卡片上对管理员显示「重新生成分发包并发布」图标按钮：按库内游戏重新 `crewpack build`（从 `<lib>/<gameId>/game`，需排除 .crewcompat/steam_settings/GBE 注入文件？——**简化约定**：重新发布以库内 game 目录构建 source 包时，只包含 `crewpack.json` 中 files 列出的原始文件（用 manifest 文件清单选择文件），不把 GBE 安装产生的文件打进分发包）；成功生成 zip 到 `<installDir>/dist/` 并 PUT 更新 catalog。若实现成本高，此按钮可先只做「重新上传服务器信息」（用既有 dist zip），确保核心添加流程完整。
    - 结果展示：卡片/弹窗显示分发包路径与「复制路径」「打开所在文件夹」按钮。
  - 源目录导入（普通成员手动）：同现有 build→import→自动安装 GBE；不上传。
- **VPN 页**：删除服务器/端点等可编辑项；端点与服务器公钥从 `GET /api/v1/vpn/info` 读取（服务端默认 `106.54.223.171:51820`）。进入页面自动流程（每进入一次最多自动尝试一次）：`vpn_generate_keypair`（无本地密钥时）→ `POST /api/v1/vpn/peers {publicKey,label}`（已有活跃 peer 则复用）→ `GET /api/v1/vpn/config?peerId=` → `vpn_write_config(peerId, privateKey, configText)`（写 `<vpnDir>/<peerId>.conf`）→ 若本机检测到 WireGuard（`vpn_wireguard_status`）且未连接则自动 `vpn_connect(peerId)`；未检测到 WireGuard 显示「未安装 WireGuard」并给安装建议（tooltip/简短提示）。页面只保留：大状态卡（状态 + 隧道/服务器地址 + 主按钮 连接/断开 + 小图标：复制配置/导出配置/撤销重置，均 3s tooltip）；无 peer 列表长表格、无密钥生成/提交等手动步骤（可折叠"高级"里保留导出与重置）。
- **测试/文档**：更新 vitest 单测（新增/调整：server URL 解析逻辑、密钥登录签名原文构造、tooltip 3s 逻辑可用假定时器、自定义显示名同步 payload 等；保持 ≥ 现有覆盖）；更新 `CREW_CLIENT_SELFTEST` 适配新设置/新路径/新命令并在夹具上通过（SELFTEST_OK）；更新 `client/README.md`、`client/src-tauri/README.md`（命令表、路径、构建、已知未验证项）；重新 `npm run build` + `cargo check` + `cargo build --features custom-protocol`；把产物复制到 `bin\crew-platform.exe`。不得修改 server/internal/compat 代码。

### 8.4 GBE 载荷与客户端分发

- `scripts/fetch-gbe.ps1` 默认 `-Dest` 改为 `<repo>/bin/gbe/2026_09_27`（与 `bin\crew-platform.exe` 安装目录布局一致），提示文案同步。
- 新增 `scripts/package-client.ps1`：组装 `dist/CrewPlatform/`：`crew-platform.exe`、`crewpack.exe`、`crew-compat.exe`、`gbe/2026_09_27/`（若存在；来自 `bin/gbe/2026_09_27` 或 `-GbeDir` 参数）、`README.txt`（管理员建号、拖入 zip 即玩、服务器地址已内置、无自助注册）。复制分发包目录可直接压成 zip 发给朋友（客户端目录；分发包是游戏 zip）。

### 8.5 一键服务端（lead）

- `deploy/oneclick/install-server.sh`（Linux Ubuntu/Debian 为主；root）：安装 `crewserver-linux-amd64`（脚本旁或参数指定）、写 `/etc/crewserver.env`（含随机/指定管理员密码、`CREW_LISTEN=0.0.0.0:18080`、`CREW_VPN_ENDPOINT=106.54.223.171:51820`、`CREW_VPN_SERVER_PUBLIC_KEY`、`CREW_VPN_SUBNET`、`CREW_WG_AUTO_SYNC=1`、`CREW_WG_INTERFACE=wg0`、`CREW_WG_CONFIG=/etc/wireguard/wg0.conf`）、systemd 服务（root，开机自启）、WireGuard 安装与密钥/`wg0.conf` 生成、sysctl ip_forward、防火墙放行 TCP 18080 与 UDP 51820（ufw/firewalld/iptables 按存在处理+打印手工命令）、输出访问地址与管理员账号密码、WG 公钥。
- 文档 `docs/ONE_CLICK_SERVER.md`（用法、前置条件、Windows 服务器说明、安全提示）。

### 8.6 v3 补充（2026-12-31 02:45，用户追加需求）

用户原话要点：**服务器是 Windows Server**（一键服务端要 Windows 版）；**VPN 改成内置的，不要让他能额外安装**；**VPN 做成启动游戏就自动启用的那种，朋友把游戏拖进去就能玩；也保留手动启动**。

- **服务端（Windows WireGuard 支持）**：
  - 新增子命令 `crewserver keygen`：生成 WireGuard X25519 密钥对，stdout 输出一行 JSON `{"privateKey":"<std base64 32B>","publicKey":"<std base64 32B>"}`（private key 按 WireGuard 规则 clamp），失败退出 1。仅用已有依赖（golang.org/x/crypto/curve25519）。测试验证公钥可由私钥推导且格式 44 字符带 `=`。
  - WG 自动同步新增运行模式：`CREW_WG_SYNC_MODE=auto|wg|service`（默认 `auto`：Windows → `service`，其它 → `wg`）；`CREW_WG_WIREGUARD_EXE`（service 模式用的 wireguard.exe，解析顺序：显式值 → `<crewserver exe 目录>\wireguard\wireguard.exe` → `C:\Program Files\WireGuard\wireguard.exe` → PATH 中的 `wireguard.exe`）。
  - `service` 模式：重写 `CREW_WG_CONFIG`（同现有 [Peer] 重写逻辑）后执行：`<wireguard.exe> /uninstalltunnelservice <iface>`（忽略失败）→ `<wireguard.exe> /installtunnelservice <configPath>`（Windows 下 WireGuard for Windows 的隧道服务方式，服务名 `WireGuardTunnel$<iface>`；安装/卸载需要管理员权限）。失败只记录 warning 日志，不影响 API；同步互斥串行。`wg` 模式（Linux）保持不变。测试：Windows 下用假 `wireguard.cmd`（PATH 或 `CREW_WG_WIREGUARD_EXE` 指向）断言调用参数、配置内容、失败降级；Linux 侧继续用假 wg-quick/wg。非 Windows 下 service 模式同样走假脚本可测。
  - 现有 Linux 测试保持通过；更新 CONTRACT/代码注释中 WG 变量说明（由 lead 在文档中同步）。
- **客户端（内置 WireGuard + 启动游戏自动 VPN）**：
  - 内置 WireGuard：客户端安装目录携带官方 WireGuard for Windows 组件 `<安装目录>\wireguard\wireguard.exe`（由 `scripts/package-client.ps1` 打包，开发机放 `bin\wireguard\`）；`vpn.rs` 的 `lookup_wireguard` 解析顺序改为：**`<安装目录>\wireguard\wireguard.exe` → `C:\Program Files\WireGuard\wireguard.exe` → PATH**。用户**不需要安装 WireGuard**；仅当内置组件也不存在时报「内置 WireGuard 组件缺失（客户端包不完整）」。删除所有「请先安装 WireGuard」引导。
  - 提权：`/installtunnelservice`、`/uninstalltunnelservice` 需要管理员。`vpn_connect`/`vpn_disconnect`/自动连接：先尝试直接执行；若服务未起来/权限不足，则用 `powershell.exe -NoProfile -NonInteractive -Command "Start-Process -FilePath '<wireguard.exe>' -ArgumentList '<param>','<arg>' -Verb RunAs -Wait"`（UAC 弹窗一次，用户点「是」）重试，等待服务状态变为 RUNNING / 移除完成；用户拒绝 UAC 或失败时返回清晰中文错误（如 `vpn_elevation_cancelled` / `vpn_connect_failed`）。隧道名仍用 `WireGuardTunnel$<peerId>`（`<安装目录>\vpn\<peerId>.conf`），不改现有密钥/配置格式。
  - **启动游戏自动启 VPN（核心）**：点击游戏卡片「启动」时：先检查当前 VPN 隧道状态；
    - 若已连接（用户手动连的）→ 直接启动游戏，记录 `autoStarted=false`；
    - 若未连接 → 自动执行 VPN 准备流程（复用/生成密钥 → 确保 peer（POST /v1/vpn/peers）→ 取配置 → `vpn_write_config` → `vpn_connect(peerId)`）；连接成功 → 启动游戏，`autoStarted=true`；连接失败 → 弹简洁确认框：「VPN 连接失败（原因）。仍然启动游戏？」按钮「仍然启动 / 取消」（不自动循环重试；可到 VPN 页手动重试）；
    - 游戏运行期间（轮询 `game_running`）：保持连接；手动断开 VPN 不强制关游戏（由用户决定）。
    - 游戏退出后：若 `autoStarted=true` → 自动 `vpn_disconnect(peerId)`，toast「游戏已退出，VPN 已断开」；若 `autoStarted=false`（手动连接）→ 保持连接不动。
    - 手动控制保留：VPN 页的连接/断开按钮、复制/导出/撤销重置按钮照旧；手动连接/断开随时可用。手动断开后下次启动游戏会再次自动连接。
    - 自动流程逻辑放在前端 `lib/vpnSession.ts`（或等价纯函数模块，可单测）：输入当前 VPN 状态/peer/config/桥接依赖，输出「准备/连接/启动/是否 autoStarted/退出是否断开」状态机；写 vitest 单测覆盖：已连接不重连、未连接自动连成功、连接失败仍启动、自动启动后退出断开、手动连接退出不断开、手动断开后再启动会重连。
  - **可靠的游戏退出检测（loader 模式）**：`game_launch` 经 loader 启动（`steamclient_loader_x64.exe`）时，loader 可能很快退出而真实游戏仍在运行。运行状态与退出检测必须以 manifest 的 `launch.executable` 对应进程（游戏 exe 文件名）为准：启动后轮询进程名（Windows Toolhelp/`tasklist`/等价方式，不引入重依赖）确认游戏进程出现；`game_running` 以游戏进程是否存在为准；游戏进程退出（或 loader 退出且 20 秒内始终没有游戏进程）才清除运行状态。`game_launch` 的返回值保持向后兼容（新增字段可），selftest 用夹具假 exe 验证（假 exe 可驻留 1-2 秒以便测试退出检测）。
  - 其它：VPN 页状态卡文案改为内置组件语义；`vpn_wireguard_status` 返回尽量包含 `source: "bundled"|"programfiles"|"path"`（可选）；`client/README.md`、`src-tauri/README.md` 更新（内置 VPN、自动启停逻辑、提权方式、未验证项）。
- **Windows Server 一键服务端（lead）**：`deploy/oneclick/install-server.ps1` + `uninstall-server.ps1` + `scripts/package-server.ps1`（组装 `dist\ServerOneclick\`：脚本 + `crewserver.exe` + `wireguard\wireguard.exe` + licenses + README）；`docs/ONE_CLICK_SERVER.md` 增加 Windows Server 章节（管理员运行、安装调度任务/防火墙、云安全组 TCP 18080/UDP 51820、输出 WG 公钥）。
- **内置 WireGuard 二进制来源（lead）**：从官方 WireGuard for Windows 分发包（npm `the-wireguard-effect` 内附的官方 `wireguard.exe` v1.1，Product=WireGuard）提取，放入 `bin\wireguard\` 与 `dist\CrewPlatform\wireguard\`、`dist\ServerOneclick\wireguard\`；附 GPLv2 许可与来源说明（credits）。

### 8.7 v3.2 修复（2027-01-01 17:00，真机发现）

- **客户端隧道名合法性（"Tunnel name is not valid"）**：wireguard-windows 的隧道名（= 配置文件文件名去掉 `.conf`）必须匹配 `^[a-zA-Z0-9_=+.-]{1,32}$` 且不能是 Windows 保留设备名（`conf.TunnelNameIsValid`）。v3/v3.1 客户端把服务端发放的 36 字符 UUID peerId 直接当隧道名/配置文件名，真机点「启动」时 `wireguard.exe /installtunnelservice` 弹 "Tunnel name is not valid"。**v3.2 要求**：客户端新增 `wg_tunnel_name(peer_id)` 派生合法隧道名（合法短 id 原样；UUID 去连字符 → 32 位十六进制；超长截断到 32 个合法字符；Windows 保留名加 `wg-` 前缀），配置文件名 `<tunnelName>.conf`、`/installtunnelservice <conf>`、`/uninstalltunnelservice <tunnelName>`、服务名 `WireGuardTunnel$<tunnelName>`、`wireguard_status.tunnelName` 全部使用该名字；peerId 本身仍作为平台/API 的 peer 标识不变（`POST/DELETE /api/v1/vpn/peers` 仍用 peerId）。Rust 单测覆盖 UUID 映射/保留名/截断/提权脚本断言；`selftest-peer` 等合法短 id 行为不变。
- 真机验证记录：服务器端一键安装/隧道/计划任务/peer 同步已在 106.54.223.171 验证通过（见 PROGRESS_LOG §9.9）；客户端的 `WireGuardManager` 自动安装已在开发机真实成功（服务指向 `<客户端目录>\wireguard\wireguard.exe /managerservice`）。v3.2 修复后的完整连接（一次 UAC → 隧道 Running → 断开）待实测。
