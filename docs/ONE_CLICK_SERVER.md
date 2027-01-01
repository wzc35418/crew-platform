# 一键服务端使用说明（Windows Server 为主；附 Linux 脚本）

> 你的服务器（`106.54.223.171`）是 Windows Server，请使用 **A. Windows Server 一键服务端**。
> 状态（2026-12-31 02:50）：`install-server.ps1` 已做 PowerShell 语法检查，并用 `-SkipTask -SkipFirewall -SkipWireGuard` 在开发机做了「文件生成」冒烟（生成 `crewserver.env` / `run-crewserver.cmd` / `stop/restart` 脚本）；**尚未在真实 Windows Server 上实际执行过**（计划任务 / 防火墙 / WireGuard 隧道服务 / IP 转发未真机验证）。第一次跑请按下面步骤做并盯输出。Linux 脚本见文末 B。

---

## A. Windows Server 一键服务端（推荐）

### 前置条件

- Windows Server 2016 / 2019 / 2022 / 2025（x64），**管理员 PowerShell**。
- 云服务器安全组 / 防火墙放行：**入站 TCP 18080**（平台网页/API/客户端）与 **入站 UDP 51820**（WireGuard）；保留 RDP/SSH。
- PowerShell 5.1 自带；无需安装 .NET、Go、Docker、WireGuard（WireGuard 已**内嵌在 install-server.ps1 里**，服务器上只需要 `install-server.ps1` + `crewserver.exe` 两个文件也能装好；`wireguard\` 文件夹也随包附带、存在时优先使用）。

### 一键包内容（在本机生成）

```powershell
cd D:\AgentProject\steamlike
. .\scripts\env.ps1
# 1) 构建 Windows 服务端（如已构建可跳过）
go build -o bin\crewserver.exe ./cmd\crewserver
# 2) 组装一键包（自动带上 bin\crewserver.exe、deploy\oneclick\*.ps1、内置 wireguard\）
pwsh -File scripts\package-server.ps1 -Zip
```

产出：
- `dist\ServerOneclick\`：`install-server.ps1`、`uninstall-server.ps1`、`crewserver.exe`、`wireguard\wireguard.exe`（官方 WireGuard for Windows，内置）、`README.txt`
- `dist\ServerOneclick.zip`（约 20+ MB，直接上传到服务器）

### 在服务器上安装（管理员 PowerShell）

把 `ServerOneclick.zip` 上传到服务器（例如 `C:\Users\Administrator\Desktop\`），解压后进入目录执行：

```powershell
powershell -ExecutionPolicy Bypass -File .\install-server.ps1 -AdminPassword '换成一个至少10位的强密码'
```

可选参数：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-Port` | `18080` | 平台 HTTP 端口（避开 8080） |
| `-AdminUser` | `admin` | 管理员用户名 |
| `-AdminPassword` | 自动生成 20 位 | 管理员初始密码（重复运行时保留已有密码，除非显式传） |
| `-VpnEndpoint` | `106.54.223.171:51820` | 客户端连接的 WireGuard 地址（写入接口信息；一般不用改） |
| `-VpnPort` | `51820` | WireGuard 监听 UDP 端口 |
| `-VpnSubnet` | `10.66.0.0/24` | VPN 子网（服务器 .1，客户端从 .2 起） |
| `-WgIface` | `wg0` | 隧道接口/配置名 |
| `-InstallDir` | `C:\CrewPlatform\server` | 安装目录（程序、数据、日志、wg0.conf） |
| `-SkipWireGuard` | — | 不装 VPN，只跑平台 |
| `-SkipFirewall` / `-SkipTask` | — | 本地调试用（不推荐在服务器上用） |

脚本会：
1. 复制 `crewserver.exe` 到 `C:\CrewPlatform\server\`，数据在 `data\crew.db`，日志在 `logs\crewserver.log`；
2. 用**内置** `wireguard\wireguard.exe` 生成/保存服务端密钥（`crewserver keygen`），写 `wg0.conf`（`Address 10.66.0.1/24`、`ListenPort 51820`、`PrivateKey`）；**先安装 WireGuard 管理器服务**（`wireguard.exe /installmanagerservice` → 系统服务 `WireGuardManager`，开机自启；驱动/适配器由其内嵌资源在隧道启动时安装），**再**安装隧道服务 `WireGuardTunnel$wg0`（不需要单独安装 WireGuard 客户端）。干净的 Windows 上缺少管理器服务时直接 `/installtunnelservice` 会报 `The specified service does not exist as an installed service.`，新版脚本已自动处理；
3. 写 `crewserver.env`（`CREW_LISTEN=0.0.0.0:18080`、管理员密码、`CREW_VPN_SERVER_PUBLIC_KEY`、`CREW_WG_AUTO_SYNC=1`、`CREW_WG_SYNC_MODE=service`、`CREW_WG_CONFIG=C:\CrewPlatform\server\wg0.conf`、`CREW_WG_WIREGUARD_EXE=...\wireguard\wireguard.exe`）；
4. 用 ScheduledTasks 模块注册计划任务 `CrewPlatformServer`（开机自启、SYSTEM 最高权限运行 `run-crewserver.cmd`、无执行时间限制）并立即启动（失败时回退 `schtasks` 直接运行 `.cmd`）；
5. 防火墙放行 TCP 18080、UDP 51820，以及 `10.66.0.0/24` 入站；开启 Windows IP 转发（供 VPN 内两台客户端经服务器互通）；
6. 健康检查后打印：访问地址 `http://106.54.223.171:18080/`、管理员账号密码、WireGuard 端点与服务端公钥。

之后：任何客户端注册/撤销 VPN peer 时，`crewserver` 会自动重写 `wg0.conf` 的 `[Peer]` 段并**重启 WireGuard 隧道服务**（`wireguard.exe /uninstalltunnelservice wg0` → `/installtunnelservice ...`；依赖 `WireGuardManager` 服务已安装——一键脚本首次会装好），不再需要手工同步 peer。

### 验证

```powershell
# 浏览器打开 http://106.54.223.171:18080/ 或：
curl.exe http://127.0.0.1:18080/healthz
schtasks /Query /TN CrewPlatformServer
Get-Service 'WireGuardTunnel$wg0'
Get-Content C:\CrewPlatform\server\logs\crewserver.log -Tail 20
# 手机上/另一台电脑上测 UDP 51820 是否可达（WireGuard 握手），并确认云安全组已放行
```

然后：浏览器登录 `http://106.54.223.171:18080/admin`（或客户端登录管理员账号）→ 管理 → 创建成员账号 → 让朋友用自己的账号登录客户端 → 你（管理员）在客户端「游戏库 → + → 源游戏目录 → 添加并发布」生成分发包并自动上传游戏信息 → 把 zip 发给朋友 → 朋友**拖进客户端窗口** → 点启动（自动连 VPN）直接玩。

### 日常管理（`C:\CrewPlatform\server\`）

- `stop-crewserver.cmd` / `run-crewserver.cmd` / `restart-crewserver.cmd`
- `schtasks /Query /TN CrewPlatformServer`；日志 `logs\crewserver.log`
- 改配置：编辑 `crewserver.env` 后运行 `restart-crewserver.cmd`（或在「任务计划程序」里结束再启动 `CrewPlatformServer`）
- 查看/重启 WireGuard：`Get-Service WireGuardManager`（管理器，需为 Running）+ `Get-Service 'WireGuardTunnel$wg0'`（隧道）；`C:\CrewPlatform\server\wireguard\wireguard.exe /uninstalltunnelservice wg0` 卸载隧道、`... /installtunnelservice C:\CrewPlatform\server\wg0.conf` 安装、`... /installmanagerservice` 安装/修复管理器（干净机器首次必做）
- 只允许 VPN 内访问管理后台：把 `crewserver.env` 里 `# CREW_ADMIN_ALLOW_CIDRS=10.66.0.0/24` 取消注释后重启（注意客户端「管理」页/管理 API 也会走此白名单）
- 卸载：`powershell -ExecutionPolicy Bypass -File .\uninstall-server.ps1`（保留数据/配置），加 `-RemoveInstallDir` 连目录一起删

### 安全提示（重要）

- 当前是 **IP + HTTP 明文**（方便你没有域名时直接用）：登录密码/token 在公网上明文传输。建议尽快给服务器配域名并用 Caddy/Nginx HTTPS 反代（见 `docs/DEPLOYMENT.md`），然后把客户端构建地址改为 https（`VITE_CREW_SERVER_URL=https://你的域名`），设 `CREW_TRUST_PROXY=true`、关闭 18080 公网直连。
- `crewserver.env` 里有管理员密码与 WG 私钥（wg0.conf），请限制文件访问权限（仅管理员/SYSTEM）；`C:\CrewPlatform` 默认在系统盘，重装系统前记得备份 `crewserver.env`、`wg0.conf`（私钥）与 `data\crew.db`。
- 2FA 尚未实现；请使用强管理员密码。
- Windows Server 上「VPN 内两台客户端经服务器互通」依赖 IP 转发 + 防火墙放行 `10.66.0.0/24`（脚本已尝试设置）；**这一项未在真实 Windows Server 上验证**。如果朋友间 VPN 连上但互相 ping 不通/游戏看不到房间，请先检查：`Get-NetIPInterface` 转发是否 Enabled、防火墙规则、`IPEnableRouter` 是否生效（可能需要 `Restart-Computer`）。
- 默认 WireGuard 隧道服务重启会使 VPN 短暂中断（几秒），你在添加/撤销 peer 时会短暂断线（游戏进行中撤销/新增 peer 才会触发）。

### 常见问题

- **PowerShell 报大量「表达式或语句中包含意外的标记 / 字符串缺少终止符」且中文乱码**：这是旧版一键包里的 `.ps1` 没有 UTF-8 BOM，Windows PowerShell 5.1 按 ANSI(GBK) 解析中文导致。脚本已改为 **UTF-8 with BOM**（`dist\ServerOneclick\install-server.ps1` 和 `uninstall-server.ps1` 开头有 `EF BB BF`；`package-server.ps1` 打包时会强制加 BOM），用新 zip 覆盖即可；解析失败的旧脚本不会执行任何操作，直接重跑新版即可。若手动编辑过脚本，请用「UTF-8 带 BOM」保存，或改用 PowerShell 7（`pwsh`）。
- **`install-server.ps1` 复制 crewserver.exe 失败**：已有 crewserver 正在运行占用文件；先 `C:\CrewPlatform\server\stop-crewserver.cmd` 或 `schtasks /End /TN CrewPlatformServer` 再重跑（重复运行会保留管理员密码/WG 密钥/数据库/peer）。
- **`C:\CrewPlatform\server` 下没有 `wireguard\` 文件夹 / 提示「找不到内置 WireGuard 组件」**：旧版脚本只从同目录 `wireguard\` 复制，若只把 `install-server.ps1` 拷到服务器（没带 `wireguard\` 文件夹）就会这样。现在 `install-server.ps1` 已内嵌 WireGuard 载荷（base64 zip，约 4.8 MB），只复制 `install-server.ps1` + `crewserver.exe` 也能自动解压出 `C:\CrewPlatform\server\wireguard\wireguard.exe`（日志会显示「已安装内置 WireGuard（脚本内嵌载荷）」）。请重新拷贝最新 zip 里的 `install-server.ps1`（并在管理员 PowerShell 下重跑；旧脚本在 WireGuard 步骤失败时只复制了 crewserver.exe、不会配置 VPN 环境变量）。
- **`安装 WireGuard 隧道服务失败：... The specified service does not exist as an installed service.`**：干净的 Windows 上缺少 WireGuard 管理器服务。新版脚本会先执行 `wireguard.exe /installmanagerservice` 并等待 `WireGuardManager` 运行，然后再 `/installtunnelservice`；请用最新 `install-server.ps1` 重跑（已有的管理员密码、WG 密钥、peer、防火墙规则会保留）。若仍失败，手动在管理员 PowerShell 执行：`C:\CrewPlatform\server\wireguard\wireguard.exe /installmanagerservice`（等 `Get-Service WireGuardManager` 为 Running）→ `...\wireguard.exe /installtunnelservice C:\CrewPlatform\server\wg0.conf` → `Get-Service 'WireGuardTunnel$wg0'`。
- **`计划任务/启动失败：错误: 系统找不到指定的文件。`**：旧版用 `schtasks /TR "cmd.exe /c \"...\""` 在 PowerShell 5.1 下引号被拆坏的兼容问题。新版改用 `New-ScheduledTaskAction`/`Register-ScheduledTask` 注册并用 `Start-ScheduledTask` 启动（失败时回退 `schtasks` 直接运行 `.cmd`）；重跑最新脚本即可。
- **`Copy-Item : 文件 "C:\CrewPlatform\server\wireguard\wireguard.exe" 正由另一进程使用…`**：`WireGuardManager`/隧道服务/托盘进程正在使用已安装的 wireguard.exe（通常说明管理器已装好并在运行），旧脚本重跑时用同目录 `wireguard\` 覆盖它失败而中断。新版脚本会检测同路径或目标被占用时保留现有已安装版本（`[warn] 目标 wireguard.exe 正在被 WireGuard 服务占用，保留现有已安装版本`）并继续执行；换用最新 `install-server.ps1` 重跑即可。
- **`WireGuard 隧道服务未确认运行` / `sc query "WireGuardTunnel$wg0"` 显示 `STATE STOPPED`、`WIN32_EXIT_CODE 1066`、`SERVICE_EXIT_CODE 2`，事件日志 7024「服务由于下列服务特定错误而终止: 系统找不到指定的文件」**：服务特定错误码 2 = `ErrorLoadConfiguration`，即隧道服务启动时**加载 wg0.conf 失败**。旧版脚本重跑时用全文 `IndexOf('[Peer]')` 提取 peer，而脚本自己的头部注释里含 `[Peer]` 字样，导致**每次重跑把旧配置整段拼到新 `[Interface]` 后面**（出现两个 `[Interface]` + 注释碎片），WireGuard 无法解析。新版 `install-server.ps1` 已改为：头部注释不含 `[Peer]`；peer 只从「恰好是 `[Peer]` 的一行」开始收集；旧的损坏 `wg0.conf` 会在重跑时自动重建修复（保留私钥和真实 `[Peer]` 段）；写完后自检只有一个 `[Interface]`。用最新 zip 的 `install-server.ps1` 重跑后，`Get-Content C:\CrewPlatform\server\wg0.conf` 应恰好只有一个 `[Interface]`，`Get-Service 'WireGuardTunnel$wg0'` 应为 Running。若手动修复：编辑 `wg0.conf` 删除重复的 `[Interface]` 段和 `[Peer] sections are maintained...` 这类注释碎片后 `...\wireguard.exe /installtunnelservice C:\CrewPlatform\server\wg0.conf`。
- **WireGuard 隧道服务未确认运行**：`Get-Service 'WireGuardTunnel$wg0'` 查看；可手动 `C:\CrewPlatform\server\wireguard\wireguard.exe /installtunnelservice C:\CrewPlatform\server\wg0.conf`，或看 `C:\CrewPlatform\server\logs\crewserver.log` 里 `WireGuard 自动同步` WARN。

---

## B. Linux 一键服务端（备选）

脚本：`deploy/oneclick/install-server.sh`（bash -n 语法检查通过；**未在真实 Linux 服务器执行过**）。适用于 Ubuntu/Debian 等 x86_64 Linux + systemd + root：

```bash
# 开发机：GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/crewserver-linux-amd64 ./cmd/crewserver
# 把 install-server.sh 与 crewserver-linux-amd64 放服务器同目录：
sudo bash install-server.sh --admin-password '强密码'
```

它会安装 `/opt/crewserver/crewserver` + systemd 服务、写 `/etc/crewserver.env`、生成 WireGuard 密钥与 `/etc/wireguard/wg0.conf`、启用 `wg-quick@wg0`、开启 ip_forward、ufw/firewalld 放行 TCP 18080/UDP 51820。平台 peer 变化时 `crewserver` 自动重写 `[Peer]` 并 `wg syncconf`。详见脚本 `--help` 与上文相同流程。
