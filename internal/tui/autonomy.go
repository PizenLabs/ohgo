package tui

import (
	"fmt"
	"strconv"
	"strings"
)

// ActionRecord is one action projected for the human activity surface.
//
// It is a view, not a decision: the program renders it and never derives
// authority, eligibility, or completion from it. The producer joins the
// ledger's decision and result stages, so one row is one action rather than
// one internal write.
type ActionRecord struct {
	// At is the preformatted local time, empty when unknown.
	At string
	// Tool is the capability's name.
	Tool string
	// Class, Risk, Scope, and Outcome are the runtime's own vocabulary.
	Class   string
	Risk    string
	Scope   string
	Outcome string
	// Autonomy is the policy mode that decided whether a prompt was owed.
	Autonomy string
	// Verified reports a verification check, not an inference.
	Verified bool
	// Failed reports that execution produced an error result.
	Failed bool
	// Files is how many paths the action touched.
	Files int
	// Detail is the command or policy reason, already bounded by the producer.
	Detail string
}

// PolicyCandidate is one pattern the ledger suggests could be automated.
//
// It is advisory: the program only displays it. Promoting a candidate requires
// a reviewed policy change, never a click that grants authority.
type PolicyCandidate struct {
	Tool      string
	Class     string
	Approvals int
	Failures  int
	Recommend string
}

// AutonomyHooks expose the autonomy policy and the action ledger to the UI.
//
// Every field is nil-safe: a program built without them reports the feature
// unavailable rather than inventing a default.
type AutonomyHooks struct {
	// Mode reports the active autonomy policy ("manual" or "adaptive").
	Mode func() string
	// SetMode changes the policy and returns the mode now in force. It never
	// changes execution authority.
	SetMode func(name string) (string, error)
	// Records returns the most recent ledger rows, newest last. all=false
	// restricts the read to taskID so /activity answers for the current task;
	// an empty taskID means no task is active and the project history is all
	// that exists.
	Records func(taskID string, all bool, limit int) ([]ActionRecord, error)
	// TaskID reports the active task identity, or "" when no task is active.
	TaskID func() string
	// Candidates derives review candidates from the ledger.
	Candidates func() ([]PolicyCandidate, error)
	// Learning reports a non-blocking reflection for the current task, or
	// false when the task exercised no consequential judgment.
	Learning func() (string, bool)
	// Health reports a ledger write failure as one diagnosable line. Empty
	// means the audit trail is healthy; a successful write is not chrome.
	Health func() string
	// Gym returns one post-task learning question, or nil when the human's
	// decisions produced no meaningful learning opportunity. It is called
	// after the task has already reached its terminal transition.
	Gym func() *GymPrompt
	// GymAnswer records the human's reflection. It never changes authority or
	// execution policy.
	GymAnswer func(id, choice string)
}

// SetAutonomyHooks installs the autonomy and ledger inspection surface.
func (p *Program) SetAutonomyHooks(hooks AutonomyHooks) { p.autonomy = hooks }

// autonomyCommand handles /autonomy [manual|adaptive|candidates].
//
// It is a policy surface, not an authority surface: it cannot move the
// workspace, grant a capability, or promote a candidate.
func (p *Program) autonomyCommand(args []string) {
	action := "status"
	if len(args) > 0 {
		action = strings.ToLower(args[0])
	}
	switch action {
	case "status":
		mode := "manual"
		if p.autonomy.Mode != nil {
			mode = p.autonomy.Mode()
		}
		p.state.Apply(Notice{Text: FormatAutonomyStatus(mode)})
	case "candidates":
		if p.autonomy.Candidates == nil {
			p.state.Apply(Notice{Text: "policy candidates are unavailable in this session"})
			return
		}
		candidates, err := p.autonomy.Candidates()
		if err != nil {
			p.state.Apply(Notice{Text: "policy candidates: " + err.Error()})
			return
		}
		p.state.Apply(Notice{Text: FormatPolicyCandidates(candidates)})
	default:
		// The host owns the mode vocabulary; the UI asks and reports.
		p.applyAutonomyMode(action)
	}
}

// applyAutonomyMode asks the host to change the policy and reports the result.
func (p *Program) applyAutonomyMode(name string) {
	if p.autonomy.SetMode == nil {
		p.state.Apply(Notice{Text: "autonomy control is unavailable in this session"})
		return
	}
	mode, err := p.autonomy.SetMode(name)
	if err != nil {
		p.state.Apply(Notice{Text: "autonomy: " + err.Error()})
		return
	}
	p.state.Apply(AutonomyUpdated{Mode: mode})
	if view := p.state.SettingsModal; view != nil {
		view.Autonomy = normalizeAutonomyLabel(mode)
	}
	p.state.Apply(Notice{Text: "autonomy: " + mode})
}

// toggleAutonomy flips MANUAL and ADAPTIVE. It is the Shift+Tab action and is
// also available from settings; it never changes authority.
func (p *Program) toggleAutonomy() {
	if p.autonomy.Mode == nil || p.autonomy.SetMode == nil {
		p.state.Apply(Notice{Text: "autonomy control is unavailable in this session"})
		return
	}
	next := "adaptive"
	if strings.EqualFold(p.autonomy.Mode(), "adaptive") {
		next = "manual"
	}
	p.applyAutonomyMode(next)
}

// PublishAutonomy records the policy in force for chrome (status bar and
// settings snapshot) without touching the transcript. Safe before Run.
func (p *Program) PublishAutonomy(mode string) {
	if p == nil {
		return
	}
	normalized := normalizeAutonomyLabel(mode)
	if p.started.Load() {
		p.publish(AutonomyUpdated{Mode: normalized})
		return
	}
	p.state.Apply(AutonomyUpdated{Mode: normalized})
}

// learningCommand handles the hidden /learn compatibility alias.
//
// Learning is automatic and non-blocking after a task reaches its terminal
// transition. This diagnostic path only repeats that reflection on demand; it
// is never a gate and normal operation never requires it.
func (p *Program) learningCommand() {
	if p.autonomy.Learning == nil {
		p.state.Apply(Notice{Text: "learning checkpoints are unavailable in this session"})
		return
	}
	text, ok := p.autonomy.Learning()
	if !ok {
		p.state.Apply(Notice{Text: "no meaningful learning checkpoint for this task"})
		return
	}
	p.state.Apply(Notice{Text: text})
}

// activityCommand handles /activity [n].
//
// Activity answers "what did Ohgo actually do?" It is a read-only audit
// surface, not a configuration surface and not a conversation surface: it is
// shown on demand and never streamed into the transcript.
func (p *Program) activityCommand(args []string) {
	limit := 20
	all := false
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case "all", "--all":
			all = true
			continue
		}
		n, err := strconv.Atoi(arg)
		if err != nil || n <= 0 {
			p.state.Apply(Notice{Text: "usage: /activity [n] [--all] (current task by default)"})
			return
		}
		if n > 200 {
			n = 200
		}
		limit = n
	}
	if p.autonomy.Records == nil {
		p.state.Apply(Notice{Text: "the activity record is unavailable in this session"})
		return
	}
	taskID := ""
	if !all && p.autonomy.TaskID != nil {
		taskID = strings.TrimSpace(p.autonomy.TaskID())
	}
	records, err := p.autonomy.Records(taskID, all, limit)
	if err != nil {
		p.state.Apply(Notice{Text: "activity: " + err.Error()})
		return
	}
	scope := "project"
	if taskID != "" {
		scope = "current task"
	}
	report := FormatActivityReportScoped(records, scope)
	if p.autonomy.Health != nil {
		if note := p.autonomy.Health(); note != "" {
			report += "\n" + note
		}
	}
	p.state.Apply(Notice{Text: report})
}

// ledgerCommand is the hidden compatibility alias for /activity.
func (p *Program) ledgerCommand(args []string) { p.activityCommand(args) }

// FormatAutonomyStatus renders the policy status shared by both interfaces.
func FormatAutonomyStatus(mode string) string {
	if mode == "" {
		mode = "manual"
	}
	return "autonomy: " + mode + "\n" +
		"authority is unchanged; /permissions still owns ASK, FUZZ, and BUILD.\n" +
		"adaptive automates eligible local checks and bounded workspace writes; " +
		"destructive, network, credential, and opaque actions still ask."
}

// FormatPolicyCandidates renders the advisory candidate report.
func FormatPolicyCandidates(candidates []PolicyCandidate) string {
	if len(candidates) == 0 {
		return "no policy candidates yet: the ledger needs repeated clean observations"
	}
	var sb strings.Builder
	sb.WriteString("policy candidates (advisory, never authority):")
	for _, c := range candidates {
		fmt.Fprintf(&sb, "\n  %s · %s · %d approved · %d failed\n    %s",
			c.Tool, c.Class, c.Approvals, c.Failures, c.Recommend)
	}
	return sb.String()
}

// FormatActivityReport renders recent actions for the read-only activity
// surface.
//
// One row is one action: time, tool, class, scope, outcome, the autonomy mode
// that decided the prompt, and the observed verification result. Internal
// lifecycle stages are not part of the human vocabulary.
func FormatActivityReport(records []ActionRecord) string {
	return FormatActivityReportScoped(records, "project")
}

// FormatActivityReportScoped renders the same bounded rows with the scope the
// caller actually read. The scope is part of the answer: "no actions" for the
// current task is not the same fact as an empty project history.
func FormatActivityReportScoped(records []ActionRecord, scope string) string {
	if scope == "" {
		scope = "project"
	}
	if len(records) == 0 {
		if scope == "current task" {
			return "no actions recorded for the current task yet"
		}
		return "no actions recorded yet: no tool call has been decided or executed in this project"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "activity (%s, last %d actions):", scope, len(records))
	for _, r := range records {
		sb.WriteString("\n  ")
		if r.At != "" {
			sb.WriteString(r.At)
			sb.WriteString("  ")
		}
		sb.WriteString(r.Tool)
		for _, field := range []string{r.Class, r.Risk, r.Outcome} {
			if field == "" {
				continue
			}
			sb.WriteString(" · ")
			sb.WriteString(field)
		}
		if r.Scope != "" {
			sb.WriteString(" · ")
			sb.WriteString(r.Scope)
		}
		sb.WriteString("  ")
		switch {
		case r.Failed:
			sb.WriteString("failed")
		case strings.EqualFold(strings.TrimSpace(r.Outcome), "GUARDED"):
			// A guarded call never ran. Reporting it as "executed" would
			// claim an action the workspace held back.
			sb.WriteString("guarded")
		case r.Verified:
			sb.WriteString("verified")
		default:
			sb.WriteString("executed")
		}
		if r.Files > 0 {
			fmt.Fprintf(&sb, " · %d file(s)", r.Files)
		}
		if r.Autonomy != "" {
			sb.WriteString(" · ")
			sb.WriteString(r.Autonomy)
		}
		if r.Detail != "" {
			sb.WriteString("\n    ")
			sb.WriteString(r.Detail)
		}
	}
	return sb.String()
}

// FormatLedgerReport is the hidden alias kept for callers that still use the
// former name. The surface is activity; the durable store remains the ledger.
func FormatLedgerReport(records []ActionRecord) string { return FormatActivityReport(records) }
