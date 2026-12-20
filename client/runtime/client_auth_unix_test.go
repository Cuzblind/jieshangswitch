//go:build !windows

package clientruntime

import (
	"os"
	"testing"
)

func TestPrivateOnboardingKeepsHomeMode(t *testing.T) {
	touched := false
	checkOnboardingWrites(t, func(t *testing.T, path string) string {
		if path == os.Getenv("RELAY_HOME") && !touched {
			// A non-private parent catches an erroneous chmod on the directory.
			if err := os.Chmod(path, 0o751); err != nil {
				t.Fatal(err)
			}
			touched = true
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().String()
	}, func(t *testing.T, path string) {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatal("private file mode lost", err)
		}
	})
}

func TestCodexPreservesProfileAndFilePermissions(t *testing.T) {
	checkCodexFiles(t, func(t *testing.T, path string) string {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().String()
	})
}
