//go:build !windows

package clientruntime

import "os"

func createPrivateTemp(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".jieshangai-*")
}
