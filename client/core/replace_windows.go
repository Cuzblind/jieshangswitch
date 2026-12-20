package core

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "replace", Old: src, New: dst, Err: err}
	}
	return nil
}

func windowsPath(path string) (*uint16, error) {
	name, err := extendedPath(path)
	if err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(name)
}

func extendedPath(path string) (string, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if len(full) >= 248 && !strings.HasPrefix(full, `\\?\`) && !strings.HasPrefix(full, `\\.\`) {
		if full[:2] == `\\` {
			full = `\\?\UNC\` + full[2:]
		} else {
			full = `\\?\` + full
		}
	}
	return full, nil
}

// CreateConfigTemp preserves the file's own DACL across a same-directory
// rename. Do not apply it to the directory or to any existing object.
// New files (including backups) start private before the first byte.
func CreateConfigTemp(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return CreatePrivateTemp(dir, ".jieshangai.tmp.")
	}
	if err != nil {
		return nil, err
	}
	if !isPlainFileInfo(st, false) {
		return nil, ErrConfigUnreadable
	}
	name, err := extendedPath(path)
	if err != nil {
		return nil, err
	}
	sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	return newTempWithSecurity(dir, ".jieshangai.tmp.", sd)
}

// CreatePrivateTemp grants access to the new file only to the current user.
// Changing a directory's DACL propagates to unrelated children on NTFS.
func CreatePrivateTemp(dir, prefix string) (*os.File, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	return newTempWithSecurity(dir, prefix, sd)
}

func newTempWithSecurity(dir, prefix string, sd *windows.SECURITY_DESCRIPTOR) (*os.File, error) {
	if strings.ContainsAny(prefix, `/\:`) {
		return nil, os.ErrInvalid
	}
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, prefix+hex.EncodeToString(suffix[:]))
	p, err := windowsPath(name)
	if err != nil {
		return nil, err
	}
	var sa windows.SecurityAttributes
	sa.Length = uint32(unsafe.Sizeof(sa))
	sa.SecurityDescriptor = sd
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}
