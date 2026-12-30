package clientruntime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func buildTestTarGz(t *testing.T, files map[string]struct {
	body []byte
	mode int64
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, f := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name: name,
			Mode: f.mode,
			Size: int64(len(f.body)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEnvironmentForRegistryUsesDistinctConfigsAndStripsHostNPMVars(t *testing.T) {
	t.Setenv("NPM_CONFIG_REGISTRY", "https://host-leak.example")
	t.Setenv("npm_config_userconfig", "/tmp/host-npmrc")
	m := newToolManager()
	m.root = t.TempDir()

	for _, tc := range []struct {
		reg      string
		wantFile string
	}{
		{npmMirror, "npmrc-mirror"},
		{npmOfficial, "npmrc-official"},
	} {
		env := m.environmentForRegistry(tc.reg)
		seen := map[string]string{}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			uk := strings.ToUpper(k)
			if strings.HasPrefix(uk, "NPM_CONFIG_") {
				if prev, dup := seen[uk]; dup {
					t.Fatalf("duplicate env key %s: %q and %q", k, prev, v)
				}
				seen[uk] = v
			}
		}
		if got := seen["NPM_CONFIG_REGISTRY"]; got != tc.reg {
			t.Fatalf("registry = %q, want %q", got, tc.reg)
		}
		userCfg := seen["NPM_CONFIG_USERCONFIG"]
		globalCfg := seen["NPM_CONFIG_GLOBALCONFIG"]
		if userCfg == "" || globalCfg == "" || userCfg == globalCfg {
			t.Fatalf("userconfig (%q) and globalconfig (%q) must be non-empty and distinct", userCfg, globalCfg)
		}
		if filepath.Base(userCfg) != tc.wantFile {
			t.Fatalf("userconfig base = %q, want %q", filepath.Base(userCfg), tc.wantFile)
		}
		raw, err := os.ReadFile(userCfg)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, line := range []string{
			"registry=" + tc.reg,
			"@openai:registry=" + tc.reg,
			"@anthropic-ai:registry=" + tc.reg,
		} {
			if !strings.Contains(text, line) {
				t.Fatalf("%s missing %q:\n%s", userCfg, line, text)
			}
		}
	}
}

func TestNPMFallbackInstallsScopedPackageWithRealNPM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script test; Windows uses node.exe")
	}
	sysNode, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	sysNpm, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("npm not installed")
	}
	resolvedNpm, err := filepath.EvalSymlinks(sysNpm)
	if err != nil {
		t.Fatal(err)
	}
	// .../node_modules/npm/bin/npm-cli.js -> npmPkgDir = .../node_modules/npm
	npmPkgDir := filepath.Dir(filepath.Dir(resolvedNpm))
	if _, err := os.Stat(filepath.Join(npmPkgDir, "bin", "npm-cli.js")); err != nil {
		t.Skipf("unable to locate real npm-cli.js at %s: %v", npmPkgDir, err)
	}

	pkgTgz := buildTestTarGz(t, map[string]struct {
		body []byte
		mode int64
	}{
		"package/package.json": {
			body: []byte(`{"name":"@openai/codex","version":"1.2.3","bin":{"codex":"bin/codex.js"}}`),
			mode: 0644,
		},
		"package/bin/codex.js": {
			body: []byte("#!/usr/bin/env node\nif (process.argv.includes('--version')) { console.log('codex 1.2.3'); process.exit(0); }\n"),
			mode: 0755,
		},
	})
	sum1 := sha1.Sum(pkgTgz)
	sum512 := sha512.Sum512(pkgTgz)
	shasum := hex.EncodeToString(sum1[:])
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum512[:])

	var mu sync.Mutex
	var events []string
	record := func(e string) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	}

	var mirrorSrv, officialSrv *httptest.Server
	mirrorSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("mirror:" + r.URL.Path)
		if r.URL.Path == "/@openai/codex/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "@openai/codex",
				"version": "1.2.3",
				"dist": map[string]any{
					"tarball": mirrorSrv.URL + "/@openai/codex/-/codex-1.2.3.tgz",
				},
			})
			return
		}
		// Deliberately fail all npm install metadata/tarball requests on the mirror.
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"mirror down"}`))
	}))
	defer mirrorSrv.Close()

	officialSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record("official:" + r.URL.Path)
		switch r.URL.Path {
		case "/@openai/codex", "/@openai%2fcodex", "/@openai%2Fcodex":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":      "@openai/codex",
				"dist-tags": map[string]string{"latest": "1.2.3"},
				"versions": map[string]any{
					"1.2.3": map[string]any{
						"name":    "@openai/codex",
						"version": "1.2.3",
						"bin":     map[string]string{"codex": "bin/codex.js"},
						"dist": map[string]any{
							"shasum":    shasum,
							"integrity": integrity,
							"tarball":   officialSrv.URL + "/@openai/codex/-/codex-1.2.3.tgz",
						},
					},
				},
			})
		case "/@openai/codex/-/codex-1.2.3.tgz":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(pkgTgz)
		default:
			http.NotFound(w, r)
		}
	}))
	defer officialSrv.Close()

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RELAY_HOME", home)
	t.Setenv("SHELL", "/bin/sh")

	root := filepath.Join(home, ".jieshangai", "tools")
	nodeDir := filepath.Join(root, "node", "v24.0.0")
	if err := os.MkdirAll(filepath.Join(nodeDir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(nodeDir, "lib", "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(npmPkgDir, filepath.Join(nodeDir, "lib", "node_modules", "npm")); err != nil {
		t.Fatal(err)
	}
	// Thin shim that satisfies ensureNode's v24.x probe while delegating all real executions to system node + real npm.
	nodeShim := filepath.Join(nodeDir, "bin", "node")
	shimScript := fmt.Sprintf("#!/bin/sh\nif [ \"$#\" -eq 1 ] && [ \"$1\" = \"--version\" ]; then echo v24.0.0; exit 0; fi\nexec %q \"$@\"\n", sysNode)
	if err := os.WriteFile(nodeShim, []byte(shimScript), 0700); err != nil {
		t.Fatal(err)
	}
	activeBytes, _ := json.Marshal(map[string]string{"path": nodeShim})
	if err := writePrivateFile(filepath.Join(root, "node", "active.json"), activeBytes); err != nil {
		t.Fatal(err)
	}

	m := newToolManager()
	m.root = root
	m.isolate = true
	m.npmRegistries = []string{mirrorSrv.URL, officialSrv.URL}
	m.download = &toolDownloader{
		client: mirrorSrv.Client(),
		cache:  filepath.Join(root, "cache"),
		allow: func(u string) bool {
			return strings.HasPrefix(u, mirrorSrv.URL+"/") || strings.HasPrefix(u, officialSrv.URL+"/")
		},
		slots: make(chan struct{}, 3),
	}

	var progressLines []string
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := m.installCLI(ctx, "codex", false, func(line string) {
		progressLines = append(progressLines, line)
	}); err != nil {
		t.Fatalf("installCLI with real npm fallback failed: %v\nevents=%v\nprogress=%v", err, events, progressLines)
	}

	entry, ok := m.readEntry("codex")
	if !ok || entry.Version != "1.2.3" {
		t.Fatalf("expected installed entry version 1.2.3, got ok=%v entry=%+v", ok, entry)
	}
	// Run the installed launcher directly with --version to confirm end-to-end execution.
	out, err := runToolCommand(ctx, filepath.Join(root, "bin", "codex"), []string{"--version"}, m.environment(), false)
	if err != nil || !strings.Contains(out, "1.2.3") {
		t.Fatalf("installed CLI --version failed: out=%q err=%v", out, err)
	}

	mu.Lock()
	gotEvents := append([]string(nil), events...)
	mu.Unlock()
	sawMirrorFail := false
	sawOfficialPackument := false
	sawOfficialTarball := false
	for _, e := range gotEvents {
		if strings.HasPrefix(e, "mirror:/@openai") && !strings.HasSuffix(e, "/latest") {
			sawMirrorFail = true
		}
		if e == "official:/@openai/codex" || e == "official:/@openai%2fcodex" || e == "official:/@openai%2Fcodex" {
			sawOfficialPackument = true
		}
		if e == "official:/@openai/codex/-/codex-1.2.3.tgz" {
			sawOfficialTarball = true
		}
	}
	if !sawMirrorFail || !sawOfficialPackument || !sawOfficialTarball {
		t.Fatalf("expected mirror failure followed by official scoped packument + tarball, got events=%v", gotEvents)
	}
}

func TestEnsureNodeFallbackCoversFullPipelineAndHonorsCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake node script test")
	}
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	osname := map[string]string{"darwin": "darwin", "linux": "linux"}[runtime.GOOS]
	if arch == "" || osname == "" {
		t.Skip("unsupported platform for POSIX node archive test")
	}
	version := "v24.1.0"
	inside := "node-" + version + "-" + osname + "-" + arch
	archiveName := inside + ".tar.gz"
	goodArchive := buildTestTarGz(t, map[string]struct {
		body []byte
		mode int64
	}{
		inside + "/bin/node": {
			body: []byte("#!/bin/sh\necho " + version + "\n"),
			mode: 0755,
		},
	})
	goodSum := sha256.Sum256(goodArchive)
	goodSHA := hex.EncodeToString(goodSum[:])

	runScenario := func(t *testing.T, mode string) ([]string, []string, string, error) {
		t.Helper()
		var mu sync.Mutex
		var reqs []string
		rec := func(s string) {
			mu.Lock()
			reqs = append(reqs, s)
			mu.Unlock()
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec("mirror:" + r.URL.Path)
			switch r.URL.Path {
			case "/index.json":
				if mode == "index-fail" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = fmt.Fprintf(w, `[{"version":%q,"lts":"Krypton"}]`, version)
			case "/" + version + "/SHASUMS256.txt":
				if mode == "sha-503" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = fmt.Fprintf(w, "%s  %s\n", goodSHA, archiveName)
			case "/" + version + "/" + archiveName:
				if mode == "cancel" {
					w.Header().Set("Content-Length", fmt.Sprint(len(goodArchive)*10))
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("partial"))
					w.(http.Flusher).Flush()
					cancel()
					<-r.Context().Done()
					return
				}
				if mode == "archive-corrupt" {
					_, _ = w.Write([]byte("truncated-or-corrupt-bytes"))
					return
				}
				_, _ = w.Write(goodArchive)
			default:
				http.NotFound(w, r)
			}
		}))
		defer mirror.Close()

		official := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec("official:" + r.URL.Path)
			switch r.URL.Path {
			case "/index.json":
				_, _ = fmt.Fprintf(w, `[{"version":%q,"lts":"Krypton"}]`, version)
			case "/" + version + "/SHASUMS256.txt":
				_, _ = fmt.Fprintf(w, "%s  %s\n", goodSHA, archiveName)
			case "/" + version + "/" + archiveName:
				_, _ = w.Write(goodArchive)
			default:
				http.NotFound(w, r)
			}
		}))
		defer official.Close()

		m := newToolManager()
		m.root = t.TempDir()
		m.goos = runtime.GOOS
		m.arch = runtime.GOARCH
		m.nodeBases = []string{mirror.URL + "/", official.URL + "/"}
		m.download = &toolDownloader{
			client: mirror.Client(),
			cache:  filepath.Join(m.root, "cache"),
			allow: func(u string) bool {
				return strings.HasPrefix(u, mirror.URL+"/") || strings.HasPrefix(u, official.URL+"/")
			},
			slots: make(chan struct{}, 3),
		}

		// Both launchers can refer to the old binary by absolute path. A
		// transient failed probe is not permission to move its directory.
		old := filepath.Join(m.root, "node", version, "bin", "node")
		const previous = "#!/bin/sh\nexit 1\n"
		if err := os.MkdirAll(filepath.Dir(old), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old, []byte(previous), 0700); err != nil {
			t.Fatal(err)
		}
		active, _ := json.Marshal(map[string]string{"path": old})
		if err := writePrivateFile(filepath.Join(m.root, "node", "active.json"), active); err != nil {
			t.Fatal(err)
		}
		var progress []string
		nodePath, err := m.ensureNode(ctx, func(line string) {
			progress = append(progress, line)
		})
		if b, e := os.ReadFile(old); e != nil || string(b) != previous {
			t.Fatalf("moved an existing runtime: %v", e)
		}
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), reqs...), progress, nodePath, err
	}

	for _, tc := range []struct {
		name     string
		wantReqs []string
	}{
		{
			name: "index-fail",
			wantReqs: []string{
				"mirror:/index.json",
				"official:/index.json",
				"official:/" + version + "/SHASUMS256.txt",
				"official:/" + version + "/" + archiveName,
			},
		},
		{
			name: "sha-503",
			wantReqs: []string{
				"mirror:/index.json",
				"mirror:/" + version + "/SHASUMS256.txt",
				"official:/index.json",
				"official:/" + version + "/SHASUMS256.txt",
				"official:/" + version + "/" + archiveName,
			},
		},
		{
			name: "archive-corrupt",
			wantReqs: []string{
				"mirror:/index.json",
				"mirror:/" + version + "/SHASUMS256.txt",
				"mirror:/" + version + "/" + archiveName,
				"official:/index.json",
				"official:/" + version + "/SHASUMS256.txt",
				"official:/" + version + "/" + archiveName,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqs, progress, nodePath, err := runScenario(t, tc.name)
			if err != nil {
				t.Fatalf("expected fallback install to succeed, got err=%v reqs=%v", err, reqs)
			}
			if _, statErr := os.Stat(nodePath); statErr != nil {
				t.Fatalf("installed node binary missing at %s: %v", nodePath, statErr)
			}
			if strings.Join(reqs, ",") != strings.Join(tc.wantReqs, ",") {
				t.Fatalf("request order mismatch:\n got: %v\nwant: %v", reqs, tc.wantReqs)
			}
			foundFallbackLine := false
			for _, line := range progress {
				if line == "国内镜像暂不可用，正在从 Node.js 官方源继续下载" {
					foundFallbackLine = true
					break
				}
			}
			if !foundFallbackLine {
				t.Fatalf("expected fallback progress notice, got %v", progress)
			}
		})
	}

	t.Run("cancel", func(t *testing.T) {
		reqs, _, _, err := runScenario(t, "cancel")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		for _, r := range reqs {
			if strings.HasPrefix(r, "official:") {
				t.Fatalf("cancelled download must not contact official fallback: %v", reqs)
			}
		}
	})
}

func TestComponentPreservesOfficialSourceAndNoticeAcrossDownloadTicks(t *testing.T) {
	m := newToolManager()
	m.root = t.TempDir()
	m.states["codex"] = ToolStatus{Agent: "codex"}

	m.component("codex", "cli", "running", "正在准备私有 Node.js，无需安装系统环境……", nil)
	if got := m.states["codex"].CLIInstall; got.Source != "npmmirror" || got.Notice != "" {
		t.Fatalf("initial state wrong: %+v", got)
	}

	m.component("codex", "cli", "running", "国内镜像暂不可用，正在从 Node.js 官方源继续下载", nil)
	if got := m.states["codex"].CLIInstall; got.Source != "official" || got.Notice != "国内镜像暂不可用，正在从 Node.js 官方源继续下载" {
		t.Fatalf("fallback state wrong: %+v", got)
	}

	// Subsequent 300ms download ticks must NOT revert Source back to npmmirror or drop Notice.
	m.component("codex", "cli", "running", "正在下载：12.0 / 30.0 MB（40%） · 2.5 MB/s", nil)
	if got := m.states["codex"].CLIInstall; got.Source != "official" || got.Phase != "download" || got.Notice != "国内镜像暂不可用，正在从 Node.js 官方源继续下载" {
		t.Fatalf("progress tick clobbered official source/notice: %+v", got)
	}

	// Moving to npm install on mirror cleanly resets source and clears the Node fallback notice.
	m.component("codex", "cli", "running", "正在从国内镜像安装 Codex 命令行版本……", nil)
	if got := m.states["codex"].CLIInstall; got.Source != "npmmirror" || got.Notice != "" {
		t.Fatalf("npm mirror phase did not reset source/notice: %+v", got)
	}
}

func TestNPMRegistrySkipsStalePrimaryForPinnedUpdate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := "0.177.3"
		if strings.HasPrefix(r.URL.Path, "/official/") {
			v = "0.179.0"
		}
		_, _ = fmt.Fprintf(w, `{"name":"@openai/codex","version":"%s","dist":{"tarball":"https://registry.npmjs.org/example.tgz"}}`, v)
	}))
	defer srv.Close()
	m := &toolManager{npmRegistries: []string{srv.URL + "/mirror", srv.URL + "/official"}, download: testDownloader(srv)}
	r, source, err := m.latestFrom(t.Context(), "codex", "0.178.0")
	if err != nil || r.Version != "0.179.0" || source != srv.URL+"/official" {
		t.Fatal(source, r.Version, err)
	}
	if _, _, err = m.latestFrom(t.Context(), "codex", "0.180.0"); err == nil {
		t.Fatal("ignored update target")
	}
}

func TestNPMRegistryIsolatesPartialInstallAndStopsOnLocalErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake npm")
	}
	for _, tc := range []struct {
		result string
		code   string
		tries  int
	}{
		{"missing", "", 2}, {"denied", "filesystem", 1}, {"disk", "disk", 1}, {"wrong-version", "verify", 1},
	} {
		t.Run(tc.result, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("RELAY_HOME", home)
			t.Setenv("SHELL", "/bin/sh")
			m := newToolManager()
			m.isolate = true
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"name":"@openai/codex","version":"1.2.3","dist":{"tarball":"https://registry.npmjs.org/example.tgz"}}`))
			}))
			defer srv.Close()
			m.npmRegistries = []string{srv.URL + "/mirror", srv.URL + "/official"}
			m.download = testDownloader(srv)
			node := filepath.Join(m.root, "node", "v24.0.0", "bin", "node")
			if err := os.MkdirAll(filepath.Dir(node), 0o700); err != nil {
				t.Fatal(err)
			}
			const fake = `#!/bin/sh
set -eu
if [ "$1" = "--version" ]; then echo v24.0.0; exit 0; fi
if [ "$2" = "--version" ]; then
  case "$1" in
    *bin/codex.js) if [ -f "$1" ]; then cat "$1"; else echo MODULE_NOT_FOUND >&2; exit 1; fi ;;
    *) exit 2 ;;
  esac
  exit 0
fi
[ "$2" = "install" ] && [ "$4" = "--prefix" ] || exit 2
echo "$5" >> "$HOME/attempts"
[ ! -e "$5/mirror-remnant" ] || exit 3
p="$5/lib/node_modules/@openai/codex"
mkdir -p "$p/bin"
echo '{"bin":{"codex":"bin/codex.js"}}' > "$p/package.json"
case "$7" in
  */mirror)
    touch "$5/mirror-remnant"
    case 'FIXTURE' in
      denied) echo EACCES >&2; exit 1 ;;
      disk) echo ENOSPC >&2; exit 1 ;;
      wrong-version) echo 0.0.1 > "$p/bin/codex.js" ;;
    esac ;;
  */official) echo 1.2.3 > "$p/bin/codex.js" ;;
esac
`
			if err := os.WriteFile(node, []byte(strings.Replace(fake, "FIXTURE", tc.result, 1)), 0o700); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(map[string]string{"path": node})
			if err := writePrivateFile(filepath.Join(m.root, "node", "active.json"), data); err != nil {
				t.Fatal(err)
			}
			err := m.installCLI(t.Context(), "codex", false, func(string) {})
			if tc.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				entry, ok := m.readEntry("codex")
				if !ok || entry.Version != "1.2.3" {
					t.Fatal("missing receipt")
				}
			} else {
				var f *InstallFailure
				if tc.code == "verify" {
					if err == nil || !strings.Contains(err.Error(), "版本校验失败") {
						t.Fatal(err)
					}
				} else if !errors.As(err, &f) || f.Code != tc.code {
					t.Fatal(err)
				}
				if _, ok := m.readEntry("codex"); ok {
					t.Fatal("activated failed install")
				}
			}
			b, err := os.ReadFile(filepath.Join(home, "attempts"))
			if err != nil || strings.Count(string(b), "\n") != tc.tries {
				t.Fatal(string(b), err)
			}
		})
	}
}

func TestLatestDoubleChecksEqualMirrorButKeepsOfflineFallback(t *testing.T) {
	for _, official := range []string{"0.179.0", "offline", "0.176.0"} {
		t.Run(official, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				v := "0.178.0"
				if strings.HasPrefix(r.URL.Path, "/official/") {
					if official == "offline" {
						w.WriteHeader(503)
						return
					}
					v = official
				}
				_, _ = fmt.Fprintf(w, `{"name":"@openai/codex","version":"%s","dist":{"tarball":"https://registry.npmjs.org/example.tgz"}}`, v)
			}))
			defer srv.Close()
			m := &toolManager{states: map[string]ToolStatus{"codex": {CLIVersion: "0.178.0"}}, npmRegistries: []string{srv.URL + "/mirror", srv.URL + "/official"}, download: testDownloader(srv)}
			want := "0.178.0"
			if official == "0.179.0" {
				want = official
			}
			r, err := m.latest(t.Context(), "codex")
			if err != nil || r.Version != want {
				t.Fatalf("got %q (%v), want %q", r.Version, err, want)
			}
		})
	}
}
