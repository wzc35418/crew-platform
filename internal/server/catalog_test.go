package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const testSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// validManifest returns a contract-valid CrewPack manifest. The second file's
// sha256 uses uppercase hex on purpose (both cases are accepted there).
func validManifest(gameID string) string {
	return fmt.Sprintf(`{"formatVersion":1,"gameId":%q,"title":"Demo Game","version":"Build.1","mode":"prepared","platform":"win64","steamAppId":123,"launch":{"executable":"Demo/Demo.exe","workingDir":".","args":[]},"files":[{"path":"game/Demo/Demo.exe","size":10,"sha256":%q},{"path":"game/data.bin","size":20,"sha256":%q}]}`,
		gameID, testSHA, strings.Repeat("AB", 32))
}

// manifestWith unmarshals validManifest, applies mutate and re-encodes it.
func manifestWith(t *testing.T, mutate func(m map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(validManifest("valid-game")), &m); err != nil {
		t.Fatalf("unmarshal valid manifest: %v", err)
	}
	mutate(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	return string(b)
}

func TestCatalogCRUD(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	// Empty catalog serialises as [] (not null).
	empty := e.wantStatus(e.get("/api/v1/catalog", admin), http.StatusOK)
	if got := strings.TrimSpace(empty.text()); got != `{"games":[]}` {
		t.Fatalf("empty catalog body: %s", got)
	}
	e.wantError(e.get("/api/v1/catalog/demo-game", admin), http.StatusNotFound, "catalog_not_found")

	// --- create without manifest (fields are trimmed) ----------------------
	created := e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug":             " demo-game ",
		"title":            " Demo Game ",
		"description":      " 一句话简介 ",
		"latestVersion":    " Build.1 ",
		"packageSha256":    " " + testSHA + " ",
		"manifestJson":     "",
		"distributionNote": " 管理员分发 ",
	}), http.StatusCreated)
	var g Game
	created.decode(t, &g)
	if g.Slug != "demo-game" || g.Title != "Demo Game" || g.Description != "一句话简介" || g.LatestVersion != "Build.1" ||
		g.PackageSha256 != testSHA || g.ManifestJSON != "" || g.DistributionNote != "管理员分发" {
		t.Fatalf("unexpected created game: %+v", g)
	}
	if g.UpdatedAt != formatTime(e.clock.Now()) {
		t.Fatalf("updatedAt: want %q, got %q", formatTime(e.clock.Now()), g.UpdatedAt)
	}
	// Exact key set.
	var raw map[string]any
	created.decode(t, &raw)
	wantKeys := []string{"slug", "title", "description", "latestVersion", "packageSha256", "manifestJson", "distributionNote", "updatedAt"}
	if len(raw) != len(wantKeys) {
		t.Fatalf("game object keys: %v", raw)
	}
	for _, k := range wantKeys {
		if _, ok := raw[k]; !ok {
			t.Fatalf("game object missing %q: %v", k, raw)
		}
	}

	// --- read ---------------------------------------------------------------
	list := e.wantStatus(e.get("/api/v1/catalog", admin), http.StatusOK)
	var games struct {
		Games []Game `json:"games"`
	}
	list.decode(t, &games)
	if len(games.Games) != 1 || games.Games[0] != g {
		t.Fatalf("catalog list mismatch: %s", list.text())
	}
	single := e.wantStatus(e.get("/api/v1/catalog/demo-game", admin), http.StatusOK)
	var g2 Game
	single.decode(t, &g2)
	if g2 != g {
		t.Fatalf("catalog GET mismatch: %+v vs %+v", g2, g)
	}

	// --- duplicate POST -> 409 ----------------------------------------------
	e.wantError(e.post("/api/v1/admin/catalog", admin, map[string]any{"slug": "demo-game", "title": "Again"}), http.StatusConflict, "slug_exists")

	// --- update via PUT ------------------------------------------------------
	e.clock.Advance(time.Minute)
	updatedAt := formatTime(e.clock.Now())
	updated := e.wantStatus(e.put("/api/v1/admin/catalog/demo-game", admin, map[string]any{
		"title":            "Demo Game 2",
		"description":      "新简介",
		"latestVersion":    "Build.2",
		"packageSha256":    "",
		"manifestJson":     "",
		"distributionNote": "新说明",
	}), http.StatusOK)
	var ug Game
	updated.decode(t, &ug)
	if ug.Slug != "demo-game" || ug.Title != "Demo Game 2" || ug.LatestVersion != "Build.2" || ug.PackageSha256 != "" ||
		ug.Description != "新简介" || ug.DistributionNote != "新说明" || ug.UpdatedAt != updatedAt {
		t.Fatalf("unexpected updated game: %+v", ug)
	}
	// A matching body slug is accepted; a conflicting one is rejected.
	e.wantStatus(e.put("/api/v1/admin/catalog/demo-game", admin, map[string]any{"slug": "demo-game", "title": "Demo Game 3"}), http.StatusOK)
	e.wantError(e.put("/api/v1/admin/catalog/demo-game", admin, map[string]any{"slug": "other", "title": "Demo Game 4"}), http.StatusBadRequest, "invalid_request")
	cur := e.wantStatus(e.get("/api/v1/catalog/demo-game", admin), http.StatusOK)
	var curGame Game
	cur.decode(t, &curGame)
	if curGame.Title != "Demo Game 3" {
		t.Fatalf("conflicting PUT changed the row: %+v", curGame)
	}
	// Updating a missing row is a 404 (PUT does not create).
	e.wantError(e.put("/api/v1/admin/catalog/missing-game", admin, map[string]any{"title": "Nope"}), http.StatusNotFound, "catalog_not_found")

	// --- delete ---------------------------------------------------------------
	del := e.wantStatus(e.del("/api/v1/admin/catalog/demo-game", admin), http.StatusNoContent)
	if len(del.Body) != 0 {
		t.Fatalf("204 must not carry a body: %q", del.Body)
	}
	e.wantError(e.get("/api/v1/catalog/demo-game", admin), http.StatusNotFound, "catalog_not_found")
	e.wantError(e.del("/api/v1/admin/catalog/demo-game", admin), http.StatusNotFound, "catalog_not_found")
	after := e.wantStatus(e.get("/api/v1/catalog", admin), http.StatusOK)
	if got := strings.TrimSpace(after.text()); got != `{"games":[]}` {
		t.Fatalf("catalog should be empty after delete: %s", got)
	}
}

func TestCatalogManifestFlow(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	// POST with manifest and empty slug -> slug derived from manifest.gameId.
	pretty := "{\n  \"formatVersion\": 1,\n  \"gameId\": \"meltdown-crew\",\n  \"title\": \"Meltdown Crew\",\n  \"version\": \"Build.27416116\",\n  \"mode\": \"prepared\",\n  \"platform\": \"win64\",\n  \"launch\": { \"executable\": \"MeltdownCrew/Binaries/Win64/MeltdownCrew-Win64-Shipping.exe\" },\n  \"files\": [ { \"path\": \"game/MeltdownCrew.exe\", \"sha256\": \"" + testSHA + "\" } ]\n}"
	created := e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug":             "",
		"title":            "Meltdown Crew",
		"latestVersion":    "Build.27416116",
		"packageSha256":    testSHA,
		"manifestJson":     pretty,
		"description":      "",
		"distributionNote": "",
	}), http.StatusCreated)
	var g Game
	created.decode(t, &g)
	if g.Slug != "meltdown-crew" {
		t.Fatalf("slug should be derived from manifest.gameId, got %q", g.Slug)
	}
	// manifestJson is stored and returned verbatim (whitespace preserved).
	if g.ManifestJSON != pretty {
		t.Fatalf("manifestJson was not stored verbatim:\nwant %q\ngot  %q", pretty, g.ManifestJSON)
	}
	got := e.wantStatus(e.get("/api/v1/catalog/meltdown-crew", admin), http.StatusOK)
	var gg Game
	got.decode(t, &gg)
	if gg.ManifestJSON != pretty {
		t.Fatalf("manifestJson was not returned verbatim")
	}

	// POST with slug == gameId works.
	e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "same-id", "title": "Same", "manifestJson": validManifest("same-id"),
	}), http.StatusCreated)
	// Same manifest again with an explicit slug still has the same slug -> conflict.
	e.wantError(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "same-id", "title": "Same", "manifestJson": validManifest("same-id"),
	}), http.StatusConflict, "slug_exists")

	// Mismatched slug -> gameid_mismatch (POST and PUT paths).
	e.wantError(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "other-slug", "title": "Mismatch", "manifestJson": validManifest("some-game"),
	}), http.StatusBadRequest, "gameid_mismatch")
	e.wantError(e.put("/api/v1/admin/catalog/meltdown-crew", admin, map[string]any{
		"title": "Meltdown Crew", "manifestJson": validManifest("different-game"),
	}), http.StatusBadRequest, "gameid_mismatch")

	// PUT with a matching manifest updates the entry.
	updatedManifest := validManifest("meltdown-crew")
	upd := e.wantStatus(e.put("/api/v1/admin/catalog/meltdown-crew", admin, map[string]any{
		"title": "Meltdown Crew", "latestVersion": "Build.2", "manifestJson": updatedManifest,
	}), http.StatusOK)
	var ug Game
	upd.decode(t, &ug)
	if ug.ManifestJSON != updatedManifest || ug.LatestVersion != "Build.2" {
		t.Fatalf("PUT with manifest failed: %+v", ug)
	}

	// A manifest whose gameId is not a valid slug fails slug validation.
	e.wantError(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "", "title": "Bad", "manifestJson": validManifest("Bad_ID"),
	}), http.StatusBadRequest, "invalid_slug")

	// A manifest with an empty files array is still "an array" (valid).
	e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "empty-files", "title": "Empty Files", "manifestJson": manifestWith(t, func(m map[string]any) {
			m["gameId"] = "empty-files"
			m["files"] = []any{}
		}),
	}), http.StatusCreated)

	// Members can read catalog entries including manifestJson.
	_, bobTok := e.createMember(admin, "bob", "Bob")
	read := e.wantStatus(e.get("/api/v1/catalog/meltdown-crew", bobTok), http.StatusOK)
	var rg Game
	read.decode(t, &rg)
	if rg.ManifestJSON != updatedManifest {
		t.Fatalf("member could not read manifestJson")
	}
}

func TestCatalogManifestValidation(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	const sha = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	file := func(path, hash string) map[string]any { return map[string]any{"path": path, "sha256": hash} }

	cases := []struct {
		name     string
		manifest string
	}{
		{"not json", `{not json`},
		{"truncated", validManifest("valid-game")[:len(validManifest("valid-game"))-1]},
		{"trailing garbage", validManifest("valid-game") + " trailing"},
		{"empty object", `{}`},
		{"json array", `[]`},
		{"json string", `"manifest"`},
		{"json null", `null`},
		{"formatVersion missing", manifestWith(t, func(m map[string]any) { delete(m, "formatVersion") })},
		{"formatVersion 2", manifestWith(t, func(m map[string]any) { m["formatVersion"] = 2 })},
		{"formatVersion 0", manifestWith(t, func(m map[string]any) { m["formatVersion"] = 0 })},
		{"formatVersion string", manifestWith(t, func(m map[string]any) { m["formatVersion"] = "1" })},
		{"formatVersion float", manifestWith(t, func(m map[string]any) { m["formatVersion"] = 1.5 })},
		{"mode weird", manifestWith(t, func(m map[string]any) { m["mode"] = "weird" })},
		{"mode missing", manifestWith(t, func(m map[string]any) { delete(m, "mode") })},
		{"mode wrong case", manifestWith(t, func(m map[string]any) { m["mode"] = "Prepared" })},
		{"platform linux", manifestWith(t, func(m map[string]any) { m["platform"] = "linux" })},
		{"platform missing", manifestWith(t, func(m map[string]any) { delete(m, "platform") })},
		{"gameId missing", manifestWith(t, func(m map[string]any) { delete(m, "gameId") })},
		{"gameId empty", manifestWith(t, func(m map[string]any) { m["gameId"] = "" })},
		{"gameId whitespace", manifestWith(t, func(m map[string]any) { m["gameId"] = "   " })},
		{"gameId wrong type", manifestWith(t, func(m map[string]any) { m["gameId"] = 5 })},
		{"title missing", manifestWith(t, func(m map[string]any) { delete(m, "title") })},
		{"title empty", manifestWith(t, func(m map[string]any) { m["title"] = "" })},
		{"title wrong type", manifestWith(t, func(m map[string]any) { m["title"] = []string{"x"} })},
		{"version missing", manifestWith(t, func(m map[string]any) { delete(m, "version") })},
		{"version empty", manifestWith(t, func(m map[string]any) { m["version"] = "" })},
		{"launch missing", manifestWith(t, func(m map[string]any) { delete(m, "launch") })},
		{"launch null", manifestWith(t, func(m map[string]any) { m["launch"] = nil })},
		{"launch executable missing", manifestWith(t, func(m map[string]any) { m["launch"] = map[string]any{} })},
		{"launch executable empty", manifestWith(t, func(m map[string]any) { m["launch"] = map[string]any{"executable": ""} })},
		{"launch executable whitespace", manifestWith(t, func(m map[string]any) { m["launch"] = map[string]any{"executable": "  "} })},
		{"launch wrong type", manifestWith(t, func(m map[string]any) { m["launch"] = "Demo.exe" })},
		{"files missing", manifestWith(t, func(m map[string]any) { delete(m, "files") })},
		{"files null", manifestWith(t, func(m map[string]any) { m["files"] = nil })},
		{"files string", manifestWith(t, func(m map[string]any) { m["files"] = "game/a" })},
		{"files object", manifestWith(t, func(m map[string]any) { m["files"] = map[string]any{"path": "game/a"} })},
		{"files number element", manifestWith(t, func(m map[string]any) { m["files"] = []any{123} })},
		{"files string element", manifestWith(t, func(m map[string]any) { m["files"] = []any{"game/a"} })},
		{"file path empty", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("", sha)} })},
		{"file path missing", manifestWith(t, func(m map[string]any) { m["files"] = []any{map[string]any{"sha256": sha}} })},
		{"file path not under game", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("Demo/Demo.exe", sha)} })},
		{"file path game prefix without slash", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("gamex/Demo.exe", sha)} })},
		{"file path traversal", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/../secret", sha)} })},
		{"file path nested traversal", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a/../../b", sha)} })},
		{"file path backslash", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game\\a.exe", sha)} })},
		{"file path double slash", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game//a.exe", sha)} })},
		{"file path trailing slash", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/dir/", sha)} })},
		{"file sha missing", manifestWith(t, func(m map[string]any) { m["files"] = []any{map[string]any{"path": "game/a"}} })},
		{"file sha short", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a", "abc")} })},
		{"file sha 63 chars", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a", strings.Repeat("a", 63))} })},
		{"file sha 65 chars", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a", strings.Repeat("a", 65))} })},
		{"file sha non hex", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a", strings.Repeat("g", 64))} })},
		{"file sha with space", manifestWith(t, func(m map[string]any) { m["files"] = []any{file("game/a", " "+strings.Repeat("a", 63))} })},
		{"file sha wrong type", manifestWith(t, func(m map[string]any) { m["files"] = []any{map[string]any{"path": "game/a", "sha256": 123}} })},
		{"second file invalid", manifestWith(t, func(m map[string]any) {
			m["files"] = []any{file("game/ok.bin", sha), file("bad/path.bin", sha)}
		})},
	}
	for _, c := range cases {
		r := e.post("/api/v1/admin/catalog", admin, map[string]any{
			"slug": "valid-game", "title": "Valid", "manifestJson": c.manifest,
		})
		if r.Status != http.StatusBadRequest {
			t.Fatalf("manifest case %q: want 400, got %s", c.name, r)
		}
		var eb errorBody
		if err := json.Unmarshal(r.Body, &eb); err != nil || eb.Error != "invalid_manifest" || strings.TrimSpace(eb.Message) == "" {
			t.Fatalf("manifest case %q: want invalid_manifest, got %s", c.name, r)
		}
		e.requireErrorKeys(r)
	}

	// Sanity: the unmutated manifest is accepted (proves the cases above are
	// actually validating something).
	e.wantStatus(e.post("/api/v1/admin/catalog", admin, map[string]any{
		"slug": "valid-game", "title": "Valid", "manifestJson": validManifest("valid-game"),
	}), http.StatusCreated)

	// Corrupt manifests are also rejected on PUT and leave the row untouched.
	e.wantError(e.put("/api/v1/admin/catalog/valid-game", admin, map[string]any{
		"title": "X", "manifestJson": `{"formatVersion":1}`,
	}), http.StatusBadRequest, "invalid_manifest")
	row := e.wantStatus(e.get("/api/v1/catalog/valid-game", admin), http.StatusOK)
	var g Game
	row.decode(t, &g)
	if g.Title != "Valid" || g.ManifestJSON != validManifest("valid-game") {
		t.Fatalf("failed PUT modified the row: %+v", g)
	}
}

func TestCatalogFieldValidation(t *testing.T) {
	e := newTestEnv(t)
	admin := e.adminToken()

	post := func(payload map[string]any) httpResult {
		return e.post("/api/v1/admin/catalog", admin, payload)
	}

	// --- packageSha256: empty or 64 lowercase hex ---------------------------
	for _, bad := range []string{"A", strings.Repeat("A", 64), strings.Repeat("a", 63), strings.Repeat("a", 65), strings.Repeat("g", 64), "0x" + strings.Repeat("a", 62)} {
		e.wantError(post(map[string]any{"slug": "sha-test", "title": "T", "packageSha256": bad}), http.StatusBadRequest, "invalid_package_sha256")
	}
	e.wantStatus(post(map[string]any{"slug": "sha-ok", "title": "T", "packageSha256": strings.Repeat("a", 64)}), http.StatusCreated)
	e.wantStatus(post(map[string]any{"slug": "sha-empty", "title": "T", "packageSha256": ""}), http.StatusCreated)

	// --- title ---------------------------------------------------------------
	for _, bad := range []string{"", "   ", strings.Repeat("长", 121)} {
		e.wantError(post(map[string]any{"slug": "title-test", "title": bad}), http.StatusBadRequest, "invalid_title")
	}
	e.wantStatus(post(map[string]any{"slug": "title-120", "title": strings.Repeat("长", 120)}), http.StatusCreated)

	// --- slug ----------------------------------------------------------------
	for _, bad := range []string{"a", "A", "Ab", "-ab", "_ab", "a_b", "a.b", "a b", strings.Repeat("a", 49)} {
		e.wantError(post(map[string]any{"slug": bad, "title": "T"}), http.StatusBadRequest, "invalid_slug")
	}
	e.wantStatus(post(map[string]any{"slug": "ab", "title": "T"}), http.StatusCreated) // 2 chars
	e.wantStatus(post(map[string]any{"slug": strings.Repeat("a", 48), "title": "T"}), http.StatusCreated)
	e.wantStatus(post(map[string]any{"slug": "a-b-c-1", "title": "T"}), http.StatusCreated)

	// --- slug is required when there is no manifest --------------------------
	e.wantError(post(map[string]any{"title": "No slug"}), http.StatusBadRequest, "invalid_slug")

	// --- optional text length limits -----------------------------------------
	e.wantError(post(map[string]any{"slug": "long-desc", "title": "T", "description": strings.Repeat("d", 4001)}), http.StatusBadRequest, "invalid_request")
	e.wantError(post(map[string]any{"slug": "long-ver", "title": "T", "latestVersion": strings.Repeat("v", 129)}), http.StatusBadRequest, "invalid_request")
	e.wantError(post(map[string]any{"slug": "long-note", "title": "T", "distributionNote": strings.Repeat("n", 2001)}), http.StatusBadRequest, "invalid_request")
	e.wantStatus(post(map[string]any{"slug": "max-desc", "title": "T", "description": strings.Repeat("d", 4000)}), http.StatusCreated)
	e.wantStatus(post(map[string]any{"slug": "max-ver", "title": "T", "latestVersion": strings.Repeat("v", 128)}), http.StatusCreated)
	e.wantStatus(post(map[string]any{"slug": "max-note", "title": "T", "distributionNote": strings.Repeat("n", 2000)}), http.StatusCreated)

	// --- malformed JSON / wrong types -----------------------------------------
	e.wantError(e.post("/api/v1/admin/catalog", admin, "{not json"), http.StatusBadRequest, "invalid_request")
	e.wantError(e.post("/api/v1/admin/catalog", admin, map[string]any{"slug": 5, "title": "T"}), http.StatusBadRequest, "invalid_request")
	e.wantError(post(map[string]any{"slug": "no-title"}), http.StatusBadRequest, "invalid_title")

	// All failed attempts above must not have created entries with those slugs.
	for _, slug := range []string{"sha-test", "title-test", "a", "long-desc", "long-ver", "long-note", "no-title"} {
		e.wantError(e.get("/api/v1/catalog/"+slug, admin), http.StatusNotFound, "catalog_not_found")
	}
}
