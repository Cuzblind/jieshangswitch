//go:build !windows

package core

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func isLink(st os.FileInfo) bool {
	return st.Mode()&os.ModeSymlink != 0
}

func replaceFile(src, dst string) error {
	dir, err := os.Open(filepath.Dir(dst))
	if err != nil {
		return err
	}
	defer dir.Close()

	if err := os.Rename(src, dst); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}

// CreateConfigTemp stages content beside its destination.
func CreateConfigTemp(path string) (*os.File, error) {
	return CreatePrivateTemp(filepath.Dir(path), ".jieshangai.tmp.")
}

// CreatePrivateTemp creates an owner-only file with a random suffix.
func CreatePrivateTemp(dir, prefix string) (*os.File, error) {
	return os.CreateTemp(dir, prefix+"*")
}
