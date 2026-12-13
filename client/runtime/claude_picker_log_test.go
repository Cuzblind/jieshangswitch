package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	pickerStart = "2026-12-13 09:00:00 [info] [managedConfig] configuration at launch { type: 'local' }\r\n"
	pickerOK    = "2026-12-13 09:00:01 [info] [custom-3p] Model discovery: skipped (inferenceModels obviates discovery); picker = 37 (inferenceModels)\r\n"
	pickerEmpty = "[custom-3p] Model discovery: failed (unreachable); picker = 0 (empty)\n"
)

func TestClaudePickerLogRecords(t *testing.T) {
	for _, tc := range []struct {
		name, log, kind string
		count           int
	}{
		{"not launched", pickerOK, "", 0},
		{"loaded", pickerStart + pickerOK, "loaded", 37},
		{"local gateway", pickerStart + "[custom-3p] Credentials loaded { configSource: 'local', provider: 'gateway' }\n" + pickerOK, "loaded", 37},
		{"multiline source", "2026-12-13 09:00:00.123 [info]  [managedConfig] configuration at launch {\n  type: 'managed',\n  remote: false\n}\n" + pickerOK, "other-source", 37},
		{"foreign error", "[managedConfig] configuration at launch { type: 'bootstrap' }\n[custom-3p] Credentials read failed\n", "other-source", 0},
		{"managed", "[managedConfig] configuration at launch { type: 'managed', remote: false }\n" + pickerOK, "other-source", 37},
		{"bootstrap", "[managedConfig] configuration at launch { type: 'local', remote: true }\n" + pickerOK, "other-source", 37},
		{"nonlocal credentials", pickerStart + "[custom-3p] Credentials loaded { configSource: 'managed', provider: 'gateway' }\n" + pickerOK, "other-source", 37},
		{"no credential", pickerStart + "[custom-3p] Model discovery: no credential (timed-out); picker = 37 (inferenceModels)\n", "credentials", 0},
		{"before launch summary", "[managedConfig] Failed to read config library file: private-path\n" + pickerStart + pickerOK, "config", 0},
		{"no launch summary", "[managedConfig] Failed to read config library file: private-path\n", "", 0},
		{"empty", pickerStart + pickerEmpty, "empty", 0},
		{"discovered", pickerStart + "[custom-3p] Model discovery: 4 found in 20ms; picker = 4 (discovery)\n", "other-source", 4},
		{"session host", pickerStart + "[custom-3p] Model discovery: skipped; picker = 7 (session host)\n", "other-source", 7},
		{"retry", pickerStart + pickerEmpty + pickerOK, "loaded", 37},
		{"later empty", pickerStart + pickerOK + pickerEmpty, "empty", 0},
		{"later launch", pickerStart + pickerOK + pickerStart, "", 0},
		{"new launch after error", pickerStart + "[custom-3p] Credentials read failed\n" + pickerStart + pickerOK, "loaded", 37},
		{"secret read failed", pickerStart + "[error] [custom-3p] Credentials read failed, staying in 3P mode (degraded): private-text\n" + pickerOK, "credentials", 0},
		{"degraded", pickerStart + "[custom-3p] 3P mode active (degraded - no valid credentials)\n" + pickerEmpty, "credentials", 0},
		{"policy", pickerStart + "[managedConfig] Managed configuration is invalid; local settings are disabled\n" + pickerOK, "config", 0},
		{"profile", pickerStart + "[managedConfig] Failed to read config library meta: private-path\n" + pickerOK, "config", 0},
		{"unauthorized", pickerStart + "[custom-3p] Model discovery: failed (auth, HTTP 401); picker = 37 (inferenceModels)\n", "rejected", 0},
		{"probe rejected", pickerStart + pickerOK + "[warn] [custom-3p] credential rejected by server {channel: 'probe'}\n", "rejected", 0},
		{"embedded", pickerStart + "[renderer] unrelated " + pickerOK, "", 0},
		{"wrong event", pickerStart + "[custom-3p] unrelated; picker = 37 (inferenceModels)\n", "", 0},
		{"no newline", pickerStart + strings.TrimSpace(pickerOK), "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseClaudePickerLog([]byte(tc.log)); got != (claudePickerResult{Kind: tc.kind, Count: tc.count}) {
				t.Fatalf("got %+v, want %q / %d", got, tc.kind, tc.count)
			}
		})
	}
}

func TestClaudePickerLogLaunchBoundary(t *testing.T) {
	dir := t.TempDir()
	cur := captureClaudePickerLog(dir)
	path := filepath.Join(dir, "logs", "main.log")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(text string, appendOnly bool) {
		t.Helper()
		flag := os.O_TRUNC
		if appendOnly {
			flag = os.O_APPEND
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err = f.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want claudePickerResult) {
		t.Helper()
		if got := readClaudePickerLog(cur); got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	unknown := claudePickerResult{}
	success := claudePickerResult{Kind: "loaded", Count: 37}
	check(unknown)
	write(pickerStart+pickerOK, false)
	check(success)
	cur = captureClaudePickerLog(dir)
	check(unknown)
	write(pickerOK, true) // background instance without a new launch
	check(unknown)
	write(pickerStart+strings.TrimSuffix(pickerOK, "\n"), true)
	check(unknown)
	write("\n", true)
	check(success)
	write(strings.Repeat("x", pickerLogLimit)+"\npartial", false)
	cur = captureClaudePickerLog(dir)
	write(pickerStart+pickerOK, true)
	check(unknown) // continuation of a line from before capture
	write(pickerStart+pickerOK, true)
	check(success) // a large prior log is fine
	write(strings.Repeat("x", pickerLogLimit)+"\n"+pickerStart+pickerOK, true)
	check(unknown) // too much new data to verify safely
	write("previous\n", false)
	cur = captureClaudePickerLog(dir)
	write("replaced\n"+pickerStart+pickerOK, false)
	check(unknown) // same inode, lost boundary
	cur = captureClaudePickerLog(dir)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	write("replaced\n"+pickerStart+pickerOK+pickerStart+pickerOK, false)
	check(unknown) // different inode with a matching prefix
}

func TestClaudePickerLogSkipsSymlinks(t *testing.T) {
	dir := t.TempDir()
	cur := captureClaudePickerLog(dir)
	outside := filepath.Join(t.TempDir(), "other.log")
	if err := os.WriteFile(outside, []byte(pickerStart+pickerOK), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "logs", "main.log")); err != nil {
		t.Skip(err)
	}
	if got := readClaudePickerLog(cur); got != (claudePickerResult{}) {
		t.Fatal("followed symlink")
	}
}
