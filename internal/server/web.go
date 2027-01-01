package server

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/steamlike/crew-platform/server/web"
)

// webAsset is one embedded static file.
type webAsset struct {
	content     []byte
	contentType string
}

// loadWebAssets reads the embedded SPA files once at startup. The UI has no
// build step: index.html, app.js and style.css are served as-is from the
// binary.
func loadWebAssets() (map[string]webAsset, error) {
	files := []struct {
		name        string
		contentType string
	}{
		{"index.html", "text/html; charset=utf-8"},
		{"app.js", "text/javascript; charset=utf-8"},
		{"style.css", "text/css; charset=utf-8"},
	}
	assets := make(map[string]webAsset, len(files))
	for _, f := range files {
		data, err := web.Assets.ReadFile(f.name)
		if err != nil {
			return nil, fmt.Errorf("读取嵌入的 Web 资源 %s 失败: %w", f.name, err)
		}
		assets[f.name] = webAsset{content: data, contentType: f.contentType}
	}
	return assets, nil
}

// isAdminWebPath reports whether a path is part of the /admin* web surface
// that CREW_ADMIN_ALLOW_CIDRS restricts.
func isAdminWebPath(path string) bool {
	return path == "/admin" || strings.HasPrefix(path, "/admin/")
}

// handleSPA serves the single-page application for "/", "/index.html",
// "/admin" and "/admin/". The frontend decides whether to show the admin view
// based on the logged-in role; /admin is additionally gated by the optional
// admin CIDR allowlist.
func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if isAdminWebPath(r.URL.Path) && !s.ipAllowed(s.clientIP(r)) {
		http.Error(w, "Forbidden: source IP is not in CREW_ADMIN_ALLOW_CIDRS", http.StatusForbidden)
		return
	}
	s.serveWebAsset(w, r, "index.html")
}

// handleWebAsset returns a handler serving one embedded static asset.
func (s *Server) handleWebAsset(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveWebAsset(w, r, name)
	}
}

// serveWebAsset writes an embedded asset with no-cache and basic security
// headers (nosniff, frame deny, no referrer, restrictive CSP).
func (s *Server) serveWebAsset(w http.ResponseWriter, r *http.Request, name string) {
	asset, ok := s.webAssets[name]
	if !ok {
		writeError(w, errRouteNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", asset.contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(asset.content)
	}
}
