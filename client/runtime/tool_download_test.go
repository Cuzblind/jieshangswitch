package clientruntime

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func downloadFixture(t *testing.T, handler http.HandlerFunc) (*toolDownloader, string, string) {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	raw := s.URL + "/latest.msix?ticket=PRIVATE"
	d := &toolDownloader{client: s.Client(), cache: t.TempDir(), allow: func(s string) bool { return s == raw }}
	return d, raw, filepath.Join(d.cache, fmt.Sprintf("%x", sha256.Sum256([]byte(raw))))
}

func TestToolDownloadRangeRecovery(t *testing.T) {
	for _, reason := range []string{"416", "412", "changed", "wrong-range", "weak", "restart", "no-tag"} {
		t.Run(reason, func(t *testing.T) {
			var calls atomic.Int32
			d, raw, dest := downloadFixture(t, func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				if r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("compressed response would change range offsets")
				}
				if call == 1 && reason != "weak" {
					if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("If-Range") != `"v1"` {
						t.Error("missing resume headers")
					}
					switch reason {
					case "416":
						w.WriteHeader(416)
						return
					case "412":
						w.WriteHeader(412)
						return
					case "changed", "wrong-range", "no-tag":
						if reason == "changed" {
							w.Header().Set("ETag", `"v2"`)
						}
						w.Header().Set("Content-Range", "bytes 3-5/6")
						if reason == "wrong-range" {
							w.Header().Set("ETag", `"v1"`)
							w.Header().Set("Content-Range", "bytes 4-6/7")
						}
						w.WriteHeader(206)
						_, _ = w.Write([]byte("bad"))
						return
					}
				} else if r.Header.Get("Range") != "" || r.Header.Get("If-Range") != "" {
					t.Error("repeated a stale range")
				}
				_, _ = w.Write([]byte("latest"))
			})
			tag := `"v1"`
			if reason == "weak" {
				tag = `W/"v1"`
			}
			for suffix, content := range map[string]string{".part": "old", ".part.etag": tag} {
				if err := os.WriteFile(dest+suffix, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := d.file(t.Context(), raw, "", func(string) {})
			want := int32(2)
			if reason == "weak" || reason == "restart" {
				want = 1
			}
			if err != nil || got != dest || calls.Load() != want {
				t.Fatal(err, got, calls.Load())
			}
			if b, err := os.ReadFile(dest); err != nil || string(b) != "latest" {
				t.Fatal("mixed old and new data", err, string(b))
			}
		})
	}
}

func TestToolDownloadRejectsIncompleteBodiesAndUnsolicited304(t *testing.T) {
	for _, header := range []string{"bytes 0-2/100", "bytes 0-2/2", "bytes 0-5/6", "bytes 0-2/*", "bytes 0-2/9223372036854775808", "empty", "304"} {
		t.Run(header, func(t *testing.T) {
			d, raw, dest := downloadFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch header {
				case "empty":
					w.WriteHeader(200)
				case "304":
					w.WriteHeader(304)
				default:
					w.Header().Set("Content-Range", header)
					w.WriteHeader(206)
					_, _ = w.Write([]byte("ABC"))
				}
			})
			if got, err := d.file(t.Context(), raw, "", func(string) {}); err == nil || got != "" {
				t.Fatal("published an invalid response")
			}
			for _, suffix := range []string{"", ".json"} {
				if _, err := os.Stat(dest + suffix); !os.IsNotExist(err) {
					t.Fatal("invalid cache entry")
				}
			}
		})
	}
}

func TestToolDownloadRangedDeliveryProgressAndCache(t *testing.T) {
	var calls atomic.Int32
	d, raw, _ := downloadFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Range", "bytes 0-2/6")
			w.WriteHeader(206)
			_, _ = w.Write([]byte("ABC"))
			return
		}
		if r.Header.Get("Range") != "bytes=3-" {
			t.Error("failed to resume the rest of the file")
		}
		w.Header().Set("Content-Range", "bytes 3-5/6")
		w.WriteHeader(206)
		_, _ = w.Write([]byte("DEF"))
	})
	var lines []string
	got, err := d.file(t.Context(), raw, "", func(line string) { lines = append(lines, line) })
	if err != nil || len(lines) != 2 || !strings.Contains(lines[0], "50%") || !strings.Contains(lines[1], "100%") {
		t.Fatal(err, lines)
	}
	b, err := os.ReadFile(got)
	if err != nil || string(b) != "ABCDEF" {
		t.Fatal("did not join matching ranges", err)
	}
}

func TestToolDownloadSourceErrorsRemainSpecific(t *testing.T) {
	for _, status := range []int{403, 404, 410, 429, 502} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			d, raw, _ := downloadFixture(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
			})
			_, err := d.file(t.Context(), raw, "", func(string) {})
			var f *InstallFailure
			want := int32(1)
			if status >= 500 {
				want = 2
			}
			if !errors.As(err, &f) || f.NativeCode != fmt.Sprintf("HTTP %d", status) || calls.Load() != want || !errors.Is(err, errInstallNetwork) || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal(err, calls.Load())
			}
		})
	}
}

func TestTransferFailureClassificationAndLocalStop(t *testing.T) {
	for _, tc := range []struct {
		err   error
		code  string
		local bool
	}{
		{&os.PathError{Op: "write", Path: "PRIVATE", Err: os.ErrPermission}, "permission", true},
		{syscall.ENOSPC, "disk", true}, {&os.LinkError{Op: "rename", Old: "PRIVATE", Err: os.ErrInvalid}, "filesystem", true},
		{&net.DNSError{IsNotFound: true, Name: "PRIVATE"}, "dns", false},
		{x509.UnknownAuthorityError{Cert: &x509.Certificate{}}, "tls", false},
	} {
		err := transferFailure("download", "https://example.org/file?key=PRIVATE", 0, tc.err)
		var f *InstallFailure
		if !errors.As(err, &f) || f.Code != tc.code || localTransferFailure(err) != tc.local || strings.Contains(err.Error(), "PRIVATE") || transferFailure("download", "", 0, err) != f {
			t.Fatal(tc.code, err)
		}
		tries := 0
		c := winGUICandidate{Source: "mirror", Resolve: func(context.Context) (string, guiRelease, bool, error) { return "", guiRelease{}, true, nil },
			Download: func(context.Context, guiRelease, string) (string, error) { tries++; return "", err }}
		_, _, got := selectWindowsGUICandidate(t.Context(), "codex", "amd64", newCodex, []winGUICandidate{c, c}, nil, nil)
		if got != err || (tc.local && tries != 1) || (!tc.local && tries != 2) {
			t.Fatal(tc.code, tries, got)
		}
	}
}

func TestDownloadWaitCancellationKeepsActiveInstaller(t *testing.T) {
	for _, kind := range []string{"desktop", "node"} {
		t.Run(kind, func(t *testing.T) {
			m := isolatedWindowsTools(t)
			lock := &m.guiMu
			if kind == "node" {
				lock = &m.nodeMu
			}
			lock.Lock()
			defer lock.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			progress := func(s string) {
				if !strings.Contains(s, "等待") {
					t.Error("missing queue status")
				}
				cancel()
			}
			result := make(chan error, 1)
			go func() {
				if kind == "desktop" {
					result <- m.installGUI(ctx, "codex", "", progress)
				} else {
					_, err := m.ensureNode(ctx, progress)
					result <- err
				}
			}()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if lock.TryLock() {
					lock.Unlock()
					t.Fatal("released the other operation")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("cancellation blocked on other installation")
			}
		})
	}
}
