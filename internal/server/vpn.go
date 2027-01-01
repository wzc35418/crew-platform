package server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

func ipv4ToString(v uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return netip.AddrFrom4(b).String()
}

// vpnPlan holds the address layout derived from CREW_VPN_SUBNET: the server
// takes base+1, peers are allocated from base+2 up to broadcast-1.
type vpnPlan struct {
	serverAddr uint32
	peerStart  uint32
	peerMax    uint32
}

func planVPNSubnet(p netip.Prefix) (vpnPlan, error) {
	p, err := normalizeVPNSubnet(p)
	if err != nil {
		return vpnPlan{}, err
	}
	base := p.Masked().Addr().As4()
	baseVal := uint64(binary.BigEndian.Uint32(base[:]))
	size := uint64(1) << (32 - p.Bits())
	broadcast := baseVal + size - 1
	if broadcast > 0xFFFFFFFF {
		return vpnPlan{}, fmt.Errorf("VPN 子网超出 IPv4 范围: %s", p)
	}
	return vpnPlan{
		serverAddr: uint32(baseVal + 1),
		peerStart:  uint32(baseVal + 2),
		peerMax:    uint32(broadcast - 1),
	}, nil
}

// allocPeerIP returns the lowest peer address that has never been assigned to
// any peer (revoked peer rows keep their address so a new peer can never
// collide with an old client config).
func (s *Server) allocPeerIP(used map[string]struct{}) (string, error) {
	for cur := s.vpnPeerStart; ; cur++ {
		ip := ipv4ToString(cur)
		if _, taken := used[ip]; !taken {
			return ip, nil
		}
		if cur == s.vpnPeerMax {
			break
		}
	}
	return "", errSubnetExhausted
}

type vpnServerInfo struct {
	Endpoint      string `json:"endpoint"`
	PublicKey     string `json:"publicKey"`
	DNS           string `json:"dns"`
	Subnet        string `json:"subnet"`
	ServerAddress string `json:"serverAddress"`
}

type vpnInfoResponse struct {
	Enabled bool          `json:"enabled"`
	Server  vpnServerInfo `json:"server"`
	Peers   []Peer        `json:"peers"`
}

// handleVPNInfo implements GET /api/v1/vpn/info. Only the caller's own peers
// are returned (including revoked ones, flagged with revoked=true).
func (s *Server) handleVPNInfo(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	records, err := s.store.listPeersByUser(info.user.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	peers := make([]Peer, 0, len(records))
	for _, p := range records {
		peers = append(peers, p.view())
	}
	writeJSON(w, http.StatusOK, vpnInfoResponse{
		Enabled: true,
		Server: vpnServerInfo{
			Endpoint:      s.cfg.VPNEndpoint,
			PublicKey:     s.cfg.VPNServerPublicKey,
			DNS:           s.cfg.VPNDNS,
			Subnet:        s.cfg.VPNSubnet.Masked().String(),
			ServerAddress: ipv4ToString(s.vpnServerAddr),
		},
		Peers: peers,
	})
}

// handleCreatePeer implements POST /api/v1/vpn/peers.
func (s *Server) handleCreatePeer(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	var req struct {
		PublicKey string `json:"publicKey"`
		Label     string `json:"label"`
	}
	if ae := decodeJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	key, ok := parseBase64Key32(req.PublicKey)
	if !ok {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_public_key", "publicKey 必须是 32 字节 WireGuard 公钥的 base64 编码（44 字符带填充或 43 字符无填充）"))
		return
	}
	label := strings.TrimSpace(req.Label)
	if runeLen(label) > 64 {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_label", "label 不能超过 64 个字符"))
		return
	}
	peer, created, err := s.store.createPeer(info.user.ID, key, label, formatTime(s.now()), MaxActivePeersPerUser, s.allocPeerIP)
	if err != nil {
		switch {
		case errors.Is(err, errTooManyPeers):
			writeError(w, newAPIErr(http.StatusConflict, "too_many_peers", fmt.Sprintf("每个用户最多同时拥有 %d 个未撤销的 VPN peer，请先撤销旧 peer", MaxActivePeersPerUser)))
		case errors.Is(err, errPeerKeyInUse):
			writeError(w, newAPIErr(http.StatusConflict, "public_key_in_use", "该公钥已被其他未撤销的 peer 使用"))
		case errors.Is(err, errSubnetExhausted):
			writeError(w, newAPIErr(http.StatusConflict, "subnet_exhausted", "VPN 地址池已耗尽，请联系管理员"))
		default:
			s.internalError(w, r, err)
		}
		return
	}
	status := http.StatusCreated
	if !created {
		// Idempotent repeat submission of the same key returns the existing peer.
		status = http.StatusOK
	}
	// Optional WireGuard auto sync: no-op unless CREW_WG_AUTO_SYNC is enabled;
	// failures are only logged as warnings and never change the API result.
	s.syncWireGuard("peer-create")
	writeJSON(w, status, peer.view())
}

// handleDeletePeer implements DELETE /api/v1/vpn/peers/{id}. A peer owned by
// somebody else is reported as 404 (existence is not revealed).
func (s *Server) handleDeletePeer(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	id := r.PathValue("id")
	peer, err := s.store.getPeer(id)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	if peer.UserID != info.user.ID {
		writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在"))
		return
	}
	if peer.RevokedAt == nil {
		if _, err := s.store.revokePeer(id, formatTime(s.now())); err != nil {
			if errors.Is(err, errNotFound) {
				writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在"))
				return
			}
			s.internalError(w, r, err)
			return
		}
	}
	s.syncWireGuard("peer-revoke")
	writeNoContent(w)
}

// renderWireGuardConfig produces the client configuration text. The server
// never stores or generates client private keys: the client generates its
// keypair locally and substitutes REPLACE_WITH_CLIENT_PRIVATE_KEY.
func (s *Server) renderWireGuardConfig(peerIP string) string {
	var b strings.Builder
	b.WriteString("[Interface]\n")
	b.WriteString("PrivateKey = REPLACE_WITH_CLIENT_PRIVATE_KEY\n")
	b.WriteString("Address = " + peerIP + "/32\n")
	b.WriteString("DNS = " + s.cfg.VPNDNS + "\n")
	b.WriteString("\n[Peer]\n")
	if key := strings.TrimSpace(s.cfg.VPNServerPublicKey); key != "" {
		b.WriteString("PublicKey = " + key + "\n")
	} else {
		b.WriteString("# 服务端未配置公钥（CREW_VPN_SERVER_PUBLIC_KEY），请将下一行替换为管理员提供的服务端公钥\n")
		b.WriteString("PublicKey = REPLACE_WITH_SERVER_PUBLIC_KEY\n")
	}
	b.WriteString("Endpoint = " + s.cfg.VPNEndpoint + "\n")
	b.WriteString("AllowedIPs = " + s.cfg.VPNSubnet.Masked().String() + "\n")
	b.WriteString("PersistentKeepalive = 25\n")
	return b.String()
}

// handleVPNConfig implements GET /api/v1/vpn/config?peerId=<id>.
func (s *Server) handleVPNConfig(w http.ResponseWriter, r *http.Request) {
	info := authFrom(r)
	peerID := strings.TrimSpace(r.URL.Query().Get("peerId"))
	if peerID == "" {
		writeError(w, newAPIErr(http.StatusBadRequest, "invalid_request", "缺少 peerId 参数"))
		return
	}
	peer, err := s.store.getPeer(peerID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在或已撤销"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	// Other users' peers and revoked peers are indistinguishable from missing ones.
	if peer.UserID != info.user.ID || peer.RevokedAt != nil {
		writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在或已撤销"))
		return
	}
	text := s.renderWireGuardConfig(peer.AllowedIP)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}

type adminPeerListResponse struct {
	Peers []AdminPeer `json:"peers"`
}

// handleAdminListPeers implements GET /api/v1/admin/vpn/peers.
func (s *Server) handleAdminListPeers(w http.ResponseWriter, r *http.Request) {
	records, err := s.store.listAllPeers()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	peers := make([]AdminPeer, 0, len(records))
	for _, p := range records {
		peers = append(peers, p.adminView())
	}
	writeJSON(w, http.StatusOK, adminPeerListResponse{Peers: peers})
}

// handleAdminRevokePeer implements POST /api/v1/admin/vpn/peers/{id}/revoke.
// Revoking an already revoked peer is idempotent.
func (s *Server) handleAdminRevokePeer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	peer, err := s.store.revokePeer(id, formatTime(s.now()))
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "peer_not_found", "VPN peer 不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	s.syncWireGuard("admin-peer-revoke")
	writeJSON(w, http.StatusOK, peer.adminView())
}

type revokeAllResponse struct {
	Revoked int64 `json:"revoked"`
}

// handleAdminRevokeAllPeers implements POST /api/v1/admin/vpn/peers/revoke-all.
// An optional body {"userId":"..."} limits the revocation to one user;
// otherwise every active peer is revoked.
func (s *Server) handleAdminRevokeAllPeers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"userId"`
	}
	if ae := decodeOptionalJSONBody(w, r, &req); ae != nil {
		writeError(w, ae)
		return
	}
	now := formatTime(s.now())
	userID := strings.TrimSpace(req.UserID)
	var n int64
	var err error
	if userID != "" {
		n, err = s.store.revokePeersForUser(userID, now)
	} else {
		n, err = s.store.revokeAllPeers(now)
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.syncWireGuard("admin-revoke-all")
	writeJSON(w, http.StatusOK, revokeAllResponse{Revoked: n})
}
