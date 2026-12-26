//go:build darwin

package clientruntime

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureApp(t *testing.T, root, name, version string) string {
	t.Helper()
	id := "com.openai.codex"
	if name == "Claude.app" {
		id = "com.anthropic.claudefordesktop"
	}
	return fixtureBundle(t, root, name, version, id)
}

func fixtureBundle(t *testing.T, root, name, version, id string) string {
	t.Helper()
	app := filepath.Join(root, name)
	contents := filepath.Join(app, "Contents")
	if err := os.MkdirAll(contents, 0700); err != nil {
		t.Fatal(err)
	}
	if version != "" {
		plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + id + `</string><key>CFBundleShortVersionString</key><string>` + version + `</string></dict></plist>`
		if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestDarwinOnlyAdoptsMatchingDesktopIdentity(t *testing.T) {
	work, system := t.TempDir(), t.TempDir()
	read := func() (guiInfo, error) { return inspectDarwinGUI(t.Context(), "codex", work, system) }
	fixtureBundle(t, work, "ChatGPT.app", "1.0.0", "com.openai.chat")
	if got, err := read(); !errors.Is(err, errGUIProbe) || got.Path != "" {
		t.Errorf("classic app accepted as Codex: %v %v", got, err)
	}
	old := fixtureApp(t, work, "Codex.app", "2.0.0")
	if got, err := read(); err != nil || got.Path != old {
		t.Errorf("legacy Codex not found: %v %v", got, err)
	}
	unified := fixtureApp(t, system, "ChatGPT.app", "3.0.0")
	if got, err := read(); err != nil || got.Path != unified {
		t.Errorf("unified app not found: %v %v", got, err)
	}
	fixtureBundle(t, work, "Claude.app", "4.0.0", "invalid.fixture")
	if got, err := inspectDarwinGUI(t.Context(), "claude", work); !errors.Is(err, errGUIProbe) || got.Path != "" {
		t.Fatal("unrelated application accepted")
	}
}

func TestDarwinLinkedApplicationsAreLaunchOnly(t *testing.T) {
	home, other := t.TempDir(), t.TempDir()
	t.Setenv("RELAY_HOME", home)
	dir := filepath.Join(home, "Applications")
	if err := os.Symlink(other, dir); err != nil {
		t.Fatal(err)
	}
	original := fixtureApp(t, other, "Claude.app", "1.0.0")
	before, err := inspectDarwinGUI(t.Context(), "claude", dir)
	if err != nil || !before.External || before.Path == "" {
		t.Errorf("redirected install offered as managed: %v %v", before, err)
	}
	m := newToolManager()
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) {
		return inspectDarwinGUI(ctx, agent, dir)
	}
	source := fixtureApp(t, t.TempDir(), "Codex.app", "2.0.0")
	if err := m.placeDarwinApp(t.Context(), "codex", guiInfo{}, darwinGUIPrepared{AppName: "Codex.app", AppPath: source, Version: "2.0.0"}, ""); err == nil {
		t.Fatal("wrote through redirected folder")
	}
	if _, err := os.Stat(original); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(other, "Codex.app")); !os.IsNotExist(err) {
		t.Fatal("application written outside managed directory")
	}
}

func TestDarwinPreflightAndInvalidArchivePreserveExistingApp(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	m := newToolManager()
	if err := os.MkdirAll(m.root, 0700); err != nil {
		t.Fatal(err)
	}
	old := fixtureApp(t, t.TempDir(), "Claude.app", "1.0.0")
	for _, step := range []string{"unknown", "removed", "external", "already-newer", "already-installed"} {
		t.Run(step, func(t *testing.T) {
			m.probeGUI = func(context.Context, string) (guiInfo, error) {
				switch step {
				case "unknown":
					return guiInfo{}, errors.New("failed")
				case "removed":
					return guiInfo{}, nil
				case "external":
					return guiInfo{Path: old, Version: "1.0.0", External: true}, nil
				default:
					return guiInfo{Path: old, Version: "3.0.0"}, nil
				}
			}
			err := m.installGUIPlatform(t.Context(), "claude", step != "already-installed", "2.0.0", func(string) { t.Fatal("unexpected download") })
			if (err == nil) != strings.HasPrefix(step, "already") {
				t.Fatal(err)
			}
		})
	}
	for _, file := range []string{"readme.txt", "ChatGPT.app/Contents/Info.plist", "Claude.app/Contents/Info.plist"} {
		name := filepath.Join(t.TempDir(), "package.zip")
		f, err := os.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		w, err := z.Create(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("fixture")); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		agent := "claude"
		if strings.HasPrefix(file, "ChatGPT") {
			agent = "codex"
		}
		if _, err = m.prepareDarwinGUIApp(t.Context(), agent, name, guiRelease{Format: "zip"}, func(string) {}); err == nil {
			t.Fatal("accepted invalid archive")
		}
		if left, err := filepath.Glob(filepath.Join(m.root, "desktop-stage-*")); err != nil || len(left) > 0 {
			t.Fatal("staging not cleaned", left, err)
		}
	}
	if current, err := inspectDarwinGUI(t.Context(), "claude", filepath.Dir(old)); err != nil || current.Version != "1.0.0" {
		t.Fatal(current, err)
	}
}

func TestDarwinInspectionDoesNotConfuseUnreadableAndMissingApps(t *testing.T) {
	user, system := t.TempDir(), t.TempDir()
	inspect := func() (guiInfo, error) { return inspectDarwinGUI(t.Context(), "claude", user, system) }
	if info, err := inspect(); err != nil || info.Path != "" {
		t.Fatalf("empty search: %+v %v", info, err)
	}
	app := fixtureApp(t, user, "Claude.app", "")
	if _, err := inspect(); !errors.Is(err, errGUIProbe) {
		t.Errorf("missing metadata treated as uninstalled: %v", err)
	}
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte("not a plist"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(); !errors.Is(err, errGUIProbe) {
		t.Errorf("damaged metadata treated as uninstalled: %v", err)
	}
	fallback := fixtureApp(t, system, "Claude.app", "1.2.3")
	if info, err := inspect(); err != nil || info.Path != fallback || info.Version != "1.2.3" {
		t.Fatalf("valid second install lost: %+v %v", info, err)
	}
	fixtureApp(t, user, "Claude.app", "1.2.4")
	if info, err := inspect(); err != nil || info.Path != app || info.Version != "1.2.4" {
		t.Fatalf("healthy local app: %+v %v", info, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := inspectDarwinGUI(ctx, "claude", user); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled lookup was conclusive: %v", err)
	}
}

// Use the actual macOS plist reader, ditto and rename operations, exclusively
// inside a temporary home. None of the fixtures contain an executable.
func TestDarwinPlaceKeepsOriginalOnFailureAndOnConcurrentChanges(t *testing.T) {
	for _, scenario := range []string{"fresh", "successful-update", "damaged-copy", "cancel", "uninstalled", "changed", "already-newer", "appeared", "linked", "inconclusive", "collision"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("RELAY_HOME", root)
			apps := filepath.Join(root, "Applications")
			const name = "Claude.app"
			dest := filepath.Join(apps, name)
			m := newToolManager()
			m.root = filepath.Join(root, "managed")
			if err := os.MkdirAll(m.root, 0700); err != nil {
				t.Fatal(err)
			}
			m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) { return inspectDarwinGUI(ctx, agent, apps) }
			before := guiInfo{Path: dest, Version: "1.0.0"}
			source := fixtureApp(t, filepath.Join(root, "official"), name, "2.0.0")
			prepared := darwinGUIPrepared{AppName: name, AppPath: source, Version: "2.0.0"}
			target := "2.0.0"
			want, success, backup := "1.0.0", false, false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if scenario == "fresh" || scenario == "appeared" || scenario == "collision" {
				before = guiInfo{}
				target = ""
			} else if scenario != "uninstalled" && scenario != "linked" {
				fixtureApp(t, apps, name, "1.0.0")
			}
			switch scenario {
			case "fresh":
				want, success = "2.0.0", true
			case "successful-update":
				want, success, backup = "2.0.0", true, true
			case "damaged-copy":
				prepared.Version = "2.0.1"
			case "cancel":
				cancel()
			case "uninstalled":
				want = ""
			case "changed":
				want = "1.5.0"
				fixtureApp(t, apps, name, want)
			case "already-newer", "appeared":
				want, success = "3.0.0", true
				fixtureApp(t, apps, name, want)
			case "linked":
				original := fixtureApp(t, filepath.Join(root, "elsewhere"), name, want)
				if err := os.MkdirAll(apps, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(original, dest); err != nil {
					t.Fatal(err)
				}
			case "inconclusive":
				m.probeGUI = func(context.Context, string) (guiInfo, error) { return guiInfo{}, errors.New("query failed") }
			case "collision":
				fixtureApp(t, apps, name, want)
				m.probeGUI = func(context.Context, string) (guiInfo, error) { return guiInfo{}, nil }
			}
			err := m.placeDarwinApp(ctx, "claude", before, prepared, target)
			if (err == nil) != success {
				t.Fatalf("unexpected install result %v, expected success %v", err, success)
			}
			current, err := inspectDarwinGUI(t.Context(), "claude", apps)
			if err != nil || current.Version != want || current.External != (scenario == "linked") {
				t.Fatalf("current install changed: %+v %v, expected %s", current, err, want)
			}
			backups, err := filepath.Glob(filepath.Join(m.root, "desktop-backup-*"))
			if err != nil || len(backups) > 1 || (len(backups) == 1) != backup {
				t.Fatal("unexpected backups", backups, err)
			}
			if backup {
				if old, err := inspectDarwinGUI(t.Context(), "claude", backups[0]); err != nil || old.Version != "1.0.0" {
					t.Fatal("missing original", old, err)
				}
			}
			if tmp, err := filepath.Glob(filepath.Join(apps, ".jieshangai-*")); err != nil || len(tmp) != 0 {
				t.Fatal("staging not cleaned", tmp, err)
			}
		})
	}
}

func TestDarwinUpdateKeepsCodexShortcutAndClassicApp(t *testing.T) {
	root := t.TempDir()
	t.Setenv("RELAY_HOME", root)
	apps := filepath.Join(root, "Applications")
	classic := fixtureBundle(t, apps, "ChatGPT.app", "4.0.0", "com.openai.chat")
	legacy := fixtureApp(t, apps, "Codex.app", "1.0.0")
	src := fixtureApp(t, t.TempDir(), "ChatGPT.app", "2.0.0")
	m := newToolManager()
	if err := os.MkdirAll(m.root, 0700); err != nil {
		t.Fatal(err)
	}
	m.probeGUI = func(ctx context.Context, agent string) (guiInfo, error) { return inspectDarwinGUI(ctx, agent, apps) }
	before := guiInfo{Path: legacy, Version: "1.0.0"}
	prepared := darwinGUIPrepared{AppName: "ChatGPT.app", AppPath: src, Version: "2.0.0"}
	if err := m.placeDarwinApp(t.Context(), "codex", before, prepared, "2.0.0"); err != nil {
		t.Fatal(err)
	}
	if got, err := inspectDarwinGUI(t.Context(), "codex", apps); err != nil || got.Path != legacy || got.Version != "2.0.0" {
		t.Fatal(got, err)
	}
	raw, err := os.ReadFile(filepath.Join(classic, "Contents", "Info.plist"))
	if err != nil || !strings.Contains(string(raw), "com.openai.chat<") || !strings.Contains(string(raw), "4.0.0<") {
		t.Fatal("modified unrelated classic app", err)
	}
	saved, err := filepath.Glob(filepath.Join(m.root, "desktop-backup-*"))
	if err != nil || len(saved) != 1 {
		t.Fatal(saved, err)
	}
	if got, err := inspectDarwinGUI(t.Context(), "codex", saved[0]); err != nil || got.Version != "1.0.0" {
		t.Fatal("lost backup", got, err)
	}
}
