package tui

import (
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/tui/design"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Pending agent-tx transaction guard actions. The host owns the execution of
// each action; the UI only captures the human's deliberate choice.
const (
	// AgentTxGuardCommit applies the transaction to the host (`tx commit`).
	AgentTxGuardCommit = "commit"
	// AgentTxGuardAbort discards the transaction shadow (`tx abort`).
	AgentTxGuardAbort = "abort"
	// AgentTxGuardDetach clears only the active pointer, leaving the
	// transaction pending on disk for later recovery.
	AgentTxGuardDetach = "detach"
)

type agentTxGuardChoice struct {
	Action string
	Label  string
}

var agentTxGuardChoices = []agentTxGuardChoice{
	{Action: AgentTxGuardCommit, Label: "Commit first (tx commit)"},
	{Action: AgentTxGuardAbort, Label: "Abort transaction (tx abort)"},
	{Action: AgentTxGuardDetach, Label: "Continue detached (leave pending)"},
}

// AgentTxGuardInfo is the pending transaction projection the host supplies
// when a new task boundary opens.
type AgentTxGuardInfo struct {
	TxID         string
	ChangedFiles int
}

// AgentTxGuardHooks installs the host seams behind the pending-transaction
// warning. Pending reports an active transaction with staged changes; Resolve
// performs commit, abort, or detach for that transaction; Reset clears the
// active pointer at an explicit /new boundary.
type AgentTxGuardHooks struct {
	Pending func() (AgentTxGuardInfo, bool)
	Resolve func(txID, action string) (string, error)
	Reset   func()
}

// AgentTxGuardState is the open pending-transaction warning. Cursor defaults
// to the conservative "continue detached" choice, so Enter alone never
// commits or aborts staged work.
type AgentTxGuardState struct {
	TxID         string
	ChangedFiles int
	Cursor       int
	Notice       string
}

// Move shifts the highlighted choice, clamping at the ends so navigation
// cannot wrap onto a destructive action from the safe default.
func (g *AgentTxGuardState) Move(delta int) {
	if g == nil || len(agentTxGuardChoices) == 0 {
		return
	}
	next := g.Cursor + delta
	if next < 0 {
		next = 0
	}
	if next >= len(agentTxGuardChoices) {
		next = len(agentTxGuardChoices) - 1
	}
	g.Cursor = next
}

// SelectedAction returns the action key for the highlighted choice.
func (g *AgentTxGuardState) SelectedAction() string {
	if g == nil || g.Cursor < 0 || g.Cursor >= len(agentTxGuardChoices) {
		return AgentTxGuardDetach
	}
	return agentTxGuardChoices[g.Cursor].Action
}

func agentTxGuardCardWidth(termWidth int) int {
	return centeredCardWidth(termWidth, 62, 34, 16)
}

func agentTxGuardFileLabel(count int) string {
	if count == 1 {
		return "1 staged file"
	}
	return fmt.Sprintf("%d staged files", count)
}

// agentTxGuardCardForTheme renders the centered warning card in both the
// full-screen and output-first surfaces.
func agentTxGuardCardForTheme(guard *AgentTxGuardState, cardW int, theme string) string {
	if guard == nil {
		return ""
	}
	if cardW < 16 {
		cardW = 16
	}
	t := design.For(theme)
	title := lipgloss.NewStyle().
		Foreground(lipgloss.Color(t.Warning)).Bold(true).
		Render("Agent-TX transaction pending")
	question := lipgloss.NewStyle().
		Foreground(lipgloss.Color(t.TextPrimary)).
		Render(fmt.Sprintf("Transaction %s has %s.", guard.TxID, agentTxGuardFileLabel(guard.ChangedFiles)))
	detail := lipgloss.NewStyle().
		Foreground(lipgloss.Color(t.TextSecondary)).
		Render(strings.Join(WrapToWidth(
			"A new run detaches the active transaction pointer. Choose how to handle it:",
			cardW-4), "\n"))
	rows := []string{title, question, detail, ""}
	for i, choice := range agentTxGuardChoices {
		active := i == guard.Cursor
		line := "[ " + choice.Label + " ]"
		if active {
			line = lipgloss.NewStyle().
				Foreground(lipgloss.Color(t.Warning)).Bold(true).
				Render("◀ " + line + " ▶")
		} else {
			line = lipgloss.NewStyle().
				Foreground(lipgloss.Color(t.TextSecondary)).
				Render(line)
		}
		rows = append(rows, line)
	}
	if notice := strings.TrimSpace(sanitizeInline(guard.Notice)); notice != "" {
		rows = append(rows, "", lipgloss.NewStyle().
			Foreground(lipgloss.Color(t.Error)).
			Render(strings.Join(WrapToWidth(notice, cardW-4), "\n")))
	}
	rows = append(rows, "", lipgloss.NewStyle().
		Foreground(lipgloss.Color(t.TextSecondary)).
		Render("↑↓ move · enter confirm · esc cancel"))
	inner := lipgloss.JoinVertical(lipgloss.Left, rows...)
	card := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color(t.Warning)).
		Padding(1, 2).
		Width(cardW).
		Render(inner)
	return paintSurface(card, t.SurfaceElevated)
}

// renderAgentTxGuardArea draws the pending-transaction warning centered in the
// conversation area.
func renderAgentTxGuardArea(sb *strings.Builder, state State, _ *Palette, layout Layout) {
	guard := state.AgentTxGuard
	if guard == nil {
		return
	}
	if state.Width <= 0 || state.Height <= 0 {
		sb.WriteString(agentTxGuardCardForTheme(guard, agentTxGuardCardWidth(0), state.Theme) + "\n")
		return
	}
	avail := layout.ConversationHeight
	if avail < 0 {
		avail = 0
	}
	card := agentTxGuardCardForTheme(guard, agentTxGuardCardWidth(state.Width), state.Theme)
	placed := lipgloss.Place(state.Width, avail, lipgloss.Center, lipgloss.Center, card)
	lines := strings.Split(placed, "\n")
	if len(lines) > avail {
		lines = lines[:avail]
	}
	for len(lines) < avail {
		lines = append(lines, strings.Repeat(" ", state.Width))
	}
	for _, line := range lines {
		sb.WriteString(line + "\n")
	}
}

// liveAgentTxGuardLines renders the pending-transaction warning in
// output-first mode.
func liveAgentTxGuardLines(s State, layout Layout) []string {
	if s.AgentTxGuard == nil {
		return nil
	}
	card := agentTxGuardCardForTheme(s.AgentTxGuard, agentTxGuardCardWidth(displayWidth(s, layout)), s.Theme)
	lines := splitLines(card)
	if limit := liveRows(s); limit > 0 && len(lines) > limit {
		lines = lines[:limit]
	}
	return lines
}

// SetAgentTxGuardHooks installs the pending transaction provider, resolver,
// and /new reset seam. Nil clears the guard.
func (p *Program) SetAgentTxGuardHooks(hooks AgentTxGuardHooks) {
	p.agentTxGuard = hooks
}

// SetAgentTxRunStartHandler installs the per-run auto-policy evaluator. The
// returned label is published in the run/footer status; an empty label leaves
// the status unchanged.
func (p *Program) SetAgentTxRunStartHandler(handler func(workspace.IntentContract, string) string) {
	p.onAgentTxRunStart = handler
}

// openAgentTxGuard asks the host for a pending transaction and opens the
// warning when one has staged changes. It returns true when the caller must
// defer its work until the human answers.
func (p *Program) openAgentTxGuard() bool {
	if p.agentTxGuard.Pending == nil {
		return false
	}
	info, ok := p.agentTxGuard.Pending()
	if !ok || strings.TrimSpace(info.TxID) == "" {
		return false
	}
	p.state.Apply(AgentTxGuardOpened{TxID: info.TxID, ChangedFiles: info.ChangedFiles})
	return true
}

func (p *Program) handleAgentTxGuardKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k", "shift+tab", "left", "h":
		p.state.Apply(AgentTxGuardMoved{Delta: -1})
		return p, nil
	case "down", "j", "tab", "right", "l":
		p.state.Apply(AgentTxGuardMoved{Delta: 1})
		return p, nil
	case "enter":
		guard := p.state.AgentTxGuard
		if guard == nil {
			return p, nil
		}
		return p.resolveAgentTxGuard(guard.SelectedAction())
	case "c", "C":
		return p.resolveAgentTxGuard(AgentTxGuardCommit)
	case "a", "A":
		return p.resolveAgentTxGuard(AgentTxGuardAbort)
	case "d", "D":
		return p.resolveAgentTxGuard(AgentTxGuardDetach)
	case "esc", "ctrl+c", "q":
		p.state.Apply(AgentTxGuardClosed{})
		p.pendingTxContinuation = nil
		p.state.Apply(Notice{Text: "agent-tx transaction left pending; request canceled"})
		return p, nil
	}
	return p, nil
}

func (p *Program) resolveAgentTxGuard(action string) (tea.Model, tea.Cmd) {
	guard := p.state.AgentTxGuard
	if guard == nil {
		return p, nil
	}
	if p.agentTxGuard.Resolve == nil {
		p.state.Apply(AgentTxGuardNoticed{Text: "agent-tx transaction control is unavailable in this session"})
		return p, nil
	}
	notice, err := p.agentTxGuard.Resolve(guard.TxID, action)
	if err != nil {
		p.state.Apply(AgentTxGuardNoticed{Text: err.Error()})
		return p, nil
	}
	p.state.Apply(AgentTxGuardClosed{})
	continuation := p.pendingTxContinuation
	p.pendingTxContinuation = nil
	if strings.TrimSpace(notice) != "" {
		p.publish(Notice{Text: notice})
	}
	if continuation != nil {
		return p, continuation()
	}
	return p, nil
}
