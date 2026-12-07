package clientruntime

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Prompt management is local only: prompts live in ~/.jieshangai/prompts and
// the enabled one is projected into the assistant's own instruction file.
// An existing hand-written file is never overwritten without being saved first.

const (
	maxPromptName    = 80
	maxPromptContent = 32 * 1024
	maxPromptLibrary = 320 << 10
)

type Prompt struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updatedAt"`
}

var (
	promptMu             sync.Mutex
	errPromptLibraryFull = errors.New("提示词库总大小已达到 320 KiB，请缩短或删除部分提示词后再保存")
)

func promptTarget(agent string) (string, error) {
	switch agent {
	case "claude":
		return filepath.Join(homeDir(), ".claude", "CLAUDE.md"), nil
	case "codex":
		return filepath.Join(homeDir(), ".codex", "AGENTS.md"), nil
	}
	return "", errors.New("请选择 Claude Code 或 Codex")
}

func promptStore(agent string) string {
	return filepath.Join(homeDir(), ".jieshangai", "prompts", agent+".json")
}

func newPromptID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func loadPrompts(agent string) ([]Prompt, error) {
	data, err := os.ReadFile(promptStore(agent))
	if os.IsNotExist(err) {
		return []Prompt{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Prompt
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("提示词记录已损坏，原文件未改动")
	}
	return list, nil
}

func savePrompts(agent string, list []Prompt) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(promptStore(agent)), 0o700); err != nil {
		return err
	}
	return writeRuntimeFile(promptStore(agent), data, 0o600)
}

func checkPromptLibrarySize(agent string, list []Prompt) error {
	other := "claude"
	if agent == other {
		other = "codex"
	}
	otherList, err := loadPrompts(other)
	if err != nil {
		return err
	}
	// Measure the same JSON encoding used by the desktop IPC reply. Escaped
	// content and per-prompt metadata both count against the byte budget.
	raw, err := json.Marshal(map[string][]Prompt{agent: list, other: otherList})
	if err != nil {
		return err
	}
	if len(raw) > maxPromptLibrary {
		return errPromptLibraryFull
	}
	return nil
}

func savePromptLibrary(agent string, list []Prompt) ([]Prompt, error) {
	if err := checkPromptLibrarySize(agent, list); err != nil {
		return nil, err
	}
	return list, savePrompts(agent, list)
}

func validatePrompt(name, content string) error {
	if strings.TrimSpace(name) == "" || len([]rune(name)) > maxPromptName {
		return errors.New("名称不能为空，且不超过 80 个字")
	}
	if len(content) > maxPromptContent {
		return errors.New("内容过长，请控制在 32 KB 以内")
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

// syncLive folds hand edits made to the live file back into the enabled prompt,
// or keeps them as a disabled backup when nothing is enabled.
func syncLive(live string, list []Prompt) ([]Prompt, bool) {
	if strings.TrimSpace(live) == "" {
		return list, false
	}
	for i := range list {
		if list[i].Enabled {
			if list[i].Content != live {
				list[i].Content, list[i].UpdatedAt = live, now()
				return list, true
			}
			return list, false
		}
	}
	for _, p := range list {
		if strings.TrimSpace(p.Content) == strings.TrimSpace(live) {
			return list, false
		}
	}
	return append(list, Prompt{ID: newPromptID("backup-"), Name: "原有设置（自动备份）", Content: live, UpdatedAt: now()}), true
}

func commitLivePrompt(agent string, previous runtimeFileSnapshot, content []byte, list []Prompt) error {
	if err := writeUserFile(previous.path, content); err != nil {
		return fmt.Errorf("没能写入助手的提示词文件：%w", err)
	}
	return previous.rollbackOnError(savePrompts(agent, list))
}

func ListPrompts(agent string) ([]Prompt, error) {
	promptMu.Lock()
	defer promptMu.Unlock()
	if _, err := promptTarget(agent); err != nil {
		return nil, err
	}
	return loadPrompts(agent)
}

// SavePrompt creates (empty id) or edits a prompt. Saving an enabled prompt
// updates the live file; saving a disabled one never touches it.
func SavePrompt(agent, id, name, content string) ([]Prompt, error) {
	promptMu.Lock()
	defer promptMu.Unlock()
	target, err := promptTarget(agent)
	if err != nil {
		return nil, err
	}
	if err := validatePrompt(name, content); err != nil {
		return nil, err
	}
	list, err := loadPrompts(agent)
	if err != nil {
		return nil, err
	}
	index := -1
	for i := range list {
		if id != "" && list[i].ID == id {
			index = i
		}
	}
	if id != "" && index < 0 {
		return nil, errors.New("没有找到这条提示词")
	}
	if index < 0 {
		list = append(list, Prompt{ID: newPromptID("p-"), Name: name, Content: content, UpdatedAt: now()})
		return savePromptLibrary(agent, list)
	}
	old := list[index]
	updated := Prompt{ID: id, Name: name, Content: content, UpdatedAt: now(), Enabled: old.Enabled}
	if !old.Enabled {
		list[index] = updated
		return savePromptLibrary(agent, list)
	}
	previous, err := snapshotRuntimeFile(target)
	if err != nil {
		return nil, err
	}
	live := string(previous.data)
	const backupName = "外部修改备份 "
	backupNeeded := live != old.Content && strings.TrimSpace(live) != "" && !slices.ContainsFunc(list, func(p Prompt) bool {
		return !p.Enabled && p.Content == live && strings.HasPrefix(p.Name, backupName)
	})
	if backupNeeded {
		timestamp := now()
		list = append(list, Prompt{
			ID: newPromptID("backup-"), Name: backupName + timestamp,
			Content: live, UpdatedAt: timestamp,
		})
	}
	list[index] = updated
	if err := checkPromptLibrarySize(agent, list); err != nil {
		return nil, err
	}
	if backupNeeded {
		list[index] = old
		if _, err := savePromptLibrary(agent, list); err != nil {
			return nil, err
		}
		list[index] = updated
	}
	if err := commitLivePrompt(agent, previous, []byte(content), list); err != nil {
		return nil, err
	}
	return list, nil
}

// EnablePrompt makes one prompt live. An empty id disables the current one.
func EnablePrompt(agent, id string) ([]Prompt, error) {
	promptMu.Lock()
	defer promptMu.Unlock()
	target, err := promptTarget(agent)
	if err != nil {
		return nil, err
	}
	list, err := loadPrompts(agent)
	if err != nil {
		return nil, err
	}
	chosen := -1
	for i := range list {
		if id != "" && list[i].ID == id {
			chosen = i
		}
	}
	if id != "" && chosen < 0 {
		return nil, errors.New("没有找到这条提示词")
	}
	previous, err := snapshotRuntimeFile(target)
	if err != nil {
		return nil, err
	}
	// Save whatever is in the live file first, so nothing is silently lost.
	list, changed := syncLive(string(previous.data), list)
	if changed {
		// This also covers automatic imports of a hand-written prompt file.
		if err := checkPromptLibrarySize(agent, list); err != nil {
			return nil, err
		}
		if err := savePrompts(agent, list); err != nil {
			return nil, err
		}
	}
	for i := range list {
		list[i].Enabled = i == chosen
	}
	if chosen < 0 && !previous.exists {
		return list, savePrompts(agent, list)
	}
	var content []byte
	if chosen >= 0 {
		content = []byte(list[chosen].Content)
	}
	if err := commitLivePrompt(agent, previous, content, list); err != nil {
		return nil, err
	}
	return list, nil
}

// DeletePrompt refuses to remove the prompt that is currently live.
func DeletePrompt(agent, id string) ([]Prompt, error) {
	promptMu.Lock()
	defer promptMu.Unlock()
	if _, err := promptTarget(agent); err != nil {
		return nil, err
	}
	list, err := loadPrompts(agent)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	found := false
	for _, p := range list {
		if p.ID == id {
			if p.Enabled {
				return nil, errors.New("正在使用的提示词不能删除，请先停用")
			}
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return nil, errors.New("没有找到这条提示词")
	}
	return out, savePrompts(agent, out)
}

// The desktop state is serialized every 200 ms, so it reads this cache instead
// of the files. Only the prompt actions refresh it.
var (
	promptCacheMu sync.Mutex
	promptCache   = map[string][]Prompt{}
)

func cachePrompts(agent string, list []Prompt) {
	promptCacheMu.Lock()
	defer promptCacheMu.Unlock()
	promptCache[agent] = append([]Prompt(nil), list...)
}

func promptSnapshot() map[string][]Prompt {
	promptCacheMu.Lock()
	defer promptCacheMu.Unlock()
	if len(promptCache) == 0 {
		return nil
	}
	out := make(map[string][]Prompt, len(promptCache))
	for agent, list := range promptCache {
		out[agent] = append([]Prompt(nil), list...)
	}
	return out
}
