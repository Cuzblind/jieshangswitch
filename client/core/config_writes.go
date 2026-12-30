package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

var ErrConfigChanged = errors.New("core: configuration changed during write")

// A connection can span several files. Keep rollback data in memory, only
// for files we publish. Never write credentials to a transaction log.
type configWrites struct {
	root    string
	changes []configChange
}

type configChange struct {
	path    string
	old     []byte
	mode    os.FileMode
	existed bool
	written string
}

func (w *configWrites) write(path string, data []byte, mode os.FileMode) error {
	return w.publish(path, data, mode, nil, false)
}

func (w *configWrites) config(path, previous, next string, fallback os.FileMode) error {
	return w.publish(path, []byte(next), fallback, &previous, true)
}

func (w *configWrites) publish(path string, data []byte, mode os.FileMode, previous *string, keepMode bool) error {
	if w == nil {
		return atomicWrite(path, data, mode)
	}
	c := configChange{path: path}
	st, err := os.Lstat(path)
	if err == nil {
		if !isPlainFileInfo(st, false) {
			return ErrConfigUnreadable
		}
		c.existed, c.mode = true, st.Mode().Perm()
		c.old, err = os.ReadFile(path)
		if err != nil {
			return err
		}
		if keepMode {
			mode = c.mode
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if previous != nil && string(c.old) != *previous {
		return ErrConfigChanged
	}
	if c.existed && c.mode == mode && bytes.Equal(data, c.old) {
		return nil
	}
	c.written = hashBytes(data)
	err = atomicWrite(path, data, mode)
	// A directory sync can fail after the rename on POSIX.
	if err != nil {
		if h, e := fileHash(path); e != nil || h != c.written {
			return err
		}
	}
	w.changes = append(w.changes, c)
	return err
}

func (w *configWrites) rollback(result *error) {
	if *result == nil {
		return
	}
	for i := len(w.changes) - 1; i >= 0; i-- {
		c := w.changes[i]
		rel, err := filepath.Rel(w.root, c.path)
		if err != nil || !filepath.IsLocal(rel) || checkContainedFile(w.root, filepath.ToSlash(rel)) != nil {
			*result = errors.Join(*result, ErrConfigUnreadable)
			continue
		}
		if h, e := fileHash(c.path); e != nil || h != c.written {
			// A different program has edited this file. Its write takes precedence.
			*result = errors.Join(*result, ErrConfigChanged)
			continue
		}
		if c.existed {
			err = atomicWrite(c.path, c.old, c.mode)
		} else {
			err = removeFile(c.path)
		}
		if err != nil {
			*result = errors.Join(*result, err)
		}
	}
}
