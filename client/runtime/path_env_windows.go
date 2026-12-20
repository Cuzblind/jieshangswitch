//go:build windows

package clientruntime

import (
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func pathSeparator() rune { return ';' }

func ensureUserPath(dir string) error { return updateWindowsPath(dir, true) }
func removeUserPath(dir string) error { return updateWindowsPath(dir, false) }

// A managed PC can allow reads while denying writes. Check with query-only
// access first. Writers re-read after opening for update in case another
// program changed the user's PATH or credential in the meantime.
func readUserEnvironment(name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE)
	if err == registry.ErrNotExist {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(name)
	if err == registry.ErrNotExist {
		return "", nil
	}
	return value, err
}

func updateWindowsPath(dir string, add bool) error {
	if os.Getenv("RELAY_HOME") != "" {
		return nil
	}
	current, err := readUserEnvironment("Path")
	if err != nil || current == editWindowsPath(current, dir, legacyToolPathEntry(), add) {
		return err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err == registry.ErrNotExist {
		if !add {
			return nil
		}
		key, _, err = registry.CreateKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	}
	if err != nil {
		return err
	}
	defer key.Close()
	value, typ, err := key.GetStringValue("Path")
	if err == registry.ErrNotExist {
		typ = registry.EXPAND_SZ
	} else if err != nil {
		return err
	}
	next := editWindowsPath(value, dir, legacyToolPathEntry(), add)
	if next == value {
		return nil
	}
	if typ == registry.SZ {
		err = key.SetStringValue("Path", next)
	} else {
		err = key.SetExpandStringValue("Path", next)
	}
	if err != nil {
		return err
	}
	return broadcastEnvironment()
}

func broadcastEnvironment() error {
	user32 := windows.NewLazySystemDLL("user32.dll")
	send := user32.NewProc("SendMessageTimeoutW")
	env, _ := windows.UTF16PtrFromString("Environment")
	_, _, callErr := send.Call(uintptr(0xffff), 0x001A, 0, uintptr(unsafe.Pointer(env)), 0x0002, 5000, 0)
	return broadcastResult(callErr)
}

// broadcastResult decides whether a SendMessageTimeoutW outcome should fail
// the caller. It runs only after HKCU\Environment\Path has already been
// written — the persisted value is what matters — so the broadcast to running
// windows is best-effort refresh. ERROR_TIMEOUT (1460, the field-reported
// "This operation returned because the timeout period expired"; 258 /
// WAIT_TIMEOUT is the equivalent wait-code variant) means one hung top-level
// window missed the WM_SETTINGCHANGE budget; the message still reached the
// responsive windows, so it is not an install failure.
func broadcastResult(callErr error) error {
	switch callErr {
	case nil, syscall.Errno(0), windows.ERROR_TIMEOUT, windows.WAIT_TIMEOUT:
		return nil
	}
	return callErr
}

func removeCodexUserKey(secret string) error {
	if secret == "" || os.Getenv("RELAY_HOME") != "" {
		return nil
	}
	const name = "JIESHANGAI_CODEX_KEY"
	current, err := readUserEnvironment(name)
	if err != nil || current != secret {
		return err
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err == registry.ErrNotExist {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(name)
	if err == registry.ErrNotExist {
		return nil
	}
	if err != nil {
		return err
	}
	if value != secret {
		return nil
	}
	if err = key.DeleteValue(name); err != nil {
		return err
	}
	_ = broadcastEnvironment()
	return nil
}

// Explorer activation reads the persisted variable, not the child environment.
// Never silently launch under a different workspace's credential.
func verifyCodexUserKey(env []string) error {
	const name = "JIESHANGAI_CODEX_KEY"
	value, err := readUserEnvironment(name)
	if err != nil || value == "" {
		return errCodexUserKey
	}
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && strings.EqualFold(k, name) {
			if v == value {
				return nil
			}
			break
		}
	}
	return errCodexUserKey
}
