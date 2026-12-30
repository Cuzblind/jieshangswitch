package clientruntime

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func buildTestSkillZipBytes(t *testing.T, slug, markdown string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(slug + "/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(markdown)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestDesktopRemoteSkillsCatalogAndInstall(t *testing.T) {
	home := t.TempDir()
	// homeDir prefers the explicit override even when HOME is a fixture.
	t.Setenv("RELAY_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	zipBytes, zipSHA := buildTestSkillZipBytes(t, "lit-review", "---\nname: lit-review\ndescription: Systematic literature review helper\n---\n# Literature Review\n")
	var lastAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastAuth.Store(r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/install/skills":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"categories": []map[string]string{{"id": "literature", "label": "文献调研"}},
					"items": []map[string]any{
						{
							"id":                  1,
							"slug":                "lit-review",
							"title":               "系统文献综述",
							"category":            "literature",
							"tier":                "free",
							"summary":             "自动归纳检索结果",
							"supported_agents":    []string{"claude", "codex"},
							"install_command":     "npx skills add lab/lit-review",
							"has_install_command": true,
							"has_zip":             true,
							"zip_size_bytes":      len(zipBytes),
							"zip_sha256":          zipSHA,
							"unlocked":            true,
						},
					},
					"entitlement": map[string]any{
						"authenticated":    true,
						"paid_fen":         5000,
						"threshold_fen":    3000,
						"is_team_member":   false,
						"premium_unlocked": true,
					},
				},
			})
		case "/api/install/skills/lit-review/download":
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("X-Content-SHA256", zipSHA)
			_, _ = w.Write(zipBytes)
		case "/api/install/skills/bad-sha/download":
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("X-Content-SHA256", "0000000000000000000000000000000000000000000000000000000000000000")
			_, _ = w.Write(zipBytes)
		case "/api/install/skills/locked-pro/download":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": false,
				"code":    "SKILL_PREMIUM_LOCKED",
				"message": "需要解锁",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	env := baseEnv()
	env.Origin = srv.URL
	env.Web = srv.URL
	env.HTTP = srv.Client()
	env.Configured = func(agent, origin string) (string, bool) {
		if agent == "claude" && origin == srv.URL {
			return "sk-test-desktop-key", true
		}
		return "", false
	}

	app := NewDesktop(env, "test")

	// 1. Load remote catalog via DesktopAction.
	if err := app.DesktopAction(DesktopRequest{Action: "skills-catalog-load", Agent: "claude"}); err != nil {
		t.Fatalf("skills-catalog-load failed: %v", err)
	}
	if lastAuth := lastAuth.Load(); lastAuth != "Bearer sk-test-desktop-key" {
		t.Fatalf("unexpected auth header: %q", lastAuth)
	}
	st := app.DesktopState()
	if st.SkillCatalog == nil || len(st.SkillCatalog.Items) != 1 || st.SkillCatalog.Items[0].Slug != "lit-review" {
		t.Fatalf("expected 1 remote skill in state, got %+v", st.SkillCatalog)
	}

	// 2. Reject invalid slug traversal.
	if err := app.DesktopAction(DesktopRequest{Action: "skill-install-remote", Agent: "claude", SkillDir: "../evil"}); err == nil {
		t.Fatal("expected error for invalid slug")
	}

	// 3. Reject SHA-256 mismatch.
	if err := app.DesktopAction(DesktopRequest{Action: "skill-install-remote", Agent: "claude", SkillDir: "bad-sha"}); err == nil {
		t.Fatal("expected error for sha256 mismatch")
	}

	// 4. Surface locked 403 clearly.
	if err := app.DesktopAction(DesktopRequest{Action: "skill-install-remote", Agent: "claude", SkillDir: "locked-pro"}); err == nil {
		t.Fatal("expected error for locked skill")
	}

	// 5. Full install into temp HOME and verify enabled in ~/.claude/skills/lit-review/SKILL.md.
	if err := app.DesktopAction(DesktopRequest{Action: "skill-install-remote", Agent: "claude", SkillDir: "lit-review"}); err != nil {
		t.Fatalf("skill-install-remote failed: %v", err)
	}
	installedMD := filepath.Join(home, ".claude", "skills", "lit-review", "SKILL.md")
	if _, err := os.Stat(installedMD); err != nil {
		t.Fatalf("expected installed SKILL.md at %s: %v", installedMD, err)
	}
	st = app.DesktopState()
	if st.View.Notice == "" {
		t.Fatal("expected success notice after remote skill install")
	}
	found := false
	for _, s := range st.Skills["claude"] {
		if s.Dir == "lit-review" && s.Enabled && s.Managed {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected lit-review in managed enabled claude skills, got %+v", st.Skills["claude"])
	}

	// 6. Root-level SKILL.md zip installed via preferred slug uses slug dir (never temp filename) and blocks duplicates.
	var rootBuf bytes.Buffer
	rzw := zip.NewWriter(&rootBuf)
	rw, err := rzw.Create("SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rw.Write([]byte("---\nname: Root Skill\ndescription: root level skill\n---\n")); err != nil {
		t.Fatal(err)
	}
	if err := rzw.Close(); err != nil {
		t.Fatal(err)
	}
	rootZipPath := filepath.Join(t.TempDir(), "jieshangai-skill-random999.zip")
	if err := os.WriteFile(rootZipPath, rootBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := ImportSkillZipWithName("claude", rootZipPath, "root-skill-slug")
	if err != nil {
		t.Fatalf("ImportSkillZipWithName failed: %v", err)
	}
	foundRoot := false
	for _, s := range list {
		if s.Dir == "root-skill-slug" {
			foundRoot = true
		}
	}
	if !foundRoot {
		t.Fatalf("expected root-skill-slug dir, got %+v", list)
	}
	if _, err := ImportSkillZipWithName("claude", rootZipPath, "root-skill-slug"); err == nil {
		t.Fatal("expected duplicate install of same slug to fail")
	}

	// 7. Connection invalidation clears cached skill catalog.
	app.connectionMu.Lock()
	app.invalidateConnectionData()
	app.connectionMu.Unlock()
	if app.DesktopState().SkillCatalog != nil {
		t.Fatal("expected skillCatalog cleared on invalidateConnectionData")
	}
}

func TestRemoteCatalogAndRechargeFollowSelectedAccount(t *testing.T) {
	var calls atomic.Int32
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/install/skills":
			calls.Add(1)
			w.Write([]byte(`{"success":true,"data":{"agent":"claude","accountAgent":"claude","items":[]}}`))
		case "/api/install/balance":
			if r.Header.Get("Authorization") == "Bearer codex-user" {
				w.Write([]byte(`{"success":true,"data":{"account_label":"a***","workspace":{"kind":"personal","label":"个人"},"balance_cny":12}}`))
			} else {
				w.Write([]byte(`{"success":true,"data":{"account_label":"b***","workspace":{"kind":"team","label":"工作室","team_id":4},"balance_cny":15}}`))
			}
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer gw.Close()
	a, _ := testDesktopApp(t, gw)
	a.env.Configured = func(agent, _ string) (string, bool) { return agent + "-user", true }
	a.env.FindCLI = func(string) bool { return true }
	var opened []string
	a.env.Open = func(url string) error { opened = append(opened, url); return nil }
	a.refreshStatus(true)
	// The scanner receives Claude, then Codex. Goroutine scheduling is reversed.
	first := a.reserveDesktopRequest(DesktopRequest{Action: "skills-catalog-load", Agent: "claude"})
	last := a.reserveDesktopRequest(DesktopRequest{Action: "skills-catalog-load", Agent: "codex"})
	for _, req := range []DesktopRequest{last, first} {
		if err := a.DesktopAction(req); err != nil {
			t.Fatal(err)
		}
	}
	cat := a.DesktopState().SkillCatalog
	if calls.Load() != 1 || cat == nil || cat.Agent != "codex" || cat.AccountAgent != "codex" {
		t.Fatal("wrong skill catalog or repeated read")
	}
	if err := a.DesktopAction(DesktopRequest{Action: "recharge", Agent: "codex"}); err != nil {
		t.Fatal(err)
	}
	if err := a.DesktopAction(DesktopRequest{Action: "recharge"}); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || opened[0] != a.web()+"/account" || opened[1] != a.web()+"/team" {
		t.Fatal("wrong billing page")
	}
	a.env.Configured = func(agent, _ string) (string, bool) { return "new-key", true }
	if a.DesktopAction(DesktopRequest{Action: "recharge", Agent: "codex"}) == nil || len(opened) != 2 {
		t.Fatal("opened stale account")
	}
}

func TestRemoteSkillInstallVerifiesCatalogAndHeaderDigests(t *testing.T) {
	data, actual := buildTestSkillZipBytes(t, "sample", "body")
	bad := strings.Repeat("0", 64)
	for _, tc := range []struct {
		name, catalogSHA, headerSHA, wantError string
		agents                                 []string
		loadFirst                              bool
		noDownload                             bool
	}{
		{name: "catalog only success", catalogSHA: strings.ToUpper(actual)},
		{name: "catalog only mismatch", catalogSHA: bad, wantError: "SHA-256"},
		{name: "header cannot override catalog", catalogSHA: bad, headerSHA: actual, wantError: "SHA-256", loadFirst: true},
		{name: "catalog cannot override header", catalogSHA: actual, headerSHA: bad, wantError: "SHA-256"},
		{name: "header only mismatch", headerSHA: bad, wantError: "SHA-256"},
		{name: "legacy no metadata"},
		{name: "selected assistant supported", agents: []string{" CLAUDE "}, headerSHA: actual},
		{name: "selected assistant unsupported", agents: []string{"codex"}, wantError: "不支持", noDownload: true, loadFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			var downloads atomic.Int32
			var catalogReads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/install/skills":
					catalogReads.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": RemoteSkillsCatalog{
						Items: []RemoteSkillItem{{
							Slug: "sample", ZipSHA256: tc.catalogSHA, SupportedAgents: tc.agents, HasZip: true,
						}},
					}})
				case "/api/install/skills/sample/download":
					downloads.Add(1)
					if tc.headerSHA != "" {
						w.Header().Set("X-Content-SHA256", tc.headerSHA)
					}
					_, _ = w.Write(data)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			env := baseEnv()
			env.Origin, env.HTTP = srv.URL, srv.Client()
			env.Configured = func(agent, origin string) (string, bool) {
				if agent == "codex" && origin == srv.URL {
					return "test-token", true
				}
				return "", false
			}
			a := NewDesktop(env, "test")
			if tc.loadFirst {
				if err := a.DesktopAction(DesktopRequest{Action: "skills-catalog-load", Agent: "claude"}); err != nil {
					t.Fatal(err)
				}
			}
			list, err := a.installRemoteSkill("claude", "sample")
			agentDir, _ := skillAgentDir("claude")
			dest := filepath.Join(agentDir, "sample")
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("got %v, want error containing %q", err, tc.wantError)
				}
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("failed install left a live skill: %v", err)
				}
			} else {
				if s, _ := skillByDir(list, "sample"); err != nil || !s.Enabled || s.Source != skillSourceRemote {
					t.Fatalf("remote install = %+v, %v", s, err)
				}
				assertRuntimeFile(t, filepath.Join(dest, skillMarker), skillInstalled+"\n")
				if err := clearSkills(); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("restore left the app-installed skill: %v", err)
				}
			}
			if got := downloads.Load(); (tc.noDownload && got != 0) || (!tc.noDownload && got != 1) {
				t.Fatalf("unexpected download count: %d", got)
			}
			if got := catalogReads.Load(); got != 1 {
				t.Fatalf("expected exactly one catalog read, got %d", got)
			}
		})
	}
}
