package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

const repairFixtureCatalog = `{"models":[{"slug":"fixture-model","display_name":"Fixture model"}]}`

func writeRepairFixture(t *testing.T, p Paths) {
	t.Helper()
	if err := p.WriteClaude(ClaudeOpts{Origin: testOrigin, Secret: testSecret}); err != nil {
		t.Fatal(err)
	}
	if err := p.WriteCodex(CodexOpts{
		Origin: testOrigin, Secret: testSecret, SkipShellEnv: true,
		CatalogModels: []CatalogModel{{ID: "fixture-model"}},
	}); err != nil {
		t.Fatal(err)
	}
}

func requireRepairPlan(t *testing.T, p Paths, issues ...RepairIssue) RepairPlan {
	t.Helper()
	plan, err := PlanRepair(p.Root, testOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Issues, issues) {
		t.Fatalf("issues = %v, want %v", plan.Issues, issues)
	}
	return plan
}

// Simulate a previous writer that recorded its malformed output.
func recordMalformedWrites(t *testing.T, p Paths, configs map[string]string) {
	t.Helper()
	seed(t, p.Root, configs)
	m, err := p.loadManifest()
	if err != nil {
		t.Fatal(err)
	}
	for key, data := range configs {
		m.Files[key].Written = hashBytes([]byte(data))
	}
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
}

func TestRepairRestoresOnlyVerifiedParseableOriginals(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	const originalClaude = `{"theme":"dark","env":{"ANTHROPIC_API_KEY":"fixture-original-secret"}}`
	const originalCodex = "model = 'native' # original\n"
	seed(t, p.Root, map[string]string{claudeKey: originalClaude, codexKey: originalCodex})
	originals := tree(t, p.Root)
	writeRepairFixture(t, p)
	recordMalformedWrites(t, p, map[string]string{claudeKey: `{"invalid-fixture-secret":`, codexKey: "["})
	before := tree(t, p.Root)

	claude := RepairIssue{Path: claudeKey, Kind: RepairCorruptLiveRecoverable, Safe: true}
	codex := RepairIssue{Path: codexKey, Kind: RepairCorruptLiveRecoverable, Safe: true}
	plan := requireRepairPlan(t, p, claude, codex)
	if plan.Manifest != ConfigValid {
		t.Fatalf("manifest = %s", plan.Manifest)
	}
	diffTrees(t, "plan is read-only", before, tree(t, p.Root))
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || !slices.Equal(result.Applied, []RepairIssue{claude, codex}) || len(result.Review) != 0 {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	mode, _, _ := strings.Cut(before[claudeKey], "\n")
	before[claudeKey] = mode + "\n" + originalClaude
	before[codexKey] = originals[codexKey]
	diffTrees(t, "restore originals without consuming backups", before, tree(t, p.Root))
	requireRepairPlan(t, p)

	data, err := json.Marshal([]any{plan, result})
	if err != nil {
		t.Fatal(err)
	}
	display := fmt.Sprintf("%+v %+v %s", plan, result, data)
	for _, private := range []string{p.Root, testOrigin, testSecret, "fixture-original-secret", "invalid-fixture-secret"} {
		if strings.Contains(display, private) {
			t.Fatal("repair plan or result disclosed private input")
		}
	}
}

func TestRepairPreservesMalformedUserEdits(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{claudeKey: nativeClaude, codexKey: "model = 'native'\n"})
	writeRepairFixture(t, p)
	seed(t, p.Root, map[string]string{claudeKey: `{"new-setting":`, codexKey: "[profiles.new"})
	before := tree(t, p.Root)
	want := []RepairIssue{
		{Path: claudeKey, Kind: RepairUserModifiedConflict},
		{Path: codexKey, Kind: RepairUserModifiedConflict},
	}
	plan := requireRepairPlan(t, p, want...)
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || len(result.Applied) != 0 || !slices.Equal(result.Review, want) {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	diffTrees(t, "malformed user edits", before, tree(t, p.Root))
}

func TestRepairRejectsUnusableBackups(t *testing.T) {
	for _, name := range []string{"missing", "mismatched", "unverified", "verified-malformed"} {
		t.Run(name, func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: `{"theme":"dark"}`})
			writeRepairFixture(t, p)
			seed(t, p.Root, map[string]string{claudeKey: " \t\n"})
			switch name {
			case "missing":
				if err := os.Remove(p.ClaudeSettings() + BackupSuffix); err != nil {
					t.Fatal(err)
				}
			case "mismatched":
				seed(t, p.Root, map[string]string{claudeKey + BackupSuffix: `{"theme":"light"}`})
			case "unverified":
				if err := os.Remove(p.manifestPath()); err != nil {
					t.Fatal(err)
				}
			case "verified-malformed":
				m, err := p.loadManifest()
				if err != nil {
					t.Fatal(err)
				}
				seed(t, p.Root, map[string]string{claudeKey + BackupSuffix: "{"})
				m.Files[claudeKey].Original = hashBytes([]byte("{"))
				if err := m.save(); err != nil {
					t.Fatal(err)
				}
			}
			before := tree(t, p.Root)
			var want []RepairIssue
			if name != "unverified" {
				want = []RepairIssue{{Path: claudeKey, Kind: RepairUserModifiedConflict}}
			}
			plan := requireRepairPlan(t, p, want...)
			result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
			if err != nil || len(result.Applied) != 0 || !slices.Equal(result.Review, want) {
				t.Fatalf("apply = %+v, %v", result, err)
			}
			diffTrees(t, "unusable backup", before, tree(t, p.Root))
		})
	}
}

func TestRepairClaudeRemovesOnlyConflictingKey(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{claudeKey: `{"theme":"dark"}`})
	writeRepairFixture(t, p)
	before := tree(t, p.Root)
	mode, raw, _ := strings.Cut(before[claudeKey], "\n")
	original, err := readClaudeObject([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	env := claudeEnv(original)
	original.set("permissions", []any{"custom command"})
	env.set("CUSTOM_VAR", "keep me")
	want := dumpJSON(original)
	env.set("ANTHROPIC_API_KEY", "fixture-conflicting-secret")
	seed(t, p.Root, map[string]string{claudeKey: string(dumpJSON(original))})

	conflict := RepairIssue{Path: claudeKey, Kind: RepairConflictingEnvKey, Safe: true}
	edited := RepairIssue{Path: claudeKey, Kind: RepairUserModifiedConflict}
	plan := requireRepairPlan(t, p, conflict, edited)
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || !slices.Equal(result.Applied, []RepairIssue{conflict}) || !slices.Equal(result.Review, []RepairIssue{edited}) {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	before[claudeKey] = mode + "\n" + string(want)
	diffTrees(t, "remove only conflicting API key", before, tree(t, p.Root))
	requireRepairPlan(t, p, edited)
}

func TestRepairClaudeLeavesChangedProviderForReview(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	writeRepairFixture(t, p)
	seed(t, p.Root, map[string]string{
		claudeKey: `{"env":{"ANTHROPIC_BASE_URL":"https://private.example","ANTHROPIC_AUTH_TOKEN":"fixture-other-token","ANTHROPIC_API_KEY":"fixture-other-key"}}`,
	})
	before := tree(t, p.Root)
	conflict := RepairIssue{Path: claudeKey, Kind: RepairConflictingEnvKey}
	edited := RepairIssue{Path: claudeKey, Kind: RepairUserModifiedConflict}
	plan := requireRepairPlan(t, p, conflict, edited)
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || len(result.Applied) != 0 || !slices.Equal(result.Review, []RepairIssue{conflict, edited}) {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	diffTrees(t, "changed provider", before, tree(t, p.Root))
}

func TestRepairCodexClearsBrokenManagedCatalog(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
	}{
		{name: "missing"},
		{name: "invalid-json", payload: `{"fixture-private":`},
		{name: "missing-slug", payload: `{"models":[{"display_name":"missing slug"}]}`},
		{name: "missing-display-name", payload: `{"models":[{"slug":"missing-display-name"}]}`},
		{name: "blank-display-name", payload: `{"models":[{"slug":"x","display_name":"  "}]}`},
		{name: "non-string-display-name", payload: `{"models":[{"slug":"x","display_name":42}]}`},
		{name: "wrong-case-display-name", payload: `{"models":[{"slug":"x","DISPLAY_NAME":"wrong key"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{
				codexKey: "model = 'native'\nmodel_catalog_json = 'user.json' # my picker\n\n[profiles.deep]\nmodel = 'private'\n",
			})
			writeRepairFixture(t, p)
			requireRepairPlan(t, p)
			if tc.payload == "" {
				if err := os.Remove(p.CodexCatalog()); err != nil {
					t.Fatal(err)
				}
			} else {
				seed(t, p.Root, map[string]string{repairCatalogPath: tc.payload})
			}
			before := tree(t, p.Root)
			broken := RepairIssue{Path: codexKey, Kind: RepairMissingCatalogTarget, Safe: true}
			plan := requireRepairPlan(t, p, broken)
			result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
			if err != nil || !slices.Equal(result.Applied, []RepairIssue{broken}) || len(result.Review) != 0 {
				t.Fatalf("apply = %+v, %v", result, err)
			}
			after := tree(t, p.Root)
			lines := strings.Split(before[codexKey], "\n")
			for i, line := range lines {
				if strings.HasPrefix(line, "model_catalog_json = ") {
					lines[i] = "# my picker"
				}
			}
			m, err := p.loadManifest()
			_, repaired, _ := strings.Cut(after[codexKey], "\n")
			if err != nil || m.Files[codexKey].Written != hashBytes([]byte(repaired)) {
				t.Fatalf("manifest didn't record repaired Codex settings: %v", err)
			}
			before[codexKey], before[repairManifestPath] = strings.Join(lines, "\n"), after[repairManifestPath]
			diffTrees(t, "catalog repair preserves Codex settings and catalog file", before, after)
			requireRepairPlan(t, p)
		})
	}
}

func TestRepairCodexLeavesUserCatalogForReview(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	writeRepairFixture(t, p)
	before := tree(t, p.Root)
	target := "~/fixture-private-catalog.json"
	mode, raw, _ := strings.Cut(before[codexKey], "\n")
	changed := strings.Replace(raw, tomlQuote(p.CodexCatalog()), tomlQuote(target), 1)
	seed(t, p.Root, map[string]string{codexKey: changed})
	before[codexKey] = mode + "\n" + changed
	missing := RepairIssue{Path: codexKey, Kind: RepairMissingCatalogTarget}
	edited := RepairIssue{Path: codexKey, Kind: RepairUserModifiedConflict}
	plan := requireRepairPlan(t, p, missing, edited)
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || len(result.Applied) != 0 || !slices.Equal(result.Review, []RepairIssue{missing, edited}) {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	data, err := json.Marshal([]any{plan, result})
	if err != nil || strings.Contains(string(data), "fixture-private-catalog") {
		t.Fatal("report exposed the user catalog path")
	}
	diffTrees(t, "user catalog preserved", before, tree(t, p.Root))
}

func TestRepairCodexPreservesValidTOMLWithChangedManagedFields(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{codexKey: "model = 'native'\n"})
	writeRepairFixture(t, p)
	seed(t, p.Root, map[string]string{
		codexKey: "model_provider = 42\n[profiles.keep]\nmodel = 'user choice'\n",
	})
	before := tree(t, p.Root)
	edited := RepairIssue{Path: codexKey, Kind: RepairUserModifiedConflict}
	plan := requireRepairPlan(t, p, edited)
	result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
	if err != nil || len(result.Applied) != 0 || !slices.Equal(result.Review, []RepairIssue{edited}) {
		t.Fatalf("apply = %+v, %v", result, err)
	}
	diffTrees(t, "valid TOML with a changed managed field", before, tree(t, p.Root))
}

func TestRepairStalePlanAbortsBeforeAnyWrite(t *testing.T) {
	for _, mutation := range []struct {
		name, file, contents string
	}{
		{"claude live", claudeKey, `{"edited-fixture-secret":true}`},
		{"codex live", codexKey, "model = 'external'\n"},
		{"backup", claudeKey + BackupSuffix, `{"theme":"light"}`},
		{"manifest", repairManifestPath, "new manifest fixture"},
		{"catalog", repairCatalogPath, repairFixtureCatalog},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			p := Paths{Root: t.TempDir()}
			seed(t, p.Root, map[string]string{claudeKey: `{"theme":"dark"}`})
			writeRepairFixture(t, p)
			recordMalformedWrites(t, p, map[string]string{claudeKey: "{"})
			if err := os.Remove(p.CodexCatalog()); err != nil {
				t.Fatal(err)
			}
			plan := requireRepairPlan(t, p,
				RepairIssue{Path: claudeKey, Kind: RepairCorruptLiveRecoverable, Safe: true},
				RepairIssue{Path: codexKey, Kind: RepairMissingCatalogTarget, Safe: true},
			)
			seed(t, p.Root, map[string]string{mutation.file: mutation.contents})
			before := tree(t, p.Root)
			result, err := ApplySafeRepairs(p.Root, testOrigin, plan)
			if !errors.Is(err, ErrRepairPlanStale) || len(result.Applied) != 0 {
				t.Fatalf("apply = %+v, %v", result, err)
			}
			if strings.Contains(err.Error(), p.Root) || strings.Contains(err.Error(), "edited-fixture-secret") {
				t.Fatal("stale-plan error exposed private input")
			}
			diffTrees(t, "stale plan writes nothing", before, tree(t, p.Root))
		})
	}
}

func TestRepairConcurrentApplyUsesPlanOnce(t *testing.T) {
	p := Paths{Root: t.TempDir()}
	seed(t, p.Root, map[string]string{
		claudeKey: `{"env":{"ANTHROPIC_BASE_URL":"` + testOrigin + `","ANTHROPIC_AUTH_TOKEN":"` + testSecret + `","ANTHROPIC_API_KEY":"fixture-conflict"}}`,
	})
	plan := requireRepairPlan(t, p, RepairIssue{Path: claudeKey, Kind: RepairConflictingEnvKey, Safe: true})
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := ApplySafeRepairs(p.Root, testOrigin, plan)
			errs <- err
		}()
	}
	first, second := <-errs, <-errs
	if !((first == nil && errors.Is(second, ErrRepairPlanStale)) || (second == nil && errors.Is(first, ErrRepairPlanStale))) {
		t.Fatalf("concurrent apply: %v, %v", first, second)
	}
	requireRepairPlan(t, p)
}
