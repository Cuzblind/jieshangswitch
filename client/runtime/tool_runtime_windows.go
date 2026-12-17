package clientruntime

import (
	"context"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func runtimeLink(info os.FileInfo) bool { return claudeReparsePoint(info) }

func claudeImages(ctx context.Context) []string {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var images []string
	path := make([]uint16, 32768)
	for err = windows.Process32First(snapshot, &entry); err == nil && ctx.Err() == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "claude.exe") {
			continue
		}
		p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if err != nil {
			continue
		}
		size := uint32(len(path))
		err = windows.QueryFullProcessImageName(p, 0, &path[0], &size)
		windows.CloseHandle(p)
		if err == nil {
			images = append(images, windows.UTF16ToString(path[:size]))
		}
	}
	return images
}

// Legacy, non-MSIX installations have no package manifest. Read the resource
// without starting the EXE. Its version is informational, never an MSIX target.
func windowsExecutableVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 || size > 4<<20 {
		return ""
	}
	data := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&data[0])) != nil {
		return ""
	}
	var info *windows.VS_FIXEDFILEINFO
	var length uint32
	if windows.VerQueryValue(unsafe.Pointer(&data[0]), "\\", unsafe.Pointer(&info), &length) != nil || info == nil || uintptr(length) < unsafe.Sizeof(*info) || info.Signature != 0xFEEF04BD {
		return ""
	}
	hi, lo := info.FileVersionMS, info.FileVersionLS
	if hi == 0 && lo == 0 {
		return ""
	}
	return fmt.Sprintf("%d.%d.%d.%d", hi>>16, hi&65535, lo>>16, lo&65535)
}
