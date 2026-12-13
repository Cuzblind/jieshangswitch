package clientruntime

import (
	"os"
	"path/filepath"
	"strings"
)

// Only these two Claude package families may hold a redirected profile. Never
// discover write destinations with a glob or from a user-supplied profile ID.
var claudePackageFamilies = [...]string{"Claude_pzs8sxrjxfjjc", "AnthropicPBC.Claude_fnn82j28hfe8t"}

func windowsClaudeRoots(base string) [][2]string {
	normal := filepath.Join(base, "Claude")
	roots := [][2]string{{normal, filepath.Join(base, "Claude-3p")}}
	for _, family := range claudePackageFamilies {
		third := filepath.Join(base, "Packages", family, "LocalCache", "Local", "Claude-3p")
		roots = append(roots, [2]string{normal, third})
	}
	return roots
}

// Check every existing component from LocalAppData down, including Packages
// and the final file. Nonexistent components may be created by the writer.
func plainClaudePath(base, path string, directory bool, isLink func(os.FileInfo) bool) bool {
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsAbs(base) || !filepath.IsLocal(rel) || rel == "." || filepath.Clean(path) != path {
		return false
	}
	current := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return true
		}
		if err != nil || isLink(info) {
			return false
		}
		if current == path && !directory {
			return info.Mode().IsRegular()
		}
		if !info.IsDir() {
			return false
		}
	}
	return true
}

// An existing configLibrary is not proof of use: previous switch versions
// created it before Claude first launched. Only Claude creates these markers.
func claudeDataPresent(dir string, isLink func(os.FileInfo) bool) bool {
	for _, name := range []string{"ant-did", "logs/main.log"} {
		path := filepath.Join(dir, name)
		if !plainClaudePath(dir, path, false, isLink) {
			continue
		}
		if _, err := os.Lstat(path); err == nil {
			return true
		}
	}
	return false
}

// Windows 11 uses LocalAppData even after upgrading from Windows 10. Before
// build 22000 an installed MSIX can still use its own pre-existing LocalCache.
// New installations can use the ordinary location too. Do not create a second
// set of credentials, or choose between conflicting live profiles by mtime.
// https://claude.com/docs/third-party/claude-desktop/data-storage
func windowsClaudeDirs(base string, build uint32, registered func(string) (bool, error), isLink func(os.FileInfo) bool) (string, string, error) {
	roots := windowsClaudeRoots(base)
	normal, local := roots[0][0], roots[0][1]
	if !plainClaudePath(base, normal, true, isLink) || !plainClaudePath(base, local, true, isLink) {
		return normal, local, errGUIUnsafe
	}
	if build >= 22000 {
		return normal, local, nil
	}
	for i, family := range claudePackageFamilies {
		dir := roots[i+1][1]
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			continue
		}
		installed, err := registered(family)
		if err != nil {
			return normal, local, errGUIAmbiguous
		}
		if !installed {
			continue
		}
		if !plainClaudePath(base, dir, true, isLink) {
			return normal, local, errGUIUnsafe
		}
		if !claudeDataPresent(dir, isLink) {
			continue
		}
		if claudeDataPresent(local, isLink) {
			return normal, local, errGUIAmbiguous
		}
		// Activation selects the newest installed package. If a second family
		// is installed, it could be the target even before its first launch.
		for _, other := range claudePackageFamilies {
			if other == family {
				continue
			}
			if active, err := registered(other); err != nil || active {
				return normal, local, errGUIAmbiguous
			}
		}
		return normal, dir, nil
	}
	return normal, local, nil
}

// App-behavior policy alone does not displace the user's connection.
// https://claude.com/docs/third-party/claude-desktop/mdm
func claudeBehaviorPolicy(key string) bool {
	switch strings.ToLower(key) {
	case "disableautoupdates", "releasechannel", "autoupdaterenforcementhours",
		"autoupdateridlerestarthours", "installedupdateenforcementhours",
		"installedupdateenforcementenabled", "relaunchenforcementhours",
		"configrecheckintervalminutes", "egressproxyurl", "egressproxypacurl",
		"updateviaupdateshost", "disablewslsessions", "claudecodeprocesswrapperenabled",
		"builtinbrowserclientcertificatehosts", "remotefiledownloads", "organizationannouncement",
		"deploymentlogo", "disableconfigdeprecationwarnings", "sshhostprogramspreinstalled":
		return true
	}
	return false
}
