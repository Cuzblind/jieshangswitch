package clientruntime

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
)

const desktopProfileID = "00000000-0000-4000-8000-0000005a1e00"

var guiConfigMu sync.Mutex
var errGUIInUse = errors.New("请先保存任务并退出 Claude 桌面版，再重试同步。")

type guiFileBackup struct {
	Existed         bool   `json:"existed"`
	Data            []byte `json:"data,omitempty"`
	Applied         []byte `json:"applied,omitempty"`
	CredentialScope string `json:"credential_scope,omitempty"`
}

func desktopGUIFiles() []string {
	normal, third := guiConfigDirs()
	lib := filepath.Join(third, "configLibrary")
	return []string{filepath.Join(normal, "claude_desktop_config.json"), filepath.Join(third, "claude_desktop_config.json"), filepath.Join(lib, desktopProfileID+".json"), filepath.Join(lib, "_meta.json")}
}
func guiBackupPath() string { return filepath.Join(paths().Dir(), "desktop-gui-backup.json") }
func readGUIBackups() (map[string]guiFileBackup, error) {
	out := map[string]guiFileBackup{}
	b, e := os.ReadFile(guiBackupPath())
	if os.IsNotExist(e) {
		return out, nil
	}
	if e != nil {
		return out, e
	}
	if e = json.Unmarshal(b, &out); e != nil {
		return out, errors.New("桌面版备份文件无法读取，请联系客服")
	}
	allowed := map[string]bool{}
	for _, p := range desktopGUIFiles() {
		allowed[p] = true
	}
	for p := range out {
		if !allowed[p] {
			return nil, errors.New("桌面版备份包含无效路径")
		}
	}
	return out, nil
}
func readJSONObject(path string) (map[string]any, error) {
	v := map[string]any{}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return v, nil
	}
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(b, &v) != nil || v == nil {
		return nil, errors.New("桌面版现有配置无法读取，请先检查配置")
	}
	return v, nil
}

type DesktopCatalogModel struct {
	DesktopID       *string  `json:"desktop_id,omitempty"`
	ID              string   `json:"id"`
	DisplayName     string   `json:"display_name,omitempty"`
	Vendor          string   `json:"vendor,omitempty"`
	ContextWindow   int      `json:"context_window,omitempty"`
	Visibility      string   `json:"visibility,omitempty"`
	IsLatest        bool     `json:"is_latest,omitempty"`
	IsRecommended   bool     `json:"is_recommended,omitempty"`
	IsCnAlternative bool     `json:"is_cn_alternative,omitempty"`
	RoleLabel       string   `json:"role_label,omitempty"`
	InputCNY        *float64 `json:"input_cny,omitempty"`
	OutputCNY       *float64 `json:"output_cny,omitempty"`
	PriceLabel      string   `json:"price_label,omitempty"`
}

type DesktopClaudeSlots struct {
	Primary string `json:"primary"`
	Sonnet  string `json:"sonnet"`
	Opus    string `json:"opus"`
	Haiku   string `json:"haiku"`
}

type DesktopCatalogPayload struct {
	NeedsReplacement bool                  `json:"needs_replacement,omitempty"`
	DesktopModel     string                `json:"desktop_model,omitempty"`
	GUIModelSynced   bool                  `json:"gui_model_synced,omitempty"`
	GUIModelPending  bool                  `json:"gui_model_pending,omitempty"`
	Enabled          bool                  `json:"enabled"`
	Source           string                `json:"source,omitempty"`
	Version          int64                 `json:"version"`
	Agent            string                `json:"agent"`
	Tier             string                `json:"tier"`
	TierLabel        string                `json:"tier_label,omitempty"`
	DefaultModel     string                `json:"default_model"`
	ActiveModel      string                `json:"active_model,omitempty"`
	ClaudeMode       string                `json:"claude_mode,omitempty"`
	ClaudeSlots      *DesktopClaudeSlots   `json:"claude_slots,omitempty"`
	CnAlternatives   []DesktopCatalogModel `json:"cn_alternatives,omitempty"`
	Models           []DesktopCatalogModel `json:"models"`
}

func configureDesktopGUI(agent, origin, secret string) error {
	return configureDesktopGUIWithCatalog(agent, origin, secret, nil, desktopGUIRunning)
}

const guiKey = "inferenceGatewayApiKey"
const guiOrigin = "inferenceGatewayBaseUrl"

func isSealedGUIKey(key string) bool {
	encoded, ok := strings.CutPrefix(key, "__sealed__:v1:")
	if !ok || len(encoded) == 0 {
		return false
	}
	_, err := base64.StdEncoding.DecodeString(encoded)
	return err == nil
}

// Claude seals the key after our write. Recognize that transition only for our
// managed profile and the connection recorded by our last successful write.
// After observing the seal we retain its exact value in the write receipt.
func matchesGUIKey(profile map[string]any, origin, secret string, receipt guiFileBackup) bool {
	key, _ := profile[guiKey].(string)
	if secret == "" || profile[guiOrigin] != origin {
		return false
	}
	if key == secret {
		return true
	}
	if !isSealedGUIKey(key) {
		return false
	}
	var applied map[string]any
	if json.Unmarshal(receipt.Applied, &applied) != nil || applied[guiOrigin] != origin {
		return false
	}
	// Older receipts contain our last plaintext write and have no scope field.
	if applied[guiKey] == secret {
		return true
	}
	return receipt.CredentialScope == desktopCredentialScope(origin, secret) && applied[guiKey] == key
}

func installedGUIOwnsKey(origin, secret string) bool {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	profile, receipt, err := managedGUIProfile()
	return err == nil && matchesGUIKey(profile, origin, secret, receipt)
}

func managedGUIProfile() (map[string]any, guiFileBackup, error) {
	path := desktopGUIFiles()[2]
	backups, err := readGUIBackups()
	if err != nil {
		return nil, guiFileBackup{}, err
	}
	profile, err := readJSONObject(path)
	return profile, backups[path], err
}

// Read the existing managed desktop choice when upgrading a pre-split profile.
func installedClaudeDesktopModel(origin, secret string) string {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	profile, receipt, err := managedGUIProfile()
	if err != nil || !matchesGUIKey(profile, origin, secret, receipt) {
		return ""
	}
	return firstGUIModel(profile)
}

func firstGUIModel(profile map[string]any) string {
	entries, _ := profile["inferenceModels"].([]any)
	if len(entries) == 0 {
		return ""
	}
	entry, _ := entries[0].(map[string]any)
	id, _ := entry["name"].(string)
	if !strings.HasPrefix(strings.ToLower(id), "claude-") {
		return ""
	}
	return id
}

func configureDesktopGUIWithCatalog(agent, origin, secret string, cat *DesktopCatalogPayload, running func(string) bool) error {
	if !validAgent(agent) || secret == "" || (origin != ProductionOrigin && origin != TestOrigin) {
		return errors.New("请先接上这个助手")
	}
	if agent == "codex" {
		return nil
	} // Same user config.toml as CLI; its key comes from the persisted user env variable install.ps1 writes (Set-CodexProcessEnv), which shell-activated GUI processes also inherit.
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	if guiManagedElsewhere() {
		return errors.New("桌面版已由管理员配置，接上AI不会覆盖系统策略")
	}
	files := desktopGUIFiles()
	backups, e := readGUIBackups()
	if e != nil {
		return e
	}
	profilePath := files[2]
	changes, e := desiredGUIFiles(origin, secret, cat, backups[profilePath])
	if e != nil {
		return e
	}
	// Don't rewrite a live desktop configuration underneath an active task.
	if running != nil && running(agent) {
		if !guiFilesMatch(changes) {
			return errGUIInUse
		}
		// Record a newly sealed value without rewriting the live profile.
		receipt := backups[profilePath]
		var prior, observed map[string]any
		if json.Unmarshal(receipt.Applied, &prior) == nil && json.Unmarshal(changes[profilePath], &observed) == nil {
			sealed, _ := observed[guiKey].(string)
			if prior[guiOrigin] == origin && prior[guiKey] == secret && isSealedGUIKey(sealed) {
				prior[guiKey] = sealed // Leave unrelated user edits outside the receipt.
				receipt.Applied, e = json.Marshal(prior)
				if e != nil {
					return e
				}
				receipt.CredentialScope = desktopCredentialScope(origin, secret)
				backups[profilePath] = receipt
				return saveGUIBackups(backups)
			}
		}
		return nil
	}
	previous := map[string]guiFileBackup{}
	for _, p := range files {
		b, e := os.ReadFile(p)
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		snapshot := guiFileBackup{Existed: e == nil, Data: b}
		previous[p] = snapshot
		if _, ok := backups[p]; !ok {
			backups[p] = snapshot
		}
	}
	// Save originals before writing. Publish new applied values only after
	// every file was written and verified, so a partial write cannot claim ownership.
	if e = saveGUIBackups(backups); e != nil {
		return e
	}
	for _, p := range files {
		if e = os.MkdirAll(filepath.Dir(p), 0700); e == nil {
			e = writePrivateFile(p, changes[p])
			if e == nil {
				var actual []byte
				actual, e = os.ReadFile(p)
				if e == nil && !bytes.Equal(actual, changes[p]) {
					e = errors.New("桌面配置写入后发生变化")
				}
			}
		}
		if e != nil {
			break
		}
	}
	if e == nil {
		for path, applied := range changes {
			saved := backups[path]
			saved.Applied = applied
			if path == profilePath {
				saved.CredentialScope = desktopCredentialScope(origin, secret)
			}
			backups[path] = saved
		}
		e = saveGUIBackups(backups)
	}
	if e != nil {
		for path, old := range previous {
			if old.Existed {
				_ = writePrivateFile(path, old.Data)
			} else {
				_ = os.Remove(path)
			}
		}
		return errors.New("桌面版接入设置未写完，已尝试恢复原配置")
	}
	return nil
}

func saveGUIBackups(backups map[string]guiFileBackup) error {
	if err := os.MkdirAll(filepath.Dir(guiBackupPath()), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(backups)
	if err != nil {
		return err
	}
	return writePrivateFile(guiBackupPath(), data)
}

func desiredGUIFiles(origin, secret string, cat *DesktopCatalogPayload, receipt guiFileBackup) (map[string][]byte, error) {
	files := desktopGUIFiles()
	changes := map[string][]byte{}
	for i, p := range files {
		v, e := readJSONObject(p)
		if e != nil {
			return nil, e
		}
		switch i {
		case 0, 1:
			v["deploymentMode"] = "3p"
		case 2:
			v["inferenceProvider"] = "gateway"
			if !matchesGUIKey(v, origin, secret, receipt) {
				v[guiKey] = secret
			}
			v[guiOrigin] = origin
			v["inferenceGatewayAuthScheme"] = "bearer"
			if cat != nil {
				delete(v, "defaultModel")
				if !cat.Enabled || len(cat.Models) == 0 {
					delete(v, "inferenceModels")
				} else {
					// Official Claude Desktop 3p gateway schema:
					// inferenceModels entries use { name, labelOverride } and the first item is the default model.
					ordered := make([]DesktopCatalogModel, 0, len(cat.Models))
					for _, m := range cat.Models {
						if cat.DefaultModel != "" && m.ID == cat.DefaultModel {
							ordered = append(ordered, m)
						}
					}
					for _, m := range cat.Models {
						if cat.DefaultModel == "" || m.ID != cat.DefaultModel {
							ordered = append(ordered, m)
						}
					}
					models := make([]map[string]any, 0, len(ordered))
					for _, m := range ordered {
						name := m.ID
						if m.DesktopID != nil && *m.DesktopID != "" {
							name = *m.DesktopID
						}
						item := map[string]any{"name": name}
						if label := m.DisplayName; label != "" && label != name {
							item["labelOverride"] = label
						} else if name != m.ID {
							item["labelOverride"] = m.ID
						}
						models = append(models, item)
					}
					v["inferenceModels"] = models
				}
			}
		case 3:
			entries := []any{}
			if value, ok := v["entries"]; ok {
				var good bool
				entries, good = value.([]any)
				if !good {
					return nil, errors.New("桌面版配置列表格式无效")
				}
			}
			found := false
			for _, entry := range entries {
				if row, ok := entry.(map[string]any); ok && row["id"] == desktopProfileID {
					row["name"] = "接上AI"
					found = true
				}
			}
			if !found {
				entries = append(entries, map[string]string{"id": desktopProfileID, "name": "接上AI"})
			}
			v["entries"] = entries
			v["appliedId"] = desktopProfileID
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		changes[p] = append(b, '\n')
	}
	return changes, nil
}

func guiFilesMatch(changes map[string][]byte) bool {
	for path, desired := range changes {
		actual, err := readJSONObject(path)
		if err != nil {
			return false
		}
		current, err := json.MarshalIndent(actual, "", "  ")
		if err != nil || !bytes.Equal(current, bytes.TrimSpace(desired)) {
			return false
		}
	}
	return true
}

func desktopMenuSynced(origin, secret string, gui *DesktopCatalogPayload) bool {
	if gui.DefaultModel == "" || !gui.Enabled {
		return false
	}
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	backups, err := readGUIBackups()
	if err != nil {
		return false
	}
	files, err := desiredGUIFiles(origin, secret, gui, backups[desktopGUIFiles()[2]])
	return err == nil && !guiManagedElsewhere() && guiFilesMatch(files)
}

// Offline launch needs the active managed menu and connection. Preferences
// or MCP settings changed elsewhere in the same files do not invalidate it.
func offlineClaudeDesktopModel(origin, secret string) string {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	profile, receipt, err := managedGUIProfile()
	if err != nil || guiManagedElsewhere() || !matchesGUIKey(profile, origin, secret, receipt) {
		return ""
	}
	var applied map[string]any
	if json.Unmarshal(receipt.Applied, &applied) != nil || !reflect.DeepEqual(applied["inferenceModels"], profile["inferenceModels"]) {
		return ""
	}
	files, err := desiredGUIFiles(origin, secret, nil, receipt)
	if err != nil || !guiFilesMatch(files) {
		return ""
	}
	return firstGUIModel(profile)
}

func desktopGUIEdited() bool {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	backups, e := readGUIBackups()
	if e != nil {
		return true
	}
	for p, b := range backups {
		current, e := os.ReadFile(p)
		if e != nil {
			return true
		}
		if bytes.Equal(current, b.Applied) {
			continue
		}
		var actual, applied map[string]any
		if json.Unmarshal(current, &actual) != nil || json.Unmarshal(b.Applied, &applied) != nil {
			return true
		}
		if p == desktopGUIFiles()[2] {
			key, _ := applied[guiKey].(string)
			origin, _ := applied[guiOrigin].(string)
			if !isSealedGUIKey(key) && matchesGUIKey(actual, origin, key, b) {
				actual[guiKey] = key
			}
		}
		if !reflect.DeepEqual(actual, applied) {
			return true
		}
	}
	return false
}
func restoreDesktopGUI() error {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	backups, e := readGUIBackups()
	if e != nil {
		return e
	}
	for p, b := range backups {
		if b.Existed {
			if e = writePrivateFile(p, b.Data); e != nil {
				return e
			}
		} else {
			if e = os.Remove(p); e != nil && !os.IsNotExist(e) {
				return e
			}
		}
	}
	if e = os.Remove(guiBackupPath()); e != nil && !os.IsNotExist(e) {
		return e
	}
	return nil
}
