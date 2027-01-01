# Crew Platform 独立 QA 复核报告（2026-12-30）

> 复核人：独立 QA（只复核与写 QA 产物；未修改任何产品代码、他人文档、CONTRACT.md、README.md；未做 git 操作）。
> 写入产物：`docs/QA_REPORT.md`、`scripts/smoke.ps1`、`.tools/qa/**`（临时，已 gitignore）。
> 复核时间：2026-12-30 03:01–03:45（Asia/Shanghai）。工具链：Go 1.27.5（.tools）、Rust 1.101.0（.tools）、Node v24.19.0、系统 Edge（playwright-core 1.66.1 于 `.tools/e2e`）。

## 1. 结论

**总体：可交付（带条件）。**

- **代码/契约/功能维度：通过。** `go build ./...`、`go vet ./...`、`go test ./... -count=1` 全部通过（5 个有测试的包全绿：`cmd/crew-compat`、`cmd/crewpack`、`internal/compat`、`internal/crewpack`、`internal/server`；`cmd/crewserver` 与 `server/web` 无测试文件）；我独立复跑的 CLI 端到端（夹具 + **真实 GBE release 载荷**）、REST/WS 服务端冒烟（109 项断言）、独立浏览器 Web UI 冒烟（22 项断言）、客户端 `npm test`（71 passed / 5 skipped，skip 的是默认跳过的真实服务端联调）、`npm run typecheck`、`npm run build`、`cargo check`、Rust 无窗口自测（`SELFTEST_OK`，36 个 `[ok]`）全部通过。**未发现阻断级或高危级缺陷**，未发现可复现的功能性契约偏差。
- **条件（交付前必须处理的是文档可信度，而非功能）：**
  1. `docs/PROGRESS_LOG.md` 第 4、5 节仍是「（待回填）」，而 `README.md:5` 明确让读者「以 docs/PROGRESS_LOG.md 中的『已验证 / 未验证』为准」——**当前根本没有可依据的最终清单**（QA-01）。
  2. `docs/PHASE0_DECISION_MEMO.md` **不存在**，但 `README.md:7`、`docs/CONTRACT.md` §6/§7 与 `docs/VERIFICATION_CHECKLIST.md` 都引用它（QA-02）。
  3. 多份文档仍写着「没有真实 gbe_fork 二进制 / 尚未在真实 release 上跑过 / 需真机解压核对 release 内容」，与 `docs/GBE_UPSTREAM_NOTES.md` §1/§2.0、`docs/GBE_COMPAT.md` §6/§12 的现状（已下载、已核对、已做文件级冒烟）矛盾；我本次也用真实 release 复核通过（QA-03）。这些过时表述会使「未验证清单」失真、显得比实际更保守/更混乱。
  4. 真实环境验证仍未做（真实游戏启动、overlay/Shift+Tab、WireGuard 真机、Docker/Caddy 公网部署、Linux 运行、客户端重新构建与 `tauri build` 打包），**不得**在任何文档中写成已验证（目前 README / VERIFICATION_CHECKLIST / client README 对这点总体是诚实的）。
- 建议：修完 QA-01～QA-03（纯文档、约 15 分钟）后即可作为「Phase 0/MVP 代码交付」；上述真实环境项仍应作为独立门槛保留在 `VERIFICATION_CHECKLIST.md`。

## 2. 执行了哪些验证与证据

所有原始日志/截图在 `.tools/qa/`（未入库）：`build.log`、`vet.log`、`gotest.log`、`cli-e2e.log`、`server-smoke.log`、`ui-smoke.log`、`client-npm-test.log`、`client-typecheck.log`、`client-build.log`、`client-cargo-check.log`、`selftest.log`、`smoke-run.log`、`shots/qa-01..06-*.png`。

### 2.1 全量构建与测试

| 命令 | 结果 | 摘要 |
| --- | --- | --- |
| `go build ./...` | **通过**（最终状态） | 首次运行（03:02 前）曾因 compat-dev 并发改写 `cmd/crewpack/main.go`、`cmd/crew-compat/main.go` 报瞬时语法错误（`syntax error: unexpected name inspect/status`，见 `build.log`）；文件 mtime 03:02:00 后重跑通过、`go vet` 通过。**属于并发编辑窗口，不是产品缺陷**（QA-13）。 |
| `go vet ./...` | **通过** | 无输出 |
| `go test ./... -count=1` | **通过**（exit 0） | `cmd/crew-compat` 0.75s（首轮）/0.64s（冒烟轮）、`cmd/crewpack` 0.38s/0.40s、`cmd/crewserver` 无测试、`internal/compat` 7.86s/7.11s、`internal/crewpack` 1.62s/1.60s、`internal/server` 3.99s/3.45s、`server/web` 无测试 |
| `go build -o bin\crewserver.exe ./cmd/crewserver` 等 3 个产物 | **通过** | crewserver.exe 17.8 MB、crewpack.exe 5.65 MB、crew-compat.exe 5.74 MB |
| `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o .tools\qa\crewserver-linux ./cmd/crewserver` | **通过** | 17.7 MB；**仅交叉编译，未在 Linux 运行** |

### 2.2 CLI 端到端（独立临时目录 `.tools/qa/clie2e`，日志 `cli-e2e.log`）

- `crewpack build` → `verify`/`inspect`/`extract`：build 输出 JSON 含 `archiveSha256` 与 `fileCount=5`，同目录 `<zip>.sha256` 存在且与 zip 实际 SHA-256 一致（`03630fad…`）；`verify`/`inspect` 的 flags 在前/在后两种顺序均 exit 0；提取的 5 个文件 SHA-256 与 manifest 全部一致；**二次 extract 到同一目录被拒**（`dest_exists`，exit 2）；`--replace` 成功且无 `.partial-*`/`.old-*` 残留；篡改 zip 后 `verify` exit 2（`invalid_archive`）；缺失 zip `verify` exit 2 且 stderr 为 `{ok:false,...}`。
- **flags 顺序（已知待改项）已修复**：`crewpack verify --json <zip>` 与 `crewpack verify <zip> --json` 均 0；`inspect` 两种顺序均 0；`extract --dest <dir> --json <zip>` 与 `extract <zip> --dest <dir> --json` 均 0；`crew-compat status --json --game-dir <dir>` 与 `--game-dir <dir> --json` 均 0。见 2.3 与 QA-14。
- **夹具 GBE 载荷**（`testdata/gbe/fixture-gbe-2026_09_27`，`--gbe-dir` + `--manifest` + `--overlay=true`）：`mode=steamclient`、`launchVia=loader`、`gbeSource=fixture`；原 `steam_api64.dll` 哈希不变；`ColdClientLoader.ini` 生成；`verify` ok；`launch-info` 返回 `{"launchVia":"loader","executable":"steamclient_loader_x64.exe","workingDir":".","args":[]}`；**运行中篡改 `steamclient64.dll` → `verify` exit 2 并报告 `file_size_mismatch`**；`repair` 后 `verify` ok；`uninstall` 后**游戏目录与安装前逐文件哈希+目录快照完全一致**（11 个条目）。
- **fixture regular 模式**：`steam_api64.dll` 被替换、原文件备份到 `.crewcompat/backup/steam_api64.dll`；`launch-info` 返回 manifest 的 exe；篡改→verify 失败→repair→verify→uninstall 快照一致。
- **真实 GBE release 载荷**（`.tools/research/gbe-win-release-vs22/release`，无 `gbe.json`，默认映射）：
  - `install --overlay=true`（auto）→ **`mode=steamclient`、`launchVia=loader`、`gbeSource=upstream`、`gbeRelease=2026_09_27`**；复制 `steamclient.dll`、`steamclient64.dll`、`GameOverlayRenderer.dll`、`GameOverlayRenderer64.dll`、`steamclient_loader_x64.exe`、`steamclient_loader_x86.exe`、`ColdClientLoader.ini`；**原 `steam_api64.dll` 哈希不变**；`verify` ok；`launch-info` 为 loader；篡改 `steamclient64.dll`→ `verify` exit 2（`file_size_mismatch`）→ `repair` → `verify` ok → `uninstall` → **与初始快照逐文件一致**。
  - `install --mode regular --overlay=false`：`steam_api64.dll` 被替换为真实 `regular/x64/steam_api64.dll`（哈希与载荷一致），备份文件哈希 = 原文件；`launch-info` 返回 manifest exe；`verify` ok；`uninstall` → 快照一致。
  - **`ColdClientLoader.ini` 实测内容**（与契约 4.3 对照）：`[SteamClient] Exe=DemoGame\Binaries\Win64\DemoGame-Win64-Shipping.exe / ExeRunDir=. / ExeCommandLine= / AppId=4824220 / SteamClientDll=steamclient.dll / SteamClient64Dll=steamclient64.dll`；`[Injection] ForceInjectSteamClient=1 / ForceInjectGameOverlayRenderer=1 / DllsToInjectFolder= / IgnoreInjectionError=1 / IgnoreLoaderArchDifference=0`；`[Persistence] Mode=0`；`[Debug] ResumeByDebugger=0` —— **与契约 4.3-5 完全一致**。
  - **`steam_settings/*.ini`**：`configs.main.ini` 含 `matchmaking_server_list_actual_type=0`、`disable_lan_only=0`、`disable_networking=0`、`offline=0`、`listen_port=47584`；`configs.user.ini` 含 `account_name=Player`、`language=schinese`；`configs.overlay.ini` 含 `enable_experimental_overlay=1`、`disable_achievement_progress=1`、`key_combo=shift + tab`、`Font_Override=`；`configs.app.ini` 仅注释（无 `unlock_all=1`）；`steam_appid.txt`、`supported_languages.txt` 存在 —— **与契约 4.3-4 一致**。
- 错误路径：缺 `--gbe-dir` → `gbe_dir_not_found` exit 2；未安装 `verify` → `state_missing` exit 2；重复 install → `already_installed` exit 2；`--force` 切换 `steamclient→regular` 成功且最终 uninstall 通过。

### 2.3 服务端独立冒烟（端口 **18090**，全新 DB `.tools/qa/server/crew.db`，`CREW_ADMIN_USER=admin CREW_ADMIN_PASSWORD=Qa-Admin-Pass-2026`，脚本 `.tools/qa/server-smoke.mjs`，日志 `server-smoke.log`）

**109 项断言全部通过**（`pass=109 fail=0`）：

- `/healthz` → 200 `{"status":"ok"}`（仅该字段）；8 个注册类路径（`/register`、`/signup`、`/api/v1/auth/register`、`/api/v1/auth/signup` 等）全部 404/405。
- 登录：错密码 401 `invalid_credentials`；admin 登录 200（token 43 字符 base64url、`expiresAt`、user.role=admin）；`/me` 200；无/坏 token 401 `unauthorized`。
- 管理员建号：`member1`/`member2` 201；非法用户名 400；短密码（<10）400；重名 409/400；member 访问 `/api/v1/admin/users` → **403 `forbidden`**；`/admin` 返回 SPA 200（前端按角色显示）。
- 聊天：POST 201 且 trim；空白/2001 字符 400；2000 字符 201；未知频道 404 `channel_not_found`；分页 `limit=2` 最新 2 条正序 + `hasMore=true`、`before=` 返回更早消息、`limit=0/101` 400；**每用户 30 条/分钟：第 31 条 429 `rate_limited` + `retryAfterSec=60`**。
- WebSocket（Node 24 全局 WebSocket）：坏 token 被拒；`hello`（online+onlineCount）；第二连接广播 `presence` onlineCount=2；**同用户重复连接仍计 2（不重复计在线）**；WS 发送 `chat` 落库并广播给两端；REST POST 也广播；`ping→pong`；空内容→`error` 帧；子协议 `bearer.<token>` 可连接。
- VPN：44 字符带填充与 43 字符无填充公钥均 201；重复公钥幂等 200 同 id；非法/短公钥 400；第 4 个活跃 peer → **409 `too_many_peers`**；`/vpn/info` 只列本人 3 个；`/vpn/config` 200 `text/plain`（`[Interface]`/`PrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY`/`Address = …/32`/`[Peer]`/`Endpoint`/`AllowedIPs = 10.66.0.0/24`/`PersistentKeepalive = 25`）；他人 peer 的 config/delete → 404；DELETE 204 后 config 404；admin revoke 200、admin `revoke-all` 返回 `{revoked:N}`；admin 列表含 `userId/username`。
- 清单：合法 manifest 201；坏 JSON / 缺 title / platform=linux / 文件 sha 非 hex / 文件不在 `game/` 下均 400 `invalid_manifest`；`slug!=gameId` → 400 `gameid_mismatch`；坏 slug、坏 packageSha 400；空 slug 从 manifest `gameId` 推导 201；member 可读列表/详情；未知 slug 404；PUT 200；DELETE 204。
- 禁用联动：disable 200 → 该用户旧 token 401、所有已启用 VPN peer 变为 0、登录 403 `account_disabled`；enable 200；**不能禁用/降级最后一个 admin → 400 `last_admin`**；reset-password 204 → 旧密码 401、新密码 200；提升 member 为 admin 后其可访问管理接口。
- 频道：创建 `qa-room` 201；非法 id 400；列表可见；向自定义频道发消息 201。
- 路由/头：未知路由 404；错误方法 405；OPTIONS 预检 204 + `Access-Control-Allow-Origin: *` + 允许 `Authorization, Content-Type`；`GET /` 为 SPA 且 `Cache-Control: no-cache`、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`、无注册入口；`CSP` 头存在（代码 `internal/server/web.go:79`）；API 响应带 `ACAO *`。
- **日志敏感信息**：debug 级别运行全程，`stdout.log` 仅 2 行（创建管理员 + 启动），**不含 admin/member 密码、不含 Bearer 或 token**。
- 补充（单独小实验，端口 18091）：`CREW_ADMIN_ALLOW_CIDRS=10.99.0.0/16` 时，本机来源访问 `/api/v1/admin/users` → **403 `ip_not_allowed`**、`/admin` → 403，而非管理路由 `/api/v1/chat/channels` 仍 200；不设 `CREW_ADMIN_PASSWORD` 时随机生成 24 字符密码并**仅打印一次**（第二次启动不再打印）。
  - 注：`/admin` 在白名单外返回**纯文本** `403 Forbidden: source IP is not in CREW_ADMIN_ALLOW_CIDRS`，与 API 的 JSON 错误体不一致（见 QA-12，轻微）。

### 2.4 Web UI 独立浏览器冒烟（playwright-core + 系统 Edge headless，独立临时 profile，`.tools/qa/qa-ui-smoke.cjs`，截图 `.tools/qa/shots/qa-01..06-*.png`）

**22 项断言全部通过**：

- 登录页：无任何「注册/register/signup/创建账号/邀请码」可点击项、无注册 href、可见表单仅 1 个（登录）、密码框 `type=password`；错密码显示错误文案且停在登录页。
- 管理员登录 → 频道 `#general`、显示登录名、在线人数徽标有值；发送 `<img src=x onerror=window.__xss=1>`：**页面以纯文本显示原文，`window.__xss === undefined`，`#messages` 中无 `img`/`script` 节点**（截图 `qa-02-chat-xss.png`）；正常消息恰好渲染一次并带发送者；**刷新后**会话保留（sessionStorage）、历史同时显示普通消息与 XSS 原文、仍未执行。
- 管理页：用户/清单/VPN/频道区块渲染；UI 创建用户 `uiuser1` 成功；粘贴非法 manifest 提交 → 不落库且显示错误提示；合法 manifest（`gameId=ui-game` 与 slug 一致）创建成功；**刷新后新建用户与 catalog 仍在**；删除该 catalog 后行消失；退出登录回到登录页且 `sessionStorage` 中 token 被清空；匿名访问 `/admin` 只见登录表单、管理面板不可见。
- 全程无未捕获 JS 异常（控制台仅有预期的 401/400 网络日志，来自故意错密码与非法 manifest 用例）。

### 2.5 客户端

| 项目 | 结果 | 摘要 |
| --- | --- | --- |
| `cd client; npm test` | **通过** | 5 个测试文件 71 passed / 5 skipped（`server.integration.test.ts` 默认 skip，需 `CREW_IT_SERVER`）；与 client README「71 passed、联调默认 skip」一致 |
| `npm run typecheck` | **通过** | `tsc --noEmit` exit 0 |
| `npm run build` | **通过** | `dist/index.html 0.45 kB / CSS 24.73 kB / JS 218.95 kB (gzip 71.20 kB)`，与 README 记录一致 |
| `cd client/src-tauri; cargo check`（`CARGO_TARGET_DIR=client\src-tauri\target\dev`） | **通过** | 复用现有依赖缓存，1.04s 完成，无 warning |
| Rust 无窗口自测（`CREW_CLIENT_SELFTEST=1` + `testdata` 夹具；用 **client-dev 于 02:59:29 构建的** `crew-platform.exe`，13,997,056 字节） | **通过** | 输出 36 个 `[ok]`、0 个失败，最后一行 `SELFTEST_OK`（`selftest.log`）；覆盖设置、VPN 密钥/占位符警告/非法 peerId、源目录导入、默认 overlay=true→steamclient、`overlay=false→regular`、launch-info、假 exe 启动失败中文错误、重复导入拒绝、卸载/删除清理。 |

- **未做**：`cargo build --features custom-protocol` 的重新构建（时间不足；我运行的是 client-dev 的既有构建产物）；`tauri build`/NSIS 打包；客户端前端在真实服务端/WebView 下的独立运行（只跑了单测、类型检查、构建与 Rust 自测）。client README 对「真实窗口」的描述有截图与自测佐证，且已知问题列表（未验证真实游戏/真实 GBE/WireGuard/打包等）**客观可信、未发现夸大**。

## 3. 缺陷清单

> 严重级别：阻断 / 高 / 中 / 低 / 建议。**阻断=0，高=0。**

| 编号 | 级别 | 位置 | 问题 | 复现/证据 | 影响 |
| --- | --- | --- | --- | --- | --- |
| QA-01 | 中 | `README.md:5`、`docs/PROGRESS_LOG.md:47,59-65` | README 指定「以 PROGRESS_LOG 的已验证/未验证为准」，但该文件 §4/§5 仍为「（待回填）」；§2 第 47 行仍写「**未拿到官方 release 二进制**…用合成载荷夹具测试」，与后续通过镜像取得真实 release 的事实矛盾 | 读文件即可 | 验收依据缺失，文档可信度受损（契约 §7 的诚实原则要求每个模块回填已验证/未验证） |
| QA-02 | 中 | `README.md:7`、`docs/CONTRACT.md` §6/§7、`docs/VERIFICATION_CHECKLIST.md` | 引用的 `docs/PHASE0_DECISION_MEMO.md` **不存在**（`docs/` 下仅有 CONTRACT/CREWPACK_SPEC/DEPLOYMENT/GBE_COMPAT/GBE_UPSTREAM_NOTES/PROGRESS_LOG/VERIFICATION_CHECKLIST/QA_REPORT） | `ls docs` | README 链接断链；技术选型偏差（Go 而非 Rust CLI）的说明无处可查 |
| QA-03 | 中 | `docs/VERIFICATION_CHECKLIST.md:3`、`docs/GBE_UPSTREAM_NOTES.md:90,95`、`docs/PROGRESS_LOG.md:47` | 过时/自相矛盾：①「没有真实 gbe_fork 二进制（…401 拒绝）」；②「官方 release 是否含 overlay 文件…需真机解压核对」；③「crew-compat…尚未在真实 release 上跑过」。实际已下载核对（同文件 §1/§2.0）并做过真实 release 文件级冒烟（GBE_COMPAT §12），本次 QA 再次复核通过 | 对照 `GBE_UPSTREAM_NOTES.md:13,21-51`、`GBE_COMPAT.md:6,452-461` 与本次 2.2 节 | 「未验证清单」失真；复审者可能误以为真实载荷从未测试 |
| QA-04 | 低 | `docs/GBE_COMPAT.md:420` | 写「`regular` 默认映射会复制可选的 `steam_api.dll`（x86）」，与同文 §2.1 第 57 行「x86 不在默认映射中」、契约 §4.2 示例及本次实测（真实 release regular 仅 `files=["steam_api64.dll"]`）矛盾 | 读第 57/420 行；2.2 节实测 | 误导管理员对 regular 模式安装内容的预期（仅夹具 `gbe.json` 才含 x86 可选条目） |
| QA-05 | 低 | `docs/GBE_COMPAT.md:206` | `steamclient-loader_x64.exe`（连字符）与实际/前文 `steamclient_loader_x64.exe`（下划线）不一致 | 读行 | 文档 typo，无功能影响 |
| QA-06 | 低 | `README.md:23` | 称 `scripts/` 含「构建、冒烟测试、发布」脚本；复核前实际只有 `env.ps1`、`fetch-gbe.ps1`（无构建/发布脚本，无冒烟脚本）。本次已新增 `scripts/smoke.ps1`，仍无构建/发布脚本 | `ls scripts` | 轻度夸大 |
| QA-07 | 低 | `internal/server/auth.go`（引导管理员生成逻辑）/ `docs/CONTRACT.md:66,76` | 契约同时要求「未设置密码则随机生成并仅打印一次到 stdout 日志」与「日志不打印密码明文」；实测随机密码以 `password=<明文>` 写入 stdout（`time=… level=WARN msg="已创建引导管理员…" password=qirZ…`）。这是契约内部张力，不是实现错误 | 2.3 节补充实验 | 若生产日志被采集/转发，初始管理员密码会随日志泄露；建议随机密码改写到仅 root 可读的 `data/admin-initial-password` 文件或不落日志的 stderr TTY，同时更新契约 |
| QA-08 | 低 | `internal/server/http.go:clientIP`、`docs/DEPLOYMENT.md:31,48` | 登录限流按 `username|clientIP` 内存计数：①反代后若未设 `CREW_TRUST_PROXY=true`，所有用户共享 `127.0.0.1` 来源 → 任意人对某用户名的 5 次失败即锁该用户名 5 分钟（对真实用户 DoS），且无法按真实来源区分；②开启后无条件信任 `X-Forwarded-For` 首个地址，仅当 8080 绝不直连时才安全。DEPLOYMENT 已建议开启并 8080 只绑 127.0.0.1，但风险条件未写明 | 代码审查 + 2.3 节 429 行为 | 部署配置不当时的账号锁定 DoS / 限流绕过；按建议部署则影响有限。建议文档显式写「反代后必须 TRUST_PROXY=true 且 8080 不得对外」 |
| QA-09 | 低 | `client/src-tauri/src/vpn.rs:save_keys` | WireGuard 私钥明文存 `<库>/vpn/keys.json`，Windows 下仅继承目录 ACL，未使用 DPAPI/凭据管理器；client README 已提示 | 代码审查 | 本机多用户/恶意软件可读取私钥（按当前「仅本地」定位可接受，建议后续加固） |
| QA-10 | 低 | `internal/compat`（state/verify/uninstall） | 已披露的限制：备份只校验存在不校验哈希（备份被替换时 verify 发现不了）；无 manifest 的 regular 模式无法阻止 `gbe.json` 的 `to` 指向游戏 exe（`target_is_executable` 需要 manifest）；`gbeDir` 取自 state 未做安全路径校验（repair 可读任意本地目录作为载荷，但写入目标仍受安全路径约束） | 代码审查 + `GBE_COMPAT.md` §8/§10 | 已被文档披露，风险低；建议后续把备份哈希写入 state |
| QA-11 | 建议 | 仓库根 `crewpack.exe`（5,650,944 B） | 仓库根遗留一个 `crewpack.exe`；`.gitignore` 只忽略 `bin/`、`*.log` 等，未忽略 `*.exe`。若未被跟踪，可能被误提交 | 初始目录列表 + `.gitignore` | 仓库卫生/误提交风险（本次不做 git 操作，未能确认是否已跟踪） |
| QA-12 | 建议 | `internal/server/web.go`（/admin 白名单拒绝路径） | `/api/v1/admin/*` 白名单拒绝返回 JSON `ip_not_allowed`，而 `/admin` 返回纯文本 `403 Forbidden: …`。契约只规定「只允许这些来源 CIDR」，未规定体格式 | 2.3 节补充实验 | 前端/客户端处理不一致时体验略差 |
| QA-13 | 信息 | `cmd/crewpack/main.go`、`cmd/crew-compat/main.go`（03:02 前） | 并发编辑窗口内 `go build ./...`、`go vet ./...` 出现瞬时语法错误，重跑通过；最终代码通过全部检查。**不是产品缺陷**，用于解释为什么有人可能看到「构建失败」 | `build.log`、`vet.log` | 无；提醒验收时确认无并发写入 |
| QA-14 | 信息 | `cmd/crewpack`、`cmd/crew-compat` | 任务背景中的「Go flag 要求 flags 在位置参数前」**已由 compat-dev 修复**：两种顺序均实测通过（见 2.2）。当前不存在该已知问题 | `cli-e2e.log`、CLI `--help` 文案 | 无 |

**其它安全审查结论（未发现缺陷，记录已核对项）：**

- 服务端：bcrypt 密码哈希（含 dummy hash 抗用户名枚举计时）、32 字节随机 token 且 DB 只存 sha256、30 天过期、禁用账号即时失效会话并断开 WS/撤销 peer（Go 测试 `ws_test.go:360` 覆盖）、所有 SQL 参数化（`internal/server/store.go` 全部 `?` 占位）、请求体上限 1 MiB（catalog 32 MiB）、manifest 只作为 JSON 字符串存取不渲染、Web 端 **`server/web/app.js` 中没有任何 `innerHTML`/`insertAdjacentHTML`/`eval`/`new Function`/`document.write`** 且 CSP 存在、日志不含密码/token、CORS 为契约要求的 `*`+Bearer（无 cookie，无 CSRF 面）、管理员鉴权顺序 CIDR→认证→role=admin。
- crewpack 解压：zip slip（`..`/绝对路径/盘符/反斜杠/冒号/空段）、符号链接/设备/硬链接、加密 zip（flag 0x1/0x40）、大小写不敏感重复、文件/目录同名冲突、Windows 保留名、结尾点/空格、NUL/控制字符、路径长度/深度、单文件/总量/压缩比限制、目录项必须为空、仅允许 `crewpack.json` + `game/...`；解压先落 `.partial-<rand>` 再原子 rename、`--replace` 旧目录移走；代码 + Go 单元测试（动态构造恶意 zip）覆盖，本次实测篡改/重复提取/替换行为正确。
- crew-compat：state 所有路径重新按安全规则校验、`backupPath` 由 `path` 推导不信任 state 字段、目标为目录/符号链接拒绝、`steamclient` 禁止覆盖 `steam_api*.dll`、`to==launch.executable` 拒绝、已在真实 release 上验证「原 `steam_api64.dll` 不变」与卸载快照还原。
- 客户端：所有外部进程用 `std::process::Command` 直接传参（**不经 shell**）；`gameId`/相对路径/workingDir/peerId 均做白名单校验；`open_external_url` 只允许 `http(s)://`；WireGuard 命令参数为校验后的 peerId；私钥不上传（只提交公钥）。

## 4. 契约偏差清单

**功能性偏差：未发现。** 以下为契约允许的扩展/实现裁量，均已记录并实测一致：

1. `crewpack` / `crew-compat` CLI 现在**同时接受 flags 在位置参数前/后**（契约原文只写了一种顺序；属于兼容性扩展，见 `CREWPACK_SPEC.md` §8/§9、client README 已知问题 8）。
2. `crew-compat` 的 `state.json` 比契约示例多出 `options.font`、`launchExecutable`、`launchWorkingDir`、`launchArgs`、`createdDirs` 等扩展字段（`GBE_COMPAT.md` §6 已说明）。
3. `crew-compat launch-info` 不读取 manifest 文件、direct 信息完全来自 state（契约 §4.3-7 已如此要求；`GBE_COMPAT.md` §7 说明）。
4. `verify` 对追加字节的篡改先报 `file_size_mismatch` 而非 `file_hash_mismatch`（两前缀都在契约/文档列出）；仍能检出并 exit 2。
5. `/admin` 在 `CREW_ADMIN_ALLOW_CIDRS` 拒绝时返回纯文本 403（API 返回 JSON），契约未规定该路径响应体（QA-12）。
6. `GET /api/v1/chat/messages` 无 `before` 时返回**最新** `limit` 条（升序）；`hasMore` 表示是否还有更早消息 —— 契约描述为「按时间正序返回」，与实现/测试/客户端行为一致。
7. 真实 GBE 载荷在无 `gbe.json` 时的默认映射与契约 §4.2 示例一致（`regular` 仅 x64；`steamclient` 6 个必需 + x86 loader/extra 可选），**实测 `gbeSource=upstream`**。
8. 客户端 `token` 按契约 §5.1 存 `localStorage`；Web 端按契约 §2.5 存 `sessionStorage` —— 两者均按各自契约实现（实测 Web 侧刷新保留、退出清空）。

## 5. 文档夸大 / 不一致清单（汇总）

1. **PROGRESS_LOG 最终清单缺失**（QA-01）——最影响验收；README 的「以此为准」指向空章节。
2. **PHASE0_DECISION_MEMO.md 缺失**且被 3 处引用（QA-02）。
3. **真实 GBE 获取/验证状态过时**：VERIFICATION_CHECKLIST 引言、GBE_UPSTREAM_NOTES §4.1/§4.6、PROGRESS_LOG §2 与 GBE_UPSTREAM_NOTES §1/§2.0、GBE_COMPAT §6/§12 互相打架（QA-03）。
4. **GBE_COMPAT §10 第 420 行**与 §2.1 关于 regular 默认映射 x86 的说法矛盾（QA-04）；第 206 行 loader 文件名 typo（QA-05）。
5. **README §仓库结构 `scripts/`** 的描述强于现状（QA-06）。
6. **PROGRESS_LOG §2** 称「真实 release 未拿到、crew-compat 用合成载荷夹具测试」——现已过时；PROGRESS_LOG 全文仍停留在 02:40 左右的状态。
7. 已核对为**诚实、无夸大**的文档：`README.md` 顶部「当前状态…尚未在真机验证」、`VERIFICATION_CHECKLIST.md` 全部 A–F 项仍为未勾选（真实环境未验证）、`GBE_COMPAT.md` §10/§12 的「未验证」声明、`client/README.md`「已知问题/未验证项」1–9、`DEPLOYMENT.md` §9、`GBE_UPSTREAM_NOTES.md` 标注「未验证」的内容（除上述过时条目）、`CREWPACK_SPEC.md` §11 限制。`docs/CONTRACT.md` 本身与实际实现一致。
8. 本次 QA 没有发现「把未验证写成已验证」的声明；问题集中在**该回填的没回填**与**旧结论未同步**。
9. `bin/smoke/` 下存在 server-dev 的冒烟脚本与截图（`.gitignore` 的 `bin/` 已忽略）；`client/docs/screenshots/` 5 张截图确实存在，与 client README 描述对应。

## 6. 未验证清单（截至本报告，不得视为已验证）

- **真实游戏**：未用任何真实游戏（含 Meltdown Crew）启动；未验证 `steamclient_loader_x64.exe` 注入、overlay 显示、Shift+Tab、邀请/接受/通知、中文字体、`auto_accept_invite.txt`、`listen_port` 实际监听、杀毒软件反应。
- **真实 GBE 二进制运行**：仅对真实 release 载荷做了**文件级**安装/校验/修复/卸载（本次 + GBE_COMPAT §12）；未运行其 DLL/loader。
- **真实游戏目录运行**：所有测试使用 `testdata/crewpack/sample-game` 副本（假 exe）。
- **WireGuard**：本机无 WireGuard；未验证真实 `wireguard.exe` 服务安装/连接/断开、握手、VPN 下 GBE 联机（二层/三层发现）、`wg0.conf` 同步。
- **服务端真实部署**：未构建 Docker 镜像、未运行 Caddy/systemd、未在 Linux 运行 `crewserver-linux`（仅交叉编译通过）；未验证 HTTPS/HSTS、真实 IP 白名单（仅在 `127.0.0.1` 上验证了 CIDR 拒绝逻辑）、公网端口暴露。
- **服务端长时间/压力行为**：未验证 WS 慢消费者断开、30s 心跳/60s 超时、`before` 深分页大数据量、SQLite 并发/WAL 恢复、限流跨重启行为（内存计数重启清零）。
- **客户端**：未重新执行 `cargo build --features custom-protocol`（用 client-dev 既有 debug exe 跑自测）；未执行 `tauri build`/NSIS 打包；未在真实 Tauri 窗口中逐项点击（沿用 client README 的未验证清单）；未做客户端前端对真实服务端的独立联调（`server.integration.test.ts` 默认 skip）；未验证 `cargo build --release`。
- **Windows 大小写不敏感文件系统上的真实大小写冲突**（crewpack 仅用动态 zip 条目测试覆盖）；>200000 条目 / >64 GiB 超大包未实测（逻辑用小限额 + 16 MiB/4 MiB 动态 zip 测试覆盖）。
- **恶意载荷**：未用真实恶意 zip（symlink/zip bomb 等）对 CLI 做独立黑盒测试（依赖 `go test ./internal/crewpack` 的动态用例，本次仅验证了篡改 zip 被拒）。
- **客户端库删除/卸载/导入的原生文件对话框** 等 UI 交互未逐项验证。
- **`docs/PHASE0_DECISION_MEMO.md`** 内容未知（文件缺失）。

## 7. `scripts/smoke.ps1`（本次新增，已实测通过）

- 用法：`. scripts\env.ps1` 后 `pwsh -NoProfile -File scripts\smoke.ps1`（可选 `-SkipGoTests`、`-Port 18090`）。
- 不依赖 `.tools/research` 真实 GBE（只用 `testdata/gbe/fixture-gbe-2026_09_27` 与 `testdata/crewpack/sample-game`），可在干净 clone 上运行；不依赖 Node。
- 流程：`go build ./...` → `go vet ./...` → `go test ./... -count=1` → 构建 `bin\crewserver.exe`/`crewpack.exe`/`crew-compat.exe` → 临时目录内 crewpack build/verify（两种 flag 顺序）/inspect/extract/二次拒绝/--replace/篡改拒绝 → crew-compat steamclient 与 regular 全流程（install/verify/launch-info/篡改→verify 失败→repair→verify→uninstall→**逐文件快照对比**）→ 在 **18090** 用独立临时 DB 启动 crewserver → REST 冒烟（健康/无注册/登录/建 member/403/聊天/分页/VPN/清单合法+非法/禁用联动/最后管理员保护/登录限流 429/CORS/安全头/登出/日志不含密码 token）→ 停进程并删除临时目录（`.tools/qa/smoke-<时间戳>/`）。
- **实测结果：`SMOKE OK: 92 checks passed`，退出码 0**（日志 `.tools/qa/smoke-run.log`；含 `go build/vet/test` 与 3 个包测试耗时）。任何断言失败会以非零退出码结束并列出失败项；脚本开头即恢复/清理临时环境变量，且不会写入产品文件或 `bin/` 之外的位置。
- 复核后已确认 18090/18091 无残留监听进程、`.tools/qa/smoke-*` 已删除；lead 的 18080 未被本 QA 使用。

## 8. 建议的后续动作（按优先级）

1. **（文档，必须）** 回填 `docs/PROGRESS_LOG.md` §4/§5 的最终「已验证/未验证」清单；补写 `docs/PHASE0_DECISION_MEMO.md` 或修正 README/CONTRACT 引用；同步 VERIFICATION_CHECKLIST 引言、GBE_UPSTREAM_NOTES §4、PROGRESS_LOG §2 中关于真实 GBE 的过时表述（QA-01～03）。
2. **（文档，小）** 修 GBE_COMPAT:420、:206、README:23（QA-04～06）；按 QA-07 调整「随机密码不落日志」的实现或契约文字。
3. **（真实环境门禁）** 按 `docs/VERIFICATION_CHECKLIST.md` A–F 在真机/真服务器逐项验证并回填；重点顺序：A（真实游戏 + overlay）、C（WireGuard + GBE 联机）、E（客户端真实窗口/打包）、D（Docker/Caddy 部署）。
4. **（加固，非阻断）** 文档写明反代必须 `CREW_TRUST_PROXY=true` 且 8080 不直连（QA-08）；客户端私钥改 DPAPI 存储（QA-09）；crew-compat 备份哈希写入 state（QA-10）；清理仓库根 `crewpack.exe`（QA-11）。
5. **（工程）** 交付前在无并发编辑的情况下重跑 `scripts/smoke.ps1` 作为最终门禁；把 `scripts/smoke.ps1` 纳入 CI/发布检查（本次已验证可重复运行）。

---

## 附：lead 处置记录（QA 报告完成后的修订，2026-12-30 03:20 左右）

> 本节由 lead 追加；上文是 QA 在 03:01–03:10 左右的原始复核记录，保留不改。

| QA 编号 | 处置 |
| --- | --- |
| QA-01（PROGRESS_LOG §4/§5 待回填、§2 过时） | **已修**：`docs/PROGRESS_LOG.md` 已定稿（§4 模块结果、§5 已验证/未验证最终清单、§6 遗留事项）；§2 已注明后经 ghproxy.net 取得真实 release 并解压核对 |
| QA-02（PHASE0_DECISION_MEMO 缺失） | **已修**：`docs/PHASE0_DECISION_MEMO.md` 已写入（含决定、真实 GBE 结构发现、验证状态、Phase 1 拆分、风险与待确认项） |
| QA-03（真实 GBE 过时表述） | **已修**：`docs/VERIFICATION_CHECKLIST.md` 引子、`docs/GBE_UPSTREAM_NOTES.md` §4-1/§4-6 已改为「真实 release 已解压核对并做文件级冒烟；真实游戏内 overlay/联机未验证」 |
| QA-04（GBE_COMPAT:420 regular x86 矛盾） | **已修**：说明改为「regular 默认映射只安装 `regular/x64/steam_api64.dll`；x86 需 `gbe.json` 自定义」 |
| QA-05（GBE_COMPAT:206 loader 文件名 typo） | **已修**：`steamclient-loader_x64.exe` → `steamclient_loader_x64.exe` |
| QA-06（README:23 scripts 描述） | **已修**：README 重写，scripts 列表与实际一致（env.ps1、fetch-gbe.ps1、smoke.ps1） |
| QA-07（引导管理员随机密码进 stdout 与契约「不打印密码」张力） | **已修（文字）**：`docs/CONTRACT.md` §2.1 明确唯一例外（未设置 `CREW_ADMIN_PASSWORD` 时随机密码只打印一次），常规日志不打印密码/token；未改服务端实现 |
| QA-08（TRUST_PROXY 条件风险） | **已修（文字）**：`docs/CONTRACT.md` §2.1 与 `docs/DEPLOYMENT.md` 第 3 节明确「反代后必须 `CREW_TRUST_PROXY=true`，且 8080 只绑定回环/容器内网，不允许直连」 |
| QA-09（客户端私钥明文 keys.json） | **未改**：README 已明示仅本地保存与风险；DPAPI 加密列为 P1 加固建议 |
| QA-10（crew-compat 备份无哈希） | **未改**：已在 `docs/GBE_COMPAT.md` §10 披露；列为后续加固 |
| QA-11（仓库根遗留 crewpack.exe） | **已修**：已删除；git 提交不包含 |
| QA-12（/admin 白名单拒绝纯文本） | **未改**：仅一致性差异，记录在 PROGRESS_LOG §6 遗留事项 |
| QA-13（首轮瞬时语法错误） | 确认非缺陷（并发编辑窗口）；最终态 QA/lead 均重跑全绿 |
| QA-14（CLI flag 顺序） | **已修复并复核**：crewpack/crew-compat 两种顺序都可用（compat-dev 改 + 测试；QA 与 lead 双序实测输出一致） |

QA 报告 §6 未验证清单中的「`docs/PHASE0_DECISION_MEMO.md` 内容未知（文件缺失）」已在 QA-02 修复后过时：该文件现已存在，其 §4 与本文件 §6、`docs/PROGRESS_LOG.md` §5 的未验证清单一致。

