package core

import (
	"os"
	"path/filepath"
)

func isPlainFileInfo(st os.FileInfo, directory bool) bool {
	if isLink(st) {
		return false
	}
	if directory {
		return st.IsDir()
	}
	return st.Mode().IsRegular()
}

func existingMode(path string, fallback os.FileMode) (os.FileMode, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return fallback, nil
	}
	if err != nil {
		return 0, err
	}
	if !isPlainFileInfo(info, false) {
		return 0, ErrConfigUnreadable
	}
	return info.Mode().Perm(), nil
}

func writeConfig(path string, data []byte, fallback os.FileMode) error {
	mode, err := existingMode(path, fallback)
	if err != nil {
		return err
	}
	return atomicWrite(path, data, mode)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".jieshangai.tmp.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmp.Name(), path)
}
