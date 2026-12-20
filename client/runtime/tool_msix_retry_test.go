package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func failedMSIXFixture(t *testing.T) (*toolManager, string) {
	t.Helper()
	m := isolatedWindowsTools(t)
	m.arch = "amd64"
	if err := os.MkdirAll(m.download.cache, 0o700); err != nil {
		t.Fatal(err)
	}
	src := makeVersionedMSIX(t, "OpenAI.Codex", codexPublisher, "x64", "26.1215.5372.0")
	path := filepath.Join(m.download.cache, strings.Repeat("a", 64))
	if err := copyToolFile(src, path, 0o600); err != nil {
		t.Fatal(err)
	}
	return m, path
}

func TestRetryMSIXAfterRestartNeedsNoDownload(t *testing.T) {
	for _, target := range []string{"", newCodex} {
		m, path := failedMSIXFixture(t)
		f := processFailure("install", "rg-adguard", "JIESHANGAI_APPX_ERROR: 0x80073CF6 windows.appExecutionAlias 0x80070005", errors.New("failed"))
		m.rememberMSIXRetry("codex", target, path, f)
		receipt, err := os.ReadFile(m.msixRetryPath("codex"))
		if err != nil || strings.Contains(string(receipt), m.root) || strings.Contains(string(receipt), "http") {
			t.Fatal("missing or unsafe receipt", err)
		}
		m = newToolManager()
		m.goos, m.arch = "windows", "amd64"
		noNetwork := winGUICandidate{Resolve: func(context.Context) (string, guiRelease, bool, error) {
			t.Fatal("contacted expired Store URL")
			return "", guiRelease{}, false, nil
		}}
		got, source, err := selectWindowsGUICandidate(t.Context(), "codex", m.arch, target,
			[]winGUICandidate{m.msixRetryCandidate("codex", target, nil), noNetwork}, nil, nil)
		if err != nil || got != path || source != "local" {
			t.Fatal("did not reuse the previous package", err, source)
		}
		m.forgetMSIXRetry("codex")
		if _, err := os.Stat(path); err != nil {
			t.Fatal("removed package", err)
		}
		if _, err := os.Stat(m.msixRetryPath("codex")); !os.IsNotExist(err) {
			t.Fatal("receipt persisted")
		}
	}
}

func TestRetryMSIXRejectsBadCacheAndIncompatibleTargets(t *testing.T) {
	for _, tc := range []string{"signature", "policy", "expired", "future", "changed", "target", "arch", "agent", "escape", "wrong-package", "old-package", "link", "removed", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			m, path := failedMSIXFixture(t)
			f := &InstallFailure{Code: "registration", Stage: "install"}
			if tc == "signature" || tc == "policy" {
				f.Code = tc
			}
			m.rememberMSIXRetry("codex", newCodex, path, f)
			receipt := m.msixRetryPath("codex")
			if f.Code != "registration" {
				if _, err := os.Stat(receipt); !os.IsNotExist(err) {
					t.Fatal("remembered untrusted package")
				}
				return
			}
			b, err := os.ReadFile(receipt)
			var r msixRetry
			if err != nil || json.Unmarshal(b, &r) != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc {
			case "cancel":
				cancel()
			case "expired":
				r.Saved = time.Now().Add(-25 * time.Hour)
			case "future":
				r.Saved = time.Now().Add(time.Hour)
			case "target":
				r.Target = ""
			case "arch":
				r.Arch = "arm64"
			case "agent":
				r.Agent = "claude"
			case "escape":
				r.Key = "../" + r.Key
			case "changed":
				// Keep the same size and a readable manifest to exercise the digest.
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				b[8] ^= 1
				if err := os.WriteFile(path, b, 0o600); err != nil {
					t.Fatal(err)
				}
			case "wrong-package", "old-package":
				replacement := makeVersionedMSIX(t, "OpenAI.Codex", codexPublisher, "x64", oldCodex)
				if tc == "wrong-package" {
					replacement = makeVersionedMSIX(t, "Claude", claudePublisher, "x64", newCodex)
				}
				b, err := os.ReadFile(replacement)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, b, 0o600); err != nil {
					t.Fatal(err)
				}
				r.Size = int64(len(b))
				r.Digest, err = fileDigestOnce(path)
				if err != nil {
					t.Fatal(err)
				}
			case "link":
				if err = os.Rename(path, path+".bak"); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(path+".bak", path); err != nil {
					t.Skip("symlink unavailable")
				}
			case "removed":
				if err = os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			next, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if err = writePrivateFile(receipt, next); err != nil {
				t.Fatal(err)
			}
			got, _, err := selectWindowsGUICandidate(ctx, "codex", m.arch, newCodex,
				[]winGUICandidate{m.msixRetryCandidate("codex", newCodex, nil)}, nil, nil)
			if got != "" || err == nil {
				t.Fatal("accepted invalid cache entry")
			}
			if tc == "cancel" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}
