package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type catalogListResponse struct {
	Games []Game `json:"games"`
}

// handleListCatalog implements GET /api/v1/catalog (any authenticated user).
func (s *Server) handleListCatalog(w http.ResponseWriter, r *http.Request) {
	games, err := s.store.listCatalog()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if games == nil {
		games = []Game{}
	}
	writeJSON(w, http.StatusOK, catalogListResponse{Games: games})
}

// handleGetCatalog implements GET /api/v1/catalog/{slug}.
func (s *Server) handleGetCatalog(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	g, err := s.store.getCatalog(slug)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "catalog_not_found", "清单条目不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// catalogRequest is the admin create/update payload for a catalog entry.
type catalogRequest struct {
	Slug             string `json:"slug"`
	Title            string `json:"title"`
	Description      string `json:"description"`
	LatestVersion    string `json:"latestVersion"`
	PackageSha256    string `json:"packageSha256"`
	ManifestJSON     string `json:"manifestJson"`
	DistributionNote string `json:"distributionNote"`
}

// manifestEnvelope is the subset of a CrewPack manifest the server validates.
type manifestEnvelope struct {
	FormatVersion *int            `json:"formatVersion"`
	GameID        string          `json:"gameId"`
	Title         string          `json:"title"`
	Version       string          `json:"version"`
	Mode          string          `json:"mode"`
	Platform      string          `json:"platform"`
	Launch        *manifestLaunch `json:"launch"`
	Files         json.RawMessage `json:"files"`
}

type manifestLaunch struct {
	Executable string `json:"executable"`
}

type manifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// validateManifest checks the manifest rules from docs/CONTRACT.md 2.3:
// formatVersion==1, mode in {prepared,source}, platform=="win64", non-empty
// gameId/title/version/launch.executable, files is an array whose entries have
// a path under game/ and a 64-hex sha256. Any violation is a 400
// invalid_manifest error. It returns the manifest's gameId.
func validateManifest(raw string) (string, *apiErr) {
	bad := func(reason string) *apiErr {
		return newAPIErr(http.StatusBadRequest, "invalid_manifest", "manifestJson 不合法："+reason)
	}

	var env manifestEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return "", bad("不是合法的 JSON 对象")
	}
	if env.FormatVersion == nil || *env.FormatVersion != 1 {
		return "", bad("formatVersion 必须为 1")
	}
	if env.Mode != "prepared" && env.Mode != "source" {
		return "", bad("mode 必须为 prepared 或 source")
	}
	if env.Platform != "win64" {
		return "", bad("platform 必须为 win64")
	}
	if strings.TrimSpace(env.GameID) == "" {
		return "", bad("gameId 不能为空")
	}
	if strings.TrimSpace(env.Title) == "" {
		return "", bad("title 不能为空")
	}
	if strings.TrimSpace(env.Version) == "" {
		return "", bad("version 不能为空")
	}
	if env.Launch == nil || strings.TrimSpace(env.Launch.Executable) == "" {
		return "", bad("launch.executable 不能为空")
	}

	filesRaw := bytes.TrimSpace(env.Files)
	if len(filesRaw) == 0 || filesRaw[0] != '[' {
		return "", bad("files 必须为数组")
	}
	var files []manifestFile
	if err := json.Unmarshal(filesRaw, &files); err != nil {
		return "", bad("files 的元素必须是包含 path 与 sha256 的对象")
	}
	for i, f := range files {
		if !strings.HasPrefix(f.Path, "game/") {
			return "", bad(fmt.Sprintf("files[%d].path 必须以 game/ 开头", i))
		}
		// Extra path hygiene on top of the contract's prefix rule: manifest
		// paths are forward-slash relative paths with no traversal segments.
		if strings.Contains(f.Path, "\\") {
			return "", bad(fmt.Sprintf("files[%d].path 不能包含反斜杠", i))
		}
		for _, seg := range strings.Split(f.Path, "/") {
			if seg == ".." {
				return "", bad(fmt.Sprintf("files[%d].path 不能包含 .. 路径段", i))
			}
			if seg == "" {
				return "", bad(fmt.Sprintf("files[%d].path 不能包含空路径段", i))
			}
		}
		if !sha256AnyRe.MatchString(f.SHA256) {
			return "", bad(fmt.Sprintf("files[%d].sha256 必须为 64 位十六进制字符串", i))
		}
	}
	return env.GameID, nil
}

// buildCatalogGame validates a catalog request and returns the row to store.
// pathSlug is the {slug} path parameter for PUT requests (empty for POST).
// When a manifest is present the effective slug must equal manifest.gameId,
// and an omitted slug is derived from it.
func (s *Server) buildCatalogGame(req catalogRequest, pathSlug string) (Game, *apiErr) {
	slug := strings.TrimSpace(req.Slug)
	if pathSlug != "" {
		if slug != "" && slug != pathSlug {
			return Game{}, newAPIErr(http.StatusBadRequest, "invalid_request", "请求体中的 slug 与路径中的 slug 不一致")
		}
		slug = pathSlug
	}

	title := strings.TrimSpace(req.Title)
	if title == "" || runeLen(title) > 120 {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_title", "title 长度需为 1..120 个字符")
	}
	description := strings.TrimSpace(req.Description)
	if runeLen(description) > 4000 {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_request", "description 不能超过 4000 个字符")
	}
	latestVersion := strings.TrimSpace(req.LatestVersion)
	if runeLen(latestVersion) > 128 {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_request", "latestVersion 不能超过 128 个字符")
	}
	packageSha := strings.TrimSpace(req.PackageSha256)
	if packageSha != "" && !sha256LowerRe.MatchString(packageSha) {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_package_sha256", "packageSha256 必须为空或 64 位小写十六进制字符串")
	}
	distributionNote := strings.TrimSpace(req.DistributionNote)
	if runeLen(distributionNote) > 2000 {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_request", "distributionNote 不能超过 2000 个字符")
	}

	// manifestJson is stored verbatim (an all-whitespace value counts as absent).
	manifestRaw := req.ManifestJSON
	if strings.TrimSpace(manifestRaw) == "" {
		manifestRaw = ""
	}
	if manifestRaw != "" {
		gameID, ae := validateManifest(manifestRaw)
		if ae != nil {
			return Game{}, ae
		}
		if slug == "" {
			slug = gameID
		}
		if slug != gameID {
			return Game{}, newAPIErr(http.StatusBadRequest, "gameid_mismatch", "slug 必须与 manifest 的 gameId 一致")
		}
	}

	if slug == "" || !slugRe.MatchString(slug) {
		return Game{}, newAPIErr(http.StatusBadRequest, "invalid_slug", "slug 需匹配 [a-z0-9][a-z0-9-]{1,47}")
	}

	return Game{
		Slug:             slug,
		Title:            title,
		Description:      description,
		LatestVersion:    latestVersion,
		PackageSha256:    packageSha,
		ManifestJSON:     manifestRaw,
		DistributionNote: distributionNote,
	}, nil
}

// handleAdminCreateCatalog implements POST /api/v1/admin/catalog.
func (s *Server) handleAdminCreateCatalog(w http.ResponseWriter, r *http.Request) {
	var req catalogRequest
	if ae := decodeJSONBodyLimit(w, r, &req, maxCatalogBodyBytes); ae != nil {
		writeError(w, ae)
		return
	}
	g, ae := s.buildCatalogGame(req, "")
	if ae != nil {
		writeError(w, ae)
		return
	}
	g.UpdatedAt = formatTime(s.now())
	if err := s.store.insertCatalog(g); err != nil {
		if errors.Is(err, errSlugExists) {
			writeError(w, newAPIErr(http.StatusConflict, "slug_exists", "该 slug 的清单条目已存在，请使用 PUT 更新"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

// handleAdminUpdateCatalog implements PUT /api/v1/admin/catalog/{slug}.
func (s *Server) handleAdminUpdateCatalog(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	var req catalogRequest
	if ae := decodeJSONBodyLimit(w, r, &req, maxCatalogBodyBytes); ae != nil {
		writeError(w, ae)
		return
	}
	g, ae := s.buildCatalogGame(req, slug)
	if ae != nil {
		writeError(w, ae)
		return
	}
	g.UpdatedAt = formatTime(s.now())
	if err := s.store.updateCatalog(g); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "catalog_not_found", "清单条目不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

// handleAdminDeleteCatalog implements DELETE /api/v1/admin/catalog/{slug}.
func (s *Server) handleAdminDeleteCatalog(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if err := s.store.deleteCatalog(slug); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, newAPIErr(http.StatusNotFound, "catalog_not_found", "清单条目不存在"))
			return
		}
		s.internalError(w, r, err)
		return
	}
	writeNoContent(w)
}
