//go:build !windows

package clientruntime

import (
	"errors"
	"syscall"
)

func isConnResetErr(err error) bool {
	return errors.Is(err, syscall.ECONNRESET)
}
