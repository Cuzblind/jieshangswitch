package clientruntime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func claudeTestLink(st os.FileInfo) bool {
	return st.Mode()&os.ModeSymlink != 0
}

func TestWindowsClaudeDirSelection(t *testing.T) {
	const win10, win11 = 19045, 22000
	for _, tc := range []struct {
		name       string
		build      uint32
		registered []int
		markers    map[int]string
		want       int
		conflict   bool
	}{
		{"clean install", win10, []int{1}, nil, 0, false},
		{"regular client", win10, nil, map[int]string{0: "ant-did"}, 0, false},
		{"uninstalled package residue", win10, nil, map[int]string{1: "logs/main.log"}, 0, false},
		{"Win11 ignores old packages", win11, []int{1}, map[int]string{0: "ant-did", 1: "ant-did"}, 0, false},
		{"Win10 ignores empty cache", win10, []int{1}, map[int]string{1: "configLibrary/_meta.json"}, 0, false},
		{"Win10 official package", win10, []int{1}, map[int]string{0: "configLibrary/_meta.json", 1: "ant-did"}, 1, false},
		{"Win10 store package", win10, []int{2}, map[int]string{1: "ant-did", 2: "logs/main.log"}, 2, false},
		{"two active families", win10, []int{1, 2}, map[int]string{1: "ant-did", 2: "ant-did"}, 0, true},
		{"newer package might be unused", win10, []int{1, 2}, map[int]string{1: "ant-did"}, 0, true},
		{"regular and package both used", win10, []int{2}, map[int]string{0: "logs/main.log", 2: "ant-did"}, 0, true},
		{"package probe failed", win10, []int{-1}, map[int]string{2: "logs/main.log"}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			roots := windowsClaudeRoots(base)
			for idx, marker := range tc.markers {
				f := filepath.Join(roots[idx][1], marker)
				if err := os.MkdirAll(filepath.Dir(f), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			registered := func(family string) (bool, error) {
				if tc.build == win11 {
					t.Fatal("unnecessary package lookup on Windows 11")
				}
				for _, i := range tc.registered {
					if i == -1 {
						return false, errors.New("probe unavailable")
					}
					if family == claudePackageFamilies[i-1] {
						return true, nil
					}
				}
				return false, nil
			}
			normal, third, err := windowsClaudeDirs(base, tc.build, registered, claudeTestLink)
			if normal != filepath.Join(base, "Claude") || third != roots[tc.want][1] || (err != nil) != tc.conflict || (tc.conflict && !errors.Is(err, errGUIAmbiguous)) {
				t.Fatalf("got %q, %q, %v", normal, third, err)
			}
			if _, err := os.Stat(normal); !os.IsNotExist(err) {
				t.Fatal("detection created a Claude profile")
			}
		})
	}
}

func TestWindowsClaudeLinkGuard(t *testing.T) {
	base, target := t.TempDir(), t.TempDir()
	if err := os.Symlink(target, filepath.Join(base, "Packages")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	third := windowsClaudeRoots(base)[1][1]
	if err := os.MkdirAll(third, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(third, "ant-did"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := windowsClaudeDirs(base, 19045, func(string) (bool, error) { return true, nil }, claudeTestLink)
	if !errors.Is(err, errGUIUnsafe) {
		t.Fatalf("routed to directory through a link: %v", err)
	}
}

func TestWindowsClaudeConfigPathRejectsRedirects(t *testing.T) {
	base := t.TempDir()
	roots := windowsClaudeRoots(base)
	profile := filepath.Join(roots[1][1], "configLibrary", "profile.json")
	if !plainClaudePath(base, profile, false, claudeTestLink) {
		t.Fatal("new profile should be writable")
	}
	if err := os.MkdirAll(filepath.Dir(profile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if !plainClaudePath(base, profile, false, claudeTestLink) {
		t.Fatal("blocked ordinary profile")
	}
	for _, name := range []string{"Packages", claudePackageFamilies[0], "LocalCache", "Local", "Claude-3p", "configLibrary", "profile.json"} {
		if plainClaudePath(base, profile, false, func(st os.FileInfo) bool { return st.Name() == name }) {
			t.Errorf("accepted reparse point at %s", name)
		}
	}
	for _, path := range []string{filepath.Dir(profile), filepath.Join(t.TempDir(), "out.json"), profile + string(filepath.Separator) + "child", base, "relative"} {
		if plainClaudePath(base, path, false, claudeTestLink) {
			t.Errorf("accepted invalid file path %q", path)
		}
	}
}

func TestWindowsClaudePolicyKinds(t *testing.T) {
	for _, name := range []string{"disableAutoUpdates", "egressProxyUrl", "autoUpdaterIdleRestartHours", "relaunchEnforcementHours", "DISABLEWSLSESSIONS", "deploymentLogo"} {
		if !claudeBehaviorPolicy(name) {
			t.Errorf("app-only setting %q blocked connection", name)
		}
	}
	for _, name := range []string{"inferenceProvider", "inferenceGatewayApiKey", "inferenceModels", "deploymentMode", "bootstrapUrl", "forceLoginOrgUUID", "coworkEgressAllowedHosts", "selfHostedUrl"} {
		if claudeBehaviorPolicy(name) {
			t.Errorf("connection policy %q ignored", name)
		}
	}
}
