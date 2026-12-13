//go:build windows

package clientruntime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func claudeLocalAppData() string {
	base := os.Getenv("LOCALAPPDATA")
	// RELAY_HOME isolates smoke tests from the machine's real app data.
	if root := os.Getenv("RELAY_HOME"); root != "" {
		if rel, err := filepath.Rel(root, base); err != nil || !filepath.IsLocal(rel) {
			base = ""
		}
	}
	if base == "" {
		base = filepath.Join(homeDir(), "AppData", "Local")
	}
	return filepath.Clean(base)
}

func guiConfigRootCandidates() [][2]string {
	return windowsClaudeRoots(claudeLocalAppData())
}

func claudeReparsePoint(info os.FileInfo) bool {
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return info.Mode()&os.ModeSymlink != 0 || (ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0)
}

func safeGUIConfigPath(path string) bool {
	base := claudeLocalAppData()
	for _, roots := range windowsClaudeRoots(base) {
		for _, dir := range roots {
			if strings.HasPrefix(path, dir+string(filepath.Separator)) {
				return plainClaudePath(base, path, false, claudeReparsePoint)
			}
		}
	}
	return false
}

func resolveGUIConfigDirs() (string, string, error) {
	base := claudeLocalAppData()
	if os.Getenv("CLAUDE_USER_DATA_DIR") != "" {
		roots := windowsClaudeRoots(base)[0]
		return roots[0], roots[1], errGUIAmbiguous
	}
	return windowsClaudeDirs(base, windows.RtlGetVersion().BuildNumber, claudePackageRegistered, claudeReparsePoint)
}

var getPackagesByPackageFamily = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackagesByPackageFamily")

// The size query alone tells us whether this family is registered for the
// current account. No PowerShell process or directory enumeration is needed.
func claudePackageRegistered(family string) (bool, error) {
	if err := getPackagesByPackageFamily.Find(); err != nil {
		return false, err
	}
	name, err := windows.UTF16PtrFromString(family)
	if err != nil {
		return false, err
	}
	var count, size uint32
	rc, _, _ := getPackagesByPackageFamily.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&size)), 0)
	if rc != 0 && syscall.Errno(rc) != windows.ERROR_INSUFFICIENT_BUFFER {
		return false, syscall.Errno(rc)
	}
	return count != 0, nil
}

func claudeWindowsManaged() bool {
	for _, hive := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		key, err := registry.OpenKey(hive, `SOFTWARE\Policies\Claude`, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			continue
		}
		if err != nil {
			return true
		}
		present, managed := claudePolicyState(key, hive == registry.LOCAL_MACHINE)
		key.Close()
		if present {
			return managed // machine policy supersedes user policy
		}
	}
	return false
}

func claudePolicyState(key registry.Key, machine bool) (present, managed bool) {
	names, err := key.ReadValueNames(-1)
	if err != nil {
		return true, true
	}
	for _, name := range names {
		_, kind, err := key.GetValue(name, nil) // inspect type without fetching secrets
		if err != nil {
			return true, true
		}
		if kind != registry.SZ && kind != registry.DWORD && !(machine && kind == registry.EXPAND_SZ) {
			continue
		}
		present = true
		if claudeBehaviorPolicy(name) || (!machine && name == "") {
			continue
		}
		if strings.EqualFold(name, "deploymentMode") && kind == registry.SZ {
			if value, _, err := key.GetStringValue(name); err == nil && value == "any" {
				continue
			}
		}
		return true, true
	}
	return present, false
}
