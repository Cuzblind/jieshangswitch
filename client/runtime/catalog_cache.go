package clientruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type catalogCacheEntry struct {
	Tier      string
	Withdrawn bool
	Catalog   *DesktopCatalogPayload
}

type catalogCacheFile struct {
	ActiveTier *string                           `json:"activeTier,omitempty"`
	Withdrawn  bool                              `json:"withdrawn,omitempty"`
	Tiers      map[string]*DesktopCatalogPayload `json:"tiers,omitempty"`
}

const catalogCacheLimit = 1 << 20

var catalogFileMu sync.Mutex // writePrivateFile uses a fixed temporary path

func catalogCachePath(origin, agent, secret string) string {
	digest := sha256.Sum256([]byte(secret))
	scope := sha256.Sum256([]byte(origin + "\x00" + agent + "\x00" + hex.EncodeToString(digest[:16])))
	return filepath.Join(homeDir(), ".jieshangai", "catalog-cache", hex.EncodeToString(scope[:])+".json")
}

func readCatalogCacheFile(path string) catalogCacheFile {
	file, err := os.Open(path)
	if err != nil {
		return catalogCacheFile{}
	}
	defer file.Close()
	data, err := boundedGatewayBody(file, catalogCacheLimit)
	var cache catalogCacheFile
	if err != nil || json.Unmarshal(data, &cache) != nil {
		return catalogCacheFile{}
	}
	return cache
}

func readCatalogCache(origin, agent, secret string) catalogCacheEntry {
	if homeDir() == "" || secret == "" {
		return catalogCacheEntry{}
	}
	catalogFileMu.Lock()
	defer catalogFileMu.Unlock()
	cache := readCatalogCacheFile(catalogCachePath(origin, agent, secret))
	entry := catalogCacheEntry{Withdrawn: cache.Withdrawn}
	if cache.ActiveTier == nil {
		return entry
	}
	entry.Tier = *cache.ActiveTier
	if cat := cache.Tiers[entry.Tier]; !cache.Withdrawn && catalogMatchesAgent(cat, agent) && cat.Enabled && cat.Models != nil && cat.Tier == entry.Tier {
		entry.Catalog = cat
	}
	return entry
}

func writeCatalogCache(origin, agent, secret string, entry catalogCacheEntry) {
	if homeDir() == "" || secret == "" {
		return
	}
	catalogFileMu.Lock()
	defer catalogFileMu.Unlock()
	path := catalogCachePath(origin, agent, secret)
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	cache := readCatalogCacheFile(path)
	if entry.Withdrawn {
		cache = catalogCacheFile{Withdrawn: true, ActiveTier: cache.ActiveTier}
		if entry.Tier != "" {
			cache.ActiveTier = &entry.Tier
		}
	} else {
		cache.ActiveTier = nil // an ambiguous switch leaves no eligible offline tier
		if entry.Catalog != nil {
			cache.Withdrawn = false
			if cache.Tiers == nil {
				cache.Tiers = make(map[string]*DesktopCatalogPayload)
			}
			cache.Tiers[entry.Tier] = entry.Catalog
		}
		if entry.Catalog != nil || entry.Tier != "" {
			cache.ActiveTier = &entry.Tier
		}
	}
	data, err := json.Marshal(cache)
	if err == nil && len(data) > catalogCacheLimit {
		// Keep the current tier when the total set of historical tiers grows.
		active := cache.Tiers[entry.Tier]
		cache.Tiers = map[string]*DesktopCatalogPayload{entry.Tier: active}
		data, err = json.Marshal(cache)
	}
	if err == nil {
		err = writePrivateFile(path, data)
	}
	if err != nil && entry.Catalog == nil {
		// Even if writing a marker fails, remove the previous authorization
		// when the filesystem still permits deletion.
		_ = os.Remove(path)
	}
}
