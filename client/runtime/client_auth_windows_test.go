//go:build windows

package clientruntime

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A private file write must not affect access to sibling trees.
func TestWritePrivateFileKeepsSiblingDirectoriesAccessible(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "files", "skill", "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePrivateFile(filepath.Join(root, "index.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(filepath.Join(root, "files")); err != nil {
		t.Fatalf("sibling directory became inaccessible after private write: %v", err)
	}
	if _, err := os.ReadFile(filepath.Join(nested, "SKILL.md")); err != nil {
		t.Fatalf("nested file became inaccessible after private write: %v", err)
	}
}

func TestPrivateOnboardingKeepsProfileAndWindowsAppsDACL(t *testing.T) {
	checkOnboardingWrites(t, func(t *testing.T, path string) string {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil || sd.String() == "" {
			t.Fatal("read directory DACL", err)
		}
		return sd.String()
	}, func(t *testing.T, path string) {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		checkPrivateDescriptor(t, sd)
	})
}

func TestPrivateStagingProtectedBeforeFirstWrite(t *testing.T) {
	dir := t.TempDir()
	f, err := createPrivateTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	checkPrivateDescriptor(t, sd)
}

func checkPrivateDescriptor(t *testing.T, sd *windows.SECURITY_DESCRIPTOR) {
	t.Helper()
	ctrl, _, err := sd.Control()
	if err != nil || ctrl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("inheriting a directory ACL", err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatal("expected exactly one permission entry", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 ||
		!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) || ace.Mask&windows.FILE_WRITE_DATA == 0 {
		t.Fatal("expected access for only this user")
	}
}

func TestCodexPreservesProfileAndFileDACL(t *testing.T) {
	checkCodexFiles(t, func(t *testing.T, path string) string {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil || sd.String() == "" {
			t.Fatal("read DACL", err)
		}
		return sd.String()
	})
}
