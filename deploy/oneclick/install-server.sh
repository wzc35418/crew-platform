#!/usr/bin/env bash
# Crew Platform 一键服务端（Linux，Ubuntu/Debian 优先，root 运行）
# ---------------------------------------------------------------------------
# 安装内容：crewserver（systemd 服务，监听 0.0.0.0:18080）+ WireGuard（wg0，UDP 51820，
#   自动生成服务端密钥、自动把平台 peer 同步进 wg0）+ 防火墙放行 + 管理员密码生成。
# 客户端已内置平台地址 http://106.54.223.171:18080（可用 --host/--port 修改）。
#
# 用法：
#   sudo bash install-server.sh
#   sudo bash install-server.sh --admin-password 'Your-Strong-Pass-2026' --port 18080
#   sudo bash install-server.sh --bin /path/to/crewserver-linux-amd64 --vpn-endpoint 106.54.223.171:51820
#
# 会把 crewserver-linux-amd64 放在脚本同目录（或 --bin 指定；也会在仓库 bin/ 里找）。
# 可重复运行：已存在的管理员密码、WireGuard 密钥、数据库都会保留。
# 仅支持 x86_64 Linux；需要 systemd。云服务器还需在控制台安全组放行 TCP 18080 与 UDP 51820。
# ---------------------------------------------------------------------------
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

PORT="18080"
BIND="0.0.0.0"
ADMIN_USER="admin"
ADMIN_PASSWORD=""
VPN_ENDPOINT="106.54.223.171:51820"
VPN_PORT="51820"
VPN_SUBNET="10.66.0.0/24"
VPN_DNS="10.66.0.1"
WG_IFACE="wg0"
SERVER_BIN=""
SKIP_WIREGUARD=0

usage() {
  sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
  cat <<'EOF'

参数：
  --bin PATH             crewserver-linux-amd64 路径（默认依次找：脚本目录、仓库 bin/）
  --port N               HTTP 端口，默认 18080
  --bind ADDR            监听地址，默认 0.0.0.0（公网访问需 0.0.0.0）
  --admin-user NAME      管理员用户名，默认 admin
  --admin-password PASS  管理员初始密码（不传则自动生成；重复运行时保留已有密码）
  --vpn-endpoint HOST:PORT  客户端连接的 WireGuard 地址，默认 106.54.223.171:51820
  --vpn-subnet CIDR      VPN 子网，默认 10.66.0.0/24（服务器 .1，客户端从 .2 起）
  --wg-iface NAME        WireGuard 接口名，默认 wg0
  --skip-wireguard       不安装/配置 WireGuard（只用平台聊天/库功能）
  -h, --help             显示本帮助
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bin) SERVER_BIN="$2"; shift 2 ;;
    --port) PORT="$2"; shift 2 ;;
    --bind) BIND="$2"; shift 2 ;;
    --admin-user) ADMIN_USER="$2"; shift 2 ;;
    --admin-password) ADMIN_PASSWORD="$2"; shift 2 ;;
    --vpn-endpoint) VPN_ENDPOINT="$2"; shift 2 ;;
    --vpn-port) VPN_PORT="$2"; shift 2 ;;
    --vpn-subnet) VPN_SUBNET="$2"; shift 2 ;;
    --vpn-dns) VPN_DNS="$2"; shift 2 ;;
    --wg-iface) WG_IFACE="$2"; shift 2 ;;
    --skip-wireguard) SKIP_WIREGUARD=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数: $1（--help 查看用法）" >&2; exit 2 ;;
  esac
done

log()  { printf '\033[1;36m[crew]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[crew][warn]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[crew][error]\033[0m %s\n' "$*" >&2; exit 1; }

[[ "$(id -u)" -eq 0 ]] || die "请用 root 运行：sudo bash $0"
[[ "$(uname -s)" == "Linux" ]] || die "本脚本只支持 Linux"
[[ "$(uname -m)" == "x86_64" ]] || warn "当前架构 $(uname -m) 不是 x86_64，请确认二进制匹配"
command -v systemctl >/dev/null 2>&1 || die "需要 systemd（未找到 systemctl）"

# --- 1. 找到 crewserver 二进制 -------------------------------------------------
if [[ -z "$SERVER_BIN" ]]; then
  for c in "$SCRIPT_DIR/crewserver-linux-amd64" "$SCRIPT_DIR/crewserver" "$REPO_ROOT/bin/crewserver-linux-amd64" "$REPO_ROOT/bin/crewserver"; do
    if [[ -f "$c" ]]; then SERVER_BIN="$c"; break; fi
  done
fi
[[ -n "$SERVER_BIN" && -f "$SERVER_BIN" ]] || die "找不到 crewserver-linux-amd64。请把它放到脚本同目录，或用 --bin 指定（仓库里可先执行：GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/crewserver-linux-amd64 ./cmd/crewserver）。"

# --- 2. 依赖 ------------------------------------------------------------------
export DEBIAN_FRONTEND=noninteractive
if command -v apt-get >/dev/null 2>&1; then
  log "安装依赖（apt）..."
  apt-get update -y >/dev/null 2>&1 || warn "apt-get update 失败，继续尝试安装"
  apt-get install -y wireguard-tools iptables curl >/dev/null 2>&1 || warn "部分依赖安装失败（wireguard-tools/iptables/curl），若 WireGuard 不可用请手动安装后重跑本脚本"
elif command -v dnf >/dev/null 2>&1; then
  log "安装依赖（dnf）..."
  dnf install -y wireguard-tools iptables curl >/dev/null 2>&1 || warn "部分依赖安装失败"
elif command -v yum >/dev/null 2>&1; then
  log "安装依赖（yum）..."
  yum install -y wireguard-tools iptables curl >/dev/null 2>&1 || warn "部分依赖安装失败"
else
  warn "未识别的包管理器；请自行确保 wireguard-tools、iptables、curl 已安装"
fi

# --- 3. 目录与二进制 -----------------------------------------------------------
install -d -m 700 /opt/crewserver /var/lib/crewserver /etc/crewserver
install -m 755 "$SERVER_BIN" /opt/crewserver/crewserver
log "已安装 /opt/crewserver/crewserver"

# --- 4. 管理员密码（保留已有） ---------------------------------------------------
ENV_FILE="/etc/crewserver.env"
gen_pass() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -base64 24 | tr -d '/+=' | cut -c1-20
  else
    tr -dc 'A-Za-z0-9' </dev/urandom | head -c 20
  fi
}
EXISTING_PASS=""
if [[ -f "$ENV_FILE" ]]; then
  EXISTING_PASS="$(grep -E '^CREW_ADMIN_PASSWORD=' "$ENV_FILE" | head -1 | cut -d= -f2- || true)"
fi
if [[ -z "$ADMIN_PASSWORD" ]]; then
  if [[ -n "$EXISTING_PASS" ]]; then ADMIN_PASSWORD="$EXISTING_PASS"; else ADMIN_PASSWORD="$(gen_pass)"; fi
fi

# --- 5. WireGuard -------------------------------------------------------------
WG_READY=0
WG_SERVER_PUBKEY=""
if [[ "$SKIP_WIREGUARD" -eq 0 ]] && command -v wg >/dev/null 2>&1 && command -v wg-quick >/dev/null 2>&1; then
  install -d -m 700 /etc/wireguard
  if [[ ! -f /etc/wireguard/${WG_IFACE}_server_private.key ]]; then
    (umask 077; wg genkey > /etc/wireguard/${WG_IFACE}_server_private.key)
  fi
  WG_SERVER_PRIV="$(cat /etc/wireguard/${WG_IFACE}_server_private.key)"
  WG_SERVER_PUBKEY="$(printf '%s' "$WG_SERVER_PRIV" | wg pubkey)"
  printf '%s\n' "$WG_SERVER_PUBKEY" > /etc/wireguard/${WG_IFACE}_server_public.key
  chmod 600 /etc/wireguard/${WG_IFACE}_server_private.key

  # 服务器地址取子网 .1（默认 /24；其它前缀长度仅影响 Interface 的 Address 前缀）
  VPN_PREFIX="${VPN_SUBNET#*/}"
  case "$VPN_PREFIX" in ''|*[!0-9]*) VPN_PREFIX=24 ;; esac
  VPN_SERVER_ADDR="$(echo "$VPN_SUBNET" | awk -F/ '{print $1}')"
  VPN_SERVER_ADDR="$(echo "$VPN_SERVER_ADDR" | awk -F. '{printf "%s.%s.%s.1", $1, $2, $3}')"
  # 保留已有 [Peer] 段（crewserver 的自动同步会重写 [Peer]；这里首次生成 [Interface]）
  WG_CONF="/etc/wireguard/${WG_IFACE}.conf"
  TEMP_PEERS=""
  if [[ -f "$WG_CONF" ]]; then
    cp -a "$WG_CONF" "$WG_CONF.bak.$(date +%s)"
    if grep -q '^\[Interface\]' "$WG_CONF"; then
      TEMP_PEERS="$(awk 'BEGIN{p=0} /^\[Peer\]/{p=1} p{print}' "$WG_CONF" || true)"
    fi
  fi
  cat > "$WG_CONF" <<EOF
# 由 Crew Platform 一键服务端生成；[Peer] 段由 crewserver 的 CREW_WG_AUTO_SYNC 自动维护。
[Interface]
Address = ${VPN_SERVER_ADDR}/${VPN_PREFIX}
ListenPort = ${VPN_PORT}
PrivateKey = ${WG_SERVER_PRIV}
PostUp = iptables -A FORWARD -i %i -j ACCEPT; iptables -A FORWARD -o %i -j ACCEPT
PostDown = iptables -D FORWARD -i %i -j ACCEPT; iptables -D FORWARD -o %i -j ACCEPT
EOF
  if [[ -n "$TEMP_PEERS" ]]; then printf '\n%s\n' "$TEMP_PEERS" >> "$WG_CONF"; fi
  chmod 600 "$WG_CONF"

  if [[ "$(sysctl -n net.ipv4.ip_forward 2>/dev/null || echo 0)" != "1" ]]; then
    echo 'net.ipv4.ip_forward=1' > /etc/sysctl.d/99-crew-wireguard.conf
    sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || warn "设置 ip_forward 失败，请手动执行：sysctl -w net.ipv4.ip_forward=1"
  fi
  WG_READY=1
  log "WireGuard 已配置：接口 $WG_IFACE，端口 $VPN_PORT，服务端公钥 $WG_SERVER_PUBKEY"
else
  if [[ "$SKIP_WIREGUARD" -eq 0 ]]; then
    warn "未找到 wg / wg-quick（wireguard-tools 安装失败？），跳过 WireGuard 配置；平台仍可运行，但 VPN 功能不可用。"
  fi
fi

# --- 6. 环境变量文件 ------------------------------------------------------------
if [[ -f "$ENV_FILE" ]]; then cp -a "$ENV_FILE" "$ENV_FILE.bak.$(date +%s)"; fi
{
  echo "# Crew Platform 服务端配置（root 可读；请勿泄露）"
  echo "CREW_LISTEN=${BIND}:${PORT}"
  echo "CREW_DB=/var/lib/crewserver/crew.db"
  echo "CREW_DATA_DIR=/var/lib/crewserver"
  echo "CREW_ADMIN_USER=${ADMIN_USER}"
  echo "CREW_ADMIN_PASSWORD=${ADMIN_PASSWORD}"
  echo "CREW_TRUST_PROXY=false"
  echo "CREW_LOG_LEVEL=info"
  # 如只允许通过 VPN/家里 IP 访问管理接口，取消下面注释并填网段：
  echo "# CREW_ADMIN_ALLOW_CIDRS=10.66.0.0/24"
  echo "CREW_VPN_ENDPOINT=${VPN_ENDPOINT}"
  echo "CREW_VPN_SERVER_PUBLIC_KEY=${WG_SERVER_PUBKEY}"
  echo "CREW_VPN_SUBNET=${VPN_SUBNET}"
  echo "CREW_VPN_DNS=${VPN_DNS}"
  if [[ "$WG_READY" -eq 1 ]]; then
    echo "CREW_WG_AUTO_SYNC=1"
    echo "CREW_WG_INTERFACE=${WG_IFACE}"
    echo "CREW_WG_CONFIG=/etc/wireguard/${WG_IFACE}.conf"
  else
    echo "CREW_WG_AUTO_SYNC=0"
  fi
} > "$ENV_FILE"
chmod 600 "$ENV_FILE"

# --- 7. systemd 服务 -----------------------------------------------------------
SERVICE_AFTER="network-online.target"
SERVICE_WANTS="network-online.target"
if [[ "$WG_READY" -eq 1 ]]; then
  SERVICE_AFTER="network-online.target wg-quick@${WG_IFACE}.service"
  SERVICE_WANTS="network-online.target wg-quick@${WG_IFACE}.service"
fi
cat > /etc/systemd/system/crewserver.service <<EOF
[Unit]
Description=Crew Platform server (crewserver)
After=${SERVICE_AFTER}
Wants=${SERVICE_WANTS}

[Service]
Type=simple
EnvironmentFile=${ENV_FILE}
ExecStart=/opt/crewserver/crewserver
Restart=always
RestartSec=3
LimitNOFILE=65536
# root 以便执行 wg / wg-quick 自动同步 peer
User=root

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
if [[ "$WG_READY" -eq 1 ]]; then
  systemctl enable wg-quick@${WG_IFACE} >/dev/null 2>&1 || warn "wg-quick 开机自启设置失败"
  systemctl restart wg-quick@${WG_IFACE} || warn "wg-quick@${WG_IFACE} 启动失败（请运行 systemctl status wg-quick@${WG_IFACE} 查看）"
fi
systemctl enable crewserver >/dev/null 2>&1 || warn "crewserver 开机自启设置失败"
systemctl restart crewserver || { warn "crewserver 启动失败，日志："; journalctl -u crewserver -n 30 --no-pager || true; }

# --- 8. 防火墙放行 --------------------------------------------------------------
if command -v ufw >/dev/null 2>&1; then
  ufw allow "${PORT}/tcp" >/dev/null 2>&1 || warn "ufw 放行 ${PORT}/tcp 失败"
  [[ "$WG_READY" -eq 1 ]] && ufw allow "${VPN_PORT}/udp" >/dev/null 2>&1 || true
  log "已尝试 ufw 放行 TCP ${PORT} 与 UDP ${VPN_PORT}"
elif command -v firewall-cmd >/dev/null 2>&1; then
  firewall-cmd --permanent --add-port="${PORT}/tcp" >/dev/null 2>&1 || warn "firewalld 放行 ${PORT}/tcp 失败"
  [[ "$WG_READY" -eq 1 ]] && firewall-cmd --permanent --add-port="${VPN_PORT}/udp" >/dev/null 2>&1 || true
  firewall-cmd --reload >/dev/null 2>&1 || true
  log "已尝试 firewalld 放行 TCP ${PORT} 与 UDP ${VPN_PORT}"
else
  warn "未检测到 ufw/firewalld；请自行确保防火墙放行 TCP ${PORT} 与 UDP ${VPN_PORT}"
fi

# --- 9. 健康检查与摘要 -----------------------------------------------------------
ok=0
for i in $(seq 1 20); do
  if curl -fsS -m 2 "http://127.0.0.1:${PORT}/healthz" >/dev/null 2>&1; then ok=1; break; fi
  sleep 0.5
done

PUBLIC_IP="$(echo "$VPN_ENDPOINT" | cut -d: -f1)"
echo
echo "=============================================================="
if [[ "$ok" -eq 1 ]]; then
  echo " Crew Platform 服务端已启动"
else
  echo " 服务端未通过健康检查（请看 journalctl -u crewserver -n 50）"
fi
echo "=============================================================="
echo " 网页 / API : http://${PUBLIC_IP}:${PORT}/   （管理后台：/admin）"
echo " 管理员账号 : ${ADMIN_USER}"
echo " 管理员密码 : ${ADMIN_PASSWORD}   （保存在 ${ENV_FILE}）"
if [[ "$WG_READY" -eq 1 ]]; then
  echo " WireGuard  : ${VPN_ENDPOINT}  （UDP ${VPN_PORT}）"
  echo " WG 服务端公钥 : ${WG_SERVER_PUBKEY}"
  echo " WG 配置    : ${WG_CONF}（[Peer] 由 crewserver 自动同步）"
else
  echo " WireGuard  : 未配置（平台可运行，VPN 不可用）"
fi
echo "--------------------------------------------------------------"
echo " 请确认云服务器安全组/防火墙已放行：TCP ${PORT}、UDP ${VPN_PORT}（SSH 22 保持）"
echo " 首次登录后请在管理后台创建成员账号；客户端已内置本服务器地址。"
echo " 安全提示：当前为 HTTP 明文（IP 直连）；如后续有域名，建议加 Caddy/Nginx HTTPS 反代并设"
echo "           CREW_TRUST_PROXY=true、不要直接暴露 ${PORT}；管理后台建议用 CREW_ADMIN_ALLOW_CIDRS 限制来源。"
echo " 查看状态：systemctl status crewserver；日志：journalctl -u crewserver -f"
echo "=============================================================="
