package clientruntime

import (
	"context"
	"errors"
)

// Remote reads bypass the action queue. Bind every result to its connection,
// wallet generation and request order before admitting it into shared state.
type desktopRead struct {
	agent, secret, tier string
	epoch, sequence     uint64
	usage               bool
}

// Reserve in admission order without waiting for configuration or network I/O.
func (a *App) reserveDesktopRead(agent string, usage bool) desktopRead {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reserveDesktopReadLocked(agent, usage)
}

func (a *App) reserveDesktopReadLocked(agent string, usage bool) desktopRead {
	r := desktopRead{agent: agent, epoch: a.walletEpoch, usage: usage}
	if usage {
		r.agent = a.walletAgent
		a.usageRequest++
		r.sequence = a.usageRequest
	} else {
		r.epoch = a.catalogEpoch[agent]
		if a.catalogRequests == nil {
			a.catalogRequests = make(map[string]uint64)
		}
		a.catalogRequests[agent]++
		r.sequence = a.catalogRequests[agent]
	}
	return r
}

func (a *App) reserveDesktopRequest(r DesktopRequest) DesktopRequest {
	if r.read.sequence != 0 {
		return r
	}
	if r.Action == "usage-load" {
		r.read = a.reserveDesktopRead("", true)
	} else if r.Action == "catalog-load" && validAgent(r.Agent) {
		r.read = a.reserveDesktopRead(r.Agent, false)
	}
	return r
}

func (a *App) beginDesktopRead(r desktopRead, expectedSecret string) desktopRead {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	a.mu.Lock()
	epoch := a.catalogEpoch[r.agent]
	if r.usage {
		epoch = a.walletEpoch
	} else {
		r.tier = a.desktopTierLocked(r.agent)
	}
	current := r.epoch == epoch
	a.mu.Unlock()
	if !current {
		return r // this request predates a connection change; never bind its new key
	}
	// Before the first balance refresh there is no selected wallet yet.
	if r.usage && r.agent == "" {
		for _, candidate := range []string{"claude", "codex"} {
			if secret, ok := a.env.Configured(candidate, a.origin); ok && secret != "" {
				r.agent, r.secret = candidate, secret
				break
			}
		}
	} else if secret, ok := a.env.Configured(r.agent, a.origin); ok {
		r.secret = secret
	}
	if expectedSecret != "" && expectedSecret != r.secret {
		r.secret = ""
	}
	return r
}

// Caller holds connectionMu, preventing a config write/restore between this
// check and the cache/native-menu write. a.mu is never held over HTTP or I/O.
func (a *App) applyDesktopRead(r desktopRead, native bool, apply func(latest bool)) bool {
	secret, _ := a.env.Configured(r.agent, a.origin)
	a.mu.Lock()
	defer a.mu.Unlock()
	sequence, epoch := a.catalogRequests[r.agent], a.catalogEpoch[r.agent]
	if r.usage {
		sequence, epoch = a.usageRequest, a.walletEpoch
	}
	latest := r.sequence == sequence
	if r.secret != secret || r.epoch != epoch || (!native && !latest) {
		return false
	}
	apply(latest)
	return true
}

// Called with connectionMu held, even after a partial failed write/restore:
// data from before the attempt must not survive a changed local connection.
func (a *App) invalidateConnectionData() {
	a.mu.Lock()
	a.walletEpoch++
	a.connectionEpoch++
	a.statusRequest++
	for _, agent := range []string{"claude", "codex"} {
		a.catalogEpoch[agent]++
	}
	clear(a.desktopChecks)
	a.usage = nil
	a.catalogs = nil
	a.skillCatalog = nil
	a.mu.Unlock()
}

func (a *App) writeConnection(agent, secret string) error {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	a.invalidateConnectionData()
	if err := a.env.Write(agent, a.origin, secret); err != nil {
		return err
	}
	if agent == "claude" {
		_ = ensureClaudeOnboarding()
	}
	return nil
}

func (a *App) loadDesktopCatalog(agent, expectedSecret string, native bool) error {
	_, err := a.loadReservedDesktopCatalogWithNotice(a.reserveDesktopRead(agent, false), expectedSecret, native)
	return err
}

func (a *App) loadReservedDesktopCatalog(r desktopRead, expectedSecret string, native bool) error {
	_, err := a.loadReservedDesktopCatalogWithNotice(r, expectedSecret, native)
	return err
}

func (a *App) loadReservedDesktopCatalogWithNotice(r desktopRead, expectedSecret string, native bool) (string, error) {
	return a.loadDesktopCatalogContext(context.Background(), r, expectedSecret, native, gatewayReadAttempts)
}

func (a *App) loadDesktopCatalogContext(ctx context.Context, r desktopRead, expectedSecret string, native bool, attempts int) (string, error) {
	r = a.beginDesktopRead(r, expectedSecret)
	if native && expectedSecret != "" && r.secret == "" {
		return "", errExpired
	}
	agent := r.agent
	var cat *DesktopCatalogPayload
	var err error
	if r.secret != "" {
		cat, err = a.fetchDesktopCatalogContext(ctx, r.secret, attempts)
	}
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Persist authoritative responses even if a newer read is still in flight.
	// A completed newer response supersedes both the active catalog and its cache.
	observed := a.recordCatalogResultLocked(r, cat, err)
	if errors.Is(err, errExpired) && observed {
		return "", err
	}
	// Check whether this read is still valid before writing native configs,
	// and clone before mutating so a previously published snapshot is never
	// written in place while DesktopState() reads a.catalogs.
	var writeCat *DesktopCatalogPayload
	latestRead := false
	superseded := false
	current := a.applyDesktopRead(r, native, func(latest bool) {
		latestRead = latest
		if err != nil {
			return
		}
		if !latest || !observed {
			// A Models-page read may overtake this native-menu sync. It must
			// not suppress menu setup; use a clone of its newer cached catalog if ready.
			if observed {
				writeCat = cloneDesktopCatalog(cat)
			} else if newer := a.catalogs[agent]; newer != nil {
				writeCat = cloneDesktopCatalog(newer)
			} else {
				superseded = r.secret != ""
			}
			return
		}
		writeCat = cloneDesktopCatalog(cat)
	})
	if !current {
		if native {
			return "", errOther
		}
		return "", nil // stale failures must not replace the current connection's UI
	}
	if superseded {
		return "", errExpired
	}
	if errors.Is(err, errNetwork) {
		if a.hydrateCatalogLocked(r) && !native {
			return "", nil
		}
	}
	fallbackMsg := ""
	if err == nil && !native && writeCat != nil {
		a.decorateCatalog(agent, r.secret, writeCat)
	}
	if err == nil && native && writeCat != nil {
		fallbackMsg, err = a.writeDesktopCatalog(agent, r.secret, writeCat)
	}
	if (err == nil || guiSyncIncomplete(err)) && (latestRead || (native && writeCat != nil)) {
		a.mu.Lock()
		if a.catalogs == nil {
			a.catalogs = make(map[string]*DesktopCatalogPayload)
		}
		if writeCat == nil {
			delete(a.catalogs, agent)
		} else {
			a.catalogs[agent] = writeCat
		}
		a.mu.Unlock()
	}
	return fallbackMsg, err
}

// connectionMu serializes local connection changes, response admission and
// persistence. The read sequence tracks completed authoritative responses,
// including denials that arrived while another request was still pending.
func (a *App) recordCatalogResultLocked(r desktopRead, cat *DesktopCatalogPayload, err error) bool {
	if r.secret == "" {
		return cat == nil && err == nil
	}
	if err != nil && !errors.Is(err, errExpired) {
		return false
	}
	if cat == nil && err == nil {
		return false
	}
	withdrawn := errors.Is(err, errExpired) || cat != nil && !cat.Enabled
	admitted := false
	a.applyDesktopRead(r, true, func(bool) {
		if r.sequence < a.catalogObserved[r.agent] {
			return
		}
		if tier := a.desktopTierLocked(r.agent); !withdrawn && tier != "" && tier != r.tier && cat.Tier != "" && cat.Tier != tier {
			return
		}
		a.catalogObserved[r.agent] = r.sequence
		admitted = true
		if withdrawn {
			// Requests already in flight can carry a pre-withdrawal snapshot.
			a.catalogObserved[r.agent] = a.catalogRequests[r.agent] + 1
			delete(a.catalogs, r.agent)
		}
	})
	if admitted {
		entry := catalogCacheEntry{Withdrawn: withdrawn}
		if !withdrawn {
			entry.Tier, entry.Catalog = cat.Tier, cat
		}
		writeCatalogCache(a.origin, r.agent, r.secret, entry)
	}
	return admitted
}

func (a *App) decorateCatalog(agent, secret string, cat *DesktopCatalogPayload) {
	prefs := loadConnectionModelPrefs(agent, a.origin, secret)
	if agent == "claude" {
		prefs.migrateDesktopModel(cat, a.origin, secret)
	}
	decorateCatalogWithPrefs(agent, cat, prefs)
	if agent == "claude" {
		gui := claudeDesktopCatalog(cat, cat.DesktopModel)
		cat.GUIModelSynced = !prefs.ClaudeTierUnconfirmed && !cat.GUIModelPending && desktopMenuSynced(a.origin, secret, &gui)
	}
}

func (a *App) hydrateCatalogLocked(r desktopRead) bool {
	if r.secret == "" {
		return false
	}
	cached := readCatalogCache(a.origin, r.agent, r.secret).Catalog
	if cached == nil {
		return false
	}
	a.decorateCatalog(r.agent, r.secret, cached)
	used := false
	a.applyDesktopRead(r, false, func(bool) {
		if tier := a.desktopTierLocked(r.agent); tier != "" && tier != cached.Tier {
			return
		}
		if a.catalogs == nil {
			a.catalogs = make(map[string]*DesktopCatalogPayload)
		}
		if a.catalogs[r.agent] == nil {
			a.catalogs[r.agent] = cached
		}
		used = a.catalogs[r.agent] != nil && a.catalogs[r.agent].Enabled
	})
	return used
}

func (a *App) desktopTierLocked(agent string) string {
	for _, st := range a.statuses {
		if st.Agent == agent {
			return st.Tier
		}
	}
	return ""
}

func (a *App) revokeDesktopCatalog(agent, secret string, epoch uint64) {
	if secret == "" {
		return
	}
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	current, _ := a.env.Configured(agent, a.origin)
	a.mu.Lock()
	valid := current == secret && a.catalogEpoch[agent] == epoch
	if valid {
		a.catalogObserved[agent] = a.catalogRequests[agent] + 1
		delete(a.catalogs, agent)
	}
	a.mu.Unlock()
	if valid {
		writeCatalogCache(a.origin, agent, secret, catalogCacheEntry{Withdrawn: true})
	}
}
