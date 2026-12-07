package core

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"strings"
)

func readClaudeObject(raw []byte) (*jsonObject, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return newObject(), nil
	}
	v, err := parseJSON(raw)
	obj, ok := v.(*jsonObject)
	if err != nil || !ok {
		return nil, ErrConfigUnreadable
	}
	return obj, nil
}

func claudeEnv(data *jsonObject) *jsonObject {
	value, _ := data.get("env")
	env, _ := value.(*jsonObject)
	return env
}

func relayClaudeOrigin(base, origin string) bool {
	if strings.TrimSpace(base) == "" {
		return false
	}
	base, err := NormalizeOrigin(base)
	if err != nil {
		return false
	}
	origin, _ = NormalizeOrigin(origin)
	if base == origin {
		return true
	}
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.User == nil &&
		(strings.EqualFold(u.Host, "jieshangai.com") || strings.EqualFold(u.Host, "www.jieshangai.com"))
}

func (p Paths) ownsLegacyClaude(env *jsonObject, origin string) bool {
	base, hasBase := env.get("ANTHROPIC_BASE_URL")
	if value, ok := base.(string); ok && relayClaudeOrigin(value, origin) {
		return true
	}
	_, hasToken := env.get("ANTHROPIC_AUTH_TOKEN")
	if hasBase || hasToken {
		return false
	}
	if checkContainedFile(p.Root, claudeKey+BackupSuffix) == nil {
		// A leftover backup after restore can be byte-identical to the live
		// native config. That pair does not establish ownership.
		original, backupErr := fileHash(p.ClaudeSettings() + BackupSuffix)
		current, liveErr := fileHash(p.ClaudeSettings())
		if backupErr == nil && liveErr == nil && original != current {
			return true
		}
	}

	// The pre-manifest installer used API_KEY and shipped an install stamp.
	// Only apply this fallback to that legacy shape.
	if _, apiKey := env.get("ANTHROPIC_API_KEY"); !apiKey {
		return false
	}
	if checkContainedFile(p.Root, ".jieshangai/install-stamp.json") != nil {
		return false
	}
	raw, err := os.ReadFile(p.Stamp())
	if err != nil {
		return false
	}
	var stamp struct{ Assistant string }
	if json.Unmarshal(raw, &stamp) != nil {
		return false
	}
	if stamp.Assistant == "claude" {
		return true
	}
	if string(bytes.TrimSpace(raw)) != "{}" || checkContainedFile(p.Root, codexKey) != nil {
		return false
	}
	codex, err := readText(p.CodexConfig())
	return err == nil && hasLine(codex, MarkerStart)
}

func (p Paths) clearClaude(tracked, legacy bool, origin string) error {
	if !tracked && !legacy {
		return nil
	}
	path := p.ClaudeSettings()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return ErrConfigUnreadable
	}
	data, err := readClaudeObject(raw)
	if err != nil {
		return err
	}
	env := claudeEnv(data)
	if env == nil || (!tracked && !p.ownsLegacyClaude(env, origin)) {
		return nil
	}
	count := env.len()
	for _, key := range []string{
		"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY",
		"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_TELEMETRY", "DISABLE_ERROR_REPORTING",
	} {
		env.del(key)
	}
	if env.len() == count {
		return nil
	}
	if env.len() == 0 {
		data.del("env")
	}
	return writeConfig(path, dumpJSON(data), 0o600)
}
