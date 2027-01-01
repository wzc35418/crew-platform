package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Server is the crewserver application: configuration, database, WebSocket
// hub, rate limiters and HTTP router.
type Server struct {
	cfg        Config
	log        *slog.Logger
	store      *store
	hub        *Hub
	router     *router
	handler    http.Handler
	now        func() time.Time
	bcryptCost int

	loginLimiter   *loginLimiter
	messageLimiter *rateLimiter
	dummyHash      []byte

	// v2 Ed25519 key login: per-IP challenge limiter, per username|IP failure
	// limiter and the in-memory challenge table.
	keyChallengeLimiter *rateLimiter
	keyLoginLimiter     *rateLimiter
	challenges          *challengeStore

	// wgMu serialises optional WireGuard auto sync (CREW_WG_AUTO_SYNC).
	wgMu sync.Mutex

	// VPN address layout derived from CREW_VPN_SUBNET.
	vpnServerAddr uint32
	vpnPeerStart  uint32
	vpnPeerMax    uint32

	webAssets map[string]webAsset

	closeOnce sync.Once
	closeErr  error
}

// New opens the database, applies the schema, bootstraps the default channel
// and administrator, and builds the HTTP handler.
func New(cfg Config) (*Server, error) {
	cfg, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	plan, err := planVPNSubnet(cfg.VPNSubnet)
	if err != nil {
		return nil, err
	}
	logger := slog.New(slog.NewTextHandler(cfg.LogWriter, &slog.HandlerOptions{Level: cfg.LogLevel})).With("component", "crewserver")
	assets, err := loadWebAssets()
	if err != nil {
		return nil, err
	}
	if !isMemoryDSN(cfg.DBPath) {
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			return nil, fmt.Errorf("创建数据目录 %s 失败: %w", cfg.DataDir, err)
		}
	}
	st, err := openStore(cfg.DBPath)
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:                 cfg,
		log:                 logger,
		store:               st,
		hub:                 newHub(logger),
		now:                 cfg.Now,
		bcryptCost:          cfg.BcryptCost,
		loginLimiter:        newLoginLimiter(cfg.Now),
		messageLimiter:      newRateLimiter(cfg.Now),
		keyChallengeLimiter: newRateLimiter(cfg.Now),
		keyLoginLimiter:     newRateLimiter(cfg.Now),
		challenges:          newChallengeStore(cfg.Now),
		vpnServerAddr:       plan.serverAddr,
		vpnPeerStart:        plan.peerStart,
		vpnPeerMax:          plan.peerMax,
		webAssets:           assets,
	}

	dummy, err := bcrypt.GenerateFromPassword([]byte("crew-timing-equaliser-not-a-real-password"), cfg.BcryptCost)
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("初始化 bcrypt 失败: %w", err)
	}
	s.dummyHash = dummy

	if err := s.bootstrap(); err != nil {
		_ = st.Close()
		return nil, err
	}

	// Optional WireGuard auto sync (v2): rewrite [Peer] sections from the
	// database and apply with "wg syncconf" once at startup. Failures only log
	// warnings and never prevent the server from starting.
	if cfg.WGAutoSync {
		switch s.wgSyncMode() {
		case WGModeService:
			if runtime.GOOS != "windows" {
				s.log.Info(wgAutoSyncServiceNonWindowsNotice, "platform", runtime.GOOS, "config", cfg.WGConfig)
			}
		default: // "wg"
			if runtime.GOOS != "linux" {
				s.log.Warn(wgAutoSyncNonLinuxWarning, "platform", runtime.GOOS, "config", cfg.WGConfig)
			}
		}
		s.syncWireGuard("startup")
	}

	s.router = s.buildRouter()
	s.handler = s.rootHandler()
	return s, nil
}

// bootstrap creates the default "general" channel and, when the users table
// is empty, the initial administrator account. There is no other way for an
// account to be created except an admin calling the admin API.
func (s *Server) bootstrap() error {
	now := s.now()
	if err := s.store.ensureChannel(Channel{ID: "general", Name: "general", Description: "全局频道"}, formatTime(now)); err != nil {
		return fmt.Errorf("创建默认频道失败: %w", err)
	}
	n, err := s.store.countUsers()
	if err != nil {
		return fmt.Errorf("统计用户失败: %w", err)
	}
	if n > 0 {
		return nil
	}

	username := strings.TrimSpace(s.cfg.AdminUser)
	if username == "" {
		username = defaultAdminUsername
	}
	if !usernameRe.MatchString(username) {
		return fmt.Errorf("CREW_ADMIN_USER %q 不合法：需匹配 [a-z0-9][a-z0-9._-]{2,31}", username)
	}

	password := s.cfg.AdminPassword
	generated := false
	if password == "" {
		pw, err := generatePassword()
		if err != nil {
			return fmt.Errorf("生成引导管理员密码失败: %w", err)
		}
		password = pw
		generated = true
	}
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("CREW_ADMIN_PASSWORD 过长（bcrypt 最多 72 字节）")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.bcryptCost)
	if err != nil {
		return fmt.Errorf("计算引导管理员密码哈希失败: %w", err)
	}
	admin := userRecord{
		ID:          newID(),
		Username:    username,
		DisplayName: "管理员",
		Role:        "admin",
		CreatedAt:   formatTime(now),
	}
	if err := s.store.createUser(admin, string(hash)); err != nil {
		return fmt.Errorf("创建引导管理员失败: %w", err)
	}
	if generated {
		// The one and only place a password is ever logged. It is printed once
		// so the operator can copy it; set CREW_ADMIN_PASSWORD to avoid this.
		s.log.Warn("已创建引导管理员：以下密码仅打印这一次，请立即保存（也可通过 CREW_ADMIN_PASSWORD 指定）",
			"username", username, "password", password)
	} else {
		s.log.Info("已创建引导管理员", "username", username, "passwordSource", "CREW_ADMIN_PASSWORD")
	}
	return nil
}

// buildRouter registers every HTTP route. Authentication is applied per route.
func (s *Server) buildRouter() *router {
	rt := &router{}

	// --- Public -----------------------------------------------------------
	rt.handle(http.MethodGet, "/healthz", s.handleHealthz)
	rt.handle(http.MethodHead, "/healthz", s.handleHealthz)
	rt.handle(http.MethodPost, "/api/v1/auth/login", s.handleLogin)
	// v2: Ed25519 challenge-response login (both endpoints are unauthenticated;
	// key/login is the only place a challenge is consumed).
	rt.handle(http.MethodPost, "/api/v1/auth/key/challenge", s.handleKeyChallenge)
	rt.handle(http.MethodPost, "/api/v1/auth/key/login", s.handleKeyLogin)
	// There is deliberately no registration endpoint: /register, /signup and
	// /api/v1/auth/register all fall through to the JSON 404 handler.

	// --- Authenticated (any role) ----------------------------------------
	rt.handle(http.MethodGet, "/api/v1/me", s.requireAuth(s.handleMe))
	rt.handle(http.MethodPatch, "/api/v1/me", s.requireAuth(s.handlePatchMe))
	rt.handle(http.MethodPut, "/api/v1/me/public-key", s.requireAuth(s.handlePutMyPublicKey))
	rt.handle(http.MethodGet, "/api/v1/meta", s.requireAuth(s.handleMeta))
	rt.handle(http.MethodPost, "/api/v1/auth/logout", s.requireAuth(s.handleLogout))

	rt.handle(http.MethodGet, "/api/v1/chat/channels", s.requireAuth(s.handleListChannels))
	rt.handle(http.MethodGet, "/api/v1/chat/messages", s.requireAuth(s.handleListMessages))
	rt.handle(http.MethodPost, "/api/v1/chat/messages", s.requireAuth(s.handlePostMessage))

	rt.handle(http.MethodGet, "/api/v1/catalog", s.requireAuth(s.handleListCatalog))
	rt.handle(http.MethodGet, "/api/v1/catalog/:slug", s.requireAuth(s.handleGetCatalog))

	rt.handle(http.MethodGet, "/api/v1/vpn/info", s.requireAuth(s.handleVPNInfo))
	rt.handle(http.MethodPost, "/api/v1/vpn/peers", s.requireAuth(s.handleCreatePeer))
	rt.handle(http.MethodDelete, "/api/v1/vpn/peers/:id", s.requireAuth(s.handleDeletePeer))
	rt.handle(http.MethodGet, "/api/v1/vpn/config", s.requireAuth(s.handleVPNConfig))

	// WebSocket: token comes from ?token=, the bearer.<token> subprotocol or
	// the Authorization header, so authentication happens inside the handler.
	rt.handle(http.MethodGet, "/api/v1/ws", s.handleWS)

	// --- Admin (IP allowlist + admin role) --------------------------------
	rt.handle(http.MethodGet, "/api/v1/admin/users", s.adminRoute(s.handleAdminListUsers))
	rt.handle(http.MethodPost, "/api/v1/admin/users", s.adminRoute(s.handleAdminCreateUser))
	rt.handle(http.MethodPost, "/api/v1/admin/users/:id/disable", s.adminRoute(s.handleAdminDisableUser))
	rt.handle(http.MethodPost, "/api/v1/admin/users/:id/enable", s.adminRoute(s.handleAdminEnableUser))
	rt.handle(http.MethodPost, "/api/v1/admin/users/:id/reset-password", s.adminRoute(s.handleAdminResetPassword))
	rt.handle(http.MethodPost, "/api/v1/admin/users/:id/role", s.adminRoute(s.handleAdminSetRole))
	rt.handle(http.MethodPost, "/api/v1/admin/users/:id/public-key", s.adminRoute(s.handleAdminSetUserPublicKey))

	rt.handle(http.MethodGet, "/api/v1/admin/channels", s.adminRoute(s.handleListChannels))
	rt.handle(http.MethodPost, "/api/v1/admin/channels", s.adminRoute(s.handleAdminCreateChannel))

	rt.handle(http.MethodPost, "/api/v1/admin/catalog", s.adminRoute(s.handleAdminCreateCatalog))
	rt.handle(http.MethodPut, "/api/v1/admin/catalog/:slug", s.adminRoute(s.handleAdminUpdateCatalog))
	rt.handle(http.MethodDelete, "/api/v1/admin/catalog/:slug", s.adminRoute(s.handleAdminDeleteCatalog))

	rt.handle(http.MethodGet, "/api/v1/admin/vpn/peers", s.adminRoute(s.handleAdminListPeers))
	rt.handle(http.MethodPost, "/api/v1/admin/vpn/peers/revoke-all", s.adminRoute(s.handleAdminRevokeAllPeers))
	rt.handle(http.MethodPost, "/api/v1/admin/vpn/peers/:id/revoke", s.adminRoute(s.handleAdminRevokePeer))

	// --- Embedded web SPA --------------------------------------------------
	rt.handle(http.MethodGet, "/", s.handleSPA)
	rt.handle(http.MethodHead, "/", s.handleSPA)
	rt.handle(http.MethodGet, "/index.html", s.handleSPA)
	rt.handle(http.MethodHead, "/index.html", s.handleSPA)
	rt.handle(http.MethodGet, "/admin", s.handleSPA)
	rt.handle(http.MethodHead, "/admin", s.handleSPA)
	rt.handle(http.MethodGet, "/admin/", s.handleSPA)
	rt.handle(http.MethodHead, "/admin/", s.handleSPA)
	rt.handle(http.MethodGet, "/app.js", s.handleWebAsset("app.js"))
	rt.handle(http.MethodHead, "/app.js", s.handleWebAsset("app.js"))
	rt.handle(http.MethodGet, "/style.css", s.handleWebAsset("style.css"))
	rt.handle(http.MethodHead, "/style.css", s.handleWebAsset("style.css"))

	return rt
}

// Handler returns the root HTTP handler (CORS, panic recovery, routing).
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Close shuts down all WebSocket connections and closes the database. It is
// safe to call more than once.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.hub.closeAll()
		s.closeErr = s.store.Close()
	})
	return s.closeErr
}

// Run listens on cfg.Listen and serves until ctx is cancelled, then performs
// a graceful shutdown. The database is not closed here; call Close for that.
func (s *Server) Run(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", s.cfg.Listen, err)
	}
	s.log.Info("crewserver 已启动", "addr", ln.Addr().String(), "version", ServerVersion, "db", s.cfg.DBPath)
	return s.Serve(ctx, ln)
}

// Serve serves HTTP on an existing listener until ctx is cancelled.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	httpSrv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
		// No ReadTimeout/WriteTimeout: they would also apply to hijacked
		// WebSocket connections. WebSocket deadlines are managed in ws.go.
	}
	errCh := make(chan error, 1)
	go func() {
		err := httpSrv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		s.log.Info("收到退出信号，正在优雅关闭")
		// WebSocket connections are hijacked and not tracked by
		// http.Server.Shutdown, so close them explicitly first.
		s.hub.closeAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		shutdownErr := httpSrv.Shutdown(shutdownCtx)
		serveErr := <-errCh
		if shutdownErr != nil {
			return fmt.Errorf("优雅关闭超时: %w", shutdownErr)
		}
		if serveErr != nil {
			return serveErr
		}
		s.log.Info("crewserver 已停止")
		return nil
	}
}
