package tools

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// cleanupStubTool is a tool that owns both a detached job table and a
// long-lived external session, so the shutdown seam must reach both.
type cleanupStubTool struct {
	Base
	sessionsClosed int
	jobsStopped    int
}

func (t *cleanupStubTool) Execute(agent.Context, map[string]any) agent.Result {
	return agent.Result{}
}

func (t *cleanupStubTool) CloseSessions() { t.sessionsClosed++ }

func (t *cleanupStubTool) StopJobs() int {
	t.jobsStopped++
	return 1
}

// Session shutdown closes persistent browser sessions as well as stopping
// detached jobs. Before this seam only tests called CloseSessions, so a
// normal ohgo exit (and any test using the shared shutdown path) left the
// Chromium process and its ohgo-livebrowser-* profile directory behind.
func TestStopToolProcessesClosesSessionsAndStopsJobs(t *testing.T) {
	tool := &cleanupStubTool{Base: NewBase("cleanup-test", "", nil, agent.Approval{})}
	if stopped := StopToolProcesses([]agent.Tool{tool}); stopped != 1 {
		t.Fatalf("StopToolProcesses = %d, want 1 stopped job", stopped)
	}
	if tool.sessionsClosed != 1 || tool.jobsStopped != 1 {
		t.Fatalf("cleanup = sessions:%d jobs:%d, want both 1", tool.sessionsClosed, tool.jobsStopped)
	}
	// The real live browser tool must satisfy the same seam.
	var _ sessionCloser = (*LiveBrowserTool)(nil)
	var _ sessionCloser = (*BrowserTool)(nil)
}
