package core

import (
	"os"
	"strings"
	"testing"
)

// Codex app-server inserts new tables before the document's trailing comments.
// They can follow our provider even though their settings belong to the user.
func TestCodexNativeTablesBeforeEndMarker(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			if err := engine.write(t, p, "codex"); err != nil {
				t.Fatal(err)
			}
			original, err := readText(p.CodexConfig())
			if err != nil {
				t.Fatal(err)
			}
			nl := newline(original)
			extra := strings.Join([]string{
				`# project trust added by Codex`,
				`[projects.'C:\Work\文档']`,
				`trust_level = "trusted"`,
				`[features]`,
				`multi_agent = true`,
				`# preserve this note`,
				`[mcp_servers.local]`,
				`command = "echo"`,
				`args = ["[foo]", "# jieshangai-provider-end"]`,
				`[[other]]`,
				`name = 'other'`, ""}, nl)
			native := strings.Replace(original, MarkerEnd, nl+extra+MarkerEnd, 1)
			if err := os.WriteFile(p.CodexConfig(), []byte(native), 0600); err != nil {
				t.Fatal(err)
			}
			if model, err := p.CodexLaunchModel(testOrigin); err != nil || model != "relay-model" {
				t.Errorf("normal Codex edit blocked launch: %s %v", model, err)
			}
			if text, _ := readText(p.CodexConfig()); text != native {
				t.Fatal("launch modified config")
			}
			if err := engine.write(t, p, "codex"); err != nil {
				t.Fatalf("update: %v", err)
			}
			text, err := readText(p.CodexConfig())
			if err != nil || strings.Count(text, extra) != 1 || strings.Count(text, MarkerStart) != 1 || strings.Index(text, extra) > strings.Index(text, MarkerStart) {
				t.Fatalf("lost or misplaced Codex tables: %q", text)
			}
			if _, err := p.CodexLaunchModel(testOrigin); err != nil {
				t.Fatal(err)
			}
			// Exercise fallback removal directly on a native edit.
			if err := os.WriteFile(p.CodexConfig(), []byte(native), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(p.CodexConfig() + BackupSuffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := engine.restore(t, p, true); err != nil {
				t.Fatal(err)
			}
			text, err = readText(p.CodexConfig())
			if err != nil || !strings.Contains(text, extra) || strings.Contains(text, MarkerStart) || strings.Contains(text, "[model_providers.jieshangai]") {
				t.Fatalf("cleanup changed unrelated settings: %q", text)
			}
		})
	}
}

func TestCodexEditorsRejectRepeatedProviderInsideMarkers(t *testing.T) {
	for _, engine := range configEngines {
		t.Run(string(engine), func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			raw := strings.Join([]string{MarkerStart, "[model_providers.jieshangai]",
				`env_key = "JIESHANGAI_CODEX_KEY"`, `wire_api = "responses"`,
				`[projects.example]`, `trust_level = "trusted"`,
				`[model_providers."jieshangai"]`, MarkerEnd, ""}, "\n")
			seed(t, p.Root, map[string]string{codexKey: raw})
			if err := engine.write(t, p, "codex"); err == nil {
				t.Fatal("accepted repeated provider")
			}
			if got, err := readText(p.CodexConfig()); err != nil || got != raw {
				t.Fatal("modified an ambiguous provider")
			}
		})
	}
}

func TestCodexNativeTablesDoNotBypassProviderCheck(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	if err := p.WriteCodex(CodexOpts{Origin: testOrigin, Secret: testSecret, SkipShellEnv: true}); err != nil {
		t.Fatal(err)
	}
	raw, _ := readText(p.CodexConfig())
	native := strings.Replace(raw, MarkerEnd, "[features]\nabc = true\n"+MarkerEnd, 1)
	for _, modified := range []string{
		strings.Replace(native, testOrigin, "https://other.invalid", 1),
		strings.Replace(native, CodexEnvName, "OTHER_KEY", 1),
		strings.Replace(native, MarkerEnd, "", 1),
		strings.Replace(native, MarkerStart, MarkerStart+"\n[other]", 1),
		strings.Replace(native, "[features]", "[[invalid", 1),
		strings.Replace(native, MarkerEnd, MarkerStart+"\n"+MarkerEnd, 1),
	} {
		if err := os.WriteFile(p.CodexConfig(), []byte(modified), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := p.CodexLaunchModel(testOrigin); err == nil {
			t.Fatal("invalid provider accepted", modified)
		}
		if after, _ := readText(p.CodexConfig()); after != modified {
			t.Fatal("modified file on refusal")
		}
	}
}
