package clientruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"jieshangai/client/core"
)

type storedClientAuth struct {
	Origin string `json:"origin"`
	Auth   string `json:"auth"`
}

func clientConfigDir() string {
	return filepath.Dir(lockFile())
}

func clientAuthPath(origin string) string {
	sum := sha256.Sum256([]byte(strings.TrimSuffix(origin, "/")))
	return filepath.Join(clientConfigDir(), "auth", hex.EncodeToString(sum[:]))
}

// Kept outside auth/ so an unavailable or locked credentials directory
// cannot resurrect the previous login when it becomes readable again.
func clientAuthBlockedPath(origin string) string {
	return filepath.Join(clientConfigDir(), "reauthorize-"+filepath.Base(clientAuthPath(origin)))
}

func validBearerValue(value string) bool {
	return value != "" && strings.IndexFunc(value, func(r rune) bool {
		return r <= ' ' || r > '~'
	}) < 0
}

func loadClientAuth(origin string) string {
	origin = strings.TrimSuffix(origin, "/")
	if origin == "" {
		return ""
	}
	if _, err := os.Lstat(clientAuthBlockedPath(origin)); !os.IsNotExist(err) {
		return ""
	}
	b, err := os.ReadFile(clientAuthPath(origin))
	if err != nil {
		return ""
	}
	var rec storedClientAuth
	if json.Unmarshal(b, &rec) != nil {
		return ""
	}
	if rec.Origin != origin || !validBearerValue(rec.Auth) {
		return ""
	}
	return rec.Auth
}

func writeClientAuth(origin, auth string) error {
	origin = strings.TrimSuffix(origin, "/")
	if origin == "" || !validBearerValue(auth) {
		return errAuthWrite
	}
	path := clientAuthPath(origin)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(storedClientAuth{Origin: origin, Auth: auth})
	if err != nil {
		return err
	}
	if err := writePrivateFile(path, b); err != nil {
		return err
	}
	return removeClientAuthFile(clientAuthBlockedPath(origin))
}

func removeClientAuth(origin string) error {
	origin = strings.TrimSuffix(origin, "/")
	if origin == "" {
		return nil
	}
	return removeClientAuthFile(clientAuthPath(origin))
}

func removeClientAuthFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return os.ErrPermission
	}
	err = os.Remove(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (a *App) clientAuthLocked() string {
	if !a.clientAuthCached {
		a.clientAuthVal = loadClientAuth(a.origin)
		a.clientAuthCached = true
	}
	return a.clientAuthVal
}

func (a *App) hasClientAuth() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.clientAuthLocked() != ""
}

func (a *App) clientAuth() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.clientAuthLocked()
}

func (a *App) saveClientAuth(auth string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := writeClientAuth(a.origin, auth); err != nil {
		a.blockClientAuthLocked()
		return errAuthWrite
	}
	a.clientAuthVal = auth
	a.clientAuthCached = true
	return nil
}

func (a *App) blockClientAuthLocked() error {
	a.clientAuthVal = ""
	a.clientAuthCached = true
	if a.origin == "" {
		return nil
	}
	// Windows can report PATH_NOT_FOUND for a child of an unavailable
	// directory. Record revocation before cleanup even if the old file
	// appears absent. Only a successful new login can retire this marker.
	marker := clientAuthBlockedPath(a.origin)
	info, err := os.Lstat(marker)
	if os.IsNotExist(err) {
		if err = os.MkdirAll(filepath.Dir(marker), 0o700); err == nil {
			err = writePrivateFile(marker, []byte("1\n"))
		}
	} else if err == nil && !info.Mode().IsRegular() {
		err = os.ErrPermission
	}
	// Still attempt removal if the marker itself could not be persisted.
	return errors.Join(err, removeClientAuth(a.origin))
}

func (a *App) clearClientAuth() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.blockClientAuthLocked()
}

func writePrivateFile(path string, data []byte) error {
	return writeRuntimeFile(path, data, 0o600)
}

// Publish a complete file from the same directory. Never change the parent,
// and leave the previous file intact if replacement fails.
func writeRuntimeFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	var f *os.File
	var err error
	if mode == 0o600 {
		f, err = createPrivateTemp(dir)
	} else {
		f, err = core.CreateConfigTemp(path)
	}
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
