# 部署指南（Linux + Docker Compose + Caddy HTTPS + WireGuard）

> 状态：**文档按本仓库生成的文件整理；未在真实公网服务器上执行过**。请按 [VERIFICATION_CHECKLIST.md](VERIFICATION_CHECKLIST.md) 在你的服务器上逐项验证。
>
> **v2 提示（2026-12-31）**：默认端口已改为 **18080**（避开 8080），`CREW_VPN_ENDPOINT` 默认 `106.54.223.171:51820`。若你没有域名、想最快上线，直接用 **Linux 一键服务端** `deploy/oneclick/install-server.sh`（见 [ONE_CLICK_SERVER.md](ONE_CLICK_SERVER.md)：把 crewserver 装成 systemd 服务 + 生成 WireGuard 密钥/wg0 + 自动同步 peer + 放行 TCP 18080 / UDP 51820 + 生成管理员密码）。下面的 Docker + Caddy HTTPS 方案更适合后续有域名时加固（一键脚本是 IP+HTTP 明文）。

## 1. 目标形态

- 一台你自己的 Linux x64 公网服务器（建议 Ubuntu 22.04/24.04 或 Debian 12）。
- 只暴露：**TCP 443**（Caddy HTTPS 反代 → 本机 crewserver）与 **UDP 51820**（WireGuard）。不暴露 8080、不暴露数据库。
- `crewserver` 单二进制（CGO 关闭，SQLite 纯 Go 驱动），数据存 `/data/crew.db`。
- 无公开注册、无公开页面：只有登录页与登录后的聊天/管理页面；管理接口需要 `admin` 角色，建议再加 `CREW_ADMIN_ALLOW_CIDRS`（如只允许 VPN 网段 `10.66.0.0/24` 或你的家用 IP）。
- 不存游戏文件：服务器只保存账号、会话、聊天、游戏清单（manifest + 哈希）、VPN peer 元数据。

## 2. 目录与文件

```
deploy/server/Dockerfile          # 多阶段构建：golang 构建 → 精简 Linux 运行镜像
deploy/server/docker-compose.yml  # crewserver 服务（数据卷、环境变量、仅本机端口）
deploy/server/Caddyfile.example   # Caddy 自动 HTTPS 反代配置
deploy/server/crewserver.service  # systemd 运行示例（非 Docker 时可用）
deploy/server/.env.example        # 环境变量模板
deploy/wireguard/                 # WireGuard 服务端示例与说明（见其 README.md）
```

（以上文件由 `server-dev` 按 `docs/CONTRACT.md` 第 2.7 节生成；若实际文件名/内容有出入，以仓库文件为准。）

## 3. 首次部署步骤（骨架）

1. 域名解析到服务器公网 IP。防火墙/安全组放行 22、443/tcp、51820/udp（SSH 端口自定）。
2. 把仓库放到服务器（`git clone` 或 scp），进入 `deploy/server/`，复制 `.env.example` 为 `.env` 并修改：
   - `CREW_ADMIN_USER=admin`、`CREW_ADMIN_PASSWORD=<强密码，至少 10 位>`（首次启动建管理员；随后可删除该变量）
   - `CREW_LISTEN=0.0.0.0:8080`（容器内），宿主机端口映射保持 `127.0.0.1:8080:8080`
   - `CREW_DB=/data/crew.db`、`CREW_DATA_DIR=/data`
   - `CREW_ADMIN_ALLOW_CIDRS=10.66.0.0/24,<你的家用IP>/32`（强烈建议；为空时不限制，仅靠 admin 角色）
   - `CREW_TRUST_PROXY=true`（Caddy 反代后**必须**开启，用于限流/白名单取真实客户端 IP；同时确保 8080 只绑定在 `127.0.0.1`/容器内网，不允许客户端绕过反代直连。否则所有来源 IP 都被视为代理地址：`CREW_ADMIN_ALLOW_CIDRS` 会失效，且登录限流按用户名计数可被他人用错密码触发 5 分钟锁定）
   - `CREW_VPN_ENDPOINT=<公网IP或域名>:51820`、`CREW_VPN_SERVER_PUBLIC_KEY=<wg 服务端公钥>`
3. `docker compose up -d --build`；确认 `curl http://127.0.0.1:8080/healthz` 返回 `{"status":"ok"}`。
4. `docker compose logs crewserver` 中确认管理员已创建（若未设置密码则复制随机密码，登录后立即改密——本期未做改密接口，可重建 DB 或重置密码 API 由管理员操作；见「管理员操作」）。
5. 用 `deploy/server/Caddyfile.example` 配置 Caddy（`caddy run --config Caddyfile` 或 systemd），确认 `https://<域名>/` 可打开登录页。
6. 按 `deploy/wireguard/README.md` 启用 WireGuard 并同步 peer。
7. 在管理页登记游戏清单（粘贴 CrewPack 的 `crewpack.json` 与整包 SHA-256），在外部渠道分发 CrewPack zip。

## 4. 管理员操作

- 创建账号：管理页「用户」→ 填用户名（`[a-z0-9][a-z0-9._-]{2,31}`）、显示名、初始密码（≥10 位）、角色（admin/member）。
- 禁用账号：立即删除其会话、断开 WebSocket、撤销其全部 VPN peer；如需从内核立刻踢掉 VPN，按 `deploy/wireguard/README.md` 从 `wg0.conf` 删除对应 `[Peer]` 并重载。
- 重置密码：管理页/API（`POST /api/v1/admin/users/{id}/reset-password`）。
- 游戏清单：粘贴 `crewpack.json` 全文 + `packageSha256`（64 位小写 hex），`slug` 必须与 manifest 的 `gameId` 一致；也可只登记名字/版本/哈希（manifest 可留空，但客户端无法据此校验——推荐粘贴完整 manifest）。
- 管理接口保护：角色为 admin；`CREW_ADMIN_ALLOW_CIDRS` 非空时，`/api/v1/admin/*` 与 `/admin*` 仅允许该网段（反代后依赖 `CREW_TRUST_PROXY=true` 读取 `X-Forwarded-For` 第一跳）。**本期未实现 2FA**，列为 Phase 1 待办；建议管理后台只从 VPN 或家用 IP 访问。

## 5. 备份与恢复

- 数据只有 `crew.db`（及可能的 WAL 文件）。备份建议（容器内/宿主）：

```bash
# 逻辑备份（推荐，SQLite 在线安全）：需要 sqlite3 命令；容器里若没有，可在宿主机对挂载卷执行
sqlite3 /var/lib/docker/volumes/xxx/_data/crew.db ".backup '/backup/crew-$(date +%F).db'"
# 或简单停服复制（WAL 存在时需一并复制 crew.db-wal/-shm）：
docker compose stop crewserver && cp -a data/crew.db* /backup/ && docker compose start crewserver
```

- 恢复：停服 → 用备份替换 `crew.db`（删除残留 `-wal/-shm`）→ 启动。
- 备份策略：每日定时 + 保留最近 14 天；聊天内容按你的隐私要求保留/清理（本期无自动清理任务；可在 DB 中 `DELETE FROM messages WHERE created_at < ...`，注意 WAL checkpoint）。

## 6. 日志与监控

- `crewserver` 输出结构化文本日志到 stdout（docker logs / journald）；不记录密码与 token 明文。
- 登录失败/限流、管理操作建议后续加审计表（本期未做，写入待办）。
- 最小监控：`/healthz` 200 即可作为存活探针（无鉴权，不含敏感信息）。

## 7. 升级与回滚

- 升级：备份 DB → 拉新代码/镜像 → 重新 `docker compose up -d --build`。DB 结构变更需向前兼容（本期建表用 `CREATE TABLE IF NOT EXISTS`，尚无迁移框架——后续加 migration 表）。
- 回滚：切回旧镜像并恢复 DB 备份。
- 不要在前端/客户端写死服务器地址；服务器变更只改客户端「服务器地址」设置。

## 8. 公网暴露检查清单（部署后逐项核对）

- [ ] 443 仅反代到 crewserver；8080 未对公网开放（`ss -lntup` / 安全组检查）。
- [ ] 51820/udp 仅 WireGuard。
- [ ] `https://域名/register`、`/signup`、`/api/v1/auth/register` 等均 404/405，且不会创建用户。
- [ ] 未登录访问 `https://域名/` 只看到登录表单，`/api/v1/*` 返回 401。
- [ ] 非管理员 member 登录后无法访问 `/api/v1/admin/*`（403）。
- [ ] `CREW_ADMIN_ALLOW_CIDRS` 生效（从白名单外访问管理接口 403）。
- [ ] 错误密码连续 5 次后出现 429（限流锁定），约 5 分钟后恢复。
- [ ] `https://域名` 证书有效（Caddy 自动签发），HTTP 自动跳 HTTPS。
- [ ] 数据库与 `.env` 文件权限 600，不在 Web 可访问目录。
- [ ] 备份 cron 已设置并成功产出可恢复文件。
- [ ] WireGuard 两台客户端能互相 ping 通 10.66.0.x，并能经 VPN 启动 GBE 联机（见 VERIFICATION_CHECKLIST）。

## 9. 已知未验证 / 限制

- 以上 Docker/Caddy/systemd 配置为本仓库生成，**未在真实公网环境执行**；不同发行版/网卡名/WireGuard 防火墙规则可能需要调整。
- 管理端 2FA、审计日志、修改自己密码的接口、聊天消息清理任务未实现（Phase 1/2 待办）。
- 没有自动的 `wg0.conf` 同步脚本（避免 Web 进程误改网络配置）；peer 生效需管理员手工同步 `wg0.conf`。
- 真实 GBE/overlay 与 VPN 的联机验证见 [VERIFICATION_CHECKLIST.md](VERIFICATION_CHECKLIST.md)。
