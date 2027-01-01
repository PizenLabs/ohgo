package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/commit"
	tea "github.com/charmbracelet/bubbletea"
)

// A repository measurement that changed after a commit must reach the footer
// without restarting ohgo: the dirty marker clears and the branch follows.
func TestGitStatusPollRefreshesWorkspaceFooter(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(WorkspaceUpdated{
		Cwd: "/work/proj", HasCwd: true,
		GitBranch: "main", GitStatus: "1 changed", GitModified: 1, GitKnown: true, HasGit: true,
	})
	if got := sessionPathBranch(p.state); !containsAll(got, "/work/proj:main", "!1") {
		t.Fatalf("initial footer = %q, want the dirty branch", got)
	}

	status := GitStatus{Branch: "feature", Status: "clean", Known: true}
	calls := 0
	p.SetGitStatusProvider(func() GitStatus {
		calls++
		return status
	})

	// The startup snapshot is the baseline: no poll before the interval.
	if cmd := p.gitTick(time.Now()); cmd != nil {
		t.Fatal("a frame before the poll interval scheduled a measurement")
	}
	at := time.Now().Add(gitPollInterval + time.Second)
	cmd := p.gitTick(at)
	if cmd == nil {
		t.Fatal("tick did not schedule a repository measurement")
	}
	p.Update(cmd())
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1", calls)
	}
	if p.state.Status.GitBranch != "feature" || p.state.Status.GitStatus != "clean" || p.state.Status.GitModified != 0 {
		t.Fatalf("status = %+v, want the measured clean branch", p.state.Status)
	}
	if got := sessionPathBranch(p.state); got != "/work/proj:feature" {
		t.Fatalf("footer = %q, want the clean branch without a dirty marker", got)
	}

	// A frame inside the poll interval must not spawn another measurement.
	if cmd := p.gitTick(at.Add(time.Second)); cmd != nil {
		t.Fatal("an unexpired poll interval scheduled another measurement")
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d, want 1 before the interval expires", calls)
	}
}

// Committing, finishing a turn, and running a shell escape are the three
// ways ohgo changes the repository. Each must refresh on the next frame even
// though the periodic poll has not expired.
func TestGitStatusRefreshesAfterCommitTurnAndShell(t *testing.T) {
	cases := []struct {
		name    string
		trigger func(p *Program)
	}{
		{
			name: "commit",
			trigger: func(p *Program) {
				p.Update(commitFinishedMsg{
					seq:    p.commitSeq,
					result: commit.Result{SHA: "abcdef123456", Subject: "feat: x"},
				})
			},
		},
		{
			name:    "turn",
			trigger: func(p *Program) { p.Update(turnFinishedMsg{}) },
		},
		{
			name:    "shell",
			trigger: func(p *Program) { p.Update(teaEvent{event: ShellFinished{Seq: 1}}) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram(nil, "test", 0)
			p.state.Apply(WorkspaceUpdated{
				Cwd: "/work/proj", HasCwd: true,
				GitBranch: "main", GitStatus: "1 changed", GitModified: 1, GitKnown: true, HasGit: true,
			})
			status := GitStatus{Branch: "main", Status: "1 changed", Modified: 1, Known: true}
			p.SetGitStatusProvider(func() GitStatus { return status })
			at := time.Now().Add(gitPollInterval + time.Second)
			first := p.gitTick(at)
			if first == nil {
				t.Fatal("initial measurement was not scheduled")
			}
			p.Update(first())

			status = GitStatus{Branch: "main", Status: "clean", Known: true}
			tc.trigger(p)
			refresh := p.gitTick(at.Add(time.Millisecond))
			if refresh == nil {
				t.Fatal("trigger did not schedule a refresh before the poll interval")
			}
			p.Update(refresh())
			if got := sessionPathBranch(p.state); got != "/work/proj:main" {
				t.Fatalf("footer = %q, want the clean branch", got)
			}
		})
	}
}

// A commit that lands while a measurement is already running must not be
// dropped: the in-flight result is superseded by one coalesced follow-up.
func TestGitStatusRefreshQueuesBehindInFlightMeasurement(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	blocked := make(chan struct{})
	release := make(chan struct{})
	current := GitStatus{Branch: "main", Status: "clean", Known: true}
	calls := 0
	p.SetGitStatusProvider(func() GitStatus {
		calls++
		if calls == 1 {
			close(blocked)
			<-release
			// The first read observed the pre-commit tree.
			return GitStatus{Branch: "main", Status: "1 changed", Modified: 1, Known: true}
		}
		return current
	})

	p.gitStatusStale = true
	first := p.gitTick(time.Now())
	if first == nil {
		t.Fatal("initial measurement was not scheduled")
	}
	result := make(chan tea.Msg, 1)
	go func() { result <- first() }()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("provider was never called")
	}

	// The commit completes while the first measurement is still running.
	p.Update(commitFinishedMsg{
		seq:    p.commitSeq,
		result: commit.Result{SHA: "abcdef123456", Subject: "feat: x"},
	})
	if next := p.gitTick(time.Now().Add(time.Millisecond)); next != nil {
		t.Fatal("a second measurement started while one was in flight")
	}
	close(release)

	var firstMsg tea.Msg
	select {
	case firstMsg = <-result:
	case <-time.After(time.Second):
		t.Fatal("in-flight provider did not return")
	}
	_, followUp := p.Update(firstMsg)
	if followUp == nil {
		t.Fatal("the coalesced refresh was not scheduled")
	}
	p.Update(followUp())

	if calls != 2 {
		t.Fatalf("provider calls = %d, want 2", calls)
	}
	if p.state.Status.GitStatus != "clean" || p.state.Status.GitModified != 0 || p.state.Status.GitKnown != true {
		t.Fatalf("status = %+v, want the post-commit measurement", p.state.Status)
	}
}

// A failed commit can leave the index changed, so completion always refreshes
// the footer rather than assuming only verified commits affect the worktree.
func TestGitStatusRefreshesAfterFailedCommit(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.commitRunning = true
	p.onCommitFinished(commitFinishedMsg{seq: p.commitSeq, err: errors.New("git commit failed")})
	if !p.gitStatusStale {
		t.Fatal("a failed commit did not mark repository state stale")
	}
}

func containsAll(text string, parts ...string) bool {
	for _, part := range parts {
		if !strings.Contains(text, part) {
			return false
		}
	}
	return true
}
