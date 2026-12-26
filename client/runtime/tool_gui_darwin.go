//go:build darwin

package clientruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func inspectGUI(ctx context.Context, agent string) (guiInfo, error) {
	return inspectDarwinGUI(ctx, agent, filepath.Join(homeDir(), "Applications"), "/Applications")
}

// The legacy Codex app and the unified ChatGPT app share a bundle ID.
// ChatGPT Classic can still have the same filename on an older Mac.
func darwinBundleVersion(ctx context.Context, agent, app string) (string, error) {
	want := "com.anthropic.claudefordesktop"
	if agent == "codex" {
		want = "com.openai.codex"
	}
	out, err := runToolCommand(ctx, "/usr/libexec/PlistBuddy", []string{
		"-c", "Print :CFBundleIdentifier", "-c", "Print :CFBundleShortVersionString",
		filepath.Join(app, "Contents", "Info.plist"),
	}, nil, false)
	id, version, ok := strings.Cut(strings.TrimSpace(out), "\n")
	if err != nil || !ok || id != want || strings.ContainsAny(version, "\r\n") || strings.TrimSpace(version) == "" {
		return "", errGUIProbe
	}
	return strings.TrimSpace(version), nil
}

func inspectDarwinGUI(ctx context.Context, agent string, bases ...string) (guiInfo, error) {
	var uncertain bool
	for _, name := range guiAppNames(agent) {
		for _, base := range bases {
			if ctx.Err() != nil {
				return guiInfo{}, ctx.Err()
			}
			p := filepath.Join(base, name)
			app, err := os.Lstat(p)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				uncertain = true
				continue
			}
			version, err := darwinBundleVersion(ctx, agent, p)
			if ctx.Err() != nil {
				return guiInfo{}, ctx.Err()
			}
			if err == nil {
				parent, statErr := os.Lstat(base)
				external := runtimeLink(app) || statErr != nil || runtimeLink(parent)
				return guiInfo{Path: p, Version: version, External: external}, nil
			}
			uncertain = true
		}
	}
	if uncertain {
		return guiInfo{}, errGUIProbe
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
	pkgVer, err := darwinBundleVersion(ctx, agent, app)
	if err != nil {
		cleanup()
		return darwinGUIPrepared{}, errors.New("无法确认桌面版安装包的应用标识和版本")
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
	info, err := m.probeDesktop(ctx, agent, update)
	if err != nil {
		return err
	}
	if update && info.Path == "" {
		return errGUIProbe
	}
	if info.Path != "" {
		if !update || versionMeetsTarget(info.Version, targetVersion) {
			return nil
		}
		if info.External || !pathInside(homeDir(), info.Path) {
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
	return m.placeDarwinApp(ctx, agent, info, prepared, enforceTarget)
}

// Only verified bundles reach here. Copy into a private directory, then make
// one filesystem change. On update the same operation puts the original at
// the existing backup location, with no interval where the app is missing.
func (m *toolManager) placeDarwinApp(ctx context.Context, agent string, before guiInfo, prepared darwinGUIPrepared, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(homeDir(), "Applications")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if parent, err := os.Lstat(dir); err != nil || runtimeLink(parent) {
		return errGUIProbe
	}
	update := target != ""
	parent, prefix := dir, ".jieshangai-"
	if update {
		parent, prefix = m.root, "desktop-backup-"
	}
	copyDir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return err
	}
	keepBackup := false
	defer func() {
		if !keepBackup {
			_ = os.RemoveAll(copyDir)
		}
	}()
	next := filepath.Join(copyDir, prepared.AppName)
	if _, err := runToolCommand(ctx, "/usr/bin/ditto", []string{prepared.AppPath, next}, nil, true); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("桌面版复制失败")
	}
	staged, err := inspectDarwinGUI(ctx, agent, copyDir)
	if err != nil || staged.External || staged.Path != next || staged.Version != prepared.Version || !versionMeetsTarget(staged.Version, target) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("无法确认复制后的桌面版版本，未更改现有应用")
	}
	// Another installer, uninstall, or relaunch may have won during download.
	current, err := m.probeDesktop(ctx, agent, update)
	if err != nil {
		return err
	}
	if current.Path != "" && (!update || versionMeetsTarget(current.Version, target)) {
		return nil
	}
	if !update {
		return unix.RenamexNp(next, filepath.Join(dir, prepared.AppName), unix.RENAME_EXCL)
	}
	// Both verified Codex bundle names use the same ID. Keep the user's
	// existing shortcut, even if the new bundle has a different name.
	dest := current.Path
	if current.External || dest != before.Path || current.Version != before.Version ||
		filepath.Dir(dest) != dir || !slices.Contains(guiAppNames(agent), filepath.Base(dest)) {
		return errGUIProbe
	}
	if guiIsRunning(current) {
		return errors.New("请先保存任务并退出桌面版，再更新")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unix.RenamexNp(next, dest, unix.RENAME_SWAP); err != nil {
		return err
	}
	keepBackup = true
	return nil
}
