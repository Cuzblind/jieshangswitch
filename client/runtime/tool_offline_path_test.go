package clientruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The bundle directory may be reached through a link (macOS /var, Windows 8.3
// names): that must not reject a genuine payload, while a payload link leaving
// the bundle must still be refused.
func TestOfflineFileThroughLinkedDirectory(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(base, "linked")
	if err := os.Symlink(real, linked); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	payload := filepath.Join(real, "payload")
	if err := os.WriteFile(payload, []byte("vendor"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := fileDigest(payload)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.WriteFile(outside, []byte("vendor"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(real, "escape")); err != nil {
		t.Fatal(err)
	}
	b := offlineBundle{Files: map[string]string{"payload": hash, "escape": hash}}
	if _, err := offlineFile(linked, b, "payload"); err != nil {
		t.Fatalf("genuine payload rejected: %v", err)
	}
	if _, err := offlineFile(linked, b, "escape"); err == nil {
		t.Fatal("payload link escaping the bundle accepted")
	}
}

// This package uses a tiny executable in a synthetic home. No real CLI,
// installer or user's shell profile is involved.
func TestOfflineCodexOnlyPublishesVerifiedEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	for _, tc := range []string{"invalid-version", "invalid-receipt", "launcher-failure", "valid"} {
		t.Run(tc, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("RELAY_HOME", home)
			m := newToolManager()
			dir := t.TempDir()
			b := offlineBundle{BuildRoot: filepath.Join(dir, "tools"), Files: map[string]string{}}
			put := func(path string, data []byte) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0700); err != nil {
					t.Fatal(err)
				}
			}
			add := func(name string, data []byte) {
				path := filepath.Join(dir, filepath.FromSlash(name))
				put(path, data)
				hash, err := fileDigest(path)
				if err != nil {
					t.Fatal(err)
				}
				b.Files[name] = hash
			}
			jsonData := func(x any) []byte {
				data, err := json.Marshal(x)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			nodeReceipt := filepath.Join(m.root, "node", "active.json")
			previousNode := filepath.Join(m.root, "node", "current", "node")
			previousCLI := filepath.Join(m.root, "codex", "current", "cli")
			put(previousNode, []byte("keep node"))
			put(previousCLI, []byte("keep cli"))
			m.node = previousNode
			prev := toolEntry{Program: previousCLI, Version: "1.0.0"}
			put(nodeReceipt, jsonData(map[string]string{"path": previousNode}))
			if err := m.activateCLI("codex", prev); err != nil {
				t.Fatal(err)
			}
			add("tools/node/active.json", jsonData(map[string]string{"path": filepath.Join(b.BuildRoot, "node/current/node")}))
			add("tools/node/current/node", []byte("#!/bin/sh\necho v24.1.0\n"))
			entry := toolEntry{Program: filepath.Join(b.BuildRoot, "codex/current/cli"), Version: "2.0.0"}
			if tc == "invalid-receipt" {
				entry.Program = filepath.Join(dir, "not-a-tool")
			}
			add("tools/codex/active.json", jsonData(entry))
			version := "2.0.0"
			if tc == "invalid-version" {
				version = "1.0.1"
			}
			add("tools/codex/current/cli", []byte("#!/bin/sh\necho codex "+version+"\n"))
			launcher := filepath.Join(m.root, "bin", "codex")
			if tc == "launcher-failure" {
				if err := os.Remove(launcher); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(launcher, 0700); err != nil {
					t.Fatal(err)
				}
			}
			before := map[string]string{}
			for _, p := range []string{previousNode, previousCLI, nodeReceipt, m.receipt("codex"), launcher} {
				if data, err := os.ReadFile(p); err == nil {
					before[p] = string(data)
				}
			}
			ok, err := m.installOfflineBundle(t.Context(), "codex", dir, b)
			if tc == "valid" {
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				got, valid := m.readEntry("codex")
				if !valid || got.Version != "2.0.0" || !m.cliReady("codex") {
					t.Fatal("not activated")
				}
				out, err := exec.Command(launcher, "--version").Output()
				if err != nil || strings.TrimSpace(string(out)) != "codex 2.0.0" {
					t.Fatal("invalid launcher", err)
				}
				delete(before, nodeReceipt)
				delete(before, m.receipt("codex"))
				delete(before, launcher)
			} else {
				if err == nil || ok {
					t.Error("unexpected success", ok, err)
				}
				if m.node != previousNode {
					t.Error("changed live Node")
				}
			}
			for path, want := range before {
				if data, err := os.ReadFile(path); err != nil || string(data) != want {
					t.Errorf("changed active file %s: %v", filepath.Base(path), err)
				}
			}
		})
	}
}

func TestOfflineCancelAndCorruptPayloadLeaveReceiptsAlone(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		t.Setenv("RELAY_HOME", t.TempDir())
		m := newToolManager()
		dir := t.TempDir()
		b := offlineBundle{BuildRoot: filepath.Join(dir, "tools"), Files: map[string]string{"tools/codex/active.json": "invalid-hash"}}
		for _, p := range []string{m.receipt("codex"), m.receipt("node"), filepath.Join(b.BuildRoot, "codex", "active.json")} {
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		if cancelled {
			cancel()
		}
		ok, err := m.installOfflineBundle(ctx, "codex", dir, b)
		cancel()
		if ok || err == nil || cancelled != errors.Is(err, context.Canceled) {
			t.Fatal(ok, err)
		}
		for _, p := range []string{m.receipt("codex"), m.receipt("node")} {
			if data, e := os.ReadFile(p); e != nil || string(data) != "keep" {
				t.Fatal("changed receipt", e)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(m.root, "offline-*")); len(left) > 0 {
			t.Fatal("failed install not cleaned")
		}
	}
}
