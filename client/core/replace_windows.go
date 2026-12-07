package core

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var moveFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

func isLink(st os.FileInfo) bool {
	data, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return st.Mode()&os.ModeSymlink != 0 || (ok && data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0)
}

func replaceFile(src, dst string) error {
	// Match Go's long path behavior and ask Windows to flush the rename.
	from, err := windowsPath(src)
	if err != nil {
		return err
	}
	to, err := windowsPath(dst)
	if err != nil {
		return err
	}
	const moveReplaceExisting = 0x1
	const moveWriteThrough = 0x8
	ok, _, err := moveFileEx.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), moveReplaceExisting|moveWriteThrough)
	if ok == 0 {
		return &os.LinkError{Op: "replace", Old: src, New: dst, Err: err}
	}
	return nil
}

func windowsPath(path string) (*uint16, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if len(full) >= 248 && full[:4] != `\\?\` {
		if full[:2] == `\\` {
			full = `\\?\UNC\` + full[2:]
		} else {
			full = `\\?\` + full
		}
	}
	return syscall.UTF16PtrFromString(full)
}
