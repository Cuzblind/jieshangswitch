package clientruntime

import (
	"context"
	"testing"
)

func TestWorkspaceReadiness(t *testing.T) {
	yes, no := true, false
	ready := workspaceProbe{Feature: 1, Boot: "new", VMCompute: true, HNS: true, Hypervisor: &yes}
	for _, tc := range []struct {
		p          workspaceProbe
		boot, want string
	}{
		{workspaceProbe{Feature: 1, Boot: "new"}, "old", "system-repair"}, {ready, "old", "ready"}, {ready, "new", "restart"},
		{workspaceProbe{Feature: 2}, "", "disabled"}, {workspaceProbe{Pending: true}, "", "restart"},
		{workspaceProbe{Feature: 1, DisabledServices: []string{"vmcompute"}}, "", "policy"}, {workspaceProbe{}, "", "unknown"}, {workspaceProbe{Feature: 1}, "", "services"},
		{workspaceProbe{Feature: 1, VMCompute: true, HNS: true, Hypervisor: &no}, "", "virtualization"},
		{workspaceProbe{Feature: 1, VMCompute: true, HNS: true}, "", "unknown"},
	} {
		got := classifyWorkspace(tc.p, tc.boot)
		if got.State != tc.want || got.Detail == "" || got.canEnablePlatform() != (tc.want == "disabled" || tc.want == "services") {
			t.Errorf("got %+v, want %s", got, tc.want)
		}
	}
}

func TestAutomaticWorkspaceRepairScope(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // exercise dispatch without starting a system command on the test machine
	for _, tc := range []struct {
		os, agent, state string
		want             bool
	}{
		{"windows", "claude", "disabled", true}, {"windows", "claude", "services", true},
		{"windows", "claude", "ready", false}, {"windows", "claude", "restart", false},
		{"windows", "claude", "policy", false}, {"windows", "claude", "virtualization", false},
		{"windows", "codex", "disabled", false}, {"darwin", "claude", "disabled", false},
	} {
		m := &toolManager{goos: tc.os, root: t.TempDir(), states: map[string]ToolStatus{tc.agent: {Workspace: &workspaceStatus{State: tc.state}}}}
		calls := 0
		m.repairWorkspaceAfterInstall(ctx, tc.agent, func(string) { calls++ })
		if (calls == 1) != tc.want {
			t.Errorf("%+v: got %d calls", tc, calls)
		}
	}
}
