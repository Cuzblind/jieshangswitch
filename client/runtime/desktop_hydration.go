package clientruntime

import (
	"context"
	"sync"
)

func (a *App) findDesktopCLI(ctx context.Context, agent string) bool {
	if a.env.FindCLIContext != nil {
		return a.env.FindCLIContext(ctx, agent)
	}
	return a.env.FindCLI(agent)
}

func (a *App) inspectDesktopTools(ctx context.Context) {
	if a.env.InspectToolsContext != nil {
		a.env.InspectToolsContext(ctx)
	} else if a.env.InspectTools != nil {
		a.env.InspectTools()
	}
}

func (a *App) hydrateOfflineCatalogs() {
	for _, agent := range []string{"claude", "codex"} {
		secret, configured := a.env.Configured(agent, a.origin)
		if !configured || readCatalogCache(a.origin, agent, secret).Catalog == nil {
			continue
		}
		r := a.beginDesktopRead(a.reserveDesktopRead(agent, false), secret)
		a.connectionMu.Lock()
		a.hydrateCatalogLocked(r)
		a.connectionMu.Unlock()
	}
}

func (a *App) desktopHydrate(ctx context.Context, force bool) {
	if force && a.env.InvalidateTools != nil {
		for _, agent := range []string{"claude", "codex"} {
			a.env.InvalidateTools(agent)
		}
	}
	if ctx.Err() != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() { a.inspectDesktopTools(ctx) })
	wg.Go(func() { a.fetchSiteStatusContext(ctx) })
	wg.Go(func() { a.refreshStatusContext(ctx, true, true) })
	for _, agent := range []string{"claude", "codex"} {
		if secret, ok := a.env.Configured(agent, a.origin); ok && secret != "" {
			a.mu.Lock()
			if ctx.Err() == nil {
				r := a.reserveDesktopReadLocked(agent, false)
				wg.Go(func() { _, _ = a.loadDesktopCatalogContext(ctx, r, secret, false, gatewayReadAttempts) })
			}
			a.mu.Unlock()
		}
	}
	wg.Wait()
}

func (a *App) serveDesktopRefreshes(ctx context.Context, requests <-chan string, emit func(string, string)) {
	var runs sync.WaitGroup
	defer runs.Wait()
	start := func(force bool) (<-chan struct{}, context.CancelFunc) {
		refreshCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		runs.Go(func() {
			defer close(done)
			a.desktopHydrate(refreshCtx, force)
		})
		return done, cancel
	}
	done, cancel := start(false)
	defer func() { cancel() }()
	var awaiting []string
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-requests:
			if len(awaiting) == 0 {
				cancel() // a manual refresh supersedes the cancellable startup pass
				done, cancel = start(true)
			}
			if len(awaiting) == cap(requests) {
				emit(id, "刷新正在进行，请稍后再试")
				continue
			}
			awaiting = append(awaiting, id)
		case <-done:
			cancel()
			done = nil
			if len(awaiting) > 0 {
				for range len(requests) {
					awaiting = append(awaiting, <-requests)
				}
			}
			for _, id := range awaiting {
				emit(id, "")
			}
			awaiting = nil
		}
	}
}
