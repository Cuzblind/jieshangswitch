//go:build darwin

package clientruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func inspectGUI(ctx context.Context, agent string) (guiInfo, error) {
	for _, name := range guiAppNames(agent) {
		for _, base := range []string{filepath.Join(homeDir(), "Applications"), "/Applications"} {
			p := filepath.Join(base, name)
			if _, e := os.Stat(filepath.Join(p, "Contents", "Info.plist")); e != nil {
				continue
			}
			out, e := runToolCommand(ctx, "/usr/libexec/PlistBuddy", []string{"-c", "Print :CFBundleShortVersionString", filepath.Join(p, "Contents", "Info.plist")}, nil, false)
			if e == nil {
				return guiInfo{Path: p, Version: strings.TrimSpace(out)}, nil
			}
		}
	}
	return guiInfo{}, nil
}
func (m *toolManager) latestGUI(ctx context.Context, agent string) (guiRelease, error) {
	return m.cask(ctx, agent)
}
func (m *toolManager) latestGUIVersion(ctx context.Context, agent string) (string, error) {
	r, err := m.cask(ctx, agent)
	return r.Version, err
}

func (m *toolManager) prepareDarwinGUIApp(ctx context.Context, agent, file string, r guiRelease, progress func(string)) (darwinGUIPrepared, error) {
	stage, e := os.MkdirTemp(m.root, "desktop-stage-")
	if e != nil {
		return darwinGUIPrepared{}, e
	}
	source := stage
	mounted := false
	cleanup := func() {
		if mounted {
			cCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_, _ = runToolCommand(cCtx, "/usr/bin/hdiutil", []string{"detach", source}, nil, true)
		}
		_ = os.RemoveAll(stage)
	}
	if r.Format == "zip" || isZIPFile(file) {
		progress("正在解包官方桌面版……")
		if e = validateGUIZIP(file, stage); e != nil {
			cleanup()
			return darwinGUIPrepared{}, e
		}
		if _, e = runToolCommand(ctx, "/usr/bin/ditto", []string{"-x", "-k", file, stage}, nil, true); e != nil {
			cleanup()
			return darwinGUIPrepared{}, errors.New("桌面版解包失败")
		}
	} else {
		source = filepath.Join(stage, "mount")
		if e = os.Mkdir(source, 0700); e != nil {
			cleanup()
			return darwinGUIPrepared{}, e
		}
		if _, e = runToolCommand(ctx, "/usr/bin/hdiutil", []string{"attach", file, "-readonly", "-nobrowse", "-mountpoint", source}, nil, true); e != nil {
			cleanup()
			return darwinGUIPrepared{}, errors.New("桌面版安装文件无法打开")
		}
		mounted = true
	}
	name := findGUIApp(source, agent)
	if name == "" {
		cleanup()
		return darwinGUIPrepared{}, errors.New("桌面版安装文件里没有找到官方应用")
	}
	vendor := "Q6L2SF6YDW"
	if agent == "codex" {
		vendor = "2DC432GLL2"
	}
	app := filepath.Join(source, name)
	progress("正在验证官方应用签名……")
	if _, e = runToolCommand(ctx, "/usr/bin/codesign", []string{"--verify", "--deep", "--strict", app}, nil, false); e != nil {
		cleanup()
		return darwinGUIPrepared{}, errors.New("桌面版签名验证失败")
	}
	out, e := runToolCommand(ctx, "/usr/bin/codesign", []string{"-dv", "--verbose=4", app}, nil, false)
	if e != nil || !strings.Contains(out, "TeamIdentifier="+vendor) {
		cleanup()
		return darwinGUIPrepared{}, errors.New("桌面版发布者不匹配")
	}
	if _, e = runToolCommand(ctx, "/usr/sbin/spctl", []string{"--assess", "--type", "execute", app}, nil, false); e != nil {
		cleanup()
		return darwinGUIPrepared{}, errors.New("macOS 没有通过官方应用的安全验证")
	}
	pkgVer := ""
	if verOut, verErr := runToolCommand(ctx, "/usr/libexec/PlistBuddy", []string{"-c", "Print :CFBundleShortVersionString", filepath.Join(app, "Contents", "Info.plist")}, nil, false); verErr == nil {
		pkgVer = strings.TrimSpace(verOut)
	}
	return darwinGUIPrepared{
		AppPath: app,
		AppName: name,
		Version: pkgVer,
		Cleanup: cleanup,
	}, nil
}

// update steers targetVersion validation; the macOS path walks offline → primary
// mirror → fallback mirror → official Cask, falling through stale mirrors to the
// official vendor package when updating.
func (m *toolManager) installGUIPlatform(ctx context.Context, agent string, update bool, targetVersion string, progress func(string)) error {
	info, _ := inspectGUI(ctx, agent)
	if info.Path != "" {
		if !pathInside(homeDir(), info.Path) {
			return errors.New("这个桌面版由系统安装，请使用它自己的更新入口")
		}
		if guiIsRunning(info) {
			return errors.New("请先保存任务并退出桌面版，再更新")
		}
	}
	prepare := func(ctx context.Context, file string, rel guiRelease) (darwinGUIPrepared, error) {
		return m.prepareDarwinGUIApp(ctx, agent, file, rel, progress)
	}
	candidates := []darwinGUICandidate{
		{
			Source:     "offline",
			DiagSource: "offline",
			Resolve: func(context.Context) (string, guiRelease, bool, error) {
				file, rel, err := offlineGUI(agent)
				if err != nil {
					if os.IsNotExist(err) {
						return "", guiRelease{}, false, nil
					}
					return "", guiRelease{}, false, err
				}
				return file, rel, file != "", nil
			},
			Prepare: prepare,
		},
		{
			Source:     "mirror",
			DiagSource: "override-mirror",
			StartNote:  "正在从加速镜像获取官方桌面版……",
			Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
				rel, ok := m.overrideGUIRelease(ctx, agent)
				return "", rel, ok, nil
			},
			Download: func(ctx context.Context, rel guiRelease) (string, error) {
				return m.overrideDownloader().file(ctx, rel.URL, "", progress)
			},
			Prepare: prepare,
		},
		{
			Source:     "mirror",
			DiagSource: "fallback-mirror",
			StartNote:  "正在从备用加速镜像获取官方桌面版……",
			Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
				rel, ok := m.fallbackOverrideGUIRelease(ctx, agent)
				return "", rel, ok, nil
			},
			Download: func(ctx context.Context, rel guiRelease) (string, error) {
				return m.overrideDownloader().file(ctx, rel.URL, "", progress)
			},
			Prepare: prepare,
		},
		{
			Source:     "official",
			DiagSource: "official",
			StartNote:  "正在获取官方桌面版安装包……",
			Resolve: func(ctx context.Context) (string, guiRelease, bool, error) {
				rel, err := m.latestGUI(ctx, agent)
				if err != nil {
					return "", guiRelease{}, false, err
				}
				return "", rel, true, nil
			},
			Download: func(ctx context.Context, rel guiRelease) (string, error) {
				return m.download.file(ctx, rel.URL, rel.SHA256, progress)
			},
			Prepare: prepare,
		},
	}

	enforceTarget := ""
	if update {
		enforceTarget = targetVersion
	}
	diag := func(stage, source string, err error) {
		m.diagnostic(agent, "gui", stage, source, "", err)
	}
	prepared, _, e := selectDarwinGUICandidate(ctx, enforceTarget, candidates, progress, diag)
	if e != nil {
		return e
	}
	if prepared.Cleanup != nil {
		defer prepared.Cleanup()
	}
	name := prepared.AppName
	app := prepared.AppPath
	dir := filepath.Join(homeDir(), "Applications")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	copyDir, e := os.MkdirTemp(dir, ".jieshangai-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(copyDir)
	next := filepath.Join(copyDir, name)
	if _, e = runToolCommand(ctx, "/usr/bin/ditto", []string{app, next}, nil, true); e != nil {
		return errors.New("桌面版复制失败")
	}
	dest := filepath.Join(dir, name)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The user may have reopened the app while its package downloaded.
	if update && info.Path != "" && guiIsRunning(info) {
		return errors.New("请先保存任务并退出桌面版，再更新")
	}
	old := ""
	if _, e = os.Stat(dest); e == nil {
		backup, e := os.MkdirTemp(m.root, "desktop-backup-")
		if e != nil {
			return e
		}
		old = filepath.Join(backup, name)
		if e = os.Rename(dest, old); e != nil {
			return e
		}
	}
	if e = os.Rename(next, dest); e != nil {
		if old != "" {
			_ = os.Rename(old, dest)
		}
		return e
	}
	return nil
}
