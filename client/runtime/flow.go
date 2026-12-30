package clientruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"jieshangai/client/core"
)

var reTicket = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// Env carries the platform hooks; tests swap them out.
type Env struct {
	GOOS, OSLabel, Origin, Web string
	HTTP                       *http.Client

	Write               func(agent, origin, secret string) error
	WriteStamp          func(agent, cli string) error
	Restore             func(confirm bool) (usedBackup bool, err error)
	Edited              func() bool
	Configured          func(agent, origin string) (secret string, ok bool)
	FindCLI             func(agent string) bool
	FindCLIContext      func(context.Context, string) bool
	InstallCLI          func(agent string) error
	InstallDesktop      func(context.Context, string, string, func(string)) error
	ToolSnapshot        func() []ToolStatus
	InspectTools        func()
	InspectToolsContext func(context.Context)
	inspectGUIContext   func(context.Context, string)
	registration        func(context.Context, string, string) registrationResult
	guiRunning          func(string) bool
	watchClaudePicker   bool
	codexLaunchModel    func(string) (string, error)
	InvalidateTools     func(string)
	WorkspaceCheck      func(context.Context, bool, bool) error
	CheckToolUpdates    func(context.Context) error
	inspectRuntime      func(context.Context)
	InstallDiagnostics  func(agent string) string
	SyncGUIModels       func(agent, origin, secret string, cat *DesktopCatalogPayload) error
	LaunchGUI           func(agent, secret, origin string) error
	Running             func(agent string) bool
	Kill                func(agent string) error
	Launch              func(agent, secret string) error
	OfficialLogin       func(agent string) bool
	Logout              func(agent string) error
	Open                func(target string) error // URL or a folder
	OpenDir             func(which string) error
}

var (
	errExpired = errors.New("expired")
	errNetwork = errors.New("network")
	errOther   = errors.New("other")
)

// ---------- gateway calls (same endpoints as /i) ----------

func (a *App) post(path string, body any) (*http.Response, error) {
	return a.postAuth(path, body, "")
}

func (a *App) postAuth(path string, body any, auth string) (*http.Response, error) {
	req, err := a.gatewayPOST(context.Background(), path, body, auth)
	if err != nil {
		return nil, err
	}
	return a.env.HTTP.Do(req)
}

func (a *App) gatewayPOST(ctx context.Context, path string, body any, auth string) (*http.Request, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.origin+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.GetBody = nil // Do not replay a POST across a 307/308 redirect.
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	return req, nil
}

var errAuthWrite = errors.New("本机登录授权未能保存，未更改助手配置。请检查文件权限后回网页重新接上。")

type ticketSource uint8

const (
	webTicket ticketSource = iota
	currentLoginTicket
)

// claim redeems the one-time ticket for the connection secret (M1).
func (a *App) claim(ticket string, source ticketSource) (string, error) {
	body := map[string]any{"token": ticket, "client": true}
	if d := a.thisDevice(); d != nil {
		body["device"] = d
	}
	resp, err := a.post("/api/install/claim", body)
	if err != nil {
		return "", errNetwork
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusGone:
		return "", errExpired
	case resp.StatusCode >= 500, resp.StatusCode == http.StatusTooManyRequests:
		return "", errNetwork
	case resp.StatusCode != http.StatusOK:
		return "", errOther
	}
	var out struct {
		Success bool
		Data    struct {
			Key        string `json:"key"`
			ClientAuth string `json:"client_auth"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil || !out.Success || !validBearerValue(out.Data.Key) {
		return "", errExpired
	}
	if out.Data.ClientAuth != "" {
		if err := a.saveClientAuth(out.Data.ClientAuth); err != nil {
			return "", err
		}
	} else if source != currentLoginTicket {
		// A key-only web import can belong to another account. Only tickets
		// requested via /client/token are tied to our existing login.
		if err := a.clearClientAuth(); err != nil {
			return "", errAuthWrite
		}
	}
	return out.Data.Key, nil
}

func (a *App) issueClientTicket(agent string) (string, error) {
	auth := a.clientAuth()
	if auth == "" {
		return "", errExpired
	}
	resp, err := a.postAuth("/api/install/client/token", map[string]any{"agent": agent}, auth)
	if err != nil {
		return "", errNetwork
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden, resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusGone:
		return "", errExpired
	case resp.StatusCode >= 500, resp.StatusCode == http.StatusTooManyRequests:
		return "", errNetwork
	case resp.StatusCode != http.StatusOK:
		return "", errOther
	}
	var out struct {
		Success bool
		Data    struct {
			Token string `json:"token"`
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return "", errNetwork // parse failure: keep auth, allow retry
	}
	if !out.Success || !reTicket.MatchString(out.Data.Token) {
		return "", errOther // business failure: keep auth, allow retry
	}
	return out.Data.Token, nil
}

func (a *App) connectFromAuth(agent string) {
	ticket, err := a.issueClientTicket(agent)
	if err != nil {
		if errors.Is(err, errExpired) {
			a.clearClientAuth()
			a.mu.Lock()
			a.ticket = ""
			a.mu.Unlock()
			a.setView(errorView("reauth", agent))
			if !a.desktop {
				go a.refreshStatus(false)
			}
			return
		}
		a.fail(agent, err, "claim-failed", "")
		return
	}
	a.mu.Lock()
	a.ticket = ticket
	a.retries = map[string]int{}
	a.current = session{} // do not reuse a key that claim may have replaced
	a.mu.Unlock()
	a.connect(agent, ticket, currentLoginTicket)
}

func (a *App) progress(ticket string, beat int, status, code string) {
	if ticket == "" {
		return
	}
	body := map[string]any{"token": ticket, "status": status}
	if beat >= 0 {
		body["beat"] = beat
	}
	if code != "" {
		body["error"] = code
	}
	if !a.desktop {
		if resp, err := a.post("/api/install/progress", body); err == nil {
			resp.Body.Close()
		}
		return
	}

	// Web progress is advisory. Capture the request before dispatch so a slow
	// report cannot delay setup or pick up a later connection's HTTP client.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	req, err := a.gatewayPOST(ctx, "/api/install/progress", body, "")
	if err != nil {
		cancel()
		return
	}
	client := a.env.HTTP
	send := func() {
		defer cancel()
		if resp, err := client.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
		}
	}
	a.installMu.Lock()
	if len(a.progressReports) >= 8 {
		a.installMu.Unlock()
		send()
		return
	}
	if a.progressReports == nil {
		a.progressReports = make(map[chan struct{}]struct{})
	}
	done := make(chan struct{})
	a.progressReports[done] = struct{}{}
	a.installMu.Unlock()
	go func() {
		send()
		a.installMu.Lock()
		delete(a.progressReports, done)
		close(done)
		a.installMu.Unlock()
	}()
}

func (a *App) checkConnection(agent, secret string) error {
	return a.checkConnectionContext(context.Background(), agent, secret)
}

func (a *App) checkConnectionContext(ctx context.Context, agent, secret string) error {
	if secret == "" {
		return errExpired
	}
	start := time.Now()
	a.mu.Lock()
	epoch := a.catalogEpoch[agent]
	a.mu.Unlock()
	err := a.checkContext(ctx, secret)
	if a.desktop && ctx.Err() == nil {
		a.mu.Lock()
		if epoch == a.catalogEpoch[agent] && !a.desktopChecks[agent].started.After(start) {
			a.desktopChecks[agent] = desktopConnectionCheck{secret: secret, err: err, started: start}
		}
		a.mu.Unlock()
		if errors.Is(err, errExpired) {
			a.revokeDesktopCatalog(agent, secret, epoch, func() bool {
				return a.desktopChecks[agent].started == start
			})
		}
	}
	return err
}

// check is the light connectivity test (M8): GET /v1/models + Bearer, as /i.
// Validates JSON response body so empty bodies, empty/null catalogs, or business
// errors are never treated as a healthy connection.
func (a *App) check(secret string) error {
	return a.checkContext(context.Background(), secret)
}

func (a *App) checkContext(ctx context.Context, secret string) error {
	resp, failure := a.gatewayGet(ctx, "/v1/models", secret, 1<<20)
	if resp.status == 0 || (resp.status == http.StatusOK && failure != nil) {
		return errors.Join(errNetwork, failure)
	}
	switch {
	case resp.status == http.StatusOK:
		trimmed := bytes.TrimSpace(resp.body)
		if len(trimmed) == 0 {
			return errOther
		}
		var probe struct {
			Success *bool           `json:"success"`
			Error   json.RawMessage `json:"error"`
			Data    []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if json.Unmarshal(trimmed, &probe) != nil {
			return errOther
		}
		if probe.Success != nil && !*probe.Success {
			return errOther
		}
		if len(bytes.TrimSpace(probe.Error)) > 0 && string(bytes.TrimSpace(probe.Error)) != "null" {
			return errOther
		}
		for _, item := range probe.Data {
			if strings.TrimSpace(item.ID) != "" {
				return nil
			}
		}
		return errOther
	case resp.status == http.StatusUnauthorized || resp.status == http.StatusForbidden:
		return errExpired
	case resp.status >= 500 || resp.status == http.StatusTooManyRequests:
		return errors.Join(errNetwork, failure)
	}
	return errors.Join(errOther, failure)
}

// Older gateways omitted the agent or used claude_code. An explicit
// different assistant must not populate local menus or authorize a probe.
func catalogMatchesAgent(cat *DesktopCatalogPayload, agent string) bool {
	return cat != nil && (cat.Agent == "" || cat.Agent == agent || agent == "claude" && cat.Agent == "claude_code")
}

// fetchDesktopCatalog retrieves the authorized multi-brand desktop model catalog
// for a connected assistant without treating empty/failed payloads as valid.
func (a *App) fetchDesktopCatalog(agent, secret string) (*DesktopCatalogPayload, error) {
	return a.fetchDesktopCatalogContext(context.Background(), agent, secret, gatewayReadAttempts)
}

func (a *App) fetchDesktopCatalogContext(ctx context.Context, agent, secret string, attempts int) (*DesktopCatalogPayload, error) {
	resp, failure := a.gatewayGetAttempts(ctx, "/api/install/catalog", secret, 1<<18, attempts)
	if failure != nil && failure.kind == gatewayResponse {
		return nil, errors.Join(errOther, failure)
	}
	if resp.status == 0 || (resp.status == http.StatusOK && failure != nil) {
		return nil, errors.Join(errNetwork, failure)
	}
	if resp.status == http.StatusUnauthorized || resp.status == http.StatusForbidden {
		return nil, errExpired
	}
	if resp.status == http.StatusTooManyRequests || resp.status >= 500 {
		return nil, errNetwork
	}
	if resp.status != http.StatusOK {
		return nil, errOther
	}
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			DesktopCatalogPayload
			Enabled *bool `json:"enabled"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil || !out.Success || out.Data.Enabled == nil {
		return nil, errOther
	}
	cat := out.Data.DesktopCatalogPayload
	cat.Enabled = *out.Data.Enabled
	if !catalogMatchesAgent(&cat, agent) {
		return nil, errors.New("模型列表与当前助手不匹配，请重新检查连接")
	}
	// A valid empty array replaces the authorized set; a missing array is
	// malformed and must not invalidate a previously authorized catalog.
	if cat.Enabled && cat.Models == nil {
		return nil, errOther
	}
	if !cat.Enabled {
		cat = DesktopCatalogPayload{Tier: cat.Tier, Agent: cat.Agent, Version: cat.Version, Source: cat.Source}
	}
	return &cat, nil
}

// syncDesktopCatalog fetches the authorized desktop catalog and writes native
// model menus for Claude Desktop or Codex.
// - On transient fetch error: preserves the previously written valid catalog.
// - On explicit withdrawal (cat.Enabled == false) or zero authorized models: removes managed catalog entries.
func (a *App) syncDesktopCatalog(agent, secret string) {
	_, _ = a.loadReservedDesktopCatalogWithNotice(a.reserveDesktopRead(agent, false), secret, true)
}

func cloneDesktopCatalog(cat *DesktopCatalogPayload) *DesktopCatalogPayload {
	if cat == nil {
		return nil
	}
	cp := *cat
	if cat.ClaudeSlots != nil {
		slots := *cat.ClaudeSlots
		cp.ClaudeSlots = &slots
	}
	if len(cat.Models) > 0 {
		cp.Models = append([]DesktopCatalogModel(nil), cat.Models...)
	}
	if len(cat.CnAlternatives) > 0 {
		cp.CnAlternatives = append([]DesktopCatalogModel(nil), cat.CnAlternatives...)
	}
	return &cp
}

func (a *App) writeDesktopCatalog(agent, secret string, cat *DesktopCatalogPayload, opts guiWriteOptions) (string, error) {
	prefs := loadConnectionModelPrefs(agent, a.origin, secret)
	return a.writeDesktopCatalogWithPrefs(agent, secret, cat, &prefs, true, opts)
}

// A failed GUI write can follow a successful CLI write. Keep the desired
// selection and retry the GUI independently on the next explicit launch.
func (a *App) syncClaudeGUI(secret string, snapshot, gui *DesktopCatalogPayload, prefs *modelPrefs, persist bool, opts guiWriteOptions) error {
	err := a.syncGUIModels("claude", secret, gui, opts)
	snapshot.GUIModelPending = err != nil
	snapshot.GUIModelIssue = guiIssueCode(err)
	snapshot.GUIModelSynced = err == nil && gui.Enabled && gui.DefaultModel != ""
	syncedTier := ""
	if snapshot.GUIModelSynced {
		syncedTier = snapshot.Tier
	}
	changed := prefs.scopeChanged || prefs.ClaudeTierUnconfirmed || prefs.ClaudeGUIPending != snapshot.GUIModelPending ||
		prefs.ClaudeGUIIssue != snapshot.GUIModelIssue || prefs.ClaudeSyncedTier != syncedTier
	prefs.ClaudeTierUnconfirmed = false
	prefs.ClaudeSyncedTier = syncedTier
	prefs.ClaudeGUIPending = snapshot.GUIModelPending
	prefs.ClaudeGUIIssue = snapshot.GUIModelIssue
	if persist && changed {
		if saveErr := saveModelPrefs(*prefs); saveErr != nil {
			return saveErr
		}
	}
	return err
}

var errGUIModels = errors.New("桌面版模型清单未同步，请检查配置权限后重试。")

func (a *App) syncGUIModels(agent, secret string, cat *DesktopCatalogPayload, opts guiWriteOptions) error {
	var err error
	if a.env.SyncGUIModels != nil {
		err = a.env.SyncGUIModels(agent, a.origin, secret, cat)
	} else {
		err = configureDesktopProfile(agent, a.origin, secret, cat, a.env.guiBusy, opts)
	}
	if err == nil {
		return nil
	}
	// Do not forward filesystem errors, raw config or credential data to IPC.
	if safe := guiSyncError(err); safe != nil {
		return safe
	}
	return errGUIModels
}

func guiSyncError(err error) error {
	if err == nil {
		return nil
	}
	var conflict *guiSwitchRequest
	if errors.As(err, &conflict) {
		return conflict
	}
	for _, safe := range []error{errGUIInUse, errGUIModels, errGUIAmbiguous, errGUIManaged, errGUIUnsafe, errGUIChanged} {
		if errors.Is(err, safe) {
			return safe
		}
	}
	return nil
}

// Persist a bounded reason only. Raw OS errors can include private paths.
func guiIssueCode(err error) string {
	var conflict *guiSwitchRequest
	switch {
	case err == nil:
		return ""
	case errors.As(err, &conflict):
		return "switch"
	case errors.Is(err, errGUIInUse):
		return "running"
	case errors.Is(err, errGUIManaged):
		return "managed"
	case errors.Is(err, errGUIAmbiguous):
		return "ambiguous"
	case errors.Is(err, errGUIUnsafe):
		return "path"
	case errors.Is(err, errGUIChanged):
		return "changed"
	default:
		return "config"
	}
}

func guiSyncIncomplete(err error) bool {
	return guiSyncError(err) != nil
}

func (a *App) writeDesktopCatalogWithPrefs(agent, secret string, cat *DesktopCatalogPayload, prefs *modelPrefs, persistFallback bool, opts guiWriteOptions) (string, error) {
	switch agent {
	case "claude":
		if !cat.Enabled || len(cat.Models) == 0 {
			if _, err := os.Stat(paths().ClaudeSettings()); err == nil {
				if err := paths().WriteClaude(core.ClaudeOpts{
					Origin:       a.origin,
					Secret:       secret,
					ManageModels: true,
				}); err != nil {
					return "", err
				}
			}
			return "", a.syncClaudeGUI(secret, cat, cat, prefs, persistFallback, opts)
		}
		sel := resolveClaudeSelection(cat, *prefs)
		fallbackMsg := ""
		if sel.fellBack {
			if persistFallback {
				prefs.ClaudeMode = "native"
				prefs.ClaudeModel = ""
				if err := saveModelPrefs(*prefs); err != nil {
					return "", err
				}
			}
			if sel.activeModel != "" {
				fallbackMsg = fmt.Sprintf("原选模型（%s）在当前线路不可用，已自动切回本档最新原版 %s。", sel.prevModel, sel.activeModel)
			}
		}
		if err := paths().WriteClaude(core.ClaudeOpts{
			Origin:       a.origin,
			Secret:       secret,
			Model:        sel.activeModel,
			SonnetModel:  sel.sonnet,
			OpusModel:    sel.opus,
			HaikuModel:   sel.haiku,
			ManageModels: true,
		}); err != nil {
			return "", err
		}
		cat.ClaudeMode = sel.mode
		cat.ActiveModel = sel.activeModel
		if prefs.ClaudeDesktopModel != "" {
			prefs.migrateDesktopModel(cat, a.origin, secret)
			if persistFallback {
				if err := saveModelPrefs(*prefs); err != nil {
					return "", err
				}
			}
		}
		guiCat := claudeDesktopCatalog(cat, prefs.ClaudeDesktopByTier[cat.Tier])
		cat.DesktopModel = guiCat.DefaultModel
		if guiCat.DefaultModel == "" {
			if len(guiCat.Models) > 0 {
				fallbackMsg += "请为当前线路选择桌面默认模型。"
			}
			// Claude uses the first entry as its default. Clear a stale menu until chosen.
			guiCat.Models = nil
		}
		return fallbackMsg, a.syncClaudeGUI(secret, cat, &guiCat, prefs, persistFallback, opts)
	case "codex":
		if !cat.Enabled || len(cat.Models) == 0 {
			if err := paths().WriteCodex(core.CodexOpts{
				Origin:       a.origin,
				Secret:       secret,
				Shell:        os.Getenv("SHELL"),
				ClearCatalog: true,
				SkipShellEnv: a.env.GOOS == "windows",
			}); err != nil {
				return "", err
			}
			return "", nil
		}
		if codexNeedsReplacement(cat, *prefs) {
			cat.ActiveModel = prefs.CodexModel
			cat.NeedsReplacement = true
			return "当前线路的 GLM 暂不支持 Codex，请在 Codex 的「模型与价格」中选择替代模型。", nil
		}
		targetModel := cat.DefaultModel
		forceModel := false
		fallbackMsg := ""
		if saved := strings.TrimSpace(prefs.CodexModel); saved != "" {
			if catalogContainsModel(cat, saved) {
				targetModel = saved
				forceModel = true
			} else {
				if persistFallback {
					prefs.CodexModel = ""
					if err := saveModelPrefs(*prefs); err != nil {
						return "", err
					}
				}
				forceModel = true
				if targetModel != "" {
					fallbackMsg = fmt.Sprintf("原选模型（%s）在当前线路不可用，已自动切回本档最新主力 %s。", saved, targetModel)
				}
			}
		}
		catalogModels := make([]core.CatalogModel, 0, len(cat.Models))
		allowed := make([]string, 0, len(cat.Models))
		for _, m := range cat.Models {
			catalogModels = append(catalogModels, core.CatalogModel{
				ID:            m.ID,
				DisplayName:   m.DisplayName,
				Vendor:        m.Vendor,
				ContextWindow: m.ContextWindow,
				Visibility:    m.Visibility,
			})
			allowed = append(allowed, m.ID)
		}
		if err := paths().WriteCodex(core.CodexOpts{
			Origin:        a.origin,
			Secret:        secret,
			Model:         targetModel,
			ForceModel:    forceModel,
			Shell:         os.Getenv("SHELL"),
			CatalogModels: catalogModels,
			AllowedModels: allowed,
			SkipShellEnv:  a.env.GOOS == "windows",
		}); err != nil {
			return "", err
		}
		if cur := configuredCodexModel(); cur != "" && catalogContainsModel(cat, cur) {
			cat.ActiveModel = cur
		} else {
			cat.ActiveModel = targetModel
		}
		return fallbackMsg, nil
	}
	return "", nil
}

type onboardingBackup struct {
	// Distinguish false from an incomplete record. A missing flag must
	// never grant permission to delete an existing profile.
	FileExisted *bool           `json:"fileExisted"`
	HadKey      *bool           `json:"hadKey"`
	OldValue    json.RawMessage `json:"oldValue,omitempty"`
}

func claudeOnboardingBackupPath() string {
	return filepath.Join(paths().Dir(), "claude-onboarding-backup.json")
}

func readOnboardingBackup() (*onboardingBackup, error) {
	path := claudeOnboardingBackupPath()
	if !plainClaudePath(homeDir(), path, false, runtimeLink) {
		return nil, core.ErrConfigUnreadable
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var bak onboardingBackup
	if json.Unmarshal(raw, &bak) != nil || bak.FileExisted == nil || bak.HadKey == nil || *bak.HadKey && !*bak.FileExisted {
		return nil, core.ErrConfigUnreadable
	}
	return &bak, nil
}

// Keep unrelated values as raw JSON. In particular, converting a large
// account or project identifier through float64 can silently round it.
func readOnboardingProfile() (map[string]json.RawMessage, error) {
	path := claudeJSONPath()
	if !plainClaudePath(homeDir(), path, false, runtimeLink) {
		return nil, core.ErrConfigUnreadable
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || doc == nil {
		return nil, core.ErrConfigUnreadable
	}
	return doc, nil
}

// This optional first-run hint shares ~/.claude.json with the MCP editor.
// Never publish it if we cannot also record how to undo it.
func ensureClaudeOnboarding() error {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	doc, err := readOnboardingProfile()
	if err != nil || string(doc["hasCompletedOnboarding"]) == "true" {
		return err
	}
	existed := doc != nil
	if !existed {
		doc = map[string]json.RawMessage{}
	}
	bak, err := readOnboardingBackup()
	if err != nil {
		return err
	}
	bpath := claudeOnboardingBackupPath()
	if bak == nil {
		old, had := doc["hasCompletedOnboarding"]
		data, err := json.Marshal(onboardingBackup{FileExisted: &existed, HadKey: &had, OldValue: old})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(bpath), 0700); err != nil {
			return err
		}
		if err := writePrivateFile(bpath, data); err != nil {
			return err
		}
	}
	doc["hasCompletedOnboarding"] = json.RawMessage("true")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err == nil {
		err = writePrivateFile(claudeJSONPath(), append(out, '\n'))
	}
	if err != nil && bak == nil {
		return errors.Join(err, os.Remove(bpath))
	}
	return err
}

// Validate before a full restore touches other configuration files. A
// Codex-only installation need not open an unrelated Claude profile.
func onboardingRestoreState() (*onboardingBackup, map[string]json.RawMessage, error) {
	bak, err := readOnboardingBackup()
	if err != nil || bak == nil {
		return nil, nil, err
	}
	doc, err := readOnboardingProfile()
	return bak, doc, err
}

func restoreClaudeOnboarding() error {
	mcpMu.Lock()
	defer mcpMu.Unlock()
	bak, doc, err := onboardingRestoreState()
	if err != nil || bak == nil {
		return err
	}
	if string(doc["hasCompletedOnboarding"]) == "true" {
		if *bak.HadKey {
			doc["hasCompletedOnboarding"] = bak.OldValue
		} else {
			delete(doc, "hasCompletedOnboarding")
		}
		if !*bak.FileExisted && len(doc) == 0 {
			if err := os.Remove(claudeJSONPath()); err != nil {
				return err
			}
		} else {
			out, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				return err
			}
			if err := writePrivateFile(claudeJSONPath(), append(out, '\n')); err != nil {
				return err
			}
		}
	}
	return os.Remove(claudeOnboardingBackupPath())
}

var reCodexConfiguredModel = regexp.MustCompile(`(?m)^\s*model\s*=\s*"([^"]+)"`)

func configuredCodexModel() string {
	raw, err := os.ReadFile(paths().CodexConfig())
	if err != nil {
		return ""
	}
	m := reCodexConfiguredModel.FindSubmatch(raw)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(string(m[1]))
}

// Read the authorized set immediately before each probe. A failed read or
// a withdrawal cannot silently fall back to a different billable model.
func (a *App) prepareChatModel(r desktopRead) (string, error) {
	agent, secret := r.agent, r.secret
	if secret == "" {
		return "", errChatChanged
	}
	cat, err := a.fetchDesktopCatalog(agent, secret)
	a.connectionMu.Lock()
	current := a.applyDesktopRead(r, true, func(bool) {})
	recorded := a.recordCatalogResultLocked(r, cat, err)
	publish := recorded && cat != nil && cat.Enabled
	if current && !recorded {
		a.mu.Lock()
		newer := a.catalogObserved[agent]
		a.mu.Unlock()
		if newer.read.secret == secret && newer.read.epoch == r.epoch && newer.read.sequence > r.sequence {
			cat, recorded = cloneDesktopCatalog(newer.catalog), true
		}
	}
	// Choose once while the credential and its preferences are pinned. Never
	// reload after publishing the model that the user will see in the menu.
	if recorded && cat != nil && cat.Enabled {
		a.decorateCatalog(agent, secret, cat)
		if publish {
			a.mu.Lock()
			a.publishCatalogLocked(r, cat)
			a.mu.Unlock()
		}
	}
	if !recorded {
		cat = nil
	}
	var model string
	switch {
	case !current:
		err = errors.New("线路或账号已变化，请刷新后再测试")
	case errors.Is(err, errExpired):
		err = errors.New("连接凭证已失效，请点「一键修复」或重新接上")
	case err != nil:
		err = errors.New("未能确认模型权限，未发送测试消息。请联网后重新检查。")
	case recorded && cat == nil, !recorded:
		err = errors.New("当前线路的模型授权已变化，请刷新后再测试")
	default:
		model, err = desktopTestChatModel(cat)
	}
	a.connectionMu.Unlock()
	return model, err
}

func (a *App) sendChatProbe(agent, secret, model string) (string, time.Duration, error) {
	path := "/v1/responses"
	payload := map[string]any{"model": model, "max_output_tokens": 16, "input": "Reply OK"}
	if agent == "claude" {
		path = "/v1/messages"
		payload = map[string]any{
			"model": model, "max_tokens": 8,
			"messages": []map[string]string{{"role": "user", "content": "Reply OK"}},
		}
	}
	client := *a.gatewayClient()
	client.Timeout = max(client.Timeout, 25*time.Second)
	data, _ := json.Marshal(payload)
	req, _ := http.NewRequest(http.MethodPost, a.origin+path, bytes.NewReader(data))
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	if agent == "claude" {
		req.Header.Set("x-api-key", secret)
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	start := time.Now()
	resp, failure := gatewayAttempt(&client, req, 1<<16)
	a.recordGatewayHealth(path, start, resp, failure, 1)
	if failure != nil && (resp.status == 0 || resp.status == http.StatusOK || failure.kind == gatewayProxy) {
		return "", 0, errors.New(failure.hint())
	}
	// Codex uses wire_api="responses". A failed request is never replayed
	// or sent to a different inference endpoint.
	if agent == "codex" && (resp.status == http.StatusNotFound || resp.status == http.StatusMethodNotAllowed) {
		return "", 0, errors.New("当前线路不支持 Codex Responses 接口，请切换其他线路或联系客服")
	}
	if err := classifyChatProbeFailure(resp.status, resp.body); err != nil {
		return "", 0, err
	}
	replyModel, err := parseChatReply(agent, resp.body)
	if err != nil {
		return "", 0, err
	}
	if replyModel != "" {
		model = replyModel
	}
	return model, resp.timing.total, nil
}

func classifyChatProbeFailure(status int, raw []byte) error {
	lower := strings.ToLower(string(raw))
	if status == http.StatusUnauthorized {
		return errors.New("连接凭证已失效，请点「一键修复」或重新接上")
	}
	var detail struct {
		Error struct {
			Code    string
			Type    string
			Message string
		}
	}
	if status != http.StatusOK {
		_ = json.Unmarshal(raw, &detail)
	}
	if status == http.StatusBadRequest {
		if match := modelVersionError.FindStringSubmatch(detail.Error.Message); match != nil {
			return fmt.Errorf("%s %s 低于这个模型要求的 %s。请更新对应的桌面版或命令行，再新建会话。", match[1], match[2], match[3])
		}
	}
	if detail.Error.Code == "BALANCE_LOW" || detail.Error.Type == "BALANCE_LOW" {
		if strings.HasPrefix(detail.Error.Message, "接上AI：") {
			return errors.New(detail.Error.Message)
		}
		return errors.New("账户可用余额不足以开始本次请求")
	}
	if status == http.StatusPaymentRequired || (status == http.StatusForbidden && (strings.Contains(lower, "insufficient_user_quota") || strings.Contains(lower, "余额"))) {
		return errors.New("账户余额不足，请先点首页余额旁的「充值」")
	}
	if status == http.StatusTooManyRequests || status >= 500 {
		return errors.New("当前线路暂时拥挤或上游异常，可切换到其他线路后再试")
	}
	if status != http.StatusOK {
		return errors.New("对话测试未通过，可切换线路或点击「检查连接」排查")
	}
	var envelope struct {
		Success *bool `json:"success"`
		Error   any   `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) == nil {
		if (envelope.Success != nil && !*envelope.Success) || envelope.Error != nil {
			return errors.New("上游模型暂时拒绝请求，可切换到其他线路后再试")
		}
	}
	return nil
}

// fetchBalance reads the user's balance with the local connection (no login).
type connState int

const (
	connOK connState = iota
	connStopped
	connExpired
	connNetwork
	connDisabled
)

type balanceMeta struct {
	accountLabel string
	workspace    *WorkspaceInfo
	today        *TodayUsageSummary
}

type tierMeta struct {
	tier       string
	tiers      []TierOption
	locked     bool
	lockReason string
}

// Single-action balance reads can also report that the connection was
// revoked. A newer home refresh owns the result once it has taken over.
// A login-only wallet has no assistant credential to revoke.
func (a *App) checkDesktopBalance(agent, secret string, attempts int) (*Balance, *balanceMeta, tierMeta, connState) {
	a.mu.Lock()
	epoch, request := a.catalogEpoch[agent], a.statusRequest
	a.mu.Unlock()
	b, meta, tier, state := a.fetchBalanceAndTierContext(context.Background(), secret, attempts)
	if a.desktop && validAgent(agent) && (state == connExpired || state == connDisabled || state == connStopped) {
		a.revokeDesktopCatalog(agent, secret, epoch, func() bool { return a.statusRequest == request })
	}
	return b, meta, tier, state
}

func (a *App) fetchBalanceAndTierContext(ctx context.Context, secret string, attempts int) (*Balance, *balanceMeta, tierMeta, connState) {
	resp, _ := a.gatewayGetAttempts(ctx, "/api/install/balance", secret, 1<<16, attempts)
	var out struct {
		Success         bool
		Stopped         bool `json:"stopped"`
		AccountDisabled bool `json:"account_disabled"`
		Message         string
		Data            struct {
			BalanceCNY     json.RawMessage `json:"balance_cny"`
			Low            bool            `json:"balance_low"`
			Tier           string          `json:"tier"`
			Tiers          []TierOption    `json:"tiers"`
			TierLocked     bool            `json:"tier_locked"`
			TierLockReason string          `json:"tier_lock_reason"`
			AccountLabel   string          `json:"account_label"`
			Workspace      *struct {
				Kind   string `json:"kind"`
				Label  string `json:"label"`
				TeamID int    `json:"team_id"`
			} `json:"workspace"`
			TodayCostCNY  string `json:"today_cost_cny"`
			TodayRequests int    `json:"today_requests"`
			TodayTokens   int64  `json:"today_tokens"`
		}
	}
	decErr := json.Unmarshal(resp.body, &out)
	tm := tierMeta{
		tier:       out.Data.Tier,
		tiers:      out.Data.Tiers,
		locked:     out.Data.TierLocked,
		lockReason: strings.TrimSpace(out.Data.TierLockReason),
	}
	switch {
	case resp.status == http.StatusUnauthorized && out.Stopped:
		return nil, nil, tierMeta{}, connStopped
	case resp.status == http.StatusForbidden && out.AccountDisabled:
		return nil, nil, tierMeta{}, connDisabled
	case resp.status == http.StatusUnauthorized || resp.status == http.StatusForbidden:
		return nil, nil, tierMeta{}, connExpired
	case resp.status == http.StatusServiceUnavailable:
		// Hi-fi: keep「能用了」, show soft balance line.
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = "暂时读不到余额，过一会儿再试。"
		}
		return &Balance{Text: msg}, nil, tm, connOK
	case resp.status != http.StatusOK || decErr != nil || !out.Success:
		return nil, nil, tierMeta{}, connNetwork
	}
	meta := &balanceMeta{
		accountLabel: strings.TrimSpace(out.Data.AccountLabel),
	}
	if out.Data.Workspace != nil && strings.TrimSpace(out.Data.Workspace.Label) != "" {
		meta.workspace = &WorkspaceInfo{
			Kind:   strings.TrimSpace(out.Data.Workspace.Kind),
			Label:  strings.TrimSpace(out.Data.Workspace.Label),
			TeamID: out.Data.Workspace.TeamID,
		}
	}
	if strings.TrimSpace(out.Data.TodayCostCNY) != "" || out.Data.TodayRequests > 0 || out.Data.TodayTokens > 0 {
		cost := strings.TrimSpace(out.Data.TodayCostCNY)
		if cost == "" {
			cost = "0.00"
		}
		meta.today = &TodayUsageSummary{
			CostCNY:  cost,
			Requests: out.Data.TodayRequests,
			Tokens:   out.Data.TodayTokens,
		}
	}
	s := strings.Trim(string(out.Data.BalanceCNY), `"`)
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, meta, tm, connOK
	}
	return balanceView(f, out.Data.Low), meta, tm, connOK
}

func normalizeUsageRange(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "7d", "30d", "90d":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "24h"
	}
}

func walletIdentityKey(agent string, meta *balanceMeta) string {
	if agent == "" && meta == nil {
		return ""
	}
	kind := ""
	teamID := 0
	acct := ""
	if meta != nil {
		acct = meta.accountLabel
		if meta.workspace != nil {
			kind = meta.workspace.Kind
			teamID = meta.workspace.TeamID
		}
	}
	return fmt.Sprintf("%s|%s|%d|%s", agent, kind, teamID, acct)
}

// fetchUsage loads the desktop Usage & Logs dashboard snapshot from /api/install/usage.
// Always uses the same connected wallet that owns balance, workspace, and today summary.
func (a *App) fetchUsage(rangeKey string) (*UsageSnapshot, error) {
	return a.fetchReservedUsage(rangeKey, a.reserveDesktopRead("", true))
}

func (a *App) fetchReservedUsage(rangeKey string, r desktopRead) (snap *UsageSnapshot, err error) {
	rangeKey = normalizeUsageRange(rangeKey)
	r = a.beginDesktopRead(r, "")
	defer func() {
		a.connectionMu.Lock()
		defer a.connectionMu.Unlock()
		if !a.applyDesktopRead(r, false, func(bool) {
			if err == nil {
				a.usage = snap
			}
		}) {
			snap, err = nil, nil
		}
	}()
	secret := r.secret
	if secret == "" {
		return nil, nil
	}
	resp, failure := a.gatewayGet(context.Background(), "/api/install/usage?range="+rangeKey, secret, 1<<20)
	if resp.status == 0 || (resp.status == http.StatusOK && failure != nil) {
		return nil, errors.New("暂时连不上服务器，没能读取用量记录")
	}
	if resp.status == http.StatusUnauthorized || resp.status == http.StatusForbidden {
		return nil, errors.New("连接凭证已失效，请回首页重新接上后再看用量")
	}
	if resp.status != http.StatusOK {
		return nil, errors.New("暂时读不到用量记录，请稍后再试")
	}
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			Range            string `json:"range"`
			CostCNY          string `json:"cost_cny"`
			Requests         int    `json:"requests"`
			Tokens           int64  `json:"tokens"`
			PromptTokens     int64  `json:"prompt_tokens"`
			CompletionTokens int64  `json:"completion_tokens"`
			Heatmap          []struct {
				Date     string `json:"date"`
				Requests int    `json:"requests"`
				Tokens   int64  `json:"tokens"`
				CostCNY  string `json:"cost_cny"`
			} `json:"heatmap"`
			Logs []struct {
				ID               int           `json:"id"`
				CreatedAt        int64         `json:"created_at"`
				Model            string        `json:"model"`
				Billing          *UsageBilling `json:"billing"`
				PromptTokens     int           `json:"prompt_tokens"`
				CompletionTokens int           `json:"completion_tokens"`
				CostCNY          string        `json:"cost_cny"`
				UseTimeMs        int           `json:"use_time_ms"`
			} `json:"logs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil || !out.Success {
		return nil, errors.New("用量数据格式异常，请稍后再试")
	}
	heatmap := make([]UsageHeatmapDay, 0, len(out.Data.Heatmap))
	for _, h := range out.Data.Heatmap {
		heatmap = append(heatmap, UsageHeatmapDay{
			Date:     h.Date,
			Requests: h.Requests,
			Tokens:   h.Tokens,
			CostCNY:  h.CostCNY,
		})
	}
	logs := make([]UsageLogRow, 0, len(out.Data.Logs))
	for _, l := range out.Data.Logs {
		logs = append(logs, UsageLogRow{
			ID:        l.ID,
			CreatedAt: l.CreatedAt,
			Model:     l.Model,
			Billing:   l.Billing, PromptTokens: l.PromptTokens,
			CompletionTokens: l.CompletionTokens,
			CostCNY:          l.CostCNY,
			UseTimeMs:        l.UseTimeMs,
		})
	}
	cost := strings.TrimSpace(out.Data.CostCNY)
	if cost == "" {
		cost = "0.00"
	}
	snap = &UsageSnapshot{
		Range:            normalizeUsageRange(out.Data.Range),
		CostCNY:          cost,
		Requests:         out.Data.Requests,
		Tokens:           out.Data.Tokens,
		PromptTokens:     out.Data.PromptTokens,
		CompletionTokens: out.Data.CompletionTokens,
		Heatmap:          heatmap,
		Logs:             logs,
	}
	return snap, nil
}

var errTierUnconfirmed = errors.New("暂未确认切换结果，请重新检查当前线路。")

// Serialize the tier mutation with native config writes. Keep a durable
// pending marker from just before the PUT until the new menu is synchronized.
func (a *App) switchTier(agent, group string) (string, error) {
	group = strings.TrimSpace(group)
	if !validAgent(agent) || group == "" {
		return "", errors.New("请选择有效的助手和线路")
	}
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	secret, ok := a.env.Configured(agent, a.origin)
	if !ok || strings.TrimSpace(secret) == "" {
		return "", errors.New("请先接上 " + agentName(agent) + " 再切换线路")
	}
	var before modelPrefs
	if agent == "claude" {
		before = loadModelPrefs()
		p := loadConnectionModelPrefs(agent, a.origin, secret)
		if p.ClaudeDesktopModel != "" {
			// Recover the tier that owned the legacy choice before the PUT.
			if p.ClaudeSyncedTier != "" && !p.ClaudeGUIPending && !p.ClaudeTierUnconfirmed {
				p.setDesktopModel(p.ClaudeSyncedTier, p.ClaudeDesktopModel)
			} else {
				r := a.reserveDesktopRead(agent, false)
				r.secret = secret
				current, err := a.fetchDesktopCatalogContext(context.Background(), agent, secret, 1)
				a.recordCatalogResultLocked(r, current, err)
				if err != nil {
					return "", err
				}
				p.migrateDesktopModel(current, a.origin, secret)
			}
		}
		p.ClaudeTierUnconfirmed = true
		if err := saveModelPrefs(p); err != nil {
			return "", err
		}
	}
	tm, err := a.requestDesktopTier(secret, group)
	if err != nil {
		if agent == "claude" && !errors.Is(err, errTierUnconfirmed) {
			if restoreErr := saveModelPrefs(before); restoreErr != nil {
				return "", errors.Join(err, restoreErr)
			}
		}
		if errors.Is(err, errTierUnconfirmed) {
			// In-flight reads that began before an ambiguous PUT may carry
			// the old tier. They must never clear the pending marker.
			a.applyDesktopTierLocked(agent, tierMeta{})
		}
		return "", err
	}
	return a.applyDesktopTierLocked(agent, tm), nil
}

func (a *App) requestDesktopTier(secret, group string) (tierMeta, error) {
	payload, _ := json.Marshal(map[string]string{"group": group})
	req, _ := http.NewRequest(http.MethodPut, a.origin+"/api/install/tier", bytes.NewReader(payload))
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.env.HTTP.Do(req)
	if err != nil {
		return tierMeta{}, errTierUnconfirmed
	}
	defer resp.Body.Close()
	var out struct {
		Success *bool  `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Tier           string       `json:"tier"`
			Tiers          []TierOption `json:"tiers"`
			TierLocked     bool         `json:"tier_locked"`
			TierLockReason string       `json:"tier_lock_reason"`
		} `json:"data"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out)
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusRequestTimeout {
		return tierMeta{}, errTierUnconfirmed
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if resp.StatusCode != http.StatusOK || decodeErr != nil || out.Success == nil || (*out.Success && strings.TrimSpace(out.Data.Tier) == "") {
			return tierMeta{}, errTierUnconfirmed
		}
	}
	if resp.StatusCode != http.StatusOK || !*out.Success {
		if msg := strings.TrimSpace(out.Message); msg != "" {
			return tierMeta{}, errors.New(msg)
		}
		return tierMeta{}, errors.New("线路切换失败，请重试。")
	}
	return tierMeta{tier: out.Data.Tier, tiers: out.Data.Tiers, locked: out.Data.TierLocked, lockReason: out.Data.TierLockReason}, nil
}

func (a *App) applyDesktopTier(agent, secret string, tm tierMeta) (string, error) {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	if a.configuredDesktopSecret(agent) != secret {
		return "", errors.New("接入账号已变更，请重新检查当前线路")
	}
	return a.applyDesktopTierLocked(agent, tm), nil
}

func (a *App) applyDesktopTierLocked(agent string, tm tierMeta) string {
	// Reject reads started on the previous tier, but retain the other
	// assistant's published catalog and the current wallet's balance.
	secret := a.configuredDesktopSecret(agent)
	a.mu.Lock()
	a.bindCatalogCredentialLocked(agent, secret)
	a.walletEpoch++
	a.catalogEpoch[agent]++
	a.usage = nil
	a.skillCatalog = nil
	delete(a.catalogs, agent)
	delete(a.catalogObserved, agent)
	for i := range a.statuses {
		if a.statuses[i].Agent == agent {
			if strings.TrimSpace(tm.tier) != "" {
				a.statuses[i].Tier = tm.tier
			}
			if len(tm.tiers) > 0 {
				a.statuses[i].Tiers = append([]TierOption(nil), tm.tiers...)
			}
			a.statuses[i].TierLocked = tm.locked
			a.statuses[i].TierLockReason = strings.TrimSpace(tm.lockReason)
			break
		}
	}
	a.mu.Unlock()
	if secret != "" {
		cached := readCatalogCache(a.origin, agent, secret)
		writeCatalogCache(a.origin, agent, secret, catalogCacheEntry{Tier: tm.tier, Withdrawn: cached.Withdrawn})
	}
	label := tm.tier
	for _, t := range tm.tiers {
		if t.Name == tm.tier && t.Label != "" {
			label = t.Label
			break
		}
	}
	return label
}

// balanceView: C27 display + C41 prompt. Amount is abs, 2 decimals, ¥; never "¥-X".
// D16: when !hasSupport(), use neutral hints (no 「联系客服」).
func balanceView(f float64, low bool) *Balance {
	c := math.Round(f*100) / 100
	switch {
	case c < 0:
		// W20: one D35 sentence only — no stacked short+long.
		return &Balance{Text: fmt.Sprintf("欠 ¥%.2f，%s", -c, debtPromptTail()), Low: true, Red: true}
	case c == 0:
		hint := "余额已用完，充值后自动恢复"
		return &Balance{Text: "余额 ¥0.00", Low: true, Hint: hint, Red: true}
	case c < 10:
		hint := "余额偏低，建议提前充值"
		return &Balance{Text: fmt.Sprintf("余额 ¥%.2f", c), Low: true, Hint: hint}
	}
	return &Balance{Text: fmt.Sprintf("余额 ¥%.2f", c), Low: low}
}

// ---------- the 5-step connect (detect → install → save → connect → check) ----------

type session struct {
	agent, ticket, secret string
	keepExistingTools     bool
}

// restoreConnections trusts the machine state rather than the script's exit
// code: a connection that is still configured means the restore did not work.
func (a *App) restoreConnections() (bool, error) {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	a.invalidateConnectionData()
	used, err := a.env.Restore(true)
	if err != nil {
		return used, err
	}
	for _, agent := range []string{"claude", "codex"} {
		if _, ok := a.env.Configured(agent, a.origin); ok {
			return used, errors.New(agent + " connection remains after restore")
		}
	}
	clearModelPrefs()
	return used, nil
}

func working(agent, line string) View {
	return View{Screen: "working", Agent: agent, Name: agentName(agent), Line: line, Busy: true}
}

// connecting is the 3-step loading screen: 装上 → 接上 → 试一下 (UX-WALK #5).
func connecting(agent string, step int) View {
	v := working(agent, "正在帮你接上 "+agentName(agent)+"……")
	v.Screen = "connecting"
	v.Data = map[string]string{"step": strconv.Itoa(step)}
	return v
}

func (a *App) connect(agent, ticket string, source ticketSource) {
	a.setView(connecting(agent, 1))
	// Every new claim starts clean: a lost claim response must not let retry reuse
	// the previous key that the server may already have replaced.
	a.mu.Lock()
	a.current = session{}
	a.mu.Unlock()
	secret, err := a.claim(ticket, source)
	if err != nil {
		if errors.Is(err, errAuthWrite) {
			// This ticket was consumed. Do not replay it or use a prior key.
			a.mu.Lock()
			a.current = session{agent: agent, ticket: ticket}
			a.ticket = ""
			a.mu.Unlock()
		}
		a.fail(agent, err, "claim-failed", ticket)
		return
	}
	a.mu.Lock()
	a.current = session{agent: agent, ticket: ticket, secret: secret}
	a.mu.Unlock()
	// Claim already marks desktop tickets running. Only report a separate
	// install phase when a CLI really needs installation.
	if !a.desktop {
		a.progress(ticket, 1, "running", "")
		a.progress(ticket, 2, "running", "")
	}
	a.finish(agent, true)
}

// finish runs install(if needed) → write → check for the a.current session.
func (a *App) finish(agent string, write bool) {
	a.mu.Lock()
	s := a.current
	a.mu.Unlock()
	cli := "present"
	a.setView(connecting(agent, 1))
	hasCLI := a.env.FindCLI(agent)
	if a.desktop && hasCLI {
		a.mu.Lock()
		a.current.keepExistingTools = true
		a.mu.Unlock()
	}
	if a.desktop && !hasCLI && !a.hasDesktopApp(agent) {
		// Finish cold desktop inspection before deciding to install a CLI.
		a.shouldAutoInstallGUI(agent)
	}
	if !hasCLI && !(a.desktop && a.hasDesktopApp(agent)) {
		var installErr error
		if a.desktop {
			a.progress(s.ticket, 2, "running", "")
			installErr = a.waitForCLIInstall(agent)
			if installErr == nil && !a.env.FindCLI(agent) {
				installErr = a.installDesktopComponent(agent, "cli")
			}
			if installErr != nil {
				a.progress(s.ticket, -1, "failed", "cli-install-failed")
				a.setView(desktopInstallFailure(agent, "cli", installErr))
				return
			}
		} else {
			installErr = a.env.InstallCLI(agent)
		}
		if installErr != nil || !a.env.FindCLI(agent) {
			cli = "failed"
		} else {
			cli = "installed"
		}
	}
	a.setView(connecting(agent, 2))
	if write {
		if !a.desktop {
			a.progress(s.ticket, 3, "running", "")
		}
		if err := a.writeConnection(agent, s.secret); err != nil {
			a.fail(agent, err, "config-write-failed", s.ticket)
			return
		}
	}
	if cli == "failed" {
		a.fail(agent, errCLI, "cli-install-failed", s.ticket)
		return
	}
	a.verifyConnection(s, cli)
}

func (a *App) verifyConnection(s session, cli string) {
	agent := s.agent
	a.setView(connecting(agent, 3))
	if !a.desktop {
		a.progress(s.ticket, 4, "running", "")
	}
	if err := a.checkConnection(agent, s.secret); err != nil {
		a.fail(agent, err, "connection-test-failed", s.ticket)
		return
	}
	if a.env.WriteStamp != nil {
		_ = a.env.WriteStamp(agent, cli)
	}
	if !a.desktop {
		a.progress(s.ticket, 5, "done", "")
	}
	a.mu.Lock()
	a.last.check, a.last.reason = "能用了", ""
	a.mu.Unlock()
	if !a.desktop {
		go a.refreshStatus(true)
	}
	if a.env.OfficialLogin(agent) {
		if a.desktop {
			a.progress(s.ticket, -1, "failed", "AUTH_INVALID")
		}
		a.setView(errorView("conflict", agent))
		return
	}
	if a.desktop {
		// The desktop worker still has to apply the assistant's model catalog.
		a.setView(View{Screen: "success", Agent: agent, Busy: true})
		return
	}
	a.setView(successView(agent, a.env.Running(agent)))
}

var errCLI = errors.New("cli")
var errCodexEnvWrite = errors.New("Windows 未能保存 Codex 的用户设置。已保留原配置，请检查当前用户的环境变量权限，无需重装。")
var errCodexRollback = errors.New("Codex 接入未完成，部分设置未能还原。请先核对账户和文件权限，暂勿重装。")

func (a *App) fail(agent string, err error, code, ticket string) {
	kind := "other"
	switch {
	case errors.Is(err, errExpired):
		kind = "expired"
	case errors.Is(err, errNetwork):
		kind = "network"
	case errors.Is(err, errCLI):
		kind = "cli"
	}
	a.progress(ticket, -1, "failed", code)
	a.mu.Lock()
	a.retries[kind]++
	n := a.retries[kind]
	a.last.check = map[string]string{"expired": "连接过期了", "network": "连不上", "cli": "没装上", "other": "没接好"}[kind]
	a.last.reason = code
	if kind == "expired" {
		a.ticket = ""
	}
	a.mu.Unlock()
	if kind == "network" && n >= 2 {
		kind = "network-again"
	}
	v := errorView(kind, agent)
	if a.desktop && code == "claim-failed" {
		v.Action, v.Button = "switch-account", "回网页重新接上"
		v.Line = "没有收到有效的连接。请回网页重新授权，原来已保存的助手配置会保留。"
	}
	if a.desktop && code == "config-write-failed" && !errors.Is(err, errCodexRollback) {
		a.offerWriteRetry(&v)
	}
	if errors.Is(err, errAuthWrite) {
		v = errorView("reauth", agent)
		v.Line = errAuthWrite.Error()
	}
	if agent == "codex" && code == "config-write-failed" {
		switch {
		case errors.Is(err, errCodexEnvWrite):
			v.Line = errCodexEnvWrite.Error()
		case errors.Is(err, errCodexRollback):
			v.Line = errCodexRollback.Error()
			if a.desktop {
				v.Action, v.Button = "home", "返回首页核对设置"
			}
		}
	}
	var failure *gatewayError
	if a.desktop && errors.As(err, &failure) {
		v.Extra = failure.hint()
	}
	a.setView(v)
	if !a.desktop {
		go a.refreshStatus(false)
	}
}

// ---------- screens (copy: docs/CLIENT-ZERO-BASE-COPY.md, verbatim) ----------

// otherAgent supports F5 serial 「再配另一个」.
func otherAgent(agent string) string {
	if agent == "codex" {
		return "claude"
	}
	return "codex"
}

// successView: ZERO-BASE ⑤, plus 「再配 {另一个}」 for the other assistant.
func successView(agent string, running bool) View {
	n := agentName(agent)
	other := otherAgent(agent)
	data := map[string]string{"other": other}
	v := View{
		Screen: "success", Agent: agent, Name: n,
		Second: "再配 " + agentName(other), Second2: "connect",
		Data: data,
	}
	if running {
		v.Line = n + " 还开着，要用新的连接得先关掉它。"
		v.Button, v.Action = "帮我关掉再打开", "restart"
		v.Note = "如果你在别的软件里用着 " + n + "，那里的对话会断开，软件本身不会关。"
		return v
	}
	// UX-WALK #9/#14: not running → just 「能用了」 + a first sentence to try; no 「关掉再打开」.
	v.Line = "先试一句：复制下面这句话，在 " + n + " 里发出去。"
	v.Button, v.Action = "复制，打开 "+n, "launch-try"
	v.Note = "会弹出一个新窗口，粘贴进去发出就行。"
	data["try"] = shared.TryFirst
	return v
}

func errorView(kind, agent string) View {
	n := agentName(agent)
	v := View{Screen: "error", Agent: agent, Name: n, Data: map[string]string{"kind": kind}}
	switch kind {
	case "expired":
		v.Line, v.Button, v.Action = "这个连接过期了，需要重新接一次。", "重新接上", "connect"
	case "network":
		v.Line, v.Button, v.Action = "现在连不上，可能是网络不太好。", "再试一次", "retry"
	case "conflict":
		v.Line, v.Button, v.Action = n+" 里还登着另一个账号，挡住了我们的连接。", "一键修好", "fix-login"
	case "stale":
		// ZERO-BASE / ACCEPT §3.3
		v.Line, v.Button, v.Action = n+" 还在用之前的设置。", "一键修好", "fix-stale"
	case "noticket":
		// F4 / ACCEPT：主路径回网页，不强调复制命令
		v.Line, v.Button, v.Action = "没收到网页发来的连接。", "回网页再点一次", "open-web"
	case "reauth":
		v.Line, v.Button, v.Action = "需要打开网页，再点一次接上。", "回网页继续", "open-web"
	case "network-again": // D31 / W16: primary stays 「再试一次」
		v.Line, v.Button, v.Action = "还是连不上。换个网络，或过会儿再试一次。", "再试一次", "retry"
	case "cli":
		v.Screen = "cli-missing"
		v.Line, v.Button, v.Action = "没能自动装上。重新打开接上AI，再试一次。", "再试一次", "install-cli" // D31/W16
	default:
		v.Line, v.Button, v.Action = "这次没接好，不是你的问题。", "再试一次", "retry" // W16
	}
	return v
}

// ---------- actions ----------

func (a *App) act(action, agent string) {
	if !validAgent(agent) {
		agent = a.getView().Agent
		if !validAgent(agent) {
			agent = "claude"
		}
	}
	if a.getView().Busy && action != "noop" {
		return
	}
	n := agentName(agent)
	switch action {
	case "home", "done":
		a.setView(View{Screen: "home"})
		if !a.desktop {
			go a.refreshStatus(true)
		}
	case "web-continue", "open-web":
		// F4: deep-link / no-ticket → back to web (not copy-command main path)
		_ = a.env.Open(a.web() + "/download?agent=" + agent + "&continue=1")
		a.setView(View{Screen: "home"})
	case "web-connect", "connect":
		a.mu.Lock()
		if a.view.Busy {
			a.mu.Unlock()
			return
		}
		if a.clientAuthLocked() == "" {
			a.mu.Unlock()
			a.setView(errorView("reauth", agent))
			return
		}
		a.view = connecting(agent, 1)
		a.mu.Unlock()
		go a.connectFromAuth(agent)
	case "recharge":
		_ = a.env.Open(a.web() + "/account")
	case "spending": // D32: 「看花费明细」 under the balance
		_ = a.env.Open(a.web() + "/spending")
	case "refresh-balance":
		if !a.desktop {
			go a.refreshStatus(true)
		}
	case "support":
		if !hasSupport() { // D30: contact page unreachable until real contact info exists
			return
		}
		a.setView(View{Screen: "support", Agent: agent, Line: "加上后，可以把出问题的情况一起发过去，里面没有你的密码和账户信息。",
			Button: "复制 QQ 号", Action: "__copyqq", Data: map[string]string{"qq": supportQQ(), "line1": supportLine1(), "line2": shared.Support.Lines[1], "report": a.supportReport()}})
	case "retry":
		a.mu.Lock()
		s := a.current
		ticket := a.ticket
		a.mu.Unlock()
		if s.secret != "" && s.agent == agent {
			a.setView(connecting(agent, 1))
			go a.finish(agent, true)
		} else if a.hasClientAuth() {
			a.setView(connecting(agent, 1))
			go a.connectFromAuth(agent)
		} else if ticket != "" {
			go a.connect(agent, ticket, webTicket)
		} else {
			a.setView(errorView("reauth", agent))
		}
	case "fix":
		go a.recheck(agent)
	case "launch", "launch-try": // launch-try: the page already copied the 先试一句 sentence
		_ = a.env.Launch(agent, a.secretFor(agent))
		a.setView(View{Screen: "home"})
		if !a.desktop {
			go a.refreshStatus(false)
		}
	case "restart", "fix-stale":
		a.setView(working(agent, "正在关掉 "+n+"，马上帮你重新打开……"))
		go func() {
			_ = a.env.Kill(agent)
			time.Sleep(800 * time.Millisecond)
			if a.env.Running(agent) {
				a.setView(errorView("other", agent))
				return
			}
			if action == "fix-stale" {
				a.recheck(agent)
				return
			}
			_ = a.env.Launch(agent, a.secretFor(agent))
			a.setView(View{Screen: "home"})
			a.refreshStatus(false)
		}()
	case "fix-login":
		a.setView(View{Screen: "confirm", Agent: agent, Name: n,
			Line:   "这会退出你在 " + n + " 里登录的官方账号，之后随时可以登回去。你的官方订阅不受影响。",
			Extra:  "以后想换回官方账号，在接上AI 点「恢复成原来的样子」就行。",
			Button: "好，帮我修好", Action: "logout-yes", Second: "先不", Second2: "logout-no"})
	case "logout-yes":
		a.setView(working(agent, "正在帮你接上 "+n+"……"))
		go func() {
			if err := a.env.Logout(agent); err != nil || a.env.OfficialLogin(agent) {
				a.setView(errorView("other", agent))
				return
			}
			a.recheck(agent)
		}()
	case "logout-no":
		a.setView(View{Screen: "error", Agent: agent, Name: n, Line: "好的，没有改动。要用便宜的模型，需要先退出那个账号。",
			Button: supportButton("知道了"), Action: supportAction("home")})
	case "install-cli":
		a.setView(View{Screen: "cli-missing", Agent: agent, Name: n, Line: "这台电脑还没有 " + n + "，我们帮你装上。",
			Button: "帮我装上", Action: "install-cli-run",
			Note: "电脑可能会问你开机密码，输入就行。"})
	case "install-cli-run":
		a.setView(working(agent, "正在帮你装上 "+n+"……"))
		go func() {
			if err := a.env.InstallCLI(agent); err != nil || !a.env.FindCLI(agent) {
				a.setView(errorView("cli", agent))
				return
			}
			a.setView(View{Screen: "home"})
			a.refreshStatus(true)
		}()
	case "restore":
		v := View{Screen: "confirm", Agent: agent, Name: n,
			Line:   n + " 会恢复成接上之前的样子，你用它做出来的东西不会变。",
			Button: "恢复", Action: "restore-yes", Second: "先不", Second2: "home",
			// F1 / M5：本机恢复 vs 网上作废回账户
			Note: "只清这台电脑上的连接。想在网上作废，请回「我的账户」停用。"}
		if a.env.Edited() {
			v.Extra = "你后来自己改过的地方，也会一起恢复。"
		}
		a.setView(v)
	case "restore-yes":
		a.setView(working(agent, "正在恢复……"))
		go func() {
			used, err := a.restoreConnections()
			if err != nil {
				a.setView(errorView("other", agent))
				return
			}
			line := "已经恢复好了。"
			if !used {
				line = "已去掉我们加的设置。如果你以前自己选过模型，需要重新选一次。"
			}
			a.mu.Lock()
			a.current = session{}
			a.balance = nil
			a.mu.Unlock()
			a.setView(View{Screen: "done", Line: line, Button: "好", Action: "done"})
			a.refreshStatus(false)
		}()
	case "open-dir": // staff only
		_ = a.env.OpenDir(agent)
	case "open-dir-site":
		_ = a.env.OpenDir("jieshangai")
	}
}

func (a *App) web() string {
	if a.env.Web != "" {
		return a.env.Web
	}
	return a.origin
}

func (a *App) secretFor(agent string) string {
	if s, ok := a.env.Configured(agent, a.origin); ok {
		return s
	}
	return ""
}

// recheck re-tests an existing local connection and lands on success or one error.
func (a *App) recheck(agent string) {
	n := agentName(agent)
	a.setView(working(agent, "正在帮你接上 "+n+"……"))
	secret, ok := a.env.Configured(agent, a.origin)
	if !ok {
		a.setView(errorView("noticket", agent))
		return
	}
	a.mu.Lock()
	if a.current.agent != agent || a.current.secret == "" {
		a.current = session{agent: agent, secret: secret}
	}
	a.mu.Unlock()
	if err := a.checkConnection(agent, secret); err != nil {
		a.fail(agent, err, "connection-test-failed", "")
		return
	}
	a.mu.Lock()
	a.last.check, a.last.reason = "能用了", ""
	a.mu.Unlock()
	if !a.desktop {
		go a.refreshStatus(true)
	}
	if a.env.OfficialLogin(agent) {
		a.setView(errorView("conflict", agent))
		return
	}
	a.setView(successView(agent, a.env.Running(agent)))
}

// fetchSiteStatus reads GET /api/status and applies relay_support_email (U2).
// On failure or a missing field, keep the previous / build-time fallback.
func (a *App) fetchSiteStatus() {
	a.fetchSiteStatusContext(context.Background())
}

func (a *App) fetchSiteStatusContext(ctx context.Context) {
	resp, failure := a.gatewayGet(ctx, "/api/status", "", 1<<16)
	if failure != nil || resp.status != http.StatusOK {
		return
	}
	var out struct {
		Success bool `json:"success"`
		Data    struct {
			RelaySupportEmail *string `json:"relay_support_email"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil || !out.Success {
		return
	}
	if out.Data.RelaySupportEmail == nil {
		return
	}
	setRuntimeSupportEmail(*out.Data.RelaySupportEmail)
}

// Badge wording shared by every refresh path, so an unchanged state never
// changes its text or width. The card title already names the assistant.
const (
	badgeNoCLI       = "还没安装"
	badgeUnconnected = "还没接"
)

// refreshStatus computes the four badges (M3) and, optionally, the balance.
// Also refreshes runtime support email so admin RelaySupportEmail takes effect
// without a client rebuild (U2: open + manual refresh).
func (a *App) refreshStatus(withBalance bool) {
	a.refreshStatusContext(context.Background(), withBalance, false)
}

func (a *App) refreshStatusContext(ctx context.Context, withBalance, hydration bool) {
	if ctx.Err() != nil {
		return
	}
	agents := [2]string{"claude", "codex"}
	var secrets [2]string
	var configuredAgents [2]bool
	if a.desktop {
		a.connectionMu.Lock()
		for i, agent := range agents {
			secrets[i], configuredAgents[i] = a.env.Configured(agent, a.origin)
			if !configuredAgents[i] {
				secrets[i] = ""
			}
		}
	}
	a.mu.Lock()
	if a.desktop {
		for i, agent := range agents {
			a.bindCatalogCredentialLocked(agent, secrets[i])
		}
	}
	a.statusRequest++
	request := a.statusRequest
	epochs := [2]uint64{a.catalogEpoch[agents[0]], a.catalogEpoch[agents[1]]}
	a.mu.Unlock()
	if a.desktop {
		a.connectionMu.Unlock()
	}
	type card struct {
		status          AgentStatus
		balance         *Balance
		meta            *balanceMeta
		active, expired bool
		secret          string
	}
	var cards [2]card
	// The legacy adapter publishes balance 503 responses immediately as its
	// soft-balance line. Desktop hydration can await bounded retries.
	balanceAttempts := 1
	if a.desktop {
		balanceAttempts = gatewayReadAttempts
	}
	fetch := func(i int, agent string) {
		c := &cards[i]
		n := agentName(agent)
		st := AgentStatus{Agent: agent, Name: n}
		secret, configured := secrets[i], configuredAgents[i]
		if !a.desktop {
			secret, configured = a.env.Configured(agent, a.origin)
		}
		c.secret = secret
		if hydration && configured {
			// CLI detection and the connectivity check can overlap.
			var wg sync.WaitGroup
			wg.Go(func() { _ = a.checkConnectionContext(ctx, agent, secret) })
			defer wg.Wait()
		}
		st.Installed, st.Configured, st.Running = a.findDesktopCLI(ctx, agent), configured, a.env.Running(agent)
		switch {
		case !st.Installed && !(a.desktop && a.hasDesktopApp(agent)):
			st.State, st.Badge, st.Button, st.Action = "nocli", badgeNoCLI, "帮我装上", "install-cli"
		case !configured:
			st.State, st.Badge, st.Button, st.Action = "none", badgeUnconnected, "帮我接上 "+n, "connect"
		default:
			b, m, tm, cs := a.fetchBalanceAndTierContext(ctx, secret, balanceAttempts)
			switch cs {
			case connStopped:
				st.State, st.Badge, st.Button, st.Action = "stopped", "已停用", "重新接上 "+n, "connect"
			case connDisabled:
				st.State, st.Badge, st.Button, st.Action = "disabled", "不能用", "现在用不了", "noop"
				st.Note = "这个账户已停用，助手暂时用不了。"
			case connOK:
				st.State, st.Badge, st.Button, st.Action = "ok", "能用了", "恢复成原来的样子", "restore"
				st.Tier, st.Tiers, st.TierLocked, st.TierLockReason = tm.tier, tm.tiers, tm.locked, tm.lockReason
				c.active, c.balance, c.meta = true, b, m
				if a.desktop && m != nil {
					st.payerKey = walletIdentityKey(agent, m)
					st.AccountLabel = m.accountLabel
					if m.workspace != nil {
						st.WorkspaceLabel = m.workspace.Label
					}
					if b != nil {
						st.BalanceText = b.Text
					}
				}
			case connExpired:
				st.State, st.Badge, st.Button, st.Action = "broken", "暂时用不了", "重新接上", "connect"
				if a.desktop {
					st.State = "expired"
				}
				c.expired = true
			default:
				st.State, st.Badge, st.Button, st.Action = "broken", "暂时用不了", "一键修好", "fix"
				if a.desktop {
					st.State = "offline"
				}
			}
		}
		if a.desktop && (st.State == "expired" || st.State == "disabled" || st.State == "stopped") && ctx.Err() == nil {
			a.revokeDesktopCatalog(agent, secret, epochs[i], func() bool { return a.statusRequest == request })
		}
		c.status = st
	}
	if hydration || a.desktop {
		var wg sync.WaitGroup
		for i, agent := range agents {
			wg.Go(func() {
				fetch(i, agent)
				if hydration && a.desktop && ctx.Err() == nil {
					a.publishAssistant(ctx, cards[i].status, cards[i].secret, request, epochs[i])
				}
			})
		}
		wg.Wait()
	} else {
		// Desktop startup and manual refresh fetch support details during
		// hydration. Connecting a tool should never wait for that endpoint.
		a.fetchSiteStatusContext(ctx)
		for i, agent := range agents {
			fetch(i, agent)
		}
	}
	if ctx.Err() != nil {
		return
	}

	var out []AgentStatus
	var bal *Balance
	var meta *balanceMeta
	var walletAgent, expired string
	configured := false
	for _, c := range cards {
		st := c.status
		if a.desktop {
			a.applyDesktopCheck(&st, c.secret)
		}
		out = append(out, st)
		configured = configured || st.Configured
		if c.active && (walletAgent == "" || meta == nil && c.meta != nil) {
			walletAgent, bal, meta = st.Agent, c.balance, c.meta
		}
		if c.expired {
			expired = st.Agent
		}
	}
	// After a restore, desktop authorization still reads the account balance.
	if withBalance && !configured {
		if auth := a.clientAuth(); auth != "" {
			if b, m, _, cs := a.fetchBalanceAndTierContext(ctx, auth, balanceAttempts); cs == connOK {
				bal, meta = b, m
			}
		}
	}
	if a.desktop {
		a.connectionMu.Lock()
		defer a.connectionMu.Unlock()
		for i, agent := range agents {
			current := a.configuredDesktopSecret(agent)
			if current != secrets[i] {
				a.mu.Lock()
				a.bindCatalogCredentialLocked(agent, current)
				a.mu.Unlock()
				return // the balance and card facts refer to the old credentials
			}
		}
	}
	a.mu.Lock()
	if ctx.Err() != nil || request != a.statusRequest {
		a.mu.Unlock()
		return
	}
	var confirmed [2]bool
	for i, st := range out {
		if !st.Configured {
			delete(a.catalogs, st.Agent)
		}
		// An unavailable balance endpoint doesn't invalidate the known tier.
		confirmed[i] = st.Tier != "" && epochs[i] == a.catalogEpoch[st.Agent]
		if st.Configured && !confirmed[i] {
			for _, previous := range a.statuses {
				if previous.Agent == st.Agent {
					out[i].Tier, out[i].Tiers = previous.Tier, previous.Tiers
					out[i].TierLocked, out[i].TierLockReason = previous.TierLocked, previous.TierLockReason
				}
			}
		}
		if cat := a.publishedCatalogLocked(st.Agent); out[i].Tier != "" && cat != nil && cat.Tier != "" && cat.Tier != out[i].Tier {
			delete(a.catalogs, st.Agent)
		}
		if observed := a.catalogObserved[st.Agent].catalog; confirmed[i] && observed != nil &&
			observed.Tier != "" && observed.Tier != st.Tier {
			// Retain the sequence fence while discarding the old tier's payload.
			result := a.catalogObserved[st.Agent]
			result.catalog = nil
			a.catalogObserved[st.Agent] = result
		}
	}
	a.statuses = out
	prevAgent, prevKey := a.walletAgent, a.walletKey
	a.walletAgent = walletAgent
	if withBalance {
		nextKey := walletIdentityKey(walletAgent, meta)
		walletChanged := prevAgent != walletAgent || (prevKey != "" && prevKey != nextKey) || (walletAgent == "" && meta == nil)
		a.balance, a.walletKey = bal, nextKey
		if meta != nil {
			a.accountLabel, a.workspace, a.today = meta.accountLabel, meta.workspace, meta.today
		} else {
			a.accountLabel, a.workspace, a.today = "", nil, nil
		}
		if walletChanged {
			a.walletEpoch++
			a.usage = nil
		}
	} else if prevAgent != walletAgent {
		a.walletEpoch++
		a.usage, a.today = nil, nil
	}
	a.mu.Unlock()
	if a.desktop {
		for i, st := range out {
			if confirmed[i] && cards[i].secret != "" {
				cached := readCatalogCache(a.origin, st.Agent, cards[i].secret)
				if cached.Tier != st.Tier {
					writeCatalogCache(a.origin, st.Agent, cards[i].secret, catalogCacheEntry{Tier: st.Tier, Withdrawn: cached.Withdrawn})
				}
			}
		}
	}
	if expired != "" && !a.desktop && a.getView().Screen == "home" {
		a.setView(errorView("expired", expired))
	}
}

// ---------- support (memo items 8/9) ----------

func (a *App) diagLocked() []string {
	check := a.last.check
	if check == "" {
		check = "还没检查"
	}
	d := []string{"电脑：" + a.env.OSLabel, "软件：" + a.appVersion, "上次检查：" + check}
	if a.last.reason != "" {
		d = append(d, "出错原因："+reasonText(a.last.reason))
	}
	for _, s := range a.statuses {
		line := s.Name + "：" + s.Badge
		if s.Tier != "" {
			line += "（线路：" + s.Tier + "）"
		}
		d = append(d, line)
	}
	for _, endpoint := range []string{"/v1/models", "/v1/messages", "/v1/responses", "/api/status", "/api/install/balance", "/api/install/usage", "/api/install/catalog"} {
		if health, ok := a.gatewayHealth[endpoint]; ok {
			d = append(d, endpoint+" · "+health.String())
		}
	}
	if a.workspace != nil {
		wsType := "个人工作区"
		if a.workspace.Kind == "team" {
			wsType = "团队工作区"
		}
		d = append(d, "工作区类型："+wsType)
	}
	return d
}

func reasonText(code string) string {
	return map[string]string{
		"claim-failed":           "没拿到网页发来的连接",
		"config-write-failed":    "没能写好设置",
		"cli-install-failed":     "没能自动装上助手",
		"connection-test-failed": "接好后检查没通过",
	}[code]
}

// supportReport is the text the user pastes into QQ (no password, no key).
func (a *App) supportReport() string {
	a.mu.Lock()
	diag := a.diagLocked()
	a.mu.Unlock()
	// Config and installer diagnostics both read from disk outside a.mu.
	var report strings.Builder
	report.WriteString("你好，我在用「接上AI」时遇到了问题。\n\n")
	report.WriteString(strings.Join(diag, "\n"))
	health := core.InspectConfigHealth(homeDir(), a.origin)
	fmt.Fprintf(&report, "\n\nconfig_health: manifest=%s", health.Manifest)
	for _, file := range health.Files {
		var agent string
		switch file.Path {
		case ".claude/settings.json":
			agent = "claude"
		case ".codex/config.toml":
			agent = "codex"
		default:
			continue
		}
		fmt.Fprintf(&report, " %s=%s %s_backup=%s/%s", agent, file.Config, agent, file.Backup, file.BackupConfig)
	}
	fmt.Fprintf(&report, " claude_auth_conflict=%t", health.ClaudeAuthConflict)
	if a.env.InstallDiagnostics != nil {
		report.WriteString("\n\n安装诊断（不含密钥）：\n")
		report.WriteString(a.env.InstallDiagnostics("claude"))
		report.WriteByte('\n')
		report.WriteString(a.env.InstallDiagnostics("codex"))
	}
	return report.String()
}

// Staff-only commands (M10): same shape as the web copy / INSTALL-COMMANDS.md.
func installCommand(goos, origin, agent string) string {
	if goos == "windows" {
		return "irm " + origin + "/i/{在网页复制} | iex"
	}
	return "curl -fsSL " + origin + "/i/{在网页复制} | bash"
}
