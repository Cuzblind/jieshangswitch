//go:build !windows

package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistentToolPathUnixIsIdempotentAndRemovable(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("unix path implementation only")
	}
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	dir := filepath.Join(home, ".jieshangai", "tools", "bin")
	if err := ensureUserPath(dir); err != nil {
		t.Fatal(err)
	}
	if err := ensureUserPath(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".zprofile", ".bash_profile"} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(b), pathBlockStart); got != 1 {
			t.Fatalf("%s block count=%d", name, got)
		}
	}
	if err := removeUserPath(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".zprofile", ".bash_profile"} {
		b, err := os.ReadFile(filepath.Join(home, name))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), pathBlockStart) || strings.Contains(string(b), dir) {
			t.Fatalf("%s still contains managed path", name)
		}
	}
}

func TestPathEditLeavesUnownedShellContentAlone(t *testing.T) {
	for _, body := range []string{
		"export KEEP=1\r\nexport KEEP2=2\r\n",
		pathBlockStart + "\nexport KEEP=1\n",
		"export KEEP=1\n" + pathBlockEnd + "\n",
		pathBlockStart + "\nexport KEEP=1\n" + pathBlockEnd + "\n",
	} {
		home := t.TempDir()
		t.Setenv("RELAY_HOME", home)
		p := filepath.Join(home, ".zprofile")
		if err := os.WriteFile(p, []byte(body), 0640); err != nil {
			t.Fatal(err)
		}
		check := func(want string) {
			t.Helper()
			b, err := os.ReadFile(p)
			if err != nil || string(b) != want {
				t.Fatalf("unrelated shell content changed, got %q, want %q: %v", b, want, err)
			}
			st, err := os.Stat(p)
			if err != nil || st.Mode().Perm() != 0640 {
				t.Fatal("profile mode lost", err)
			}
		}
		if err := removePersistentToolPath(); err != nil {
			t.Fatal(err)
		}
		check(body)
		if err := ensurePersistentToolPath(); err != nil {
			t.Fatal(err)
		}
		if err := ensurePersistentToolPath(); err != nil {
			t.Fatal(err)
		}
		if err := removePersistentToolPath(); err != nil {
			t.Fatal(err)
		}
		check(body)
	}
}

func TestManagedCLIStaysReadyIfTerminalPathCannotBeSaved(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	m := newToolManager()
	m.probeCLI = func(agent string) (toolEntry, cliProbe) {
		return toolEntry{Program: filepath.Join(m.root, agent, "cli"), Version: "1.2.3"}, cliFound
	}
	// A non-file at the startup path must neither be replaced nor prevent
	// a verified tool from being launched through the app.
	locked := filepath.Join(home, ".zprofile")
	if err := os.Mkdir(locked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.install(t.Context(), "codex", "cli", nil); err != nil {
		t.Fatalf("mistook terminal setup for a failed installation: %v", err)
	}
	status := m.state("codex")
	if !status.CLIInstalled || status.CLIInstall == nil || status.CLIInstall.Status != "ready" ||
		status.CLIInstall.Failure != nil || !strings.Contains(status.CLIInstall.Notice, "终端") {
		t.Fatal("missing non-blocking path notice", status.CLIInstall)
	}
	if err := os.Remove(locked); err != nil {
		t.Fatal(err)
	}
	if err := m.install(t.Context(), "codex", "cli", nil); err != nil || m.state("codex").CLIInstall.Notice != "" {
		t.Fatal("warning did not clear after repair", err)
	}
}
