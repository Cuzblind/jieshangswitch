package clientruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jieshangai/client/core"
)

const (
	defaultWorkspaceFolderName = "接上AI工作区"
	maxRecentWorkDirs          = 5
	workDirCacheTTL            = 2 * time.Second
)

var (
	workDirMu    sync.Mutex
	workDirCache atomic.Pointer[workDirState]
)

type workDirStore struct {
	WorkDir    string   `json:"workDir,omitempty"`
	RecentDirs []string `json:"recentDirs,omitempty"`
}

type workDirState struct {
	home    string
	active  string
	recent  []string
	expires time.Time
}

func workDirStorePath() string {
	return workDirStorePathFor(homeDir())
}

func workDirStorePathFor(home string) string {
	return filepath.Join(core.Paths{Root: home}.Dir(), "workspace-dirs.json")
}

// defaultWorkspaceDir returns a dedicated folder, created only on launch.
func defaultWorkspaceDir(home string) string {
	desktop := filepath.Join(home, "Desktop")
	if st, err := os.Stat(desktop); err == nil && st.IsDir() {
		return filepath.Join(desktop, defaultWorkspaceFolderName)
	}
	return filepath.Join(home, "jieshangai-workspace")
}

func readWorkDirStore(path string) (workDirStore, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return workDirStore{}, nil
	}
	if err != nil {
		return workDirStore{}, fmt.Errorf("无法读取工作目录设置：%w", err)
	}
	var st *workDirStore
	if err := json.Unmarshal(raw, &st); err != nil || st == nil {
		return workDirStore{}, errors.New("工作目录设置已损坏，原文件未改动")
	}
	return *st, nil
}

func saveWorkDirStore(path string, st workDirStore) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeRuntimeFile(path, append(b, '\n'), 0o600)
}

func isUsableDir(dir string) bool {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n") {
		return false
	}
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func recentWorkDirs(dirs []string, chosen string) []string {
	recent := make([]string, 0, maxRecentWorkDirs)
	seen := map[string]bool{}
	if chosen != "" {
		recent = append(recent, chosen)
		seen[chosen] = true
	}
	for _, d := range dirs {
		clean := filepath.Clean(strings.TrimSpace(d))
		if seen[clean] || !isUsableDir(clean) {
			continue
		}
		seen[clean] = true
		recent = append(recent, clean)
		if len(recent) >= maxRecentWorkDirs {
			break
		}
	}
	return recent
}

func cacheWorkDir(home, active string, recent []string) *workDirState {
	st := &workDirState{home: home, active: active, recent: slices.Clone(recent), expires: time.Now().Add(workDirCacheTTL)}
	workDirCache.Store(st)
	return st
}

func refreshWorkDir(home string) *workDirState {
	st, err := readWorkDirStore(workDirStorePathFor(home))
	if err != nil {
		// The snapshot has no error channel. Keep the last valid state until
		// the store is readable again. An explicit set reports the error.
		if current := workDirCache.Load(); current != nil && current.home == home {
			return cacheWorkDir(home, current.active, current.recent)
		}
	}
	active := st.WorkDir
	if !isUsableDir(active) {
		active = defaultWorkspaceDir(home)
	}
	return cacheWorkDir(home, active, recentWorkDirs(st.RecentDirs, ""))
}

// workDirSnapshot reads immutable cached state on the desktop's polling path.
// Once initialized, expiry triggers a single background filesystem refresh.
func workDirSnapshot() (string, []string) {
	home := homeDir()
	st := workDirCache.Load()
	if st != nil && st.home == home {
		if time.Now().After(st.expires) && workDirMu.TryLock() {
			if workDirCache.Load() == st {
				go func() {
					defer workDirMu.Unlock()
					refreshWorkDir(home)
				}()
			} else {
				workDirMu.Unlock()
			}
		}
		return st.active, slices.Clone(st.recent)
	}
	if !workDirMu.TryLock() {
		return filepath.Join(home, "jieshangai-workspace"), nil
	}
	defer workDirMu.Unlock()
	st = workDirCache.Load()
	if st == nil || st.home != home {
		st = refreshWorkDir(home)
	}
	return st.active, slices.Clone(st.recent)
}

// setWorkDir validates and saves the selected folder. An empty string resets
// to the default workspace while keeping the valid recent directories.
func setWorkDir(raw string) (string, []string, error) {
	workDirMu.Lock()
	defer workDirMu.Unlock()
	home := homeDir()
	path := workDirStorePathFor(home)
	st, err := readWorkDirStore(path)
	if err != nil {
		return "", nil, err
	}
	trimmed := strings.TrimSpace(raw)
	chosen := ""
	if trimmed != "" {
		if strings.ContainsAny(trimmed, "\x00\r\n") || len(trimmed) > 1024 {
			return "", nil, errors.New("文件夹路径无效，请重新选择")
		}
		chosen = filepath.Clean(trimmed)
		if !filepath.IsAbs(chosen) {
			return "", nil, errors.New("请选择完整的本机文件夹路径")
		}
		if !isUsableDir(chosen) {
			return "", nil, errors.New("所选文件夹不存在或无法访问")
		}
	}
	st.WorkDir, st.RecentDirs = chosen, recentWorkDirs(st.RecentDirs, chosen)
	if err := saveWorkDirStore(path, st); err != nil {
		return "", nil, fmt.Errorf("没能保存工作目录设置：%w", err)
	}
	active := chosen
	if active == "" {
		active = defaultWorkspaceDir(home)
	}
	cacheWorkDir(home, active, st.RecentDirs)
	return active, st.RecentDirs, nil
}

// resolveLaunchWorkDir rechecks the directory before launching and creates
// the default workspace on demand.
func resolveLaunchWorkDir() string {
	home := homeDir()
	st, _ := readWorkDirStore(workDirStorePath())
	if isUsableDir(st.WorkDir) {
		return st.WorkDir
	}
	def := defaultWorkspaceDir(home)
	if err := os.MkdirAll(def, 0o755); err == nil {
		return def
	}
	return home
}
