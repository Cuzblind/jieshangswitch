package clientruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"jieshangai/client/core"
)

// MCP management is local only. Servers are kept in ~/.jieshangai/mcp and an
// enabled server is projected into the assistant's own config:
//   Claude Code: the "mcpServers" field of ~/.claude.json, every other field kept;
//   Codex:       a marked block of [mcp_servers.*] tables in ~/.codex/config.toml.
// Whether a server is enabled is always read back from that file, so a restore
// or a hand edit can never leave the list out of date. Servers the user added
// themselves are listed read-only and never overwritten.

const (
	mcpBlockStart = "# jieshangai-mcp-start"
	mcpBlockEnd   = "# jieshangai-mcp-end"
	maxMCPServers = 50
)

var (
	reMCPName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	reEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	// Header names double as bare TOML keys in Codex's http_headers table.
	reHeaderName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

type MCPServer struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Type    string            `json:"type"` // "stdio", "http" or "sse"
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	// Headers go with http and sse; values are secrets like env values.
	Headers map[string]string `json:"headers,omitempty"`
	// Cwd is the optional working directory of a stdio server.
	Cwd string `json:"cwd,omitempty"`
	// Derived on every read, never stored.
	Enabled     bool `json:"enabled"`
	Conflict    bool `json:"conflict,omitempty"`
	External    bool `json:"external,omitempty"`
	SummaryOnly bool `json:"summaryOnly,omitempty"`
}

var mcpMu sync.Mutex

func mcpStore(agent string) string {
	return filepath.Join(homeDir(), ".jieshangai", "mcp", agent+".json")
}

func claudeJSONPath() string { return filepath.Join(homeDir(), ".claude.json") }
func codexConfigPath() string {
	return filepath.Join(homeDir(), ".codex", "config.toml")
}

// resolveUserFile preserves links to an assistant's user-owned config.
func resolveUserFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return filepath.EvalSymlinks(path)
	}
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return path, nil
}

// writeUserFile preserves an existing file's mode and leaves its parent alone.
func writeUserFile(path string, data []byte) error {
	path, err := resolveUserFile(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		if !st.Mode().IsRegular() {
			return errors.New("助手的配置路径不是普通文件")
		}
		mode = st.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeRuntimeFile(path, data, mode)
}

type runtimeFileSnapshot struct {
	path   string
	data   []byte
	mode   os.FileMode
	exists bool
}

func snapshotRuntimeFile(path string) (runtimeFileSnapshot, error) {
	path, err := resolveUserFile(path)
	if err != nil {
		return runtimeFileSnapshot{}, err
	}
	snapshot := runtimeFileSnapshot{path: path}
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, err
	}
	if !info.Mode().IsRegular() {
		return snapshot, errors.New("助手的配置路径不是普通文件")
	}
	snapshot.exists, snapshot.mode = true, info.Mode().Perm()
	snapshot.data, err = os.ReadFile(path)
	return snapshot, err
}

func (s runtimeFileSnapshot) rollbackOnError(commitErr error) error {
	if commitErr == nil {
		return nil
	}
	var err error
	if s.exists {
		err = writeRuntimeFile(s.path, s.data, s.mode)
	} else if err = os.Remove(s.path); os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		return errors.Join(commitErr, fmt.Errorf("保存失败，恢复助手原配置也失败：%w", err))
	}
	return commitErr
}

func loadMCP(agent string) ([]MCPServer, error) {
	data, err := os.ReadFile(mcpStore(agent))
	if os.IsNotExist(err) {
		return []MCPServer{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []MCPServer
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, errors.New("MCP 记录已损坏，原文件未改动")
	}
	return list, nil
}

func saveMCP(agent string, list []MCPServer) error {
	clean := make([]MCPServer, 0, len(list))
	for _, s := range list {
		if s.External {
			continue
		}
		s.Enabled, s.Conflict = false, false
		clean = append(clean, s)
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(mcpStore(agent)), 0o700); err != nil {
		return err
	}
	return writeRuntimeFile(mcpStore(agent), data, 0o600)
}

func validateMCP(s MCPServer) error {
	if !reMCPName.MatchString(s.Name) {
		return errors.New("名称只能用英文字母、数字、- 和 _，不超过 40 个字符")
	}
	ok := func(v string, n int) bool { return utf8.ValidString(v) && len(v) <= n && !strings.ContainsRune(v, 0) }
	switch s.Type {
	case "stdio":
		if strings.TrimSpace(s.Command) == "" || !ok(s.Command, 1024) {
			return errors.New("请填写要运行的命令")
		}
		if len(s.Args) > 64 {
			return errors.New("参数太多")
		}
		for _, a := range s.Args {
			if !ok(a, 2048) {
				return errors.New("参数无效")
			}
		}
		if !ok(s.Cwd, 1024) {
			return errors.New("工作目录无效")
		}
	case "http", "sse":
		if !ok(s.URL, 2048) || strings.ContainsAny(s.URL, " \n\r\t") {
			return errors.New("请填写有效的 HTTP 或 HTTPS 地址")
		}
		u, err := url.Parse(s.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return errors.New("请填写有效的 HTTP 或 HTTPS 地址")
		}
		if len(s.Headers) > 32 {
			return errors.New("请求头太多")
		}
		for k, v := range s.Headers {
			if !reHeaderName.MatchString(k) || !ok(v, 4096) || strings.ContainsAny(v, "\r\n") {
				return errors.New("请求头名称或值无效")
			}
		}
	default:
		return errors.New("请选择本地命令、HTTP 或 SSE")
	}
	if len(s.Env) > 32 {
		return errors.New("环境变量太多")
	}
	for k, v := range s.Env {
		if !reEnvName.MatchString(k) || !ok(v, 4096) {
			return errors.New("环境变量名或值无效")
		}
	}
	return nil
}

// claudeEntry is the exact JSON Claude Code expects for one server.
func claudeEntry(s MCPServer) map[string]any {
	if s.Type == "http" || s.Type == "sse" {
		e := map[string]any{"type": s.Type, "url": s.URL}
		if len(s.Headers) > 0 {
			e["headers"] = s.Headers
		}
		return e
	}
	e := map[string]any{"type": "stdio", "command": s.Command, "args": nonNil(s.Args)}
	if len(s.Env) > 0 {
		e["env"] = s.Env
	}
	if s.Cwd != "" {
		e["cwd"] = s.Cwd
	}
	return e
}

func nonNil(a []string) []string {
	if a == nil {
		return []string{}
	}
	return a
}

// readClaudeJSON keeps every top-level field as raw JSON so a rewrite only
// changes "mcpServers".
func readClaudeJSON() (map[string]json.RawMessage, map[string]json.RawMessage, error) {
	top := map[string]json.RawMessage{}
	servers := map[string]json.RawMessage{}
	data, err := os.ReadFile(claudeJSONPath())
	if os.IsNotExist(err) {
		return top, servers, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(data, &top); err != nil || top == nil {
		return nil, nil, errors.New("Claude 的配置文件 ~/.claude.json 必须是 JSON 对象，没有改动它")
	}
	if raw, ok := top["mcpServers"]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &servers); err != nil {
			return nil, nil, errors.New("Claude 的 MCP 设置格式不正确，没有改动它")
		}
	}
	return top, servers, nil
}

func writeClaudeServers(top, servers map[string]json.RawMessage) error {
	raw, err := json.Marshal(servers)
	if err != nil {
		return err
	}
	top["mcpServers"] = raw
	data, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	if err := backupOnce(claudeJSONPath()); err != nil {
		return err
	}
	return writeUserFile(claudeJSONPath(), data)
}

func sameJSON(a json.RawMessage, b any) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil {
		return false
	}
	bb, _ := json.Marshal(b)
	_ = json.Unmarshal(bb, &y)
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return bytes.Equal(xb, yb)
}

// backupOnce keeps the first version of a file we ever change, so a user can
// always get back to it by hand.
func backupOnce(path string) error {
	bak := path + ".jieshangai-mcp.bak"
	if _, err := os.Lstat(bak); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeRuntimeFile(bak, data, 0o600)
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func codexTable(s MCPServer) string {
	var b strings.Builder
	b.WriteString("[mcp_servers." + s.Name + "]\n")
	// Codex infers the transport from url, so http and sse are written alike.
	if s.Type == "http" || s.Type == "sse" {
		b.WriteString("url = " + tomlString(s.URL) + "\n")
		writeTOMLTable(&b, "[mcp_servers."+s.Name+".http_headers]", s.Headers)
		return b.String()
	}
	b.WriteString("command = " + tomlString(s.Command) + "\n")
	quoted := make([]string, len(s.Args))
	for i, a := range s.Args {
		quoted[i] = tomlString(a)
	}
	b.WriteString("args = [" + strings.Join(quoted, ", ") + "]\n")
	if s.Cwd != "" {
		b.WriteString("cwd = " + tomlString(s.Cwd) + "\n")
	}
	writeTOMLTable(&b, "[mcp_servers."+s.Name+".env]", s.Env)
	return b.String()
}

// writeTOMLTable writes a sorted key/value sub-table, or nothing when empty.
func writeTOMLTable(b *strings.Builder, header string, values map[string]string) {
	if len(values) == 0 {
		return
	}
	b.WriteString("\n" + header + "\n")
	for _, k := range sortedKeys(values) {
		b.WriteString(k + " = " + tomlString(values[k]) + "\n")
	}
}

const codexTOMLKey = `[A-Za-z0-9_-]+|"(?:[^"\\]|\\.)*"|'[^']*'`

var reCodexMCPTable = regexp.MustCompile(`^\[\s*(` + codexTOMLKey + `)\s*\.\s*(` + codexTOMLKey + `)(?:\s*\.\s*(?:` + codexTOMLKey + `))*\s*\]\s*(?:#.*)?$`)
var reCodexRootTable = regexp.MustCompile(`^\[\s*(` + codexTOMLKey + `)\s*\]\s*(?:#.*)?$`)
var reCodexAssignmentKey = regexp.MustCompile(`^(` + codexTOMLKey + `)\s*([.=])\s*`)

func codexMCPTableName(line string) string {
	match := reCodexMCPTable.FindStringSubmatch(line)
	if match == nil || unquoteTOMLKey(match[1]) != "mcp_servers" {
		return ""
	}
	return unquoteTOMLKey(match[2])
}

func unquoteTOMLKey(key string) string {
	switch key[0] {
	case '\'':
		return key[1 : len(key)-1]
	case '"':
		decoded, _ := strconv.Unquote(key)
		return decoded
	}
	return key
}

// Track multiline values so their strings and comments do not become
// declarations or managed-block markers.
func codexTOMLContinuation(line string, multiline byte, depth int) (byte, int) {
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if multiline != 0 {
			if multiline == '"' && ch == '\\' {
				i++
			} else if ch == multiline && i+2 < len(line) && line[i+1] == ch && line[i+2] == ch {
				multiline = 0
				i += 2
				for i+1 < len(line) && line[i+1] == ch {
					i++
				}
			}
			continue
		}
		if ch == '#' {
			break
		}
		switch ch {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
		if ch != '"' && ch != '\'' {
			continue
		}
		if i+2 < len(line) && line[i+1] == ch && line[i+2] == ch {
			multiline = ch
			i += 2
			continue
		}
		for i++; i < len(line) && line[i] != ch; i++ {
			if ch == '"' && line[i] == '\\' {
				i++
			}
		}
	}
	return multiline, depth
}

var errCodexMCPBlock = errors.New("Codex 的 MCP 配置区块标记不完整或包含其他设置，没有改动原文件")

// splitCodexMCP removes only a matched managed block. The remaining bytes,
// including comments and line endings, belong to the user.
func splitCodexMCP(config string, stored []MCPServer, old *MCPServer) (rest string, ours, theirs map[string]bool, err error) {
	ours, theirs = map[string]bool{}, map[string]bool{}
	var remaining strings.Builder
	// A marker alone does not prove ownership. Keep the exact bytes of any
	// new or manually edited table, including comments and nested fields.
	type section struct {
		name string
		text strings.Builder
	}
	var sections []*section
	blockOffset := 0
	afterBlock := false
	var multiline byte
	var depth int
	inside, found := false, false
	root, mcpTable := true, false
	for line := range strings.SplitAfterSeq(config, "\n") {
		trimmed := strings.TrimSpace(line)
		name := ""
		topLevel := multiline == 0 && depth == 0
		if topLevel {
			switch trimmed {
			case mcpBlockStart:
				if inside || found {
					return config, nil, nil, errCodexMCPBlock
				}
				inside, found = true, true
				blockOffset = remaining.Len()
				continue
			case mcpBlockEnd:
				if !inside {
					return config, nil, nil, errCodexMCPBlock
				}
				inside, afterBlock = false, true
				continue
			}
			name = codexMCPTableName(trimmed)
			if inside && strings.HasPrefix(trimmed, "[") && name == "" {
				return config, nil, nil, errCodexMCPBlock
			}
		}
		multiline, depth = codexTOMLContinuation(line, multiline, depth)
		if inside {
			if name != "" && (len(sections) == 0 || sections[len(sections)-1].name != name) {
				sections = append(sections, &section{name: name})
			}
			if len(sections) == 0 {
				if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
					return config, nil, nil, errCodexMCPBlock
				}
				remaining.WriteString(line)
				blockOffset = remaining.Len()
			} else {
				sections[len(sections)-1].text.WriteString(line)
			}
			continue
		}
		if afterBlock && trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			// A marker is only a comment in TOML. A following assignment
			// still belongs to the last table and cannot safely be moved.
			if !strings.HasPrefix(trimmed, "[") && len(sections) > 0 {
				return config, nil, nil, errCodexMCPBlock
			}
			afterBlock = false
		}
		if name != "" {
			theirs[name] = true
		}
		if topLevel {
			if strings.HasPrefix(trimmed, "[") {
				root = false
				table := reCodexRootTable.FindStringSubmatch(trimmed)
				mcpTable = table != nil && unquoteTOMLKey(table[1]) == "mcp_servers"
			} else if mcpTable || root {
				key := reCodexAssignmentKey.FindStringSubmatch(trimmed)
				if root && key != nil && unquoteTOMLKey(key[1]) == "mcp_servers" && key[2] == "." {
					key = reCodexAssignmentKey.FindStringSubmatch(trimmed[len(key[0]):])
				} else if root {
					key = nil
				}
				if key != nil {
					theirs[unquoteTOMLKey(key[1])] = true
				}
			}
		}
		remaining.WriteString(line)
	}
	if inside || multiline != 0 {
		return config, nil, nil, errCodexMCPBlock
	}
	if len(sections) == 0 {
		return remaining.String(), ours, theirs, nil
	}
	known := make(map[string]MCPServer, len(stored))
	for _, entry := range stored {
		if !entry.External && (old == nil || entry.ID != old.ID) {
			known[entry.Name] = entry
		}
	}
	if old != nil {
		known[old.Name] = *old
	}
	for _, part := range sections {
		entry, ok := known[part.name]
		content := strings.ReplaceAll(part.text.String(), "\r\n", "\n")
		if !ok || theirs[part.name] || ours[part.name] || strings.TrimRight(content, "\n") != strings.TrimRight(codexTable(entry), "\n") {
			theirs[part.name] = true
			delete(ours, part.name)
			continue
		}
		ours[part.name] = true
	}
	var user strings.Builder
	for _, part := range sections {
		if theirs[part.name] {
			user.WriteString(part.text.String())
		}
	}
	rest = remaining.String()
	return rest[:blockOffset] + user.String() + rest[blockOffset:], ours, theirs, nil
}

func readCodexConfig() (string, error) {
	data, err := os.ReadFile(codexConfigPath())
	if os.IsNotExist(err) {
		return "", nil
	}
	return string(data), err
}

var errInvalidCodexTOML = errors.New("Codex 配置含无效 TOML 或重复键，原文件未改动")

func validateCodexMCPConfig(config string) error {
	// Core exposes its complete Codex TOML parser through config inspection.
	// Stage the candidate in a private temporary home, away from live files.
	home, err := os.MkdirTemp("", "jieshangai-codex-mcp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	path := (core.Paths{Root: home}).CodexConfig()
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		return err
	}
	const rel = ".codex/config.toml"
	for _, file := range core.InspectConfigHealth(home, "").Files {
		if file.Path == rel && file.Config == core.ConfigValid {
			return nil
		}
	}
	return errInvalidCodexTOML
}

func writeCodexMCP(rest, config string, enabled []MCPServer) error {
	var block strings.Builder
	if len(enabled) > 0 {
		sort.Slice(enabled, func(i, j int) bool { return enabled[i].Name < enabled[j].Name })
		lineEnding := "\n"
		if i := strings.IndexByte(config, '\n'); i > 0 && config[i-1] == '\r' {
			lineEnding = "\r\n"
		}
		if rest != "" && !strings.HasSuffix(rest, "\n") {
			rest += lineEnding
		}
		block.WriteString(mcpBlockStart + "\n")
		for i, s := range enabled {
			if i > 0 {
				block.WriteString("\n")
			}
			block.WriteString(codexTable(s))
		}
		block.WriteString(mcpBlockEnd + "\n")
		rest += strings.ReplaceAll(block.String(), "\n", lineEnding)
	}
	if err := validateCodexMCPConfig(rest); err != nil {
		return err
	}
	if err := backupOnce(codexConfigPath()); err != nil {
		return err
	}
	return writeUserFile(codexConfigPath(), []byte(rest))
}

// decorate fills Enabled/Conflict from the live file and appends read-only
// rows for servers the user configured themselves.
func decorate(agent string, list []MCPServer) ([]MCPServer, error) {
	known := map[string]bool{}
	for _, s := range list {
		known[s.Name] = true
	}
	switch agent {
	case "claude":
		_, live, err := readClaudeJSON()
		if err != nil {
			return nil, err
		}
		for i := range list {
			list[i].Enabled, list[i].Conflict = false, false
			if raw, ok := live[list[i].Name]; ok {
				list[i].Enabled = sameJSON(raw, claudeEntry(list[i]))
				list[i].Conflict = !list[i].Enabled
			}
		}
		for _, name := range sortedKeys(live) {
			if !known[name] {
				list = append(list, MCPServer{ID: "external-" + name, Name: name, External: true, Enabled: true})
			}
		}
	case "codex":
		text, err := readCodexConfig()
		if err != nil {
			return nil, err
		}
		_, ours, theirs, err := splitCodexMCP(text, list, nil)
		if err != nil {
			return nil, err
		}
		for i := range list {
			list[i].Conflict = theirs[list[i].Name]
			list[i].Enabled = ours[list[i].Name] && !list[i].Conflict
		}
		for _, name := range sortedKeys(theirs) {
			if !known[name] {
				list = append(list, MCPServer{ID: "external-" + name, Name: name, External: true, Enabled: true})
			}
		}
	default:
		return nil, errors.New("请选择 Claude Code 或 Codex")
	}
	return list, nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var errMCPConflict = errors.New("助手里已有同名的 MCP 服务，是你自己加的，没有覆盖。请换个名称")

// project takes old off the assistant's config (only if it is still exactly
// ours) and puts next on. list is the stored list after the change.
// A nil pair removes all unchanged managed entries in one pass.
func project(agent string, list []MCPServer, old, next *MCPServer) error {
	switch agent {
	case "claude":
		top, live, err := readClaudeJSON()
		if err != nil {
			return err
		}
		if old == nil && next == nil {
			before := len(live)
			for _, entry := range list {
				if raw, ok := live[entry.Name]; ok && !entry.External && sameJSON(raw, claudeEntry(entry)) {
					delete(live, entry.Name)
				}
			}
			if len(live) == before {
				return nil
			}
		} else if old != nil {
			if !sameJSON(live[old.Name], claudeEntry(*old)) {
				return errMCPConflict
			}
			delete(live, old.Name)
		}
		if next != nil {
			if raw, ok := live[next.Name]; ok && !sameJSON(raw, claudeEntry(*next)) {
				return errMCPConflict
			}
			raw, err := json.Marshal(claudeEntry(*next))
			if err != nil {
				return err
			}
			live[next.Name] = raw
		}
		if err := writeClaudeServers(top, live); err != nil {
			return errors.New("没能写入 Claude 的配置文件")
		}
		return nil
	case "codex":
		text, err := readCodexConfig()
		if err != nil {
			return err
		}
		rest, ours, theirs, err := splitCodexMCP(text, list, old)
		if err != nil {
			return err
		}
		if old == nil && next == nil {
			if len(ours) == 0 {
				return nil
			}
			clear(ours)
		} else if old != nil {
			if !ours[old.Name] {
				return errMCPConflict
			}
			delete(ours, old.Name)
		}
		if next != nil {
			if theirs[next.Name] {
				return errMCPConflict
			}
			ours[next.Name] = true
		}
		var enabled []MCPServer
		for _, s := range list {
			if ours[s.Name] && !theirs[s.Name] && !s.External {
				enabled = append(enabled, s)
			}
		}
		if err := writeCodexMCP(rest, text, enabled); err != nil {
			if errors.Is(err, errInvalidCodexTOML) {
				return err
			}
			return errors.New("没能写入 Codex 的配置文件")
		}
		return nil
	}
	return errors.New("请选择 Claude Code 或 Codex")
}

// saveMCPChange keeps the live projection and registry consistent when a
// registry write fails during an active edit or deletion.
func saveMCPChange(agent string, list []MCPServer, old, next *MCPServer) error {
	if old == nil || !old.Enabled {
		return saveMCP(agent, list)
	}
	path := claudeJSONPath()
	if agent == "codex" {
		path = codexConfigPath()
	}
	previous, err := snapshotRuntimeFile(path)
	if err != nil {
		return err
	}
	if err := project(agent, list, old, next); err != nil {
		return err
	}
	return previous.rollbackOnError(saveMCP(agent, list))
}

func findMCP(list []MCPServer, id string) int {
	for i := range list {
		if list[i].ID == id && !list[i].External {
			return i
		}
	}
	return -1
}

func ListMCP(agent string) ([]MCPServer, error) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	list, err := loadMCP(agent)
	if err != nil {
		return nil, err
	}
	return decorate(agent, list)
}

// SaveMCP creates (empty ID) or edits a server. Editing an enabled server
// updates the assistant's config in place.
func SaveMCP(agent string, s MCPServer) ([]MCPServer, error) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	if s.SummaryOnly {
		return nil, errors.New("请先读取完整 MCP 配置")
	}
	s.Enabled, s.Conflict, s.External = false, false, false
	s.Name = strings.TrimSpace(s.Name)
	s.Command = strings.TrimSpace(s.Command)
	s.URL = strings.TrimSpace(s.URL)
	s.Cwd = strings.TrimSpace(s.Cwd)
	if s.Type == "http" || s.Type == "sse" {
		s.Command, s.Args, s.Env, s.Cwd = "", nil, nil, ""
	} else {
		s.URL, s.Headers = "", nil
	}
	if err := validateMCP(s); err != nil {
		return nil, err
	}
	stored, err := loadMCP(agent)
	if err != nil {
		return nil, err
	}
	list, err := decorate(agent, slices.Clone(stored))
	if err != nil {
		return nil, err
	}
	for _, other := range list {
		if other.Name == s.Name && other.ID != s.ID {
			return nil, errors.New("已经有同名的 MCP 服务")
		}
	}
	index := -1
	var previous *MCPServer
	if s.ID != "" {
		if index = findMCP(list, s.ID); index < 0 {
			return nil, errors.New("没有找到这个 MCP 服务")
		}
	}
	if index < 0 {
		if len(stored) >= maxMCPServers {
			return nil, errors.New("MCP 服务太多了，请先删掉一些")
		}
		s.ID = newPromptID("m-")
		stored = append(stored, s)
	} else {
		old := list[index]
		previous = &old
		// A blank field may reuse a masked secret only for the same target.
		s.Env, s.Headers = maps.Clone(s.Env), maps.Clone(s.Headers)
		sameTarget := old.Type == s.Type && old.URL == s.URL && old.Command == s.Command &&
			old.Cwd == s.Cwd && slices.Equal(old.Args, s.Args)
		for key, value := range s.Env {
			if value == "" && old.Env[key] != "" {
				if !sameTarget {
					return nil, errors.New("命令、参数或工作目录已更改，请重新填写环境变量或删除对应行")
				}
				s.Env[key] = old.Env[key]
			}
		}
		for key, value := range s.Headers {
			if value == "" && old.Headers[key] != "" {
				if !sameTarget {
					return nil, errors.New("地址或连接方式已更改，请重新填写请求头或删除对应行")
				}
				s.Headers[key] = old.Headers[key]
			}
		}
		stored[index] = s
	}
	if err := saveMCPChange(agent, stored, previous, &s); err != nil {
		return nil, err
	}
	return decorate(agent, stored)
}

func SetMCPEnabled(agent, id string, on bool) ([]MCPServer, error) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	stored, err := loadMCP(agent)
	if err != nil {
		return nil, err
	}
	list, err := decorate(agent, append([]MCPServer(nil), stored...))
	if err != nil {
		return nil, err
	}
	i := findMCP(list, id)
	if i < 0 {
		return nil, errors.New("没有找到这个 MCP 服务")
	}
	s := list[i]
	if on && !s.Enabled {
		err = project(agent, stored, nil, &s)
	} else if !on && s.Enabled {
		err = project(agent, stored, &s, nil)
	}
	if err != nil {
		return nil, err
	}
	return decorate(agent, stored)
}

// DeleteMCP also takes the server off the assistant if it is enabled.
func DeleteMCP(agent, id string) ([]MCPServer, error) {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	stored, err := loadMCP(agent)
	if err != nil {
		return nil, err
	}
	list, err := decorate(agent, append([]MCPServer(nil), stored...))
	if err != nil {
		return nil, err
	}
	i := findMCP(list, id)
	if i < 0 {
		return nil, errors.New("没有找到这个 MCP 服务")
	}
	old := list[i]
	stored = append(stored[:i:i], stored[i+1:]...)
	if err := saveMCPChange(agent, stored, &old, nil); err != nil {
		return nil, err
	}
	return decorate(agent, stored)
}

// clearMCP is part of the global restore: our servers come off both
// assistants, the stored list stays so they can be enabled again.
func clearMCP() error {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	var failures []error
	for _, agent := range []string{"claude", "codex"} {
		stored, err := loadMCP(agent)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s：%w", agentName(agent), err))
			continue
		}
		if len(stored) == 0 {
			continue
		}
		if err := project(agent, stored, nil, nil); err != nil {
			failures = append(failures, fmt.Errorf("%s：%w", agentName(agent), err))
		}
	}
	return errors.Join(failures...)
}

var (
	mcpCacheMu sync.Mutex
	mcpCache   = map[string][]MCPServer{}
)

func cacheMCP(agent string, list []MCPServer) {
	mcpCacheMu.Lock()
	defer mcpCacheMu.Unlock()
	rows := maskMCP(list)
	// Keep bulky argument lists out of repeated tray/progress snapshots.
	if data, err := json.Marshal(rows); err == nil && len(data) > 96<<10 {
		rows = summarizeMCP(rows)
	}
	mcpCache[agent] = rows
}

func summarizeMCP(rows []MCPServer) []MCPServer {
	out := slices.Clone(rows)
	for i, row := range out {
		if row.External || row.SummaryOnly {
			continue
		}
		row.Args, row.Env, row.Headers = nil, nil, nil
		row.Command, row.URL, row.Cwd = "", "", ""
		row.SummaryOnly = true
		out[i] = row
	}
	return out
}

// Only the requesting editor receives this row. Do not replace the shared
// snapshot with one row or send unmasked environment and header values.
func readMCPDetail(agent, id string) (*MCPServer, error) {
	if !validAgent(agent) || id == "" || len(id) > 64 {
		return nil, errors.New("MCP 服务无效")
	}
	list, err := ListMCP(agent)
	if err != nil {
		return nil, err
	}
	i := findMCP(list, id)
	if i < 0 {
		return nil, errors.New("没有找到这个 MCP 服务，请刷新后重试")
	}
	return &maskMCP(list[i : i+1])[0], nil
}

// maskMCP hides environment and header values (usually tokens) from the UI
// state; the form shows the keys and keeps the stored value unless retyped.
func maskMCP(list []MCPServer) []MCPServer {
	out := make([]MCPServer, len(list))
	for i, s := range list {
		out[i] = s
		out[i].Args = append([]string(nil), s.Args...)
		out[i].Env = blankValues(s.Env)
		out[i].Headers = blankValues(s.Headers)
	}
	return out
}

func blankValues(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k := range m {
		out[k] = ""
	}
	return out
}

func mcpSnapshot() map[string][]MCPServer {
	mcpCacheMu.Lock()
	defer mcpCacheMu.Unlock()
	if len(mcpCache) == 0 {
		return nil
	}
	out := make(map[string][]MCPServer, len(mcpCache))
	for k, v := range mcpCache {
		out[k] = maskMCP(v)
	}
	return out
}
