package clientruntime

import (
	"context"
	"errors"
)

// Remote reads bypass the action queue. Bind every result to its connection,
// wallet generation and request order before admitting it into shared state.
type desktopRead struct {
	gui                 guiWriteOptions
	agent, secret, tier string
	epoch, sequence     uint64
	usage               bool
}

type desktopCatalogResult struct {
	read    desktopRead
	catalog *DesktopCatalogPayload
	// A tier change also drops the payload, but is not a denial.
	withdrawn bool
}

func (a *App) configuredDesktopSecret(agent string) string {
	secret, ok := a.env.Configured(agent, a.origin)
	if ok {
		return secret
	}
	return ""
}

// Caller holds connectionMu and a.mu. Also fence requests that started before
// an externally edited credential was observed, even if the key later returns.
func (a *App) bindCatalogCredentialLocked(agent, secret string) {
	previous, known := a.catalogSecrets[agent]
	a.catalogSecrets[agent] = secret
	if !known || previous == secret {
		return
	}
	if agent == "claude" {
		a.cancelPickerLocked()
		a.failedSeal = ""
	}
	a.catalogEpoch[agent]++
	delete(a.chatApprovals, agent)
	a.connectionEpoch++
	a.skillCatalogReq++
	a.skillCatalog = nil
	delete(a.catalogObserved, agent)
	delete(a.catalogs, agent)
	for i := range a.statuses {
		if st := &a.statuses[i]; st.Agent == agent {
			st.Tier, st.Tiers, st.TierLocked, st.TierLockReason = "", nil, false, ""
			st.AccountLabel, st.WorkspaceLabel, st.BalanceText = "", "", ""
		}
	}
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
	} else if r.Action == "skills-catalog-load" {
		a.mu.Lock()
		a.skillCatalogReq++
		r.read = desktopRead{agent: r.Agent, sequence: a.skillCatalogReq, epoch: a.walletEpoch}
		a.mu.Unlock()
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
	} else {
		r.secret = a.configuredDesktopSecret(r.agent)
	}
	if !r.usage {
		a.mu.Lock()
		a.bindCatalogCredentialLocked(r.agent, r.secret)
		r.epoch, r.tier = a.catalogEpoch[r.agent], a.desktopTierLocked(r.agent)
		a.mu.Unlock()
		if r.tier == "" && r.secret != "" {
			r.tier = readCatalogCache(a.origin, r.agent, r.secret).Tier
		}
	}
	if expectedSecret != "" && expectedSecret != r.secret {
		r.secret = ""
	}
	return r
}

// Caller holds connectionMu, preventing a config write/restore between this
// check and the cache/native-menu write. a.mu is never held over HTTP or I/O.
func (a *App) applyDesktopRead(r desktopRead, allowOvertaken bool, apply func(latest bool)) bool {
	secret := a.configuredDesktopSecret(r.agent)
	a.mu.Lock()
	defer a.mu.Unlock()
	sequence, epoch := a.catalogRequests[r.agent], a.catalogEpoch[r.agent]
	if r.usage {
		sequence, epoch = a.usageRequest, a.walletEpoch
	}
	latest := r.sequence == sequence
	if r.secret != secret || r.epoch != epoch || (!allowOvertaken && !latest) {
		return false
	}
	apply(latest)
	return true
}

// Called with connectionMu held, even after a partial failed write/restore:
// data from before the attempt must not survive a changed local connection.
func (a *App) invalidateConnectionData() {
	a.mu.Lock()
	a.cancelPickerLocked()
	a.failedSeal = ""
	a.walletEpoch++
	a.connectionEpoch++
	a.statusRequest++
	for _, agent := range []string{"claude", "codex"} {
		a.catalogEpoch[agent]++
	}
	clear(a.desktopChecks)
	clear(a.chatApprovals)
	a.usage = nil
	clear(a.catalogs)
	clear(a.catalogObserved)
	a.skillCatalog = nil
	a.mu.Unlock()
}

func (a *App) writeConnection(agent, secret string) error {
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	return a.writeConnectionLocked(agent, secret)
}

func (a *App) writeConnectionLocked(agent, secret string) error {
	a.invalidateConnectionData()
	err := a.env.Write(agent, a.origin, secret)
	if a.desktop {
		configured := a.configuredDesktopSecret(agent)
		a.mu.Lock()
		a.bindCatalogCredentialLocked(agent, configured)
		a.mu.Unlock()
	}
	if err != nil {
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
		cat, err = a.fetchDesktopCatalogContext(ctx, agent, r.secret, attempts)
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
	writeRead := r
	latestRead := false
	superseded := false
	current := a.applyDesktopRead(r, native, func(latest bool) {
		latestRead = latest
		if err != nil {
			return
		}
		if !observed {
			if newer := a.catalogObserved[agent]; native && newer.read.secret == r.secret &&
				newer.read.epoch == r.epoch && newer.read.sequence > r.sequence && newer.catalog != nil {
				writeCat = cloneDesktopCatalog(newer.catalog)
				writeRead = newer.read
			} else {
				superseded = true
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
		if native {
			return "", errOther
		}
		return "", nil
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
		fallbackMsg, err = a.writeDesktopCatalog(agent, r.secret, writeCat, r.gui)
	}
	if (err == nil || guiSyncIncomplete(err)) && (latestRead || (native && writeCat != nil)) {
		a.mu.Lock()
		a.publishCatalogLocked(writeRead, writeCat)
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
		if r.sequence < a.catalogObserved[r.agent].read.sequence {
			return
		}
		tier := a.desktopTierLocked(r.agent)
		if !withdrawn && tier != "" && tier != r.tier && cat.Tier != tier && (cat.Tier != "" || r.tier != "") {
			return // the balance confirmed a new tier while this request was in flight
		}
		admitted = true
		if withdrawn {
			// Requests already in flight can carry a pre-withdrawal snapshot.
			delete(a.chatApprovals, r.agent)
			r.sequence = a.catalogRequests[r.agent] + 1
			delete(a.catalogs, r.agent)
		} else {
			// Tier-less responses from older gateways belong to the last
			// confirmed tier, when one is known for this credential.
			if cat.Tier == "" {
				cat.Tier = tier
				if cat.Tier == "" {
					cat.Tier = r.tier
				}
			}
		}
		result := desktopCatalogResult{read: r, withdrawn: withdrawn}
		if !withdrawn {
			result.catalog = cloneDesktopCatalog(cat)
		}
		a.catalogObserved[r.agent] = result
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

// The caller holds both mutexes and has checked the catalog's credential.
func (a *App) publishCatalogLocked(r desktopRead, cat *DesktopCatalogPayload) {
	if cat == nil || !cat.Enabled || a.catalogWithdrawnLocked(r.agent) {
		delete(a.catalogs, r.agent)
		return
	}
	a.catalogs[r.agent] = desktopCatalogResult{read: r, catalog: cat}
}

func (a *App) publishedCatalogLocked(agent string) *DesktopCatalogPayload {
	entry := a.catalogs[agent]
	if entry.read.secret != a.catalogSecrets[agent] || entry.read.epoch != a.catalogEpoch[agent] {
		return nil
	}
	return entry.catalog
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
		if a.catalogWithdrawnLocked(r.agent) {
			return
		}
		if tier := a.desktopTierLocked(r.agent); tier != "" && tier != cached.Tier {
			return
		}
		published := a.publishedCatalogLocked(r.agent)
		if published == nil {
			a.publishCatalogLocked(r, cached)
			published = cached
		}
		used = published.Enabled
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

// Called with a.mu held. A cached denial can seed an unobserved connection,
// never supersede a newer response that arrived during the disk read.
func (a *App) rememberWithdrawalLocked(agent, secret string) {
	if _, ok := a.catalogObserved[agent]; !ok && secret != "" && a.catalogSecrets[agent] == secret {
		a.catalogObserved[agent] = desktopCatalogResult{withdrawn: true, read: desktopRead{agent: agent, secret: secret, epoch: a.catalogEpoch[agent]}}
	}
}

func (a *App) catalogWithdrawnLocked(agent string) bool {
	current := a.catalogObserved[agent]
	return current.withdrawn && current.read.secret == a.catalogSecrets[agent] && current.read.epoch == a.catalogEpoch[agent]
}

func (a *App) revokeDesktopCatalog(agent, secret string, epoch uint64, stillCurrent func() bool) {
	if secret == "" {
		return
	}
	a.connectionMu.Lock()
	defer a.connectionMu.Unlock()
	current := a.configuredDesktopSecret(agent)
	a.mu.Lock()
	valid := current == secret && a.catalogEpoch[agent] == epoch && stillCurrent()
	if valid {
		delete(a.chatApprovals, agent)
		a.catalogObserved[agent] = desktopCatalogResult{withdrawn: true, read: desktopRead{
			agent: agent, secret: secret, epoch: epoch, sequence: a.catalogRequests[agent] + 1,
		}}
		delete(a.catalogs, agent)
	}
	a.mu.Unlock()
	if valid {
		writeCatalogCache(a.origin, agent, secret, catalogCacheEntry{Withdrawn: true})
	}
}
