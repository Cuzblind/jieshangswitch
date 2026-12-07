package clientruntime

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestEnablePromptKeepsHandWrittenFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("RELAY_HOME", home)
	target := filepath.Join(home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("我手写的规则\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := SavePrompt("claude", "", "论文写作", "请用学术语气")
	if err != nil {
		t.Fatal(err)
	}
	if list, err = EnablePrompt("claude", list[0].ID); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "请用学术语气" {
		t.Fatalf("live file = %q", got)
	}
	backup := false
	for _, p := range list {
		if strings.Contains(p.Content, "我手写的规则") && !p.Enabled {
			backup = true
		}
	}
	if !backup {
		t.Fatalf("hand-written file was not preserved: %+v", list)
	}
}

func TestEnabledPromptFollowsEditsAndCannotBeDeleted(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	list, _ := SavePrompt("codex", "", "代码审查", "先读测试")
	id := list[0].ID
	if _, err := EnablePrompt("codex", id); err != nil {
		t.Fatal(err)
	}
	if _, err := SavePrompt("codex", id, "代码审查", "先读测试，再改代码"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(homeDir(), ".codex", "AGENTS.md"))
	if string(got) != "先读测试，再改代码" {
		t.Fatalf("live file = %q", got)
	}
	if _, err := DeletePrompt("codex", id); err == nil {
		t.Fatal("deleted an enabled prompt")
	}
	if _, err := EnablePrompt("codex", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := DeletePrompt("codex", id); err != nil {
		t.Fatal(err)
	}
}

func TestPromptRejectsBadInput(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	if _, err := SavePrompt("gemini", "", "x", "y"); err == nil {
		t.Fatal("accepted an unknown assistant")
	}
	if _, err := SavePrompt("claude", "", "  ", "y"); err == nil {
		t.Fatal("accepted an empty name")
	}
	if _, err := SavePrompt("claude", "", "x", strings.Repeat("a", maxPromptContent+1)); err == nil {
		t.Fatal("accepted oversized content")
	}
}

func TestPromptLibraryBudgetCountsEscapedBytesAcrossAssistants(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	if _, err := SavePrompt("claude", "", "已有提示词", strings.Repeat("<", 30<<10)); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, agent := range []string{"claude", "codex"} {
		go func() {
			<-start
			_, err := SavePrompt(agent, "", "新增提示词", strings.Repeat("<", 15<<10))
			results <- err
		}()
	}
	close(start)
	var rejected int
	for range 2 {
		err := <-results
		if errors.Is(err, errPromptLibraryFull) {
			rejected++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	claude, err := ListPrompts("claude")
	if err != nil {
		t.Fatal(err)
	}
	codex, err := ListPrompts("codex")
	if err != nil {
		t.Fatal(err)
	}
	if rejected != 1 || len(claude)+len(codex) != 2 {
		t.Fatalf("cross-assistant writes bypassed the aggregate limit: %d rejected, %d stored", rejected, len(claude)+len(codex))
	}
}

func TestPromptLibraryRejectsOversizedExternalBackupBeforeWriting(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	const agent = "claude"
	list, err := SavePrompt(agent, "", "原有提示词", "original")
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	if _, err := EnablePrompt(agent, id); err != nil {
		t.Fatal(err)
	}
	target, _ := promptTarget(agent)
	handwritten := strings.Repeat("<", 60<<10)
	writeHardeningFixture(t, target, handwritten)
	before, err := os.ReadFile(promptStore(agent))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SavePrompt(agent, id, "变更", "replacement"); !errors.Is(err, errPromptLibraryFull) {
		t.Fatalf("save of an oversized backup returned %v", err)
	}
	if _, err := EnablePrompt(agent, ""); !errors.Is(err, errPromptLibraryFull) {
		t.Fatalf("disable with oversized live edits returned %v", err)
	}
	assertRuntimeFile(t, target, handwritten)
	assertRuntimeFile(t, promptStore(agent), string(before))
}

func TestPromptActionsThroughDesktop(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	app := NewDesktop(Env{}, "test")
	if err := app.DesktopAction(DesktopRequest{Action: "prompt-save", Agent: "claude", Name: "写作", Content: "简洁"}); err != nil {
		t.Fatal(err)
	}
	list := promptSnapshot()["claude"]
	if len(list) != 1 || list[0].Name != "写作" {
		t.Fatalf("cache not updated: %+v", list)
	}
	if err := app.DesktopAction(DesktopRequest{Action: "prompt-enable", Agent: "claude", PromptID: list[0].ID}); err != nil {
		t.Fatal(err)
	}
	if !promptSnapshot()["claude"][0].Enabled {
		t.Fatal("enable not reflected in state")
	}
	if err := app.DesktopAction(DesktopRequest{Action: "prompt-save", Agent: "gemini", Name: "x"}); err == nil {
		t.Fatal("accepted an unknown assistant")
	}
}

func TestSaveActivePromptBacksUpHandWrittenEdits(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			t.Setenv("RELAY_HOME", t.TempDir())
			list, err := SavePrompt(agent, "", "Original", "original")
			if err != nil {
				t.Fatal(err)
			}
			id := list[0].ID
			if _, err := EnablePrompt(agent, id); err != nil {
				t.Fatal(err)
			}
			target, _ := promptTarget(agent)
			const handwritten = "# Handwritten rules\r\n\nKeep spacing.  \n"
			if err := os.WriteFile(target, []byte(handwritten), 0o600); err != nil {
				t.Fatal(err)
			}
			temp := target + ".jieshangai.tmp"
			if err := os.WriteFile(temp, []byte("existing file"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := SavePrompt(agent, id, "Updated", "new content"); err != nil {
				t.Fatal(err)
			}
			assertRuntimeFile(t, target, "new content")
			assertRuntimeFile(t, temp, "existing file")
			list, err = ListPrompts(agent)
			if err != nil || len(list) != 2 {
				t.Fatalf("list after active save = %+v, %v", list, err)
			}
			active, backup := list[0], list[1]
			if active.ID != id || !active.Enabled || active.Content != "new content" || active.Name != "Updated" {
				t.Fatalf("unexpected active prompt: %+v", active)
			}
			if backup.Enabled || backup.Content != handwritten || !strings.Contains(backup.Name, backup.UpdatedAt) {
				t.Fatalf("invalid backup: %+v", backup)
			}
			if _, err := time.Parse(time.RFC3339, backup.UpdatedAt); err != nil {
				t.Fatalf("backup timestamp: %v", err)
			}
			if list, err = SavePrompt(agent, id, "Updated again", "another edit"); err != nil || len(list) != 2 {
				t.Fatalf("unchanged live file created another backup: %+v, %v", list, err)
			}
		})
	}
}

func TestPromptCommitFailureRestoresLiveFile(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	agent := "codex"
	target, _ := promptTarget(agent)
	list, err := SavePrompt(agent, "", "A", "original\n")
	if err != nil {
		t.Fatal(err)
	}
	first := list[0].ID
	list, err = SavePrompt(agent, "", "B", "new content")
	if err != nil {
		t.Fatal(err)
	}
	second := list[1].ID
	if _, err := EnablePrompt(agent, first); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(target, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	mode := runtimeFileMode(t, target)
	registry, err := os.ReadFile(promptStore(agent))
	if err != nil {
		t.Fatal(err)
	}
	preventRegistryWrite(t, promptStore(agent))

	if _, err := SavePrompt(agent, first, "A", "revised"); !os.IsPermission(err) {
		t.Fatalf("save = %v, want permission error", err)
	}
	assertRuntimeFile(t, target, "original\n")
	if _, err := EnablePrompt(agent, second); !os.IsPermission(err) {
		t.Fatalf("enable = %v, want permission error", err)
	}
	assertRuntimeFile(t, target, "original\n")
	if _, err := EnablePrompt(agent, ""); !os.IsPermission(err) {
		t.Fatalf("disable = %v, want permission error", err)
	}
	assertRuntimeFile(t, target, "original\n")
	if got := runtimeFileMode(t, target); got != mode {
		t.Fatalf("rollback mode is %o, want %o", got, mode)
	}

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if _, err := EnablePrompt(agent, second); !os.IsPermission(err) {
		t.Fatalf("enable with missing live file = %v, want permission error", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("rollback should remove newly created file: %v", err)
	}
	assertRuntimeFile(t, promptStore(agent), string(registry))
}

func TestSaveActivePromptLeavesLiveEditsWhenBackupCannotBeSaved(t *testing.T) {
	t.Setenv("RELAY_HOME", t.TempDir())
	const agent = "claude"
	list, err := SavePrompt(agent, "", "A", "saved")
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	if _, err := EnablePrompt(agent, id); err != nil {
		t.Fatal(err)
	}
	target, _ := promptTarget(agent)
	if err := os.WriteFile(target, []byte("hand edits"), 0o600); err != nil {
		t.Fatal(err)
	}
	preventRegistryWrite(t, promptStore(agent))
	if _, err := SavePrompt(agent, id, "A", "replacement"); !os.IsPermission(err) {
		t.Fatalf("save = %v, want permission error", err)
	}
	assertRuntimeFile(t, target, "hand edits")
}
