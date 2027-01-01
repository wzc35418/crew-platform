# WireGuard 服务端部署说明（示例，未在真机验证）

> 状态：**未实测**。本机（Windows 开发机）没有安装 WireGuard，也没有公网 Linux 服务器；以下是按 WireGuard 官方常规做法整理的部署步骤，供你在自己的 Linux 服务器上执行。平台的 `crewserver` 只负责 peer 元数据（公钥/分配 IP/撤销）和生成客户端 `.conf` 文本，**不会**自动改 `wg0.conf`，这是为了不让 Web 进程直接动内核网络配置。

## 1. 服务端（Linux，示例为 Ubuntu/Debian）

```bash
sudo apt update && sudo apt install -y wireguard qrencode iptables
sudo sysctl -w net.ipv4.ip_forward=1
echo 'net.ipv4.ip_forward=1' | sudo tee -a /etc/sysctl.conf

sudo mkdir -p /etc/wireguard && cd /etc/wireguard
wg genkey | sudo tee server_private.key | wg pubkey | sudo tee server_public.key
sudo chmod 600 server_private.key
```

把 `deploy/wireguard/wg0.conf.example` 复制为 `/etc/wireguard/wg0.conf`，填入 `PrivateKey`（`server_private.key` 内容），按需放开转发规则。

在 `crewserver` 的环境（`deploy/server/.env` 或 systemd）中设置：

```bash
CREW_VPN_ENDPOINT=你的公网IP或域名:51820
CREW_VPN_SERVER_PUBLIC_KEY=<server_public.key 内容>
CREW_VPN_SUBNET=10.66.0.0/24
CREW_VPN_DNS=10.66.0.1
```

启动：

```bash
sudo systemctl enable --now wg-quick@wg0
sudo ufw allow 51820/udp
sudo ufw allow 443/tcp
# 不要对公网开放 8080；crewserver 只监听 127.0.0.1 或 docker 内网，由 Caddy 反代。
```

## 2. 添加/撤销 peer

1. 客户端生成密钥对（私钥只留本地），在客户端「VPN」页提交公钥，或由管理员在 Web 管理页用 API 创建（MVP 客户端走 `POST /api/v1/vpn/peers`，管理员可在 `GET /api/v1/admin/vpn/peers` 看到全部）。
2. 管理员在后台看到 `publicKey` 与 `allowedIp` 后，把对应 `[Peer]` 段写入 `/etc/wireguard/wg0.conf`（见示例文件末尾注释）并重载：

```bash
sudo wg syncconf wg0 <(wg-quick strip wg0)
# 或：sudo systemctl restart wg-quick@wg0
sudo wg show
```

3. 撤销：在后台点「撤销」后按同样方式从 `wg0.conf` 删除该 `[Peer]` 段并重载。**平台里的撤销是元数据层**（客户端无法再取到该 peer 的配置）；要立刻切断已连接的客户端，必须同步删除服务端 `wg0.conf` 里的 peer。禁用用户时平台会自动撤销其全部 peer 并断开聊天会话。

也可以手写一个管理员脚本从 `wg0.conf` 同步（本期未提供自动化脚本，避免误改网络配置）。

## 3. 客户端（Windows）

- 安装官方 WireGuard for Windows（<https://www.wireguard.com/install/>）。
- 客户端「VPN」页：生成密钥对 → 提交公钥 → 选择 peer → 拉取配置 → 写入 `.conf` → 导出到本地（或 `wireguard.exe /installtunnelservice <path>` 一键安装隧道服务，通常需要管理员权限）。
- 断开：`wireguard.exe /uninstalltunnelservice <tunnelName>`（隧道名默认取自配置文件名）。
- 安装 WireGuard 之后客户端 VPN 状态检测才有意义；本仓库的客户端在未安装 WireGuard 时会给出明确中文提示。

## 4. 与 GBE 联机的注意点（未实测）

- GBE 的 LAN 模式默认 `listen_port=47584`（UDP/TCP），`configs.main.ini` 的 `[main::connectivity]` 中生成的是 `disable_lan_only=0`、`disable_networking=0`、`offline=0`。
- 若 GBE 的大厅发现依赖二层广播（GFN/SteamWorks 大厅的 LAN 发现），三层 WireGuard 可能无法互相发现：先用两台机器实测；不通则评估 ZeroTier / OpenVPN TAP（二层）或保持同一物理局域网，并在 Phase 0 备忘录记录结论。
- Windows 防火墙需允许游戏 exe 的 UDP/TCP 47584（或游戏实际使用的端口）。
- 不要在带在线反作弊的游戏中启用 GBE/overlay。

## 5. 未验证项

- 本机无 WireGuard，以上命令/配置未实际执行；`wg0.conf` 的转发规则、防火墙与 NAT 取决于你的服务器发行版和网卡名（示例里是 `eth0`）。
- 客户端 `vpn_*` 的 WireGuard 调用逻辑仅编译/代码审查（若未装 WireGuard），未在两台机器间实测连通。
