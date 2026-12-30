package core

import (
	"bytes"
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

// CheckClaudeSettings validates the local inputs before a desktop import can
// replace the previous key. The writer must still reread them at write time.
func (p Paths) CheckClaudeSettings() error {
	configMu.Lock()
	defer configMu.Unlock()
	if _, err := p.loadManifestFor("claude"); err != nil {
		return err
	}
	path, err := resolveManagedPath(p.Root, claudeKey)
	if err != nil {
		return err
	}
	text, err := readText(path)
	if err != nil {
		return err
	}
	doc, err := readClaudeObject([]byte(text))
	if err != nil {
		return err
	}
	if env, ok := doc.get("env"); ok && env != nil && claudeEnv(doc) == nil {
		return ErrConfigUnreadable
	}
	return nil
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

func ownsClaudeEnv(env *jsonObject, origin string) bool {
	base, _ := env.get("ANTHROPIC_BASE_URL")
	value, _ := base.(string)
	return relayClaudeOrigin(value, origin)
}

func (p Paths) clearClaude(origin string) error {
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
	if env == nil || !ownsClaudeEnv(env, origin) {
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
