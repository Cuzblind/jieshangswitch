package clientruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeVersionedMSIX(t *testing.T, name, publisher, arch, version string) string {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, err := z.Create("AppxManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(f, `<Package><Identity Name="%s" Publisher="%s" Version="%s" ProcessorArchitecture="%s" /></Package>`, html.EscapeString(name), html.EscapeString(publisher), html.EscapeString(version), html.EscapeString(arch))
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), name+"-"+version+"-"+arch+".msix")
	if err := os.WriteFile(p, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseStoreMirrorMSIXExtractsVersion(t *testing.T) {
	body := []byte(`<table><tr><td><a href="http://tlu.dl.delivery.mp.microsoft.com/filestreamingservice/files/def?P1=2&amp;P2=404">AnthropicPBC.Claude_3.6556.2.0_x64__fnn82j28hfe8t.msix</a></td><td>e44ee881c37accc8dcec0265723661f89e6cbb34</td></tr></table>`)
	r, err := parseStoreMirrorMSIX(body, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "3.6556.2.0" {
		t.Fatalf("expected extracted version 3.6556.2.0, got %q", r.Version)
	}
}

func TestWindowsUpdateSkipsStaleStoreAndPicksR2TargetVersion(t *testing.T) {
	oldStorePkg := makeVersionedMSIX(t, "AnthropicPBC.Claude", claudePublisher, "x64", "1.1.0.0")
	newR2Pkg := makeVersionedMSIX(t, "AnthropicPBC.Claude", claudePublisher, "x64", "1.2.0.0")

	var downloaded []string
	candidates := []winGUICandidate{
		{
			Source:     "rg-adguard",
			DiagSource: "rg-adguard",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				// Store filename already reveals version 1.1.0.0 < target 1.2.0.0.
				return "", guiRelease{URL: "https://tlu.dl.delivery.mp.microsoft.com/old.msix", Version: "1.1.0.0", Format: "msix"}, true, nil
			},
			Download: func(ctx context.Context, rel guiRelease, minVersion string) (string, error) {
				downloaded = append(downloaded, "rg-adguard")
				if _, err := validateMSIXVersion(oldStorePkg, "claude", "amd64", minVersion); err != nil {
					return "", err
				}
				return oldStorePkg, nil
			},
		},
		{
			Source:     "mirror",
			DiagSource: "fallback-mirror",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://dl.jieshangai.com/gui/claude/win-x64.msix", Format: "msix"}, true, nil
			},
			ProbeVer: func(context.Context, guiRelease) (string, error) {
				return "1.2.0.0", nil
			},
			Download: func(ctx context.Context, rel guiRelease, minVersion string) (string, error) {
				downloaded = append(downloaded, "r2")
				if _, err := validateMSIXVersion(newR2Pkg, "claude", "amd64", minVersion); err != nil {
					return "", err
				}
				return newR2Pkg, nil
			},
		},
	}

	file, source, err := selectWindowsGUICandidate(context.Background(), "claude", "amd64", "1.2.0.0", candidates, nil, nil)
	if err != nil {
		t.Fatalf("expected R2 target package to be selected, got err=%v", err)
	}
	if file != newR2Pkg || source != "mirror" {
		t.Fatalf("got (%q, %q), want (%q, mirror)", file, source, newR2Pkg)
	}
	// Pre-download version filter should skip downloading the stale Store package completely.
	if strings.Join(downloaded, ",") != "r2" {
		t.Fatalf("expected only R2 to be downloaded, got %v", downloaded)
	}
}

func TestWindowsUpdateRejectsAllStaleSourcesAndPreservesExistingInstall(t *testing.T) {
	oldStorePkg := makeVersionedMSIX(t, "AnthropicPBC.Claude", claudePublisher, "x64", "1.1.0.0")
	oldOfficialPkg := makeVersionedMSIX(t, "AnthropicPBC.Claude", claudePublisher, "x64", "1.1.5.0")

	candidates := []winGUICandidate{
		{
			Source:     "rg-adguard",
			DiagSource: "rg-adguard",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://tlu.dl.delivery.mp.microsoft.com/old.msix", Version: "1.1.0.0", Format: "msix"}, true, nil
			},
			Download: func(ctx context.Context, rel guiRelease, minVersion string) (string, error) {
				if _, err := validateMSIXVersion(oldStorePkg, "claude", "amd64", minVersion); err != nil {
					return "", err
				}
				return oldStorePkg, nil
			},
		},
		{
			Source:     "official",
			DiagSource: "official",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				// Simulate missing Range probe so version is checked after download via AppxManifest.xml.
				return "", guiRelease{URL: "https://claude.ai/api/desktop/win32/x64/msix/latest/redirect", Format: "msix"}, true, nil
			},
			Download: func(ctx context.Context, rel guiRelease, minVersion string) (string, error) {
				if _, err := validateMSIXVersion(oldOfficialPkg, "claude", "amd64", minVersion); err != nil {
					return "", err
				}
				return oldOfficialPkg, nil
			},
		},
	}

	file, _, err := selectWindowsGUICandidate(context.Background(), "claude", "amd64", "1.2.0.0", candidates, nil, nil)
	if err == nil || file != "" {
		t.Fatalf("expected failure when all sources are below target 1.2.0.0, got file=%q err=%v", file, err)
	}
	if !strings.Contains(err.Error(), "目标版本 1.2.0.0") || !strings.Contains(err.Error(), "已保留当前") {
		t.Fatalf("unexpected error message: %v", err)
	}
	if friendly := installErrorMessage(err); !strings.Contains(friendly, "目标版本 1.2.0.0") {
		t.Fatalf("installErrorMessage hid target-version error: %q", friendly)
	}
}

func TestVerifyGUIInstallStateRequiresActualOSVersionToMeetTarget(t *testing.T) {
	m := newToolManager()
	m.root = t.TempDir()
	m.recordGUI("claude", guiInfo{Path: `C:\Apps\Claude.exe`, Version: "1.1.0.0"})

	if err := m.verifyGUIInstallState("claude", true, "1.2.0.0"); err == nil {
		t.Fatal("expected error when OS still reports 1.1.0.0 after updating to 1.2.0.0")
	}

	m.recordGUI("claude", guiInfo{Path: `C:\Apps\Claude.exe`, Version: "1.2.0.0"})
	if err := m.verifyGUIInstallState("claude", true, "1.2.0.0"); err != nil {
		t.Fatalf("expected exact target version to pass: %v", err)
	}

	m.recordGUI("claude", guiInfo{Path: `C:\Apps\Claude.exe`, Version: "1.2.1.0"})
	if err := m.verifyGUIInstallState("claude", true, "1.2.0.0"); err != nil {
		t.Fatalf("expected newer-than-target version to pass: %v", err)
	}
}

func TestDarwinUpdateFallsBackToOfficialWhenMirrorIsStale(t *testing.T) {
	var cleaned []string
	var tried []string
	candidates := []darwinGUICandidate{
		{
			Source:     "mirror",
			DiagSource: "override-mirror",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://dl.jieshangai.com/gui/claude/mac.zip", Format: "zip"}, true, nil
			},
			Download: func(context.Context, guiRelease) (string, error) {
				tried = append(tried, "mirror")
				return "/tmp/stale-mirror.zip", nil
			},
			Prepare: func(context.Context, string, guiRelease) (darwinGUIPrepared, error) {
				return darwinGUIPrepared{
					AppPath: "/tmp/stage-mirror/Claude.app",
					AppName: "Claude.app",
					Version: "1.1.0",
					Cleanup: func() { cleaned = append(cleaned, "mirror") },
				}, nil
			},
		},
		{
			Source:     "official",
			DiagSource: "official",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://downloads.claude.ai/releases/darwin/universal/Claude-1.2.0.zip", Version: "1.2.0", Format: "zip"}, true, nil
			},
			Download: func(context.Context, guiRelease) (string, error) {
				tried = append(tried, "official")
				return "/tmp/official-1.2.0.zip", nil
			},
			Prepare: func(context.Context, string, guiRelease) (darwinGUIPrepared, error) {
				return darwinGUIPrepared{
					AppPath: "/tmp/stage-official/Claude.app",
					AppName: "Claude.app",
					Version: "1.2.0",
					Cleanup: func() { cleaned = append(cleaned, "official") },
				}, nil
			},
		},
	}

	var notes []string
	prepared, source, err := selectDarwinGUICandidate(context.Background(), "1.2.0", candidates, func(s string) { notes = append(notes, s) }, nil)
	if err != nil {
		t.Fatalf("expected official fallback to succeed when mirror is stale, got err=%v", err)
	}
	if source != "official" || prepared.Version != "1.2.0" {
		t.Fatalf("got source=%q version=%q, want official 1.2.0", source, prepared.Version)
	}
	if strings.Join(tried, ",") != "mirror,official" {
		t.Fatalf("expected mirror then official, got %v", tried)
	}
	if strings.Join(cleaned, ",") != "mirror" {
		t.Fatalf("expected stale mirror stage to be cleaned up immediately, got %v", cleaned)
	}
}

func TestDarwinUpdateRejectsAllStaleSourcesAndPreservesExistingInstall(t *testing.T) {
	cleaned := 0
	candidates := []darwinGUICandidate{
		{
			Source:     "mirror",
			DiagSource: "override-mirror",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://dl.jieshangai.com/gui/claude/mac.zip", Format: "zip"}, true, nil
			},
			Download: func(context.Context, guiRelease) (string, error) { return "/tmp/m.zip", nil },
			Prepare: func(context.Context, string, guiRelease) (darwinGUIPrepared, error) {
				return darwinGUIPrepared{AppName: "Claude.app", Version: "1.1.0", Cleanup: func() { cleaned++ }}, nil
			},
		},
		{
			Source:     "official",
			DiagSource: "official",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				return "", guiRelease{URL: "https://downloads.claude.ai/releases/darwin/universal/Claude.zip", Format: "zip"}, true, nil
			},
			Download: func(context.Context, guiRelease) (string, error) { return "/tmp/o.zip", nil },
			Prepare: func(context.Context, string, guiRelease) (darwinGUIPrepared, error) {
				return darwinGUIPrepared{AppName: "Claude.app", Version: "1.1.5", Cleanup: func() { cleaned++ }}, nil
			},
		},
	}

	_, _, err := selectDarwinGUICandidate(context.Background(), "1.2.0", candidates, nil, nil)
	if err == nil {
		t.Fatal("expected error when all macOS sources are below target 1.2.0")
	}
	if cleaned != 2 {
		t.Fatalf("expected both stale stages to be cleaned up, got %d", cleaned)
	}
	if !strings.Contains(err.Error(), "目标版本 1.2.0") || !strings.Contains(err.Error(), "已保留当前") {
		t.Fatalf("unexpected error: %v", err)
	}
	if friendly := installErrorMessage(err); !strings.Contains(friendly, "目标版本 1.2.0") {
		t.Fatalf("installErrorMessage hid macOS target-version error: %q", friendly)
	}
}
