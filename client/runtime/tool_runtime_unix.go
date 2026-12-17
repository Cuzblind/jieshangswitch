//go:build !windows

package clientruntime

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func runtimeLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func claudeImages(ctx context.Context) []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// comm has the image path only, never command line arguments or environment.
	b, err := exec.CommandContext(ctx, "/bin/ps", "-xww", "-o", "comm=").Output()
	if err != nil {
		return nil
	}
	var images []string
	for _, path := range strings.Split(string(b), "\n") {
		if strings.HasSuffix(path, "/claude") {
			images = append(images, path)
		}
	}
	return images
}
