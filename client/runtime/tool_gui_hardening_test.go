package clientruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	codexPublisher  = "CN=50BDFD77-8903-4850-9FFE-6E8522F64D5B"
	claudePublisher = `CN="Anthropic, PBC", O="Anthropic, PBC", L=San Francisco, S=California, C=US, SERIALNUMBER=4860621, OID.2.5.4.15=Private Organization, OID.1.3.6.1.4.1.311.60.2.1.2=Delaware, OID.1.3.6.1.4.1.311.60.2.1.3=US`
)

// A package shaped like the real Codex MSIX: thousands of entries, so reading
// the central directory piecemeal would trip the mirror's 429 rate limit.
func remoteMSIX(t *testing.T, name, publisher, version string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("AppxManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	escaped := strings.ReplaceAll(publisher, `"`, "&quot;")
	_, _ = fmt.Fprintf(f, `<Package><Identity Name="%s" Publisher="%s" Version="%s" ProcessorArchitecture="x64" /></Package>`, name, escaped, version)
	for i := 0; i < 3700; i++ {
		entry, err := z.Create(fmt.Sprintf("app/resources/file-%05d.bin", i))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = entry.Write([]byte("x"))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func rangeServer(t *testing.T, body []byte, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests != nil {
			requests.Add(1)
		}
		http.ServeContent(w, r, "app.msix", time.Time{}, bytes.NewReader(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testDownloader(srv *httptest.Server) *toolDownloader {
	return &toolDownloader{client: srv.Client(), allow: func(string) bool { return true }}
}

// Windows GUI sources carry no version, so LatestGUI stayed empty and desktop
// updates were neither offered nor installed.
func TestRemoteMSIXVersionReadsManifestWithFewRequests(t *testing.T) {
	var requests atomic.Int32
	srv := rangeServer(t, remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.1027.3384.0"), &requests)
	got, err := testDownloader(srv).remoteMSIXVersion(context.Background(), srv.URL, "codex", "amd64")
	if err != nil || got != "26.1027.3384.0" {
		t.Fatalf("version %q err %v", got, err)
	}
	if n := requests.Load(); n > 6 {
		t.Fatalf("used %d requests; a rate-limited mirror answers 429", n)
	}
}

func TestRemoteMSIXVersionRejectsForeignPackage(t *testing.T) {
	srv := rangeServer(t, remoteMSIX(t, "OpenAI.Codex", "CN=OpenAI Lookalike", "99.0.0.0"), nil)
	if v, err := testDownloader(srv).remoteMSIXVersion(context.Background(), srv.URL, "codex", "amd64"); err == nil {
		t.Fatalf("foreign package offered as update %q", v)
	}
}

func TestRemoteMSIXVersionFallsBackToNextSource(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer down.Close()
	good := rangeServer(t, remoteMSIX(t, "Claude", claudePublisher, "4.29.0.0"), nil)
	got, err := testDownloader(good).firstRemoteMSIXVersion(context.Background(), []string{down.URL, good.URL}, "claude", "amd64", guiInfo{PackageName: "Claude", Publisher: claudePublisher})
	if err != nil || got != "4.29.0.0" {
		t.Fatalf("version %q err %v", got, err)
	}
}

func TestMSIXPublisherMustMatchExactly(t *testing.T) {
	for _, tc := range []struct{ publisher, agent string }{
		{claudePublisher, "claude"},
		{"CN=0ED83B57-1FA9-465C-98F8-41F190D0DF7F", "claude"},
		{codexPublisher, "codex"},
	} {
		if !msixPublisherAllowed(tc.publisher, tc.agent) {
			t.Errorf("official publisher rejected: %s", tc.publisher)
		}
	}
	for _, tc := range []struct{ publisher, agent string }{
		{"CN=Not Anthropic Ltd", "claude"},
		{`CN="Anthropic, PBC"`, "claude"},
		{"CN=OpenAI Lookalike", "codex"},
		{claudePublisher, "codex"},
	} {
		if msixPublisherAllowed(tc.publisher, tc.agent) {
			t.Errorf("lookalike publisher accepted: %s", tc.publisher)
		}
	}
}

func TestRemoteMSIXVersionSkipsStalePrimaryMirror(t *testing.T) {
	old := rangeServer(t, remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.100.0.1"), nil)
	next := rangeServer(t, remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.101.0.1"), nil)
	channel := guiInfo{PackageName: "OpenAI.Codex", Publisher: codexPublisher, Version: "26.100.0.1"}
	got, err := testDownloader(next).firstRemoteMSIXVersion(t.Context(), []string{old.URL, next.URL}, "codex", "amd64", channel)
	if err != nil || got != "26.101.0.1" {
		t.Fatalf("got %q err %v", got, err)
	}
}

func TestRemoteMSIXDropsStaleValidator(t *testing.T) {
	body := remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.100.0.1")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("ETag", `"strong"`)
		case 2:
			w.Header().Set("ETag", `W/"weak"`)
		default:
			if r.Header.Get("If-None-Match") != "" {
				t.Error("reused an obsolete validator")
			}
		}
		http.ServeContent(w, r, "app.msix", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	d := testDownloader(srv)
	for range 3 {
		if _, err := d.remoteMSIXVersion(t.Context(), srv.URL, "codex", "amd64"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRemoteMSIXRejectsChangedManifestRange(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("AppxManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(f, `<Package><Identity Name="OpenAI.Codex" Publisher="%s" Version="26.101.0.1" ProcessorArchitecture="x64" /></Package>`, codexPublisher)
	f, err = z.CreateHeader(&zip.FileHeader{Name: "app/padding", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(make([]byte, msixTailBytes+100)); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"first"`)
		if !strings.HasPrefix(r.Header.Get("Range"), "bytes=-") {
			if r.Header.Get("If-Range") != `"first"` {
				t.Error("missing strong If-Range")
			}
			w.Header().Set("ETag", `"second"`)
			// Simulate a mirror that serves a different 206 despite If-Range.
			r.Header.Del("If-Range")
			changed.Store(true)
		}
		http.ServeContent(w, r, "app.msix", time.Time{}, bytes.NewReader(b.Bytes()))
	}))
	defer srv.Close()
	d := testDownloader(srv)
	if got, err := d.remoteMSIXVersion(t.Context(), srv.URL, "codex", "amd64"); !changed.Load() || err == nil || got != "" || len(d.versions) != 0 {
		t.Fatal("mixed two different packages or cached an unverified version", got, err)
	}
}

// One unreachable Store must not cost each desktop app its own long wait.
func TestStoreOutageIsSharedBetweenApps(t *testing.T) {
	m := newToolManager()
	m.root = t.TempDir()
	m.storeUnavailable = map[string]time.Time{}
	m.markStoreUnavailable("claude")
	if !m.storeUnavailableFor("codex") {
		t.Fatal("Codex would wait on a Store that Claude just found unavailable")
	}
	m.clearStoreUnavailable("codex")
	if m.storeUnavailableFor("claude") {
		t.Fatal("a working Store stayed marked unavailable")
	}
}

func TestStoreLocalFailureDoesNotBlockOtherAppOrSurviveRestart(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	for _, code := range []string{"", "installation", "access", "storage", "cancelled", "in-use", "policy"} {
		m.recordStoreResult("claude", code, false)
		if m.storeUnavailableFor("claude") || m.storeUnavailableFor("codex") || newToolManager().storeUnavailableFor("codex") {
			t.Fatalf("%q suppressed an unrelated Store installation", code)
		}
	}
	m.recordStoreResult("claude", "source-unavailable", false)
	if !newToolManager().storeUnavailableFor("codex") {
		t.Fatal("lost a confirmed outage")
	}
	m.recordStoreResult("codex", "", true)
	if newToolManager().storeUnavailableFor("claude") {
		t.Fatal("successful query did not clear outage")
	}
	// A beta.28 local failure may already have left a 24-hour marker.
	old := filepath.Join(m.root, "claude", "gui-store-unavailable-until")
	if err := os.WriteFile(old, []byte(time.Now().Add(23*time.Hour).Format(time.RFC3339)), 0600); err != nil {
		t.Fatal(err)
	}
	if newToolManager().storeUnavailableFor("claude") {
		t.Fatal("legacy error still suppresses the Store")
	}
}

func TestGUIDiskCheckFailsBeforeDownload(t *testing.T) {
	low := func(string) (int64, error) { return 1 << 30, nil }
	err := checkGUIDisk("codex", "C:\\tools", low)
	if err == nil || !strings.Contains(installErrorMessage(err), "磁盘空间不足") {
		t.Fatalf("low disk: %v", err)
	}
	if err := checkGUIDisk("claude", "C:\\tools", low); err == nil {
		t.Fatal("1 GiB is below the Claude requirement")
	}
	plenty := func(string) (int64, error) { return 8 << 30, nil }
	if err := checkGUIDisk("codex", "C:\\tools", plenty); err != nil {
		t.Fatal(err)
	}
	// A failed probe must never block an install that might well succeed.
	unknown := func(string) (int64, error) { return 0, errors.New("probe failed") }
	if err := checkGUIDisk("codex", "C:\\tools", unknown); err != nil {
		t.Fatal(err)
	}
}

func TestFreeDiskBytesReportsThisVolume(t *testing.T) {
	if n, err := freeDiskBytes(t.TempDir()); err != nil || n <= 0 {
		t.Fatalf("free %d err %v", n, err)
	}
}

// The Codex mirror ships Codex-mac-*.dmg while the Cask ships ChatGPT.app.
func TestFindGUIAppAcceptsEitherBundleName(t *testing.T) {
	dir := t.TempDir()
	if got := findGUIApp(dir, "codex"); got != "" {
		t.Fatalf("empty stage returned %q", got)
	}
	if err := os.Mkdir(filepath.Join(dir, "Codex.app"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := findGUIApp(dir, "codex"); got != "Codex.app" {
		t.Fatalf("got %q", got)
	}
	if got := findGUIApp(dir, "claude"); got != "" {
		t.Fatalf("Codex bundle accepted as Claude: %q", got)
	}
}

func TestRemoteMSIXVersionRevalidatesStrongETagAndIdentity(t *testing.T) {
	bodies := [][]byte{remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.101.0.1"), remoteMSIX(t, "OpenAI.Codex", codexPublisher, "26.102.0.1")}
	var version, conditional atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := version.Load()
		if r.Header.Get("If-None-Match") != "" {
			conditional.Add(1)
		}
		w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, i))
		http.ServeContent(w, r, "app.msix", time.Time{}, bytes.NewReader(bodies[i]))
	}))
	defer srv.Close()
	d := testDownloader(srv)
	for _, tc := range []struct {
		version int32
		want    string
	}{{0, "26.101.0.1"}, {0, "26.101.0.1"}, {1, "26.102.0.1"}, {1, "26.102.0.1"}} {
		version.Store(tc.version)
		if v, err := d.remoteMSIXVersion(t.Context(), srv.URL, "codex", "amd64"); err != nil || v != tc.want {
			t.Fatal(v, err)
		}
	}
	if got := conditional.Load(); got != 3 {
		t.Fatalf("got %d conditional requests, want 3", got)
	}
	if _, err := d.remoteMSIXVersion(t.Context(), srv.URL, "codex", "arm64"); err == nil {
		t.Fatal("cached version crossed architectures")
	}
	if _, err := d.remoteMSIXVersion(t.Context(), srv.URL, "claude", "amd64"); err == nil {
		t.Fatal("cached version crossed assistants")
	}
	if _, err := d.remoteMSIXVersionFor(t.Context(), srv.URL, "codex", "amd64", guiInfo{PackageName: "Other", Publisher: codexPublisher}); err == nil {
		t.Fatal("cached version crossed channels")
	}
}
