package clientruntime

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourcePlanNoHeadOfLineBlockingOrDuplicateDownloads(t *testing.T) {
	relay := make(chan struct{})
	done := make(chan struct{})
	var resolved, downloaded atomic.Int32
	slow := winGUICandidate{Source: "rg-adguard", Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
		close(relay)
		<-ctx.Done()
		close(done)
		return "", guiRelease{}, false, ctx.Err()
	}, Sample: func(context.Context, guiRelease) bool { return false }}
	fast := winGUICandidate{Source: "mirror", Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
		resolved.Add(1)
		select {
		case <-relay:
		case <-ctx.Done():
			return "", guiRelease{}, false, ctx.Err()
		}
		return "", guiRelease{Version: newCodex, URL: "https://example.org/package.msix"}, true, nil
	}, Sample: func(ctx context.Context, r guiRelease) bool { return ctx.Err() == nil && r.Version == newCodex },
		Download: func(ctx context.Context, r guiRelease, target string) (string, error) {
			downloaded.Add(1)
			if ctx.Err() != nil || target != newCodex || r.Version != target {
				return "", errors.New("wrong download")
			}
			return "verified-file", nil
		}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	got, source, err := selectWindowsGUICandidate(ctx, "codex", "amd64", newCodex, []winGUICandidate{slow, fast}, nil, nil)
	if err != nil || got != "verified-file" || source != "mirror" || resolved.Load() != 1 || downloaded.Load() != 1 {
		t.Fatal(got, source, err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("relay not cancelled")
	}
}

func TestSourcePlanPreservesPriorityAndVersionGate(t *testing.T) {
	var probes atomic.Int32
	makeSource := func(source, version string) winGUICandidate {
		return winGUICandidate{Source: source, Resolve: func(context.Context) (string, guiRelease, bool, error) {
			return "", guiRelease{Version: version}, true, nil
		}, Sample: func(context.Context, guiRelease) bool { probes.Add(1); return true },
			Download: func(context.Context, guiRelease, string) (string, error) { return source, nil }}
	}
	first := makeSource("primary", newCodex)
	first.Sample = nil
	old := makeSource("old", oldCodex)
	next := makeSource("official", newCodex)
	for i, sources := range [][]winGUICandidate{{first, old, next}, {old, next}} {
		got, _, err := selectWindowsGUICandidate(t.Context(), "codex", "amd64", newCodex, sources, nil, nil)
		if err != nil || got != []string{"primary", "official"}[i] || int(probes.Load()) != i {
			t.Fatal(got, err, probes.Load())
		}
	}
}

func TestSourcePlanUsesSmallPackageSamplesAndRejectsHTML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-65535" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("missing bounded range")
		}
		switch r.URL.Path {
		case "/html":
			_, _ = io.WriteString(w, "<html>"+strings.Repeat("X", msixProbeBytes))
		case "/denied":
			w.WriteHeader(403)
		default:
			w.Header().Set("Content-Range", "bytes 0-65535/90000")
			w.WriteHeader(206)
			_, _ = io.WriteString(w, "PK\x03\x04"+strings.Repeat("X", msixProbeBytes-4))
		}
	}))
	defer srv.Close()
	d := toolDownloader{allow: func(s string) bool { return strings.HasPrefix(s, srv.URL+"/") }, client: srv.Client()}
	for _, name := range []string{"/", "/html", "/denied"} {
		if d.sampleMSIX(t.Context(), guiRelease{URL: srv.URL + name}) != (name == "/") {
			t.Fatal(name)
		}
	}
}

func TestSourcePlanCancelledBeforeDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	c := winGUICandidate{Resolve: func(context.Context) (string, guiRelease, bool, error) { return "", guiRelease{}, true, nil },
		Sample:   func(probe context.Context, r guiRelease) bool { cancel(); <-probe.Done(); return false },
		Download: func(context.Context, guiRelease, string) (string, error) { t.Error("download started"); return "", nil }}
	_, _, err := selectWindowsGUICandidate(ctx, "codex", "amd64", "", []winGUICandidate{c, c}, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWindowsChannelChecksBeforeFullMSIXTransfer(t *testing.T) {
	m := isolatedWindowsTools(t)
	store := guiInfo{Path: "Claude.exe", PackageName: "AnthropicPBC.Claude", Publisher: msixPublishers["claude"][0], Version: "19.0.0.0", PackageStatus: "Ok"}
	m.recordGUI("claude", store)
	channel := m.state("claude").appxChannel()
	direct := rangeServer(t, remoteMSIX(t, "Claude", claudePublisher, "19.39161.4.0"), nil)
	vendor := rangeServer(t, remoteMSIX(t, store.PackageName, store.Publisher, "19.39161.4.0"), nil)
	for _, tc := range []struct {
		server *httptest.Server
		ok     bool
	}{{direct, false}, {vendor, true}} {
		version, err := testDownloader(tc.server).remoteMSIXVersionFor(t.Context(), tc.server.URL, "claude", "amd64", channel)
		var f *InstallFailure
		if tc.ok {
			if err != nil || version != "19.39161.4.0" {
				t.Fatal(version, err)
			}
		} else if !errors.As(err, &f) || f.Code != "channel" || version != "" {
			t.Fatal("offered wrong package family", version, err)
		}
	}
	candidate := winGUICandidate{
		Source: "mirror",
		Resolve: func(context.Context) (string, guiRelease, bool, error) {
			return "", guiRelease{URL: direct.URL}, true, nil
		},
		ProbeVer: func(ctx context.Context, r guiRelease) (string, error) {
			return testDownloader(direct).remoteMSIXVersionFor(ctx, r.URL, "claude", "amd64", channel)
		},
		Download: func(context.Context, guiRelease, string) (string, error) {
			t.Fatal("downloaded incompatible package")
			return "", nil
		},
	}
	next := winGUICandidate{Source: "rg-adguard",
		Resolve: func(context.Context) (string, guiRelease, bool, error) {
			return "", guiRelease{Version: "19.39161.4.0"}, true, nil
		},
		Download: func(context.Context, guiRelease, string) (string, error) { return "verified", nil }}
	got, source, err := selectWindowsGUICandidate(t.Context(), "claude", "amd64", "19.39161.4.0", []winGUICandidate{candidate, next}, nil, nil)
	if err != nil || got != "verified" || source != "rg-adguard" {
		t.Fatal(got, source, err)
	}
}

func TestCodexOlderOfficialPackageCannotDisplaceStoreVersion(t *testing.T) {
	// The vendor's direct download and the Store may roll out at different
	// times. The faster source is not necessarily the newer one.
	const vendor = "26.1215.2850.0"
	const store = "26.1215.5372.0"
	m := isolatedWindowsTools(t)
	m.recordGUI("codex", installedCodex(store))
	m.recordLatest("codex", "", vendor)
	if m.state("codex").updatable("gui") {
		t.Fatal("offered a downgrade")
	}
	m.recordLatest("codex", "", store)
	m.recordLatest("codex", "", vendor)
	if got := newToolManager().state("codex"); got.GUIVersion != store || got.LatestGUI != store {
		t.Fatal("stale check replaced the known version after restart", got.GUIVersion, got.LatestGUI)
	}
	// If the upgrade is still pending, skip the smaller version before
	// downloading the full MSIX even when that source answered first.
	srv := rangeServer(t, remoteMSIX(t, "OpenAI.Codex", codexPublisher, vendor), nil)
	official := winGUICandidate{Source: "official",
		Resolve: func(context.Context) (string, guiRelease, bool, error) {
			return "", guiRelease{URL: srv.URL}, true, nil
		},
		Sample: func(context.Context, guiRelease) bool { return true },
		ProbeVer: func(ctx context.Context, r guiRelease) (string, error) {
			return testDownloader(srv).remoteMSIXVersionFor(ctx, r.URL, "codex", "amd64", installedCodex(oldCodex))
		},
		Download: func(context.Context, guiRelease, string) (string, error) {
			t.Fatal("downloaded the older Codex package")
			return "", nil
		},
	}
	unavailable := winGUICandidate{Source: "mirror", Resolve: func(context.Context) (string, guiRelease, bool, error) {
		return "", guiRelease{}, false, nil
	}, Sample: func(context.Context, guiRelease) bool { return false }}
	path, _, err := selectWindowsGUICandidate(t.Context(), "codex", "amd64", store, []winGUICandidate{unavailable, official}, nil, nil)
	if err == nil || path != "" || !strings.Contains(err.Error(), store) {
		t.Fatal("did not retain the original target", err)
	}
	done, err := checkAppxDeployment(installedCodex(store), msixIdentity{Name: "OpenAI.Codex", Publisher: codexPublisher, Version: vendor}, true, vendor)
	if !done || err != nil {
		t.Fatal("would deploy over a newer Store install", err)
	}
}

func TestSourcePlanRejectsNonStoreHostEvenWhenGenerallyTrusted(t *testing.T) {
	b := []byte(`<table><tr><td><a href="https://registry.npmjs.org/private">OpenAI.Codex_26.1.1.0_x64__test.msix</a></td></tr></table>`)
	if _, err := parseStoreMirrorMSIX(b, "amd64"); err == nil {
		t.Fatal("not a Microsoft link")
	}
}
