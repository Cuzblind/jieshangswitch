package clientruntime

import (
	"errors"
	"syscall"

	"golang.org/x/sys/windows"
)

func isConnResetErr(err error) bool {
	return errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, syscall.ECONNRESET)
}
