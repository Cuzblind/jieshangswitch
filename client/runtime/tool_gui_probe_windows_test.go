//go:build windows

package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Listing every installed package and filtering it was the slow part of the
// desktop-app check; ask for the known package names directly.
func TestInspectGUIQueriesPackagesByName(t *testing.T) {
	script := inspectGUIScript([]string{"AnthropicPBC.Claude", "Claude"})
	if !strings.Contains(script, "Get-AppxPackage -Name") || strings.Contains(script, "Get-AppxPackage |") {
		t.Fatalf("script still lists every package: %s", script)
	}
	if guiProbeTimeout < 20*time.Second {
		t.Fatalf("desktop-app check gives up after %s on a slow machine", guiProbeTimeout)
	}
}

func TestGUIRunningMatchesProcessImagePath(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !guiIsRunning(guiInfo{Path: exe}) {
		t.Fatal("current process was not found")
	}
	if guiIsRunning(guiInfo{Path: filepath.Join(t.TempDir(), filepath.Base(exe))}) {
		t.Fatal("matched an executable with the same name at a different path")
	}
}
