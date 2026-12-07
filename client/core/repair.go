package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"jieshangai/client/core/internal/toml"
)

type RepairKind string

const (
	RepairCorruptLiveRecoverable RepairKind = "corrupt_live_recoverable"
	RepairConflictingEnvKey      RepairKind = "conflicting_env_key"
	RepairMissingCatalogTarget   RepairKind = "missing_catalog_target"
	RepairUserModifiedConflict   RepairKind = "user_modified_conflict"
)

var (
	ErrRepairPlanStale = errors.New("core: config changed since repair was planned")
	ErrRepairWrite     = errors.New("core: could not write config repair")
)

// RepairIssue identifies a fixed managed path and a reason without exposing
// config values or paths taken from user settings.
type RepairIssue struct {
	Path string
	Kind RepairKind
	Safe bool
}

// RepairPlan is a read-only assessment. Pass the original Go value to
// ApplySafeRepairs; the private preconditions are intentionally omitted from
// serialized or displayed reports.
type RepairPlan struct {
	Manifest ConfigState
	Issues   []RepairIssue
	guard    repairGuard
}

type RepairResult struct {
	Applied []RepairIssue
	Review  []RepairIssue
}

const (
	repairManifestPath = ".jieshangai/" + manifestName
	repairCatalogPath  = ".jieshangai/codex-catalog.json"
)

var repairPaths = [...]string{claudeKey, codexKey}

type repairFingerprint struct {
	state ConfigState
	sum   [sha256.Size]byte
}

type repairGuard struct {
	home, origin [sha256.Size]byte
	manifest     repairFingerprint
	live, backup [len(repairPaths)]repairFingerprint
	catalog      repairFingerprint
}

type repairAction struct {
	issue         RepairIssue
	before, after []byte
	recordWrite   bool
}

// PlanRepair inspects live settings, original backups and manifest
// fingerprints without modifying any file.
func PlanRepair(home, origin string) (RepairPlan, error) {
	configMu.Lock()
	defer configMu.Unlock()
	plan, _, _, err := prepareRepairs(home, origin)
	return plan, err
}

// ApplySafeRepairs re-plans under the config lock and verifies all input
// fingerprints before writing. Repairs use atomic replacement per file.
func ApplySafeRepairs(home, origin string, plan RepairPlan) (RepairResult, error) {
	configMu.Lock()
	defer configMu.Unlock()

	var result RepairResult
	current, m, actions, err := prepareRepairs(home, origin)
	if err != nil {
		return result, err
	}
	if current.guard != plan.guard || current.Manifest != plan.Manifest || !slices.Equal(current.Issues, plan.Issues) {
		return result, ErrRepairPlanStale
	}
	for _, issue := range current.Issues {
		if !issue.Safe {
			result.Review = append(result.Review, issue)
		}
	}

	manifestGuard := current.guard.manifest
	for _, action := range actions {
		key := action.issue.Path
		i := slices.Index(repairPaths[:], key)
		if fingerprintArtifact(home, key) != current.guard.live[i] ||
			fingerprintArtifact(home, repairManifestPath) != manifestGuard ||
			(action.issue.Kind == RepairCorruptLiveRecoverable &&
				fingerprintArtifact(home, key+BackupSuffix) != current.guard.backup[i]) ||
			(action.issue.Kind == RepairMissingCatalogTarget &&
				fingerprintArtifact(home, repairCatalogPath) != current.guard.catalog) {
			return result, ErrRepairPlanStale
		}
		path := m.abs(key)
		if err := writeRepairConfig(key, path, action.after); err != nil {
			return result, ErrRepairWrite
		}
		if action.recordWrite {
			if fingerprintArtifact(home, repairManifestPath) != manifestGuard {
				if !rollbackRepair(home, action) {
					result.Applied = append(result.Applied, action.issue)
				}
				return result, ErrRepairPlanStale
			}
			if err := m.recordWrite(path, action.after); err != nil {
				if !rollbackRepair(home, action) {
					result.Applied = append(result.Applied, action.issue)
				}
				return result, ErrRepairWrite
			}
			manifestGuard = fingerprintArtifact(home, repairManifestPath)
		}
		result.Applied = append(result.Applied, action.issue)
	}
	return result, nil
}

func rollbackRepair(home string, action repairAction) bool {
	key := action.issue.Path
	if fingerprintArtifact(home, key) != fingerprintRepairData(action.after, ConfigValid) {
		// An external writer now owns the live file.
		return true
	}
	return writeRepairConfig(key, filepath.Join(home, filepath.FromSlash(key)), action.before) == nil
}

func writeRepairConfig(key, path string, data []byte) error {
	if key == claudeKey {
		return atomicWrite(path, data, 0o600)
	}
	return writeConfig(path, data, 0o600)
}

func prepareRepairs(home, origin string) (RepairPlan, *manifest, []repairAction, error) {
	var plan RepairPlan
	useRecordedOrigin := strings.TrimSpace(origin) == ""
	origin, err := NormalizeOrigin(origin)
	if err != nil || strings.TrimSpace(home) == "" {
		return plan, nil, nil, ErrBadInput
	}
	root, err := filepath.Abs(home)
	if err != nil {
		return plan, nil, nil, ErrBadInput
	}
	p := Paths{Root: root}
	plan.guard.home, plan.guard.origin = sha256.Sum256([]byte(root)), sha256.Sum256([]byte(origin))
	plan.guard.manifest = fingerprintArtifact(root, repairManifestPath)
	m, err := p.loadManifest()
	if fingerprintArtifact(root, repairManifestPath) != plan.guard.manifest {
		return RepairPlan{}, nil, nil, ErrRepairPlanStale
	}
	plan.Manifest = configManifestState(m, err)
	if useRecordedOrigin && m != nil && m.claudeOrigin != "" {
		origin = m.claudeOrigin
	}
	canWrite := plan.Manifest == ConfigValid || plan.Manifest == ConfigMissing
	var actions []repairAction
	for i, key := range repairPaths {
		live, state := inspectArtifact(root, key)
		backup, backupState := inspectArtifact(root, key+BackupSuffix)
		plan.guard.live[i] = fingerprintRepairData(live, state)
		plan.guard.backup[i] = fingerprintRepairData(backup, backupState)
		var entry *BackupEntry
		if m != nil {
			entry = m.Files[key]
		}
		written, edited := repairWriteState(entry, live)
		var kind RepairKind
		var replacement []byte
		switch {
		case state == ConfigMalformed && !edited && backupState == ConfigValid &&
			entry != nil && entry.HadOriginal && hashBytes(backup) == entry.Original &&
			canRecoverMalformedConfig(key, live):
			kind, replacement = RepairCorruptLiveRecoverable, backup
		case state == ConfigValid && key == claudeKey:
			kind, replacement = planClaudeRepair(live, origin)
		case state == ConfigValid && key == codexKey:
			kind, replacement, plan.guard.catalog = planCodexRepair(p, live)
		}
		if kind != "" {
			issue := RepairIssue{Path: key, Kind: kind, Safe: canWrite && replacement != nil}
			plan.Issues = append(plan.Issues, issue)
			if issue.Safe {
				actions = append(actions, repairAction{
					issue: issue, before: live, after: replacement,
					recordWrite: written && kind != RepairCorruptLiveRecoverable,
				})
				// A surgical repair that exactly reconstructs the previous
				// write explains the drift. Other changes still need review.
				if edited && hashBytes(replacement) == entry.Written {
					edited = false
				}
			}
		}
		if edited {
			plan.Issues = append(plan.Issues, RepairIssue{Path: key, Kind: RepairUserModifiedConflict})
		}
	}
	return plan, m, actions, nil
}

func canRecoverMalformedConfig(key string, raw []byte) bool {
	if key == claudeKey {
		return true
	}
	// The managed Codex parser also rejects valid TOML with changed
	// provider markers or unexpected managed field types. Keep those
	// user edits for review.
	var doc map[string]any
	return toml.Unmarshal(raw, &doc) != nil
}

func repairWriteState(entry *BackupEntry, live []byte) (written, edited bool) {
	if entry == nil {
		return false, false
	}
	if live == nil {
		return false, entry.Written != ""
	}
	sum := hashBytes(live)
	return sum == entry.Written, sum != entry.Written && (!entry.HadOriginal || sum != entry.Original)
}

func planClaudeRepair(live []byte, origin string) (RepairKind, []byte) {
	doc, _ := readClaudeObject(live)
	env := claudeEnv(doc)
	if env == nil {
		return "", nil
	}
	_, hasKey := env.get("ANTHROPIC_API_KEY")
	token, hasToken := env.get("ANTHROPIC_AUTH_TOKEN")
	if !hasKey || !hasToken {
		return "", nil
	}
	secret, _ := token.(string)
	if strings.TrimSpace(secret) == "" || !ownsClaudeEnv(env, origin) {
		return RepairConflictingEnvKey, nil
	}
	env.del("ANTHROPIC_API_KEY")
	return RepairConflictingEnvKey, dumpJSON(doc)
}

func planCodexRepair(p Paths, live []byte) (RepairKind, []byte, repairFingerprint) {
	text := string(live)
	doc, _ := parseCodex(text)
	target, ok := doc.root[catalogKey].(string)
	if !ok {
		return "", nil, repairFingerprint{}
	}
	// Codex resolves relative paths against the config directory and
	// expands home-relative paths. Inspect files inside the selected home.
	if target == "" {
		return RepairMissingCatalogTarget, nil, repairFingerprint{}
	}
	target = p.resolveCodexCatalog(target)
	rel, err := filepath.Rel(p.Root, target)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil, repairFingerprint{}
	}
	rel = filepath.ToSlash(rel)
	raw, state := inspectArtifact(p.Root, rel)
	guard := fingerprintRepairData(raw, state)
	if state == ConfigUnreadable || (state == ConfigValid && usableCodexCatalog(raw)) {
		return "", nil, guard
	}
	a, exists := doc.keys[catalogKey]
	if !exists || rel != repairCatalogPath || !taggedComment(a.comment, CatalogTag) {
		return RepairMissingCatalogTarget, nil, guard
	}
	// Removing our broken override lets Codex use its default catalog until
	// the normal sync fetches the authorized list again.
	out := editText(text, []textEdit{a.remove(text, CatalogTag, newline(text))})
	return RepairMissingCatalogTarget, []byte(out), guard
}

func usableCodexCatalog(raw []byte) bool {
	var catalog map[string]any
	if json.Unmarshal(raw, &catalog) != nil {
		return false
	}
	models, _ := catalog["models"].([]any)
	if len(models) == 0 {
		return false
	}
	for _, model := range models {
		fields, _ := model.(map[string]any)
		slug, _ := fields["slug"].(string)
		displayName, _ := fields["display_name"].(string)
		if strings.TrimSpace(slug) == "" || strings.TrimSpace(displayName) == "" {
			return false
		}
	}
	return true
}

func fingerprintArtifact(home, key string) repairFingerprint {
	raw, state := inspectArtifact(home, key)
	return fingerprintRepairData(raw, state)
}

func fingerprintRepairData(raw []byte, state ConfigState) repairFingerprint {
	return repairFingerprint{state: state, sum: sha256.Sum256(raw)}
}
