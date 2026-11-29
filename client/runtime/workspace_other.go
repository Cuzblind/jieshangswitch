//go:build !windows

package clientruntime

import (
	"context"
	"errors"
)

func (m *toolManager) windowsWorkspace(context.Context, bool, bool) (workspaceStatus, error) {
	return workspaceStatus{}, errors.New("工作区检查需要 Windows")
}
