package core

import (
	"cmp"
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jieshangai/client/core/internal/toml"
	"jieshangai/client/core/internal/toml/unstable"
)

const (
	modelKey    = "model"
	providerKey = "model_provider"
	catalogKey  = "model_catalog_json"
)

type codexDocument struct {
	root  map[string]any
	keys  map[string]tomlAssignment
	block *textEdit
}

type tomlAssignment struct {
	lineStart, lineEnd int
	valueStart         int
	comment            string
}

type textEdit struct {
	start, end int
	text       string
}

func parseCodex(text string) (codexDocument, error) {
	doc := codexDocument{keys: make(map[string]tomlAssignment)}
	raw := []byte(text)
	if toml.Unmarshal(raw, &doc.root) != nil {
		return doc, ErrConfigUnreadable
	}
	var p unstable.Parser
	p.KeepComments = true
	p.Reset(raw)
	root := true
	blockStart := -1
	blockProvider := false
	tailStart := -1
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			root = false
			if blockStart >= 0 && tailStart < 0 {
				key := n.Key()
				if !key.Next() {
					return doc, ErrConfigUnreadable
				}
				if blockProvider {
					// Codex inserts new tables before trailing comments, including
					// our end marker. Only the provider belongs to this installer.
					// Refuse ambiguous markers around an incomplete provider.
					providers, _ := doc.root["model_providers"].(map[string]any)
					relay, _ := providers[ProviderID].(map[string]any)
					if relay["env_key"] != CodexEnvName || relay["wire_api"] != "responses" {
						return doc, ErrConfigUnreadable
					}
					tailStart = lineStart(text, int(key.Node().Raw.Offset))
					// Keep section comments together with the user's first table.
					for tailStart > blockStart {
						prev := lineStart(text, tailStart-1)
						line := strings.TrimSpace(text[prev:tailStart])
						if line != "" && !strings.HasPrefix(line, "#") {
							break
						}
						tailStart = prev
					}
					continue
				}
				matches := n.Kind == unstable.Table && string(key.Node().Data) == "model_providers" &&
					key.Next() && string(key.Node().Data) == ProviderID && !key.Next()
				if !matches {
					return doc, ErrConfigUnreadable
				}
				blockProvider = true
			}
		case unstable.Comment:
			switch strings.TrimRight(string(n.Data), " \t\r") {
			case MarkerStart:
				if blockStart >= 0 || doc.block != nil {
					return doc, ErrConfigUnreadable
				}
				blockStart = lineStart(text, int(n.Raw.Offset))
			case MarkerEnd:
				if blockStart >= 0 {
					if !blockProvider {
						return doc, ErrConfigUnreadable
					}
					doc.block = &textEdit{start: blockStart, end: lineEnd(text, int(n.Raw.Offset))}
					if tailStart >= 0 {
						doc.block.text = text[tailStart:lineStart(text, int(n.Raw.Offset))]
					}
					blockStart = -1
				}
			}
		case unstable.KeyValue:
			if blockStart >= 0 && !blockProvider {
				return doc, ErrConfigUnreadable
			}
			if !root {
				continue
			}
			key := n.Key()
			key.Next()
			name, pos := string(key.Node().Data), int(key.Node().Raw.Offset)
			if key.Next() || (name != modelKey && name != providerKey && name != catalogKey) {
				continue
			}
			value := n.Value()
			// The three managed root keys take string values in Codex.
			if value.Kind != unstable.String {
				return doc, ErrConfigUnreadable
			}
			end := int(value.Raw.Offset + value.Raw.Length)
			lineEnd := lineEnd(text, end)
			doc.keys[name] = tomlAssignment{
				lineStart:  lineStart(text, pos),
				lineEnd:    lineEnd,
				valueStart: int(value.Raw.Offset),
				comment:    strings.TrimSpace(text[end:lineEnd]),
			}
		}
	}
	if p.Error() != nil || blockStart >= 0 {
		return doc, ErrConfigUnreadable
	}
	return doc, nil
}

func lineStart(text string, pos int) int {
	return strings.LastIndexByte(text[:pos], '\n') + 1
}

func lineEnd(text string, pos int) int {
	if i := strings.IndexByte(text[pos:], '\n'); i >= 0 {
		return pos + i + 1
	}
	return len(text)
}

func newline(text string) string {
	if i := strings.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

func (a tomlAssignment) set(text, value, tag, nl string) textEdit {
	comment := retainedComment(a.comment, tag)
	out := text[a.lineStart:a.valueStart] + value
	if tag != "" {
		out += " " + tag
		if comment != "" {
			out += " | " + comment
		}
	} else if comment != "" {
		out += " " + comment
	}
	return textEdit{a.lineStart, a.lineEnd, out + nl}
}

func (a tomlAssignment) remove(text, tag, nl string) textEdit {
	comment := retainedComment(a.comment, tag)
	if comment != "" {
		indent := text[a.lineStart:a.valueStart]
		indent = indent[:len(indent)-len(strings.TrimLeft(indent, " \t"))]
		comment = indent + comment + nl
	}
	return textEdit{a.lineStart, a.lineEnd, comment}
}

func taggedComment(comment, tag string) bool {
	return comment == tag || strings.HasPrefix(comment, tag+" | #")
}

func retainedComment(comment, tag string) string {
	if tag != "" && taggedComment(comment, tag) {
		return strings.TrimPrefix(strings.TrimPrefix(comment, tag), " | ")
	}
	return comment
}

func editText(text string, edits []textEdit) string {
	slices.SortStableFunc(edits, func(a, b textEdit) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.end, b.end)) })
	var b strings.Builder
	pos := 0
	for _, edit := range edits {
		b.WriteString(text[pos:edit.start])
		b.WriteString(edit.text)
		pos = edit.end
	}
	b.WriteString(text[pos:])
	return b.String()
}

func renderCodex(text string, doc codexDocument, base, model, catalogPath string, clearCatalog bool) (string, error) {
	nl := newline(text)
	var edits []textEdit
	if doc.block != nil {
		edits = append(edits, *doc.block)
	}
	provider, hasProvider := doc.keys[providerKey]
	var rootPrefix string
	if hasProvider {
		edits = append(edits, provider.set(text, tomlQuote(ProviderID), "", nl))
	} else {
		rootPrefix = "model_provider = " + tomlQuote(ProviderID) + nl
	}
	assignment, hasModel := doc.keys[modelKey]
	if model == "" && !hasModel {
		model = DefaultCodexModel
	}
	if model != "" {
		if hasModel {
			edits = append(edits, assignment.set(text, tomlQuote(model), ModelTag, nl))
		} else if hasProvider {
			edits = append(edits, textEdit{provider.lineEnd, provider.lineEnd, modelLine(model) + nl})
		} else {
			rootPrefix += modelLine(model) + nl
		}
	}
	if catalog, exists := doc.keys[catalogKey]; exists {
		if catalogPath != "" {
			edits = append(edits, catalog.set(text, tomlQuote(catalogPath), CatalogTag, nl))
		} else if clearCatalog && taggedComment(catalog.comment, CatalogTag) {
			edits = append(edits, catalog.remove(text, CatalogTag, nl))
		}
	} else if catalogPath != "" {
		line := "model_catalog_json = " + tomlQuote(catalogPath) + " " + CatalogTag + nl
		if hasProvider || hasModel {
			at := max(provider.lineEnd, assignment.lineEnd)
			if at == len(text) && !strings.HasSuffix(text, "\n") && (!hasProvider || at != provider.lineEnd) && (model == "" || !hasModel) {
				line = nl + line
			}
			edits = append(edits, textEdit{at, at, line})
		} else {
			rootPrefix += line
		}
	}

	out := strings.TrimRight(rootPrefix+editText(text, edits), "\r\n") + nl + nl + strings.Join([]string{
		MarkerStart,
		"[model_providers." + ProviderID + "]",
		`name = "接上AI"`,
		"base_url = " + tomlQuote(base),
		"env_key = " + tomlQuote(CodexEnvName),
		`wire_api = "responses"`,
		MarkerEnd,
		"",
	}, nl)
	if _, err := parseCodex(out); err != nil {
		return "", err
	}
	return out, nil
}

func clearCodex(path string) error {
	text, err := readText(path)
	if err != nil {
		return err
	}
	if !strings.Contains(text, ProviderID) {
		return nil
	}
	doc, err := parseCodex(text)
	if err != nil {
		return err
	}
	nl := newline(text)
	var edits []textEdit
	if doc.block != nil {
		edits = append(edits, *doc.block)
	}
	if a, ok := doc.keys[providerKey]; ok && doc.root[providerKey] == ProviderID {
		edits = append(edits, a.remove(text, "", nl))
	}
	for _, entry := range []struct{ key, tag string }{{modelKey, ModelTag}, {catalogKey, CatalogTag}} {
		if a, ok := doc.keys[entry.key]; ok && taggedComment(a.comment, entry.tag) {
			edits = append(edits, a.remove(text, entry.tag, nl))
		}
	}
	if len(edits) == 0 {
		return nil
	}
	out := strings.TrimRight(editText(text, edits), "\r\n") + nl
	if _, err := parseCodex(out); err != nil {
		return err
	}
	return writeConfig(path, []byte(out), 0o600)
}

func tomlQuote(s string) string {
	// JSON quoted strings are also TOML basic strings. TOML additionally
	// requires an escape for DEL.
	b, _ := json.Marshal(s)
	return strings.ReplaceAll(string(b), "\x7f", `\u007f`)
}

func modelLine(model string) string { return "model = " + tomlQuote(model) + " " + ModelTag }

func (p Paths) resolveCodexCatalog(target string) string {
	if strings.HasPrefix(filepath.ToSlash(target), "~/") {
		return filepath.Join(p.Root, target[2:])
	}
	if !filepath.IsAbs(target) {
		return filepath.Join(filepath.Dir(p.CodexConfig()), target)
	}
	return filepath.Clean(target)
}

func (p Paths) catalogStillReferenced(text string) bool {
	doc, err := parseCodex(text)
	if err != nil {
		return true
	}
	target, _ := doc.root[catalogKey].(string)
	if target == "" {
		return false
	}
	resolved, resolveErr := filepath.Abs(p.resolveCodexCatalog(target))
	managed, managedErr := filepath.Abs(p.CodexCatalog())
	if resolveErr != nil || managedErr != nil {
		return true
	}
	return resolved == managed || (runtime.GOOS == "windows" && strings.EqualFold(resolved, managed))
}

// CodexLaunchModel checks the active provider, not just the presence of an
// old relay block. Unrelated TOML changes are allowed and never rewritten.
func (p Paths) CodexLaunchModel(origin string) (string, error) {
	configMu.Lock()
	defer configMu.Unlock()
	text, err := readText(p.CodexConfig())
	if err != nil {
		return "", err
	}
	doc, err := parseCodex(text)
	if err != nil || doc.block == nil || doc.root[providerKey] != ProviderID {
		return "", ErrConfigUnreadable
	}
	providers, _ := doc.root["model_providers"].(map[string]any)
	relay, _ := providers[ProviderID].(map[string]any)
	if relay["base_url"] != strings.TrimSuffix(origin, "/")+"/v1" || relay["env_key"] != CodexEnvName {
		return "", ErrConfigUnreadable
	}
	model, _ := doc.root[modelKey].(string)
	return model, nil
}
