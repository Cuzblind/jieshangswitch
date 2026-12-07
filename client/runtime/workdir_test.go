package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkDirPersistenceAndLaunchDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	desktop := filepath.Join(home, "Desktop")
	if err := os.MkdirAll(desktop, 0o755); err != nil {
		t.Fatal(err)
	}

	// Default points to Desktop/接上AI工作区 without eagerly creating it on snapshot.
	dir, recent := workDirSnapshot()
	wantDefault := filepath.Join(desktop, defaultWorkspaceFolderName)
	if dir != wantDefault {
		t.Fatalf("default workDir = %q, want %q", dir, wantDefault)
	}
	if len(recent) != 0 {
		t.Fatalf("expected empty recentDirs, got %v", recent)
	}
	if _, err := os.Stat(wantDefault); !os.IsNotExist(err) {
		t.Fatalf("snapshot should not eagerly create default workspace dir")
	}

	// Launch resolves and creates the default folder on demand.
	resolved := resolveLaunchWorkDir()
	if resolved != wantDefault {
		t.Fatalf("resolveLaunchWorkDir = %q, want %q", resolved, wantDefault)
	}
	if st, err := os.Stat(wantDefault); err != nil || !st.IsDir() {
		t.Fatalf("expected default workspace dir to be created on launch: %v", err)
	}

	// Setting a real user directory persists and deduplicates recentDirs.
	projA := filepath.Join(home, "paper-a")
	projB := filepath.Join(home, "paper-b")
	_ = os.MkdirAll(projA, 0o755)
	_ = os.MkdirAll(projB, 0o755)

	got, rec, err := setWorkDir(projA)
	if err != nil || got != projA || len(rec) != 1 || rec[0] != projA {
		t.Fatalf("setWorkDir(A) = (%q, %v, %v)", got, rec, err)
	}
	got, rec, err = setWorkDir(projB)
	if err != nil || got != projB || len(rec) != 2 || rec[0] != projB || rec[1] != projA {
		t.Fatalf("setWorkDir(B) = (%q, %v, %v)", got, rec, err)
	}
	if resolveLaunchWorkDir() != projB {
		t.Fatalf("expected resolveLaunchWorkDir to return chosen dir %q", projB)
	}

	// Invalid / non-existent directory is rejected without corrupting state.
	if _, _, err := setWorkDir(filepath.Join(home, "does-not-exist")); err == nil {
		t.Fatal("expected error for missing directory")
	}
	if _, _, err := setWorkDir("relative/path"); err == nil {
		t.Fatal("expected error for relative path")
	}

	// Resetting with empty string returns to default workspace.
	got, _, err = setWorkDir("")
	if err != nil || got != wantDefault {
		t.Fatalf("reset workDir = (%q, %v), want %q", got, err, wantDefault)
	}
}

func TestWorkDirSnapshotUsesCacheWhileFilesystemRefreshIsBusy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	selected := filepath.Join(home, "selected")
	if err := os.Mkdir(selected, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := setWorkDir(selected); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(selected); err != nil {
		t.Fatal(err)
	}

	workDirMu.Lock()
	state := *workDirCache.Load()
	state.expires = time.Time{}
	workDirCache.Store(&state)
	result := make(chan string, 1)
	go func() {
		dir, _ := workDirSnapshot()
		result <- dir
	}()
	select {
	case dir := <-result:
		workDirMu.Unlock()
		if dir != selected {
			t.Fatalf("snapshot revalidated on the hot path: %q", dir)
		}
	case <-time.After(time.Second):
		workDirMu.Unlock()
		<-result
		t.Fatal("snapshot waited for filesystem refresh lock")
	}

	workDirSnapshot() // Trigger the refresh after releasing the lock.
	workDirMu.Lock()
	workDirMu.Unlock() // Wait for the triggered refresh to complete.
	if dir, recent := workDirSnapshot(); dir != defaultWorkspaceDir(home) || len(recent) != 0 {
		t.Fatalf("refresh kept removed folder: %q, %v", dir, recent)
	}
}

func TestWorkDirSnapshotImmediatelyTracksConcurrentMutations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	a, b := filepath.Join(home, "A"), filepath.Join(home, "B")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := setWorkDir(a); err != nil {
		t.Fatal(err)
	}

	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 100 {
				dir, recent := workDirSnapshot()
				if len(recent) == 0 || dir != recent[0] || (dir != a && dir != b) {
					t.Errorf("inconsistent cached work directory: %q, %v", dir, recent)
					return
				}
				recent[0] = "caller mutation"
			}
		})
	}
	defer readers.Wait()
	for range 20 {
		for _, want := range []string{b, a} {
			if _, recent, err := setWorkDir(want); err != nil {
				t.Fatal(err)
			} else {
				recent[0] = "mutation result changed by caller"
			}
			if dir, recent := workDirSnapshot(); dir != want || len(recent) != 2 || recent[0] != want {
				t.Fatalf("snapshot after set %q = %q, %v", want, dir, recent)
			}
		}
	}
}

func TestSetWorkDirRefusesCorruptedStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	if _, _, err := setWorkDir(home); err != nil {
		t.Fatal(err)
	}
	path := workDirStorePath()
	for _, data := range []string{"null", "[]", "{\"workDir\":1}", "{\"workDir\":"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{home, ""} {
			if _, _, err := setWorkDir(dir); err == nil || !strings.Contains(err.Error(), "损坏") {
				t.Fatalf("set %q on corrupted store %q: %v", dir, data, err)
			}
			assertRuntimeFile(t, path, data)
		}
		if dir, _ := workDirSnapshot(); dir != home {
			t.Fatalf("failed mutation changed cached directory to %q", dir)
		}
	}
}
