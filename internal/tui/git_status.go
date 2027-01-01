package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// GitStatus is the measured repository state the workspace footer shows.
//
// The host owns Git discovery; the TUI only folds the measured value into
// chrome. Counts are valid only when Known; an unknown read leaves them zero
// rather than rendering a clean tree.
type GitStatus struct {
	// Branch is the short branch name, or the detached HEAD label.
	Branch string
	// Status is the cleanliness summary used when counts are unknown.
	Status string
	// Staged, Modified, and Untracked are the measured file counts.
	Staged    int
	Modified  int
	Untracked int
	// Known reports that the counts were measured.
	Known bool
}

// gitPollInterval bounds the background poll for repository changes ohgo did
// not trigger itself (an external commit or checkout). ohgo's own commits,
// turn ends, and shell escapes refresh on the next frame.
const gitPollInterval = 5 * time.Second

// gitStatusMsg carries one host measurement back into Update.
type gitStatusMsg struct {
	seq    uint64
	status GitStatus
}

// SetGitStatusProvider installs the host's repository-state reader.
//
// The host owns Git discovery and the reading seam; nil keeps the startup
// snapshot published through PublishIdentity as the final word. The startup
// snapshot is the baseline, so the first periodic poll waits one interval;
// mutations ohgo observes still refresh on the next frame. Call it before Run,
// or on the update goroutine before any turn starts.
func (p *Program) SetGitStatusProvider(read func() GitStatus) {
	if p == nil {
		return
	}
	p.gitStatus = read
	p.lastGitPoll = time.Now()
}

// refreshGitStatus starts one host measurement off the update goroutine.
//
// One measurement runs at a time; a request arriving during it coalesces into
// one follow-up so a commit finishing behind an in-flight read is still
// observed. A nil provider returns nil.
func (p *Program) refreshGitStatus() tea.Cmd {
	read := p.gitStatus
	if read == nil {
		return nil
	}
	if p.gitRefreshing {
		p.gitRefreshQueued = true
		return nil
	}
	p.gitRefreshing = true
	p.gitSeq++
	seq := p.gitSeq
	return func() tea.Msg {
		return gitStatusMsg{seq: seq, status: read()}
	}
}

// gitTick decides whether this frame starts a repository measurement. A
// mutation ohgo observed marks the state stale and refreshes on the next
// frame; otherwise the slow poll bounds staleness for external changes.
func (p *Program) gitTick(at time.Time) tea.Cmd {
	if p.gitStatus == nil {
		return nil
	}
	if p.gitStatusStale {
		p.gitStatusStale = false
		p.lastGitPoll = at
		return p.refreshGitStatus()
	}
	if p.gitRefreshing {
		return nil
	}
	if !p.lastGitPoll.IsZero() && at.Sub(p.lastGitPoll) < gitPollInterval {
		return nil
	}
	p.lastGitPoll = at
	return p.refreshGitStatus()
}

// onGitStatus folds one measurement into chrome, dropping a stale generation
// and running the coalesced refresh when one was requested in flight.
func (p *Program) onGitStatus(msg gitStatusMsg) tea.Cmd {
	if msg.seq != p.gitSeq {
		return nil
	}
	p.gitRefreshing = false
	p.applyGitStatus(msg.status)
	if p.gitRefreshQueued {
		p.gitRefreshQueued = false
		return p.refreshGitStatus()
	}
	return nil
}

// applyGitStatus writes a measured status only when it differs, so an
// unchanged poll does not churn the frame state.
func (p *Program) applyGitStatus(status GitStatus) {
	current := p.state.Status
	if current.GitBranch == status.Branch && current.GitStatus == status.Status &&
		current.GitStaged == status.Staged && current.GitModified == status.Modified &&
		current.GitUntracked == status.Untracked && current.GitKnown == status.Known {
		return
	}
	// A git update is chrome only: it never touches the identity greeting,
	// readiness, or transcript.
	p.state.Apply(WorkspaceUpdated{
		HasGit:       true,
		GitBranch:    status.Branch,
		GitStatus:    status.Status,
		GitStaged:    status.Staged,
		GitModified:  status.Modified,
		GitUntracked: status.Untracked,
		GitKnown:     status.Known,
	})
}
