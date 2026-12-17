package clientruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type modelPrefs struct {
	ClaudeScope           string `json:"claude_desktop_scope,omitempty"`
	ClaudeTierUnconfirmed bool   `json:"claude_tier_unconfirmed,omitempty"`
	scopeChanged          bool
	ClaudeDesktopModel    string            `json:"claude_desktop_model,omitempty"`
	ClaudeDesktopByTier   map[string]string `json:"claude_desktop_by_tier,omitempty"`
	ClaudeApprovedOpus    map[string]string `json:"claude_approved_opus,omitempty"`
	ClaudeSyncedTier      string            `json:"claude_synced_tier,omitempty"`
	ClaudeGUIIssue        string            `json:"claude_gui_issue,omitempty"`
	ClaudeGUIPending      bool              `json:"claude_gui_pending,omitempty"`
	ClaudeMode            string            `json:"claude_mode,omitempty"`  // "" | "native" | "cn"
	ClaudeModel           string            `json:"claude_model,omitempty"` // explicit selected model ID
	CodexModel            string            `json:"codex_model,omitempty"`  // explicit selected Codex model ID
}

func (p modelPrefs) desktopOpusApproved(tier, model string) bool {
	return model != "" && model == p.ClaudeApprovedOpus[tier]
}

func (p *modelPrefs) approveDesktopOpus(tier, model string) {
	if p.ClaudeApprovedOpus == nil {
		p.ClaudeApprovedOpus = map[string]string{}
	}
	p.ClaudeApprovedOpus[tier] = model
}

// A gateway-issued connection key belongs to one account/workspace. Rotation
// starts a new desktop preference scope, including fresh price confirmation.
func desktopCredentialScope(origin, secret string) string {
	sum := sha256.Sum256([]byte(origin + "\x00" + secret))
	return hex.EncodeToString(sum[:])
}

func loadConnectionModelPrefs(agent, origin, secret string) modelPrefs {
	p := loadModelPrefs()
	if agent != "claude" {
		return p
	}
	scope := desktopCredentialScope(origin, secret)
	if p.ClaudeScope == scope {
		return p
	}
	if p.ClaudeScope != "" || !installedGUIOwnsKey(origin, secret) {
		p.ClaudeDesktopModel = ""
		p.ClaudeDesktopByTier = nil
		p.ClaudeSyncedTier = ""
		p.ClaudeGUIPending = false
		p.ClaudeGUIIssue = ""
		p.ClaudeTierUnconfirmed = false
	}
	p.ClaudeApprovedOpus = nil // Unscoped confirmations have no billing identity.
	p.ClaudeScope = scope
	p.scopeChanged = true
	return p
}

func (p *modelPrefs) setDesktopModel(tier, model string) {
	if p.ClaudeDesktopByTier == nil {
		p.ClaudeDesktopByTier = map[string]string{}
	}
	p.ClaudeDesktopByTier[tier] = model
	p.ClaudeDesktopModel = ""
}

// The legacy explicit choice lacked a tier. Bind it once when the active
// managed profile confirms the same model, including its desktop alias.
func (p *modelPrefs) migrateDesktopModel(cat *DesktopCatalogPayload, origin, secret string) {
	if p.ClaudeDesktopModel == "" {
		return
	}
	installed := installedClaudeDesktopModel(origin, secret)
	gui := claudeDesktopCatalog(cat, "")
	for _, m := range gui.Models {
		if m.ID == p.ClaudeDesktopModel && installed != "" && (installed == m.ID || m.DesktopID != nil && installed == *m.DesktopID) {
			p.setDesktopModel(cat.Tier, m.ID)
			break
		}
	}
	p.ClaudeDesktopModel = ""
}

func modelPrefsPath() string {
	return filepath.Join(paths().Dir(), "model-prefs.json")
}

func loadModelPrefs() modelPrefs {
	raw, err := os.ReadFile(modelPrefsPath())
	if err != nil || len(raw) == 0 {
		return modelPrefs{}
	}
	var p modelPrefs
	if json.Unmarshal(raw, &p) != nil {
		return modelPrefs{}
	}
	return p
}

func saveModelPrefs(p modelPrefs) error {
	path := modelPrefsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, append(b, '\n'))
}

func clearModelPrefs() {
	_ = os.Remove(modelPrefsPath())
}

func catalogContainsModel(cat *DesktopCatalogPayload, id string) bool {
	if cat == nil || strings.TrimSpace(id) == "" {
		return false
	}
	for _, m := range cat.Models {
		if m.ID == id {
			return true
		}
	}
	return false
}

func catalogModelIsCN(cat *DesktopCatalogPayload, id string) bool {
	if cat == nil || id == "" {
		return false
	}
	for _, m := range cat.CnAlternatives {
		if m.ID == id {
			return true
		}
	}
	for _, m := range cat.Models {
		if m.ID == id && m.IsCnAlternative {
			return true
		}
	}
	return false
}

type resolvedClaudeSelection struct {
	mode        string // "native" | "cn"
	activeModel string
	sonnet      string
	opus        string
	haiku       string
	fellBack    bool
	prevModel   string
}

func resolveClaudeSelection(cat *DesktopCatalogPayload, prefs modelPrefs) resolvedClaudeSelection {
	primary := ""
	sonnet, opus, haiku := "", "", ""
	if cat != nil {
		if cat.ClaudeSlots != nil {
			sonnet = strings.TrimSpace(cat.ClaudeSlots.Sonnet)
			opus = strings.TrimSpace(cat.ClaudeSlots.Opus)
			haiku = strings.TrimSpace(cat.ClaudeSlots.Haiku)
		}
		// Respect the server's explicit default_model (e.g. admin-published Opus)
		// before falling back to computed claude_slots.primary.
		if dm := strings.TrimSpace(cat.DefaultModel); dm != "" && catalogContainsModel(cat, dm) {
			primary = dm
		} else if cat.ClaudeSlots != nil {
			primary = strings.TrimSpace(cat.ClaudeSlots.Primary)
		}
		if primary == "" && len(cat.Models) > 0 {
			primary = strings.TrimSpace(cat.Models[0].ID)
		}
		if sonnet == "" {
			sonnet = primary
		}
		if opus == "" {
			opus = primary
		}
		if haiku == "" {
			haiku = primary
		}
	}

	chosen := strings.TrimSpace(prefs.ClaudeModel)
	if prefs.ClaudeMode == "cn" && chosen == "" && cat != nil && len(cat.CnAlternatives) > 0 {
		chosen = strings.TrimSpace(cat.CnAlternatives[0].ID)
	}
	if chosen != "" {
		if catalogContainsModel(cat, chosen) {
			isCN := prefs.ClaudeMode == "cn" || catalogModelIsCN(cat, chosen) || !strings.HasPrefix(strings.ToLower(chosen), "claude")
			if isCN {
				// Map all 4 Claude Code slots to the chosen CN/non-Claude model so
				// background Haiku/Sonnet/Opus sub-agents never fail with 403/404.
				return resolvedClaudeSelection{
					mode:        "cn",
					activeModel: chosen,
					sonnet:      chosen,
					opus:        chosen,
					haiku:       chosen,
				}
			}
			return resolvedClaudeSelection{
				mode:        "native",
				activeModel: chosen,
				sonnet:      sonnet,
				opus:        opus,
				haiku:       haiku,
			}
		}
		// Previously selected model is no longer live in this tier -> auto-fallback to server default!
		if primary != "" && !strings.HasPrefix(strings.ToLower(primary), "claude") {
			return resolvedClaudeSelection{
				mode:        "cn",
				activeModel: primary,
				sonnet:      primary,
				opus:        primary,
				haiku:       primary,
				fellBack:    true,
				prevModel:   chosen,
			}
		}
		return resolvedClaudeSelection{
			mode:        "native",
			activeModel: primary,
			sonnet:      sonnet,
			opus:        opus,
			haiku:       haiku,
			fellBack:    true,
			prevModel:   chosen,
		}
	}
	if prefs.ClaudeMode == "cn" {
		// Wanted CN mode but this tier has no Anthropic-compatible CN alternatives.
		return resolvedClaudeSelection{
			mode:        "native",
			activeModel: primary,
			sonnet:      sonnet,
			opus:        opus,
			haiku:       haiku,
			fellBack:    true,
			prevModel:   "国产平替",
		}
	}
	if primary != "" && !strings.HasPrefix(strings.ToLower(primary), "claude") {
		return resolvedClaudeSelection{
			mode:        "cn",
			activeModel: primary,
			sonnet:      primary,
			opus:        primary,
			haiku:       primary,
		}
	}
	return resolvedClaudeSelection{
		mode:        "native",
		activeModel: primary,
		sonnet:      sonnet,
		opus:        opus,
		haiku:       haiku,
	}
}

func claudeDesktopCatalog(cat *DesktopCatalogPayload, preferred string) DesktopCatalogPayload {
	gui := *cat
	gui.Models = nil
	gui.DefaultModel = ""
	if !cat.Enabled {
		return gui
	}
	for _, m := range cat.Models {
		// Older gateways omit desktop_id. New gateways explicitly return an
		// empty ID when this tier cannot serve the model through Messages.
		legacyNative := m.DesktopID == nil && !m.IsCnAlternative && strings.HasPrefix(strings.ToLower(m.ID), "claude-")
		if legacyNative || (m.DesktopID != nil && *m.DesktopID != "") {
			gui.Models = append(gui.Models, m)
		}
	}
	if len(gui.Models) == 0 {
		return gui
	}
	for _, m := range gui.Models {
		if m.ID == preferred || (preferred != "" && m.DesktopID != nil && *m.DesktopID == preferred) {
			gui.DefaultModel = m.ID
			return gui
		}
	}
	if catalogContainsModel(&gui, cat.DefaultModel) {
		gui.DefaultModel = cat.DefaultModel
	} else if len(gui.Models) == 1 {
		gui.DefaultModel = gui.Models[0].ID
	}
	return gui
}

func codexNeedsReplacement(cat *DesktopCatalogPayload, prefs modelPrefs) bool {
	return cat != nil && prefs.CodexModel == "glm-5.3-flashx" && !catalogContainsModel(cat, prefs.CodexModel)
}

func decorateCatalogWithPrefs(agent string, cat *DesktopCatalogPayload, prefs modelPrefs) {
	if cat == nil {
		return
	}
	if agent == "claude" {
		sel := resolveClaudeSelection(cat, prefs)
		cat.DesktopModel = claudeDesktopCatalog(cat, prefs.ClaudeDesktopByTier[cat.Tier]).DefaultModel
		cat.GUIModelPending = prefs.ClaudeGUIPending
		cat.GUIModelIssue = prefs.ClaudeGUIIssue
		cat.ClaudeMode = sel.mode
		cat.ActiveModel = sel.activeModel
		return
	}
	if agent == "codex" {
		if codexNeedsReplacement(cat, prefs) {
			cat.ActiveModel = prefs.CodexModel
			cat.NeedsReplacement = true
			return
		}
		if prefs.CodexModel != "" && catalogContainsModel(cat, prefs.CodexModel) {
			cat.ActiveModel = prefs.CodexModel
			return
		}
		if cur := configuredCodexModel(); cur != "" && catalogContainsModel(cat, cur) {
			cat.ActiveModel = cur
			return
		}
		cat.ActiveModel = cat.DefaultModel
	}
}
