package main

import (
	"fmt"
	"strings"
	"sync"

	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/control/autonomy"
	"github.com/PizenLabs/ohgo/internal/security"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// adaptiveMode maps the invocation flag to the starting policy.
func adaptiveMode(adaptive bool) autonomy.Mode {
	if adaptive {
		return autonomy.Adaptive
	}
	return autonomy.Manual
}

// autonomyPolicy is the session's mutable autonomy mode.
//
// It is shared by the security gate and both interfaces, so a runtime toggle
// changes the next decision without rebuilding the gate (which would drop its
// one-shot grants). It owns policy only: execution authority stays with the
// workspace gate.
type autonomyPolicy struct {
	mu   sync.RWMutex
	mode autonomy.Mode
}

// newAutonomyPolicy returns a policy in the given mode.
func newAutonomyPolicy(mode autonomy.Mode) *autonomyPolicy {
	if !mode.Valid() {
		mode = autonomy.Manual
	}
	return &autonomyPolicy{mode: mode}
}

// Mode reports the policy in force.
func (p *autonomyPolicy) Mode() autonomy.Mode {
	if p == nil {
		return autonomy.Manual
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.mode
}

// Set changes the policy. An invalid value is refused at the parse boundary,
// never stored.
func (p *autonomyPolicy) Set(mode autonomy.Mode) {
	if p == nil || !mode.Valid() {
		return
	}
	p.mu.Lock()
	p.mode = mode
	p.mu.Unlock()
}

// installAutonomy wires the runtime policy toggle and the ledger inspection
// surface into the full-screen program.
//
// The hooks are read-only except for the explicit human toggle: no model-facing
// path can call them, and a candidate is never applied here.
func installAutonomy(program *tui.Program, opts options) {
	program.SetAutonomyHooks(tui.AutonomyHooks{
		Mode: func() string { return string(opts.security.AutonomyMode()) },
		SetMode: func(name string) (string, error) {
			mode, ok := autonomy.ParseMode(name)
			if !ok {
				return "", fmt.Errorf("unknown mode %q: use manual or adaptive", name)
			}
			opts.security.SetAutonomyMode(mode)
			return string(mode), nil
		},
		Records: func(taskID string, all bool, limit int) ([]tui.ActionRecord, error) {
			return ledgerRows(opts.security, taskID, all, limit)
		},
		TaskID: func() string {
			if opts.security == nil {
				return ""
			}
			return opts.security.CurrentTaskID()
		},
		Candidates: func() ([]tui.PolicyCandidate, error) { return policyCandidates(opts.security) },
		Learning:   func() (string, bool) { return learningCheckpoint(opts.security) },
		Gym: func() *tui.GymPrompt {
			prompt := opts.security.TakeHumanLearningPrompt()
			if prompt == nil {
				return nil
			}
			out := &tui.GymPrompt{ID: prompt.ID, Question: prompt.Question, Detail: prompt.Detail}
			for _, choice := range prompt.Choices {
				out.Choices = append(out.Choices, tui.GymChoice{ID: choice.ID, Label: choice.Label})
			}
			return out
		},
		GymAnswer: func(id, choice string) {
			opts.security.AnswerHumanLearning(id, choice)
		},
		Health: func() string { return ledgerHealthNote(opts.security) },
	})
}

// ledgerRows projects the most recent actions for the activity surface.
//
// The durable ledger records a decision before execution and a result at the
// turn boundary. The human view is one row per action, so both stages are
// joined by action id: showing them as two rows made a single execution look
// like two events and hid the outcome that belongs to the decision.
func ledgerRows(gate *securityGate, taskID string, all bool, limit int) ([]tui.ActionRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	// Two records per action in the common case; the read is bounded by the
	// store's own retention bound as well.
	records, err := readLedgerFor(gate, taskID, all, limit*2)
	if err != nil {
		return nil, err
	}
	type aggregate struct {
		decision *ledger.Record
		result   *ledger.Record
	}
	order := make([]string, 0, len(records))
	byID := make(map[string]*aggregate, len(records))
	for i := range records {
		r := records[i]
		id := r.ActionID
		if id == "" {
			// An action without an id cannot be joined; keep it visible as its
			// own row rather than silently dropping it.
			id = fmt.Sprintf("record-%d", i)
		}
		agg, ok := byID[id]
		if !ok {
			agg = &aggregate{}
			byID[id] = agg
			order = append(order, id)
		}
		copied := r
		if r.Stage == ledger.StageDecision {
			// The loop evaluates twice for an approved action: the decision
			// that owed a prompt, then the confirmation satisfied by the new
			// grant ("AUTO" by rule "grant"). The human-facing fact is the
			// first decision; keeping the confirmation would make every
			// approved action look automatic.
			if agg.decision == nil {
				agg.decision = &copied
			}
		} else {
			agg.result = &copied
		}
	}

	out := make([]tui.ActionRecord, 0, len(order))
	for _, id := range order {
		agg := byID[id]
		base := agg.decision
		if base == nil {
			base = agg.result
		}
		if base == nil {
			continue
		}
		row := tui.ActionRecord{
			At:       base.Timestamp.Local().Format("15:04:05"),
			Tool:     base.Tool,
			Class:    base.ActionClass,
			Risk:     base.Risk,
			Scope:    base.Scope,
			Outcome:  base.PolicyOutcome,
			Autonomy: base.Autonomy,
			Detail:   ledgerDetail(*base),
		}
		if agg.result != nil {
			row.Verified = agg.result.Verified
			row.Failed = agg.result.Failed
			row.Files = len(agg.result.Files)
			// The result stage carries the outcome that actually applied: a
			// human refusal or an approval that no longer matched is recorded
			// there as DENY even though the pre-execution decision was APPROVE.
			// A successful grant confirmation is AUTO, which would erase the
			// prompt the human actually answered, so only a denial replaces a
			// decision outcome.
			switch {
			case agg.result.PolicyOutcome == string(security.OutcomeDeny):
				row.Outcome = agg.result.PolicyOutcome
			case row.Outcome == "":
				row.Outcome = agg.result.PolicyOutcome
			}
			if row.Detail == "" && len(agg.result.Files) > 0 {
				row.Detail = strings.Join(agg.result.Files, ", ")
			}
		}
		out = append(out, row)
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

// ledgerHealthNote renders a telemetry failure for the activity surface.
//
// An empty result means the ledger is healthy: a quiet audit trail is the
// normal state, so a successful write never becomes chrome.
func ledgerHealthNote(gate *securityGate) string {
	path, writes, failures, last := gate.LedgerHealth()
	if failures == 0 {
		return ""
	}
	note := fmt.Sprintf("ledger: %d write failure(s) after %d successful record(s)", failures, writes)
	if path != "" {
		note += " (" + path + ")"
	}
	if last != "" {
		note += ": " + last
	}
	return note
}

// policyCandidates derives review candidates from the ledger.
func policyCandidates(gate *securityGate) ([]tui.PolicyCandidate, error) {
	records, err := readLedger(gate, ledger.MaxRecords)
	if err != nil {
		return nil, err
	}
	candidates := autonomy.Candidates(observationsFrom(records))
	out := make([]tui.PolicyCandidate, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, tui.PolicyCandidate{
			Tool:      c.Tool,
			Class:     string(c.Class),
			Approvals: c.Approvals,
			Failures:  c.Failures,
			Recommend: c.Recommend,
		})
	}
	return out, nil
}

// learningCheckpoint reports a non-blocking reflection for the current task.
//
// It is derived from the ledger only: counts of decisions, denials, failures,
// and high-risk classes. It never changes authority or completion, and a clean
// task returns false so no interruption appears.
func learningCheckpoint(gate *securityGate) (string, bool) {
	// Reflection is task-scoped. Without a task identity the ledger holds the
	// whole project, and reflecting on that would attribute an older task's
	// denials or failures to the work that just finished. Silence is the only
	// truthful answer when the boundary is unknown.
	taskID := gate.CurrentTaskID()
	if taskID == "" {
		return "", false
	}
	records, err := readLedger(gate, ledger.MaxRecords)
	if err != nil {
		return "", false
	}
	filtered := make([]ledger.Record, 0, len(records))
	for _, r := range records {
		if r.TaskID == taskID {
			filtered = append(filtered, r)
		}
	}
	reflection := autonomy.Reflect(observationsFrom(filtered))
	if !reflection.Value {
		return "", false
	}
	return reflection.Message(), true
}

// readLedger returns the most recent records, or an error when no store is
// installed. It never creates a ledger as a side effect of inspection.
func readLedger(gate *securityGate, limit int) ([]ledger.Record, error) {
	return readLedgerFor(gate, "", true, limit)
}

// readLedgerFor reads the activity source for one scope. A named task with
// all=false is filtered at the store, so the result is the current task's
// history rather than the tail of the project intersected by chance.
func readLedgerFor(gate *securityGate, taskID string, all bool, limit int) ([]ledger.Record, error) {
	store := gate.LedgerStore()
	if store == nil {
		return nil, fmt.Errorf("no action ledger for this session")
	}
	if !all && strings.TrimSpace(taskID) != "" {
		return store.ReadTask(taskID, limit)
	}
	return store.Read(limit)
}

// ledgerDetail renders the one line that explains an action.
func ledgerDetail(r ledger.Record) string {
	detail := r.Command
	if detail == "" {
		detail = r.Reason
	}
	if len(detail) > 160 {
		detail = detail[:157] + "..."
	}
	return detail
}

// observationsFrom joins decision records with their result outcome so a
// failure is attributed to the pattern that produced it.
//
// An approved action writes two decision records (the prompt and the grant
// confirmation). Only the first is a human observation; counting both would
// double every approval and every attributed failure, which would corrupt the
// candidate threshold and the reflection counts.
func observationsFrom(records []ledger.Record) []autonomy.Observation {
	failed := make(map[string]bool)
	for _, r := range records {
		if r.Stage == ledger.StageResult {
			failed[r.ActionID] = r.Failed
		}
	}
	out := make([]autonomy.Observation, 0, len(records))
	for _, r := range records {
		if r.Stage != ledger.StageDecision {
			continue
		}
		// The confirmation that consumes a just-created grant is evidence
		// that the approval succeeded, not a second human decision. Every
		// other record is a distinct observation, even if a caller reused an
		// action id.
		if r.PolicyRule == security.RuleGrant {
			continue
		}
		out = append(out, autonomy.Observation{
			Class:   autonomy.Class(r.ActionClass),
			Tool:    r.Tool,
			Risk:    security.Risk(r.Risk),
			Outcome: security.Outcome(r.PolicyOutcome),
			Failed:  failed[r.ActionID],
		})
	}
	return out
}
