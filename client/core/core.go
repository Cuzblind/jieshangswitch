// Package core is the shared write / clear / backup / restore module for the
// 接上AI thin client (TRD §11.0, §11.4). Semantics mirror the POSIX scripts
// install/sh/install.sh (/i) and install/sh/uninstall.sh (/u) so that the
// resulting file diffs are identical. Secrets are never logged or put into
// errors; use MaskSecret for any display.
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	ProviderID        = "jieshangai"
	CodexEnvName      = "JIESHANGAI_CODEX_KEY"
	DefaultCodexModel = "gpt-5.6-sol"
	MarkerStart       = "# jieshangai-provider-start"
	MarkerEnd         = "# jieshangai-provider-end"
	RCStart           = "# jieshangai-connection-start"
	RCEnd             = "# jieshangai-connection-end"
	BackupSuffix      = ".jieshangai.bak"
	ModelTag          = "# jieshangai-model"   // trailing tag on any model line /i writes
	CatalogTag        = "# jieshangai-catalog" // trailing tag on root model_catalog_json line
)

var (
	ErrBadInput         = errors.New("core: bad input")
	ErrConfigUnreadable = errors.New("core: config file unreadable")
	ErrNeedsConfirm     = errors.New("core: files changed after our write; confirmation required")
)

// Serialize config mutations within the engine so concurrent callers cannot
// overwrite one another's manifest entries or publish a stale catalog reference.
var configMu sync.Mutex

// Paths are relative to Root ($RELAY_HOME or $HOME in the scripts).
type Paths struct{ Root string }

func (p Paths) ClaudeSettings() string { return filepath.Join(p.Root, ".claude", "settings.json") }
func (p Paths) CodexConfig() string    { return filepath.Join(p.Root, ".codex", "config.toml") }
func (p Paths) Dir() string            { return filepath.Join(p.Root, ".jieshangai") }
func (p Paths) CodexEnv() string       { return filepath.Join(p.Dir(), "codex.env") }
func (p Paths) CodexCatalog() string   { return filepath.Join(p.Dir(), "codex-catalog.json") }
func (p Paths) Stamp() string          { return filepath.Join(p.Dir(), "install-stamp.json") }
func (p Paths) ErrorLog() string       { return filepath.Join(p.Dir(), "install-error.log") }
func (p Paths) Zshrc() string          { return filepath.Join(p.Root, ".zshrc") }
func (p Paths) Bashrc() string         { return filepath.Join(p.Root, ".bashrc") }

// RCFor mirrors pick_rc: basename($SHELL)=="zsh" -> .zshrc, else .bashrc.
func (p Paths) RCFor(shell string) string {
	if shell == "" {
		shell = "bash"
	}
	if filepath.Base(shell) == "zsh" {
		return p.Zshrc()
	}
	return p.Bashrc()
}

// MaskSecret returns a display-safe form: never the full value.
func MaskSecret(s string) string {
	if len(s) <= 8 {
		return "****"
	}
	return s[:3] + "****" + s[len(s)-2:]
}

var (
	reSecret = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{1,200}$`)
	reModel  = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
)

// NormalizeOrigin mirrors site_root.
func NormalizeOrigin(origin string) (string, error) {
	o := strings.TrimSpace(origin)
	if o == "" {
		o = "https://jieshangai.com"
	}
	o = strings.TrimSuffix(o, "/")
	if !strings.HasPrefix(o, "http://") && !strings.HasPrefix(o, "https://") {
		return "", ErrBadInput
	}
	if strings.ContainsAny(o, " \t\n\r\v\f'\"\\") {
		return "", ErrBadInput
	}
	return strings.TrimSuffix(o, "/v1"), nil
}

func checkSecret(s string) error {
	if !reSecret.MatchString(s) {
		return ErrBadInput
	}
	return nil
}

// ---------- write (/i) ----------

type ClaudeOpts struct {
	Origin       string // site origin; written as ANTHROPIC_BASE_URL
	Secret       string
	Model        string // startup model (ANTHROPIC_MODEL), required when syncing model aliases
	SonnetModel  string // optional ANTHROPIC_DEFAULT_SONNET_MODEL
	OpusModel    string // optional ANTHROPIC_DEFAULT_OPUS_MODEL
	HaikuModel   string // optional ANTHROPIC_DEFAULT_HAIKU_MODEL
	ManageModels bool   // sync the four managed keys, or remove them all when no models are supplied
}

// WriteClaude mirrors write_claude_settings (python3 branch).
func (p Paths) WriteClaude(o ClaudeOpts) (result error) {
	configMu.Lock()
	defer configMu.Unlock()
	origin, err := NormalizeOrigin(o.Origin)
	if err != nil {
		return err
	}
	if err := checkSecret(o.Secret); err != nil {
		return err
	}
	for _, m := range []string{o.Model, o.SonnetModel, o.OpusModel, o.HaikuModel} {
		if trimmed := strings.TrimSpace(m); trimmed != "" && !reModel.MatchString(trimmed) {
			return ErrBadInput
		}
	}
	hasAliases := strings.TrimSpace(o.SonnetModel) != "" ||
		strings.TrimSpace(o.OpusModel) != "" || strings.TrimSpace(o.HaikuModel) != ""
	if o.ManageModels && hasAliases && strings.TrimSpace(o.Model) == "" {
		return fmt.Errorf("%w: managed Claude aliases require ClaudeOpts.Model", ErrBadInput)
	}
	m, err := p.loadManifestFor("claude")
	if err != nil {
		return err
	}
	path, err := resolveManagedPath(p.Root, claudeKey)
	if err != nil {
		return err
	}
	cur, err := readText(path)
	if err != nil {
		return err
	}
	data, err := readClaudeObject([]byte(cur))
	if err != nil {
		return err
	}
	env := claudeEnv(data)
	if env == nil {
		env = newObject()
	}
	env.set("ANTHROPIC_BASE_URL", origin)
	env.set("ANTHROPIC_AUTH_TOKEN", o.Secret)
	// Avoid Claude Code's "Auth conflict" warning when both token and API key coexist.
	env.del("ANTHROPIC_API_KEY")
	// Prevent first-run stalls / telemetry timeouts on mainland China networks.
	env.set("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
	env.set("DISABLE_TELEMETRY", "1")
	env.set("DISABLE_ERROR_REPORTING", "1")
	if o.ManageModels || hasAliases || strings.TrimSpace(o.Model) != "" {
		setOrDel := func(key, val string) {
			v := strings.TrimSpace(val)
			if v != "" {
				env.set(key, v)
			} else if o.ManageModels {
				env.del(key)
			}
		}
		setOrDel("ANTHROPIC_MODEL", o.Model)
		setOrDel("ANTHROPIC_DEFAULT_SONNET_MODEL", o.SonnetModel)
		setOrDel("ANTHROPIC_DEFAULT_OPUS_MODEL", o.OpusModel)
		setOrDel("ANTHROPIC_DEFAULT_HAIKU_MODEL", o.HaikuModel)
	}
	data.set("env", env)
	out := dumpJSON(data)
	if !json.Valid(out) {
		return ErrConfigUnreadable
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	m.writes = &configWrites{root: p.Root}
	defer m.writes.rollback(&result)
	if err := m.backupOnce(path); err != nil {
		return err
	}
	// Recheck the bytes we merged without inheriting a public mode for credentials.
	if err := m.writes.publish(path, out, 0o600, &cur, false); err != nil {
		return err
	}
	m.claudeOrigin = origin
	return m.recordUpdate(path, cur, out)
}

type CatalogModel struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name,omitempty"`
	Vendor        string `json:"vendor,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	Visibility    string `json:"visibility,omitempty"` // "list" (default) | "hide"
}

type CodexOpts struct {
	Origin        string // site origin; base_url = origin + "/v1"
	Secret        string
	Model         string         // RELAY_CODEX_MODEL or authorized catalog default
	ForceModel    bool           // Explicit user model choice overrides existing config.toml model
	Shell         string         // $SHELL, selects rc file
	CatalogModels []CatalogModel // Optional authorized multi-brand menu catalog
	AllowedModels []string       // Existing user-selected model is preserved when in this set (unless ForceModel)
	ClearCatalog  bool           // Explicitly remove managed catalog when server withdraws it
	SkipShellEnv  bool           // Skip POSIX codex.env and shell rc writes (e.g. Windows desktop sync)
}

// WriteCodexCatalog writes the managed Codex native model catalog JSON file
// matching Codex CLI's model_catalog_json schema after validating its payload.
func (p Paths) WriteCodexCatalog(models []CatalogModel) (string, error) {
	configMu.Lock()
	defer configMu.Unlock()
	return p.writeCodexCatalog(models, nil)
}

func (p Paths) writeCodexCatalog(models []CatalogModel, writes *configWrites) (string, error) {
	if len(models) == 0 {
		return "", nil
	}
	if err := checkContainedFile(p.Root, ".jieshangai/codex-catalog.json"); err != nil {
		return "", err
	}
	type codexReasoningLevel struct {
		Effort      string `json:"effort"`
		Description string `json:"description"`
	}
	type codexTruncationPolicy struct {
		Mode  string `json:"mode"`
		Limit int    `json:"limit"`
	}
	type codexCatalogEntry struct {
		Slug                       string                `json:"slug"`
		DisplayName                string                `json:"display_name"`
		Description                string                `json:"description,omitempty"`
		DefaultReasoningLevel      string                `json:"default_reasoning_level"`
		SupportedReasoningLevels   []codexReasoningLevel `json:"supported_reasoning_levels"`
		ShellType                  string                `json:"shell_type"`
		Visibility                 string                `json:"visibility"`
		SupportedInAPI             bool                  `json:"supported_in_api"`
		Priority                   int                   `json:"priority"`
		BaseInstructions           string                `json:"base_instructions"`
		SupportsReasoningSummaries bool                  `json:"supports_reasoning_summaries"`
		SupportVerbosity           bool                  `json:"support_verbosity"`
		TruncationPolicy           codexTruncationPolicy `json:"truncation_policy"`
		SupportsParallelToolCalls  bool                  `json:"supports_parallel_tool_calls"`
		ContextWindow              int                   `json:"context_window,omitempty"`
		ExperimentalSupportedTools []string              `json:"experimental_supported_tools"`
	}
	defaultLevels := []codexReasoningLevel{
		{Effort: "low", Description: "Faster responses with lighter reasoning"},
		{Effort: "medium", Description: "Balanced speed and reasoning depth"},
		{Effort: "high", Description: "Greater reasoning depth for complex tasks"},
	}
	entries := make([]codexCatalogEntry, 0, len(models))
	for i, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" || !reModel.MatchString(id) {
			return "", ErrBadInput
		}
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = id
		}
		ctxWin := m.ContextWindow
		if ctxWin <= 0 {
			ctxWin = 128000
		}
		vis := strings.TrimSpace(m.Visibility)
		if vis != "hide" {
			vis = "list"
		}
		entries = append(entries, codexCatalogEntry{
			Slug:                       id,
			DisplayName:                name,
			Description:                strings.TrimSpace(m.Vendor),
			DefaultReasoningLevel:      "medium",
			SupportedReasoningLevels:   defaultLevels,
			ShellType:                  "unified_exec",
			Visibility:                 vis,
			SupportedInAPI:             true,
			Priority:                   i + 1,
			BaseInstructions:           "You are a helpful coding assistant.",
			SupportsReasoningSummaries: false,
			SupportVerbosity:           false,
			TruncationPolicy:           codexTruncationPolicy{Mode: "bytes", Limit: 10000},
			SupportsParallelToolCalls:  true,
			ContextWindow:              ctxWin,
			ExperimentalSupportedTools: []string{},
		})
	}
	payload := map[string]any{"models": entries}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	raw = append(raw, '\n')
	catPath := p.CodexCatalog()
	var verified struct{ Models []codexCatalogEntry }
	if json.Unmarshal(raw, &verified) != nil || len(verified.Models) != len(models) {
		return "", ErrConfigUnreadable
	}
	if err := os.MkdirAll(p.Dir(), 0o700); err != nil {
		return "", err
	}
	if err := writes.write(catPath, raw, 0o600); err != nil {
		return "", err
	}
	return catPath, nil
}

// WriteCodex mirrors write_codex_config + write_codex_env_file + write_shell_rc.
func (p Paths) WriteCodex(o CodexOpts) (result error) {
	configMu.Lock()
	defer configMu.Unlock()
	origin, err := NormalizeOrigin(o.Origin)
	if err != nil {
		return err
	}
	if err := checkSecret(o.Secret); err != nil {
		return err
	}
	model := strings.TrimSpace(o.Model)
	if model != "" && !reModel.MatchString(model) {
		return ErrBadInput
	}
	m, err := p.loadManifestFor("codex")
	if err != nil {
		return err
	}
	path := p.CodexConfig()
	for _, rel := range []string{codexKey, codexKey + BackupSuffix, ".jieshangai/codex-catalog.json"} {
		if err := checkContainedFile(p.Root, rel); err != nil {
			return err
		}
	}
	rc := p.RCFor(o.Shell)
	if !o.SkipShellEnv {
		rcKey := m.key(rc)
		for _, rel := range []string{rcKey, rcKey + BackupSuffix, ".jieshangai/codex.env"} {
			if err := checkContainedFile(p.Root, rel); err != nil {
				return err
			}
		}
	}
	cur, err := readText(path)
	if err != nil {
		return err
	}
	doc, err := parseCodex(cur)
	if err != nil {
		return err
	}
	if !o.ForceModel {
		if existing, ok := doc.root[modelKey].(string); ok && slices.Contains(o.AllowedModels, existing) {
			model = ""
		}
	}
	catalogPath := ""
	if !o.ClearCatalog && len(o.CatalogModels) > 0 {
		catalogPath = p.CodexCatalog()
	}
	out, err := renderCodex(cur, doc, origin+"/v1", model, catalogPath, o.ClearCatalog)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	m.writes = &configWrites{root: p.Root}
	defer m.writes.rollback(&result)
	if err := m.backupOnce(path); err != nil {
		return err
	}
	if catalogPath != "" {
		if _, err := p.writeCodexCatalog(o.CatalogModels, m.writes); err != nil {
			return err
		}
	}
	if err := m.writes.config(path, cur, out, 0o600); err != nil {
		return err
	}
	if err := m.recordUpdate(path, cur, []byte(out)); err != nil {
		return err
	}
	if !o.SkipShellEnv {
		// codex.env (ours; never backed up)
		if err := os.MkdirAll(p.Dir(), 0o700); err != nil {
			return err
		}
		env := fmt.Sprintf("export %s=%s\n", CodexEnvName, shellQuote(o.Secret))
		if err := m.writes.write(p.CodexEnv(), []byte(env), 0o600); err != nil {
			return err
		}
		// shell rc
		if err := os.MkdirAll(filepath.Dir(rc), 0o700); err != nil {
			return err
		}
		if err := m.backupOnce(rc); err != nil {
			return err
		}
		cur, err = readText(rc)
		if err != nil {
			return err
		}
		rcOut := renderRC(cur)
		if err := m.writes.config(rc, cur, rcOut, 0o644); err != nil {
			return err
		}
		if err := m.recordUpdate(rc, cur, []byte(rcOut)); err != nil {
			return err
		}
	}
	if o.ClearCatalog && !p.catalogStillReferenced(out) {
		if err := removeFile(p.CodexCatalog()); err != nil {
			return err
		}
	}
	return nil
}

// WriteStamp mirrors write_stamp + clear_log (called after a successful install).
func (p Paths) WriteStamp(assistant, cli string) error {
	configMu.Lock()
	defer configMu.Unlock()
	for _, name := range []string{"install-stamp.json", "install-error.log"} {
		if err := checkContainedFile(p.Root, ".jieshangai/"+name); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(p.Dir(), 0o700); err != nil {
		return err
	}
	s := fmt.Sprintf("{\"assistant\":%s,\"cli\":%s,\"connection\":\"ok\"}\n", tomlQuote(assistant), tomlQuote(cli))
	if err := atomicWrite(p.Stamp(), []byte(s), 0o600); err != nil {
		return err
	}
	_ = os.Remove(p.ErrorLog())
	return nil
}

// LogCode mirrors log_code (local half; progress report is the caller's job).
func (p Paths) LogCode(code string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if err := checkContainedFile(p.Root, ".jieshangai/install-error.log"); err != nil {
		return err
	}
	if err := os.MkdirAll(p.Dir(), 0o700); err != nil {
		return err
	}
	return atomicWrite(p.ErrorLog(), []byte(code+"\n"), 0o600)
}

func renderRC(cur string) string {
	text := trimNL(strings.Join(stripBlock(splitLines(trimNL(cur)), RCStart, RCEnd), "\n"))
	var b strings.Builder
	if text != "" {
		b.WriteString(text + "\n\n")
	}
	b.WriteString(RCStart + "\n")
	b.WriteString("if [ -f \"$HOME/.jieshangai/codex.env\" ]; then\n")
	b.WriteString("  . \"$HOME/.jieshangai/codex.env\"\n")
	b.WriteString("fi\n")
	b.WriteString(RCEnd + "\n")
	return b.String()
}

// ---------- clear (/u) ----------

// Clear removes only our entries (the strip step of /u). It does not touch
// backups, the manifest or official CLIs. For full /u behaviour use Restore.
func (p Paths) Clear() error {
	configMu.Lock()
	defer configMu.Unlock()
	m, err := p.loadManifest()
	if err != nil {
		return err
	}
	if err := p.checkCleanupPaths(""); err != nil {
		return err
	}
	if err := p.clearFiles(m, nil, "", ""); err != nil {
		return err
	}
	if err := p.clearSiteFiles(""); err != nil {
		return err
	}
	_ = os.Remove(p.Dir())
	return nil
}

func inRestoreScope(key, agent string) bool {
	if agent == "" {
		return true
	}
	if key == claudeKey {
		return agent == "claude"
	}
	return agent == "codex" && (key == codexKey || key == ".zshrc" || key == ".bashrc")
}

func (p Paths) clearFiles(m *manifest, backups map[string]originalBackup, origin, agent string) error {
	if strings.TrimSpace(origin) == "" {
		origin = m.claudeOrigin
	}
	skip := func(key string) bool {
		_, restore := backups[key]
		return !inRestoreScope(key, agent) || restore || m.matchesOriginal(key)
	}
	if !skip(claudeKey) {
		e := m.Files[claudeKey]
		if e != nil || !m.exists {
			if err := p.clearClaude(origin); err != nil {
				return err
			}
		}
	}
	if !skip(codexKey) {
		if err := clearCodex(p.CodexConfig()); err != nil {
			return err
		}
	}
	for _, key := range []string{".zshrc", ".bashrc"} {
		if !skip(key) {
			if err := stripMarkedFile(m.abs(key), RCStart, RCEnd); err != nil {
				return err
			}
		}
	}
	return nil
}

// Legacy Windows Terminal scripts carried a second copy of the key. Match
// the entire generated file, never remove a user's similarly named script.
const legacyTerminalPath = ".jieshangai/launch/codex-terminal.cmd"

func (p Paths) removeLegacyTerminal() error {
	if err := checkContainedFile(p.Root, legacyTerminalPath); err != nil {
		return err
	}
	path := filepath.Join(p.Root, legacyTerminalPath)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Size() > 512 {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	key, ok := strings.CutPrefix(string(raw), "@echo off\r\nset \"PATH=%~dp0..\\tools\\bin;%PATH%\"\r\nset \"JIESHANGAI_CODEX_KEY=")
	if !ok {
		return nil
	}
	key, ok = strings.CutSuffix(key, "\"\r\ncall \"%~dp0..\\tools\\bin\\codex.cmd\"\r\n")
	if !ok || !reSecret.MatchString(key) {
		return nil
	}
	return removeFile(path)
}

func (p Paths) clearSiteFiles(agent string) error {
	if agent == "" || agent == "codex" {
		if err := p.removeLegacyTerminal(); err != nil {
			return err
		}
	}
	for _, name := range siteFiles {
		if !siteInScope(name, agent) {
			continue
		}
		if name == "codex-catalog.json" {
			text, err := readText(p.CodexConfig())
			if err != nil {
				return err
			}
			if p.catalogStillReferenced(text) {
				continue
			}
		}
		if err := removeFile(filepath.Join(p.Dir(), name)); err != nil {
			return err
		}
	}
	return nil
}

func stripMarkedFile(path, start, end string) error {
	cur, err := readText(path)
	if err != nil {
		return err
	}
	lines := splitLines(trimNL(cur))
	kept := stripBlock(lines, start, end)
	if len(kept) == len(lines) {
		return nil
	}
	return writeConfig(path, []byte(trimNL(strings.Join(kept, "\n"))+"\n"), 0o644)
}

// ---------- helpers ----------

// splitLines mimics `printf '%s\n' "$text" | awk`: "" yields one empty line.
func splitLines(s string) []string { return strings.Split(s, "\n") }

func hasLine(text, line string) bool {
	for _, current := range splitLines(text) {
		if strings.TrimSuffix(current, "\r") == line {
			return true
		}
	}
	return false
}

// trimNL mimics $(...) stripping trailing newlines.
func trimNL(s string) string { return strings.TrimRight(s, "\n") }

// A truncated marker must not discard everything after it. Delay removal
// until the corresponding end, keeping any earlier unmatched starts intact.
func stripBlock(lines []string, start, end string) []string {
	out := make([]string, 0, len(lines))
	pending := -1
	for _, line := range lines {
		marker := strings.TrimSuffix(line, "\r")
		if marker == start {
			pending = len(out)
		}
		if marker == end && pending >= 0 {
			out = out[:pending]
			pending = -1
			continue
		}
		out = append(out, line)
	}
	return out
}

func readText(path string) (string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
