package clientruntime

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
)

const desktopProfileID = "00000000-0000-4000-8000-0000005a1e00"

var guiConfigMu sync.Mutex

// Claude accepts only these identifiers when opening a library entry.
var guiProfileID = regexp.MustCompile(`^[a-f0-9-]{36}$`)
var (
	errGUIInUse     = errors.New("请先保存任务并完全退出 Claude 桌面版（包括托盘），再重试同步。")
	errGUIAmbiguous = errors.New("无法确定 Claude 使用的配置目录，已暂停写入。请检查是否安装了多个版本或指定了自定义数据目录。")
	errGUIManaged   = errors.New("Claude 桌面版由系统或用户策略管理，接上AI未改动配置。请联系设备管理员。")
	errGUIUnsafe    = errors.New("Claude 桌面版配置路径不可用或指向其他位置，已停止写入。请检查目录权限和链接。")
	errGUIChanged   = errors.New("Claude 桌面版配置已变更，请完全退出 Claude 后重新打开。")
)

// This stays inside the engine. A confirmation is valid only for the exact
// connection, model choice and local files the user was asked to switch.
type guiSwitchRequest struct{ stamp [sha256.Size]byte }

type guiWriteOptions struct {
	approved   *guiSwitchRequest
	failedSeal string // fingerprint only, scoped to one observed launch failure
}

func (*guiSwitchRequest) Error() string {
	return "Claude 正在使用另一份配置。请点「打开 Claude」确认是否切换到接上AI。"
}

type guiFileBackup struct {
	Existed         bool   `json:"existed"`
	Edited          bool   `json:"edited,omitempty"`
	Data            []byte `json:"data,omitempty"`
	Applied         []byte `json:"applied,omitempty"`
	CredentialScope string `json:"credential_scope,omitempty"`
}

func desktopGUIFiles() []string {
	return guiFilesAt(guiConfigDirs())
}
func guiFilesAt(normal, third string) []string {
	lib := filepath.Join(third, "configLibrary")
	return []string{filepath.Join(normal, "claude_desktop_config.json"), filepath.Join(third, "claude_desktop_config.json"), filepath.Join(lib, desktopProfileID+".json"), filepath.Join(lib, "_meta.json")}
}
func activeGUIFiles() ([]string, error) {
	if guiManagedElsewhere() {
		return nil, errGUIManaged
	}
	normal, third, err := resolveGUIConfigDirs()
	if err != nil {
		return nil, err
	}
	files := guiFilesAt(normal, third)
	for _, path := range files {
		if !safeGUIConfigPath(path) {
			return nil, errGUIUnsafe
		}
	}
	return files, nil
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
	if e = json.Unmarshal(b, &out); e != nil || out == nil {
		return out, errors.New("桌面版备份文件无法读取，请联系客服")
	}
	allowed := map[string]bool{}
	// An OS upgrade or a change of installer can move Claude's active
	// directory. Keep the exact old paths restorable, never a glob from disk.
	for _, pair := range guiConfigRootCandidates() {
		for _, p := range guiFilesAt(pair[0], pair[1]) {
			allowed[p] = true
		}
	}
	for p := range out {
		if !allowed[p] || !safeGUIConfigPath(p) {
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
	return parseGUIObject(b)
}

func parseGUIObject(b []byte) (map[string]any, error) {
	var v map[string]any
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber() // never round unrelated settings while applying a menu
	if !json.Valid(b) || decoder.Decode(&v) != nil || v == nil {
		return nil, errors.New("桌面版现有配置无法读取，请先检查配置")
	}
	return v, nil
}

type DesktopCatalogModel struct {
	MinCLIVersion     string   `json:"min_cli_version,omitempty"`
	MinRuntimeVersion string   `json:"min_runtime_version,omitempty"`
	DesktopID         *string  `json:"desktop_id,omitempty"`
	ID                string   `json:"id"`
	DisplayName       string   `json:"display_name,omitempty"`
	Vendor            string   `json:"vendor,omitempty"`
	ContextWindow     int      `json:"context_window,omitempty"`
	Visibility        string   `json:"visibility,omitempty"`
	IsLatest          bool     `json:"is_latest,omitempty"`
	IsRecommended     bool     `json:"is_recommended,omitempty"`
	IsCnAlternative   bool     `json:"is_cn_alternative,omitempty"`
	RoleLabel         string   `json:"role_label,omitempty"`
	InputCNY          *float64 `json:"input_cny,omitempty"`
	OutputCNY         *float64 `json:"output_cny,omitempty"`
	PriceLabel        string   `json:"price_label,omitempty"`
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
	GUIModelIssue    string                `json:"gui_model_issue,omitempty"`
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
	files, err := activeGUIFiles()
	if err != nil {
		return nil, guiFileBackup{}, err
	}
	path := files[2]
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
	return configureDesktopProfile(agent, origin, secret, cat, running, guiWriteOptions{})
}

func configureDesktopProfile(agent, origin, secret string, cat *DesktopCatalogPayload, running func(string) bool, opts guiWriteOptions) error {
	if !validAgent(agent) || secret == "" || (origin != ProductionOrigin && origin != TestOrigin) {
		return errors.New("请先接上这个助手")
	}
	if agent == "codex" {
		return nil
	} // Same user config.toml as CLI; its key comes from the persisted user env variable install.ps1 writes (Set-CodexProcessEnv), which shell-activated GUI processes also inherit.
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	files, e := activeGUIFiles()
	if e != nil {
		return e
	}
	backups, e := readGUIBackups()
	if e != nil {
		return e
	}
	profilePath := files[2]
	previous, e := readGUISnapshots(files)
	if e != nil {
		return e
	}
	changes, conflict, e := desiredGUIFiles(files, previous, origin, secret, cat, backups[profilePath])
	if e != nil {
		return e
	}
	// Only retry an unreadable seal on an explicit, online launch. A healthy
	// sealed profile must never be converted back to plaintext on routine sync.
	if opts.failedSeal != "" && cat != nil && cat.Enabled && cat.DefaultModel != "" {
		profile, err := parseGUIObject(changes[profilePath])
		if err != nil {
			return err
		}
		if guiSealFingerprint(origin, secret, profile) == opts.failedSeal {
			profile[guiKey] = secret
			raw, err := json.MarshalIndent(profile, "", "  ")
			if err != nil {
				return err
			}
			changes[profilePath] = append(raw, '\n')
		}
	}
	// A live process can retain older settings and rewrite them on exit. Never
	// stop it or write through it, even with a confirmed profile switch.
	live := running != nil && running(agent)
	// Avoid even a formatting-only rewrite when an installed profile and
	// receipt already match. This also keeps user edits visible to restore.
	matched := conflict == nil && guiFilesMatch(changes)
	if live || matched && len(backups[profilePath].Applied) > 0 {
		if !matched {
			return errGUIInUse
		}
		// Record a newly sealed value without rewriting the live profile.
		receipt := backups[profilePath]
		prior, priorErr := parseGUIObject(receipt.Applied)
		observed, observedErr := parseGUIObject(changes[profilePath])
		if priorErr == nil && observedErr == nil {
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
	if conflict != nil && (cat == nil || !cat.Enabled || cat.DefaultModel == "" || len(cat.Models) == 0) {
		return errGUIModels
	}
	if conflict != nil && (opts.approved == nil || *opts.approved != *conflict) {
		return conflict
	}
	originalBackups := maps.Clone(backups)
	for i, p := range files {
		if !guiSnapshotUnchanged(p, previous[p]) {
			return errGUIChanged
		}
		if saved, ok := backups[p]; !ok {
			backups[p] = previous[p]
		} else if conflict != nil && previous[p].Existed && !sameGUIObject(previous[p].Data, saved.Applied) {
			// A different selection may have appeared after the first install.
			// Preserve it on restore without adopting our own profile or key.
			backups[p], e = backupBeforeSwitch(i, saved, previous[p])
			if e != nil {
				return e
			}
		}
	}
	// Save originals before writing. Publish new applied values only after
	// every file was written and verified, so a partial write cannot claim ownership.
	if e = saveGUIBackups(backups); e != nil {
		return e
	}
	written := make([]string, 0, len(files))
	for _, p := range files {
		if !guiSnapshotUnchanged(p, previous[p]) {
			e = errGUIChanged
			break
		}
		if sameGUIObject(previous[p].Data, changes[p]) {
			continue
		}
		if e = os.MkdirAll(filepath.Dir(p), 0700); e == nil {
			// Don't change Claude's own directory permissions or Windows ACL.
			e = writeRuntimeFile(p, changes[p], 0600)
		}
		if e != nil {
			break
		}
		written = append(written, p)
	}
	if e == nil && !guiFilesMatch(changes) {
		e = errGUIChanged
	}
	if e == nil {
		for path, applied := range changes {
			saved := backups[path]
			// Updating the model receipt must not silently adopt unrelated
			// edits that will be replaced when the original file is restored.
			if prev := previous[path]; prev.Existed && len(saved.Applied) > 0 && guiHasEdits(path, prev.Data, saved) {
				saved.Edited = true
			}
			saved.Applied = applied
			if path == profilePath {
				saved.CredentialScope = desktopCredentialScope(origin, secret)
			}
			backups[path] = saved
		}
		e = saveGUIBackups(backups)
	}
	if e != nil {
		reverted := true
		for _, path := range written {
			if !guiSnapshotUnchanged(path, guiFileBackup{Existed: true, Data: changes[path]}) {
				reverted = false
				continue // never roll back a newer edit from Claude or the user
			}
			old := previous[path]
			if old.Existed {
				reverted = writeRuntimeFile(path, old.Data, 0600) == nil && reverted
			} else {
				reverted = os.Remove(path) == nil && reverted
			}
		}
		if reverted {
			// A future restore must not delete a file we never installed.
			if len(originalBackups) == 0 {
				_ = os.Remove(guiBackupPath())
			} else {
				_ = saveGUIBackups(originalBackups)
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
	return writeRuntimeFile(guiBackupPath(), data, 0600)
}

func readGUISnapshots(files []string) (map[string]guiFileBackup, error) {
	previous := make(map[string]guiFileBackup, len(files))
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		previous[p] = guiFileBackup{Existed: err == nil, Data: b}
	}
	return previous, nil
}

func guiSnapshotUnchanged(path string, before guiFileBackup) bool {
	if !safeGUIConfigPath(path) {
		return false
	}
	b, err := os.ReadFile(path)
	if !before.Existed {
		return os.IsNotExist(err)
	}
	return err == nil && bytes.Equal(b, before.Data)
}

func sameGUIObject(existing, desired []byte) bool {
	if bytes.Equal(existing, desired) {
		return true
	}
	obj, err := parseGUIObject(existing)
	if err != nil {
		return false
	}
	canonical, err := json.MarshalIndent(obj, "", "  ")
	return err == nil && bytes.Equal(canonical, bytes.TrimSpace(desired))
}

func backupBeforeSwitch(index int, saved, current guiFileBackup) (guiFileBackup, error) {
	now, err := parseGUIObject(current.Data)
	if err != nil {
		return saved, err
	}
	if index == 2 {
		// Do not make a credential we installed part of a future restore.
		applied, err := parseGUIObject(saved.Applied)
		if err == nil && now[guiOrigin] != nil && !reflect.DeepEqual(now[guiOrigin], applied[guiOrigin]) && !reflect.DeepEqual(now[guiKey], applied[guiKey]) {
			saved.Data, saved.Existed = current.Data, true
		}
		return saved, nil
	}
	before := map[string]any{}
	if saved.Existed {
		before, err = parseGUIObject(saved.Data)
		if err != nil {
			return saved, err
		}
	}
	undo := func(key string, managed any) {
		if now[key] == managed {
			delete(now, key)
			if original, ok := before[key]; ok {
				now[key] = original
			}
		}
	}
	if index < 2 {
		undo("deploymentMode", "3p")
	} else {
		undo("appliedId", desktopProfileID)
		originalEntries, _ := before["entries"].([]any)
		entries, _ := now["entries"].([]any)
		var keep []any
		for _, item := range entries {
			row, _ := item.(map[string]any)
			if row["id"] != desktopProfileID {
				keep = append(keep, item)
			}
		}
		for _, item := range originalEntries {
			if row, _ := item.(map[string]any); row["id"] == desktopProfileID {
				keep = append(keep, item)
			}
		}
		delete(now, "entries")
		if len(keep) > 0 || originalEntries != nil {
			now["entries"] = append([]any{}, keep...)
		}
	}
	if reflect.DeepEqual(now, before) {
		return saved, nil
	}
	saved.Data, err = json.MarshalIndent(now, "", "  ")
	saved.Existed = true
	return saved, err
}

// Claude prefers a locally selected bootstrap over appliedId. Only an explicit
// choice may displace that bootstrap or a foreign provider. Bind it to the
// observed files, so a later user edit cannot inherit a prior confirmation.
func desiredGUIFiles(files []string, previous map[string]guiFileBackup, origin, secret string, cat *DesktopCatalogPayload, receipt guiFileBackup) (map[string][]byte, *guiSwitchRequest, error) {
	changes := map[string][]byte{}
	needsSwitch := false
	for i, p := range files {
		v := map[string]any{}
		if old := previous[p]; old.Existed {
			var e error
			v, e = parseGUIObject(old.Data)
			if e != nil {
				return nil, nil, e
			}
		}
		switch i {
		case 0, 1:
			if v["deploymentMode"] == "1p" {
				needsSwitch = true
			}
			v["deploymentMode"] = "3p"
		case 2:
			ours := matchesGUIKey(v, origin, secret, receipt)
			kind, _ := v["inferenceCredentialKind"].(string)
			// Without an explicit kind, helper and interactive credentials
			// take precedence over the static gateway key.
			competingAuth := kind != "static" && (v["inferenceCredentialKind"] != nil ||
				v["inferenceCredentialHelper"] != nil || v["inferenceCredentialHelperWindows"] != nil ||
				v["inferenceGatewayOidc"] != nil || v["inferenceIdpOidc"] != nil ||
				v["inferenceGatewayAuthScheme"] == "sso")
			if (v["inferenceProvider"] != nil && v["inferenceProvider"] != "gateway") ||
				(v[guiOrigin] != nil && v[guiOrigin] != origin) ||
				(v["bootstrapUrl"] != nil && v["bootstrapEnabled"] != false) ||
				(!ours && competingAuth) {
				needsSwitch = true
			}
			if v["bootstrapUrl"] != nil {
				v["bootstrapEnabled"] = false
			}
			v["inferenceProvider"] = "gateway"
			// Pin the method for new profiles and repair stale SSO/helper
			// selections. Existing implicit static profiles can stay live.
			if !ours || competingAuth {
				v["inferenceCredentialKind"] = "static"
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
			if id, _ := v["appliedId"].(string); id != desktopProfileID && guiProfileID.MatchString(id) {
				needsSwitch = true
			}
			if v["hybridPointer"] != nil {
				needsSwitch = true
				delete(v, "hybridPointer")
			}
			entries := []any{}
			if value, ok := v["entries"]; ok {
				var good bool
				entries, good = value.([]any)
				if !good {
					return nil, nil, errors.New("桌面版配置列表格式无效")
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
	if needsSwitch {
		scope := desktopCredentialScope(origin, secret)
		var tier, model string
		if cat != nil {
			tier, model = cat.Tier, cat.DefaultModel
		}
		data, _ := json.Marshal([]any{scope, tier, model, previous})
		return changes, &guiSwitchRequest{stamp: sha256.Sum256(data)}, nil
	}
	return changes, nil, nil
}

func guiFilesMatch(changes map[string][]byte) bool {
	for path, desired := range changes {
		if !safeGUIConfigPath(path) {
			return false
		}
		actual, err := os.ReadFile(path)
		if err != nil || !sameGUIObject(actual, desired) {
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
	return guiMenuMatches(origin, secret, gui, backups)
}

func guiMenuMatches(origin, secret string, gui *DesktopCatalogPayload, backups map[string]guiFileBackup) bool {
	files, err := activeGUIFiles()
	if err != nil {
		return false
	}
	previous, err := readGUISnapshots(files)
	if err != nil {
		return false
	}
	changes, conflict, err := desiredGUIFiles(files, previous, origin, secret, gui, backups[files[2]])
	return err == nil && conflict == nil && guiFilesMatch(changes)
}

// Offline launch needs the active managed menu and connection. Preferences
// or MCP settings changed elsewhere in the same files do not invalidate it.
func offlineClaudeDesktopModel(origin, secret string) string {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	files, err := activeGUIFiles()
	if err != nil {
		return ""
	}
	backups, err := readGUIBackups()
	if err != nil {
		return ""
	}
	receipt := backups[files[2]]
	profile, err := readJSONObject(files[2])
	if err != nil || !matchesGUIKey(profile, origin, secret, receipt) {
		return ""
	}
	applied, err := parseGUIObject(receipt.Applied)
	if err != nil || !reflect.DeepEqual(applied["inferenceModels"], profile["inferenceModels"]) {
		return ""
	}
	if !guiMenuMatches(origin, secret, nil, backups) {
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
		if e != nil || guiHasEdits(p, current, b) {
			return true
		}
	}
	return false
}

func guiHasEdits(path string, current []byte, b guiFileBackup) bool {
	if b.Existed && bytes.Equal(current, b.Data) {
		return false
	}
	if b.Edited || bytes.Equal(current, b.Applied) {
		return b.Edited
	}
	var actual, applied map[string]any
	if json.Unmarshal(current, &actual) != nil || json.Unmarshal(b.Applied, &applied) != nil {
		return true
	}
	if filepath.Base(path) == desktopProfileID+".json" {
		key, _ := applied[guiKey].(string)
		origin, _ := applied[guiOrigin].(string)
		if !isSealedGUIKey(key) && matchesGUIKey(actual, origin, key, b) {
			actual[guiKey] = key
		}
	}
	return !reflect.DeepEqual(actual, applied)
}

func restoreDesktopGUI() error {
	guiConfigMu.Lock()
	defer guiConfigMu.Unlock()
	backups, e := readGUIBackups()
	if e != nil {
		return e
	}
	// Save all changed files before replacing any. This covers both scoped
	// restore and sign-out, and keeps credential-bearing copies private.
	current := make(map[string]guiFileBackup, len(backups))
	for p, b := range backups {
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		current[p] = guiFileBackup{Existed: true, Data: data}
		if guiHasEdits(p, data, b) {
			copyPath := filepath.Join(paths().Dir(), filepath.Base(p)+".recovery."+randHex(8))
			if err := writePrivateFile(copyPath, data); err != nil {
				return err
			}
		}
	}
	for p, b := range backups {
		if !guiSnapshotUnchanged(p, current[p]) {
			return errGUIChanged
		}
		if b.Existed {
			if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
				return e
			}
			if e = writeRuntimeFile(p, b.Data, 0600); e != nil {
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
