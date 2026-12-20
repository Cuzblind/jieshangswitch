//go:build windows

package clientruntime

import (
	"os"

	"jieshangai/client/core"
)

func createPrivateTemp(dir string) (*os.File, error) {
	return core.CreatePrivateTemp(dir, ".jieshangai-")
}
