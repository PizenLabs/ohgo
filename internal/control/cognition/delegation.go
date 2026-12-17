package cognition

import (
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// DelegationPhase is the parent-observed lifecycle of delegated engineering
// execution. NOT_LAUNCHED is the implicit zero state; every later phase is
// recorded only from an actual tool outcome, never from model prose.
type DelegationPhase string

// Delegation lifecycle phases.
const (
	DelegationNotLaunched     DelegationPhase = "NOT_LAUNCHED"
	DelegationLaunchRequested DelegationPhase = "LAUNCH_REQUESTED"
	DelegationLaunched        DelegationPhase = "LAUNCHED"
	DelegationExecuting       DelegationPhase = "EXECUTING"
	DelegationCompleted       DelegationPhase = "COMPLETED"
	DelegationFailed          DelegationPhase = "FAILED"
	DelegationBlocked         DelegationPhase = "BLOCKED"
)

// DelegationRecord is the durable parent-side state of the delegated child.
// Launched is independent of Completed so a child that starts and fails is
// still observed as launched, and a background spawn is not mistaken for a
// completed child.
type DelegationRecord struct {
	Phase            DelegationPhase   `json:"phase,omitempty"`
	Launched         bool              `json:"launched,omitempty"`
	Completed        bool              `json:"completed,omitempty"`
	ProviderFailure  string            `json:"providerFailure,omitempty"`
	Reason           string            `json:"reason,omitempty"`
	StructuredResult bool              `json:"structuredResult,omitempty"`
	Mutated          bool              `json:"mutated,omitempty"`
	Verified         bool              `json:"verified,omitempty"`
	Seq              int               `json:"seq,omitempty"`
	History          []DelegationPhase `json:"history,omitempty"`
}

// DelegationLifecycle returns the current delegation phase. An unrecorded
// state is NOT_LAUNCHED.
func DelegationLifecycle(evidence *EvidenceState) DelegationPhase {
	if evidence == nil || evidence.Delegation.Phase == "" {
		return DelegationNotLaunched
	}
	return evidence.Delegation.Phase
}

// DelegationHistory returns a copy of the recorded phase sequence, for audit
// and contract tests.
func DelegationHistory(evidence *EvidenceState) []DelegationPhase {
	if evidence == nil {
		return nil
	}
	return append([]DelegationPhase(nil), evidence.Delegation.History...)
}

func delegationTransitionAllowed(from, to DelegationPhase) bool {
	if from == "" {
		from = DelegationNotLaunched
	}
	switch from {
	case DelegationNotLaunched:
		return to == DelegationLaunchRequested
	case DelegationLaunchRequested:
		return to == DelegationLaunched || to == DelegationFailed
	case DelegationLaunched:
		return to == DelegationExecuting || to == DelegationFailed
	case DelegationExecuting:
		return to == DelegationCompleted || to == DelegationFailed || to == DelegationBlocked
	case DelegationCompleted, DelegationFailed, DelegationBlocked:
		// A new delegation attempt starts a fresh launch request while keeping
		// the prior history visible.
		return to == DelegationLaunchRequested
	}
	return false
}

// transitionDelegation advances the lifecycle only along a truthful edge. An
// invalid edge is ignored rather than fabricating a state the runtime did not
// observe.
func (s *EvidenceState) transitionDelegation(to DelegationPhase, seq int) bool {
	if s == nil {
		return false
	}
	d := &s.Delegation
	if len(d.History) == 0 {
		d.History = []DelegationPhase{DelegationNotLaunched}
	}
	from := d.Phase
	if from == "" {
		from = DelegationNotLaunched
	}
	if from == to {
		d.Seq = seq
		return false
	}
	if !delegationTransitionAllowed(from, to) {
		return false
	}
	if to == DelegationLaunchRequested && (from == DelegationCompleted || from == DelegationFailed || from == DelegationBlocked) {
		// Starting another child attempt clears the previous terminal verdict;
		// the history retains what happened before.
		d.Completed = false
		d.ProviderFailure = ""
		d.Reason = ""
		d.StructuredResult = false
		d.Mutated = false
		d.Verified = false
	}
	d.Phase = to
	d.Seq = seq
	if to == DelegationLaunched {
		d.Launched = true
	}
	if to == DelegationCompleted {
		d.Completed = true
		d.Reason = ""
		d.ProviderFailure = ""
	}
	d.History = append(d.History, to)
	return true
}

// startDelegationAttempt records the launch request and actual process start.
func (s *EvidenceState) startDelegationLaunch(seq int) {
	// If a prior attempt is terminal, begin a new chain; otherwise continue.
	switch s.Delegation.Phase {
	case "", DelegationNotLaunched, DelegationCompleted, DelegationFailed, DelegationBlocked:
		s.transitionDelegation(DelegationLaunchRequested, seq)
	}
}

// parseDelegatedResult extracts the structured result a delegated child wrote
// into the tool details through the shared contract decoder.
func parseDelegatedResult(details map[string]any) (contract.DelegatedResult, bool) {
	return contract.DelegatedResultFromDetails(details)
}

// delegatedCommand returns the shell command for a bash/check/verify/wait
// outcome, preferring the tool's recorded command over model arguments.
func delegatedCommand(outcome agent.ToolOutcome, details map[string]any) string {
	if command := detailString(details, "command"); command != "" {
		return command
	}
	return argString(outcome.Args, "command")
}

// recordRefusedDelegation records a delegation proposal the control plane
// refused before a process started: LAUNCH_REQUESTED → FAILED with Launched
// false, so the projector still truthfully says the child was not launched.
func (s *EvidenceState) recordRefusedDelegation(outcome agent.ToolOutcome, seq int) {
	command := argString(outcome.Args, "command")
	if command == "" || !contract.DelegationCommand(command) {
		return
	}
	s.startDelegationLaunch(seq)
	s.transitionDelegation(DelegationLaunchRequested, seq)
	s.Delegation.Reason = bound("delegation launch refused: "+outcome.Result.Text, 240)
	s.transitionDelegation(DelegationFailed, seq)
}

// recordDelegationOutcome folds one delegation command or background-job wait
// outcome into the lifecycle and evidence ledger. It returns whether new
// evidence was recorded.
func (s *EvidenceState) recordDelegationOutcome(outcome agent.ToolOutcome, details map[string]any, seq int) bool {
	if s == nil {
		return false
	}
	tool := outcome.ToolName
	switch tool {
	case "bash", "check", "verify", "wait":
	default:
		return false
	}
	command := delegatedCommand(outcome, details)
	if command == "" || !contract.DelegationCommand(command) {
		return false
	}
	if tool == "wait" {
		return s.recordWaitDelegation(outcome, command, details, seq)
	}

	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	structured, hasStructured := parseDelegatedResult(details)
	providerReason := ""
	if hasStructured && structured.ProviderFailure {
		providerReason = structured.ProviderFailureReason
		if providerReason == "" {
			providerReason = "provider unavailable"
		}
	}
	if providerReason == "" {
		providerReason = contract.ProviderFailureReason(outcome.Result.Text)
	}

	s.startDelegationLaunch(seq)
	if providerReason == "" && !outcome.Result.Executes {
		// The shell never started a child process: launch failure.
		s.transitionDelegation(DelegationFailed, seq)
		s.Delegation.Reason = bound("delegation launch failed: "+firstLine(outcome.Result.Text), 240)
		return s.upsertDelegationItem(outcome, command, seq, text, false, "", hasStructured, structured)
	}

	s.transitionDelegation(DelegationLaunched, seq)
	backgrounded := argBoolValue(outcome.Args, "background") ||
		(outcome.Result.Executes && !outcome.Result.Finished)
	if backgrounded && !hasStructured {
		// A detached launch returns before the child finishes. It is launched,
		// not completed; only a later wait outcome can report the result.
		s.Delegation.Reason = "delegated child launched in background; result not yet observed"
		changed := s.upsertDelegationItem(outcome, command, seq, text, false, "", false, structured)
		return changed
	}

	// A blocking launch ran the child through execution to its terminal state.
	s.transitionDelegation(DelegationExecuting, seq)
	switch {
	case providerReason != "":
		s.Delegation.ProviderFailure = providerReason
		s.Delegation.Reason = bound("delegated child blocked by provider failure: "+providerReason, 240)
		s.transitionDelegation(DelegationBlocked, seq)
	case hasStructured:
		s.Delegation.StructuredResult = true
		s.Delegation.Mutated = structured.Mutated
		s.Delegation.Verified = structured.Verified
		if !structured.OK || !strings.EqualFold(structured.State, string(runStateCompleted)) ||
			(structured.Mutated && !structured.Verified) {
			reason := strings.TrimSpace(structured.Reason)
			if structured.Mutated && !structured.Verified {
				reason = "child reported a change without successful verification"
			}
			if reason == "" {
				reason = structured.State
			}
			if reason == "" {
				reason = "child did not report completion"
			}
			s.Delegation.Reason = bound("delegated child finished without completion: "+reason, 240)
			s.transitionDelegation(DelegationFailed, seq)
		} else if outcome.Result.IsError {
			s.Delegation.Reason = bound("delegated child reported completion but exited failed", 240)
			s.transitionDelegation(DelegationFailed, seq)
		} else {
			s.transitionDelegation(DelegationCompleted, seq)
			return s.upsertDelegationItem(outcome, command, seq, text, true, "", true, structured)
		}
	case outcome.Result.IsError:
		s.Delegation.Reason = bound("delegated child command failed: "+firstLine(outcome.Result.Text), 240)
		s.transitionDelegation(DelegationFailed, seq)
	default:
		// A finished shell command with no structured result is not proof the
		// child completed its engineering objective.
		s.Delegation.Reason = "delegated child finished without structured completion evidence"
		s.transitionDelegation(DelegationFailed, seq)
	}
	changed := s.upsertDelegationItem(outcome, command, seq, text, false, providerReason, hasStructured, structured)
	if providerReason != "" && s.upsertDelegationProviderFailure(outcome, command, providerReason, seq, text) {
		changed = true
	}
	return changed
}

// recordWaitDelegation advances a detached delegation job. A still-running job
// becomes EXECUTING; a finished job moves to its terminal phase. Because a
// background spawn did not allocate the structured result channel, a
// successful finish without one still cannot complete.
func (s *EvidenceState) recordWaitDelegation(outcome agent.ToolOutcome, command string, details map[string]any, seq int) bool {
	text := bound(outcome.Result.Text, MaxEvidenceValueBytes)
	providerReason := contract.ProviderFailureReason(outcome.Result.Text)
	done := detailBool(details, "done")
	if !done && !outcome.Result.Finished {
		if s.Delegation.Phase == DelegationLaunched {
			s.transitionDelegation(DelegationExecuting, seq)
		}
		s.Delegation.Reason = "delegated child still executing"
		return s.upsertDelegationItem(outcome, command, seq, text, false, "", false, contract.DelegatedResult{})
	}
	phase := s.Delegation.Phase
	if providerReason == "" && !outcome.Result.IsError && s.Delegation.Phase == DelegationLaunched {
		// The child finished cleanly after a detached launch, but no
		// structured completion evidence exists for this attempt.
		s.Delegation.Reason = "delegated child finished without structured completion evidence"
		s.transitionDelegation(DelegationFailed, seq)
	} else if providerReason != "" {
		s.Delegation.ProviderFailure = providerReason
		s.Delegation.Reason = bound("delegated child blocked by provider failure: "+providerReason, 240)
		if phase == DelegationLaunched {
			s.transitionDelegation(DelegationExecuting, seq)
		}
		s.transitionDelegation(DelegationBlocked, seq)
	} else if outcome.Result.IsError {
		s.Delegation.Reason = bound("delegated child command failed: "+firstLine(outcome.Result.Text), 240)
		// A detached job whose first terminal observation is a failure is the
		// LAUNCHED → FAILED edge; an already-executing job is EXECUTING → FAILED.
		s.transitionDelegation(DelegationFailed, seq)
	} else {
		s.Delegation.Reason = "delegated child finished without structured completion evidence"
		s.transitionDelegation(DelegationFailed, seq)
	}
	changed := s.upsertDelegationItem(outcome, command, seq, text, false, providerReason, false, contract.DelegatedResult{})
	if providerReason != "" && s.upsertDelegationProviderFailure(outcome, command, providerReason, seq, text) {
		changed = true
	}
	return changed
}

// runStateCompleted is the delegated result state string for a completed child.
// It lives here rather than importing cmd/ohgo: the contract between parent and
// child is the JSON state name.
const runStateCompleted = "COMPLETED"

func (s *EvidenceState) upsertDelegationItem(outcome agent.ToolOutcome, command string, seq int, text string, completed bool, providerReason string, structured bool, result contract.DelegatedResult) bool {
	phase := string(s.Delegation.Phase)
	summary := fmt.Sprintf("delegated execution %s: $ %s", phase, bound(command, 120))
	if providerReason != "" {
		summary += " (provider failure: " + providerReason + ")"
	}
	if structured && result.OK && runtimeString(result.State) == runStateCompleted {
		summary += fmt.Sprintf(" (child completed; mutated=%t verified=%t)", result.Mutated, result.Verified)
	}
	idKey := command
	if outcome.ToolName != "bash" {
		idKey = outcome.ToolName + ":" + command
	}
	return s.upsert(EvidenceItem{
		ID:         "delegation:" + digest(idKey),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound(summary, MaxEvidenceSummaryBytes),
		Value:      text,
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        seq,
		Executed:   completed || s.Delegation.Launched,
	})
}

func runtimeString(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

func (s *EvidenceState) upsertDelegationProviderFailure(outcome agent.ToolOutcome, command, reason string, seq int, text string) bool {
	return s.upsert(EvidenceItem{
		ID:         "provider-failure:" + digest(command+"\x00"+reason),
		Status:     StatusKnown,
		Retention:  RetentionExact,
		Provenance: ProvenanceDiagnostic,
		Summary:    bound("delegated provider failure: "+reason, MaxEvidenceSummaryBytes),
		Value:      bound(text, MaxEvidenceValueBytes),
		Digest:     digest(text),
		Source:     Source{Tool: outcome.ToolName, CallID: outcome.CallID},
		Seq:        seq,
		Executed:   true,
	})
}

// argBoolValue reads a boolean tool argument without treating a malformed
// value as true.
func argBoolValue(args map[string]any, key string) bool {
	if args == nil {
		return false
	}
	value, ok := args[key].(bool)
	return ok && value
}

// delegationObserved reports whether an accepted observation actually started
// the delegated child. A request, refusal, or planned launch is not observed;
// a started child that later failed is.
func delegationObserved(evidence *EvidenceState) bool {
	if evidence == nil {
		return false
	}
	if evidence.Delegation.Phase != "" {
		return evidence.Delegation.Launched
	}
	// Legacy checkpoints predating the explicit record: retain the old marker
	// scan so a resumed task keeps its observed delegation.
	for _, item := range evidence.Items {
		if strings.HasPrefix(item.ID, "delegation:") && item.Status == StatusKnown {
			return true
		}
	}
	return false
}

// delegationCompleted reports whether the child returned a truthful completed
// verdict, not merely that it was launched.
func delegationCompleted(evidence *EvidenceState) bool {
	if evidence == nil {
		return false
	}
	return evidence.Delegation.Phase == DelegationCompleted && evidence.Delegation.Completed
}

// providerFailureBlocker reports a recorded delegated provider failure that
// makes further parent actions unable to advance the task.
func providerFailureBlocker(evidence *EvidenceState) string {
	if evidence == nil {
		return ""
	}
	if evidence.Delegation.ProviderFailure != "" {
		return "delegated provider failure: " + evidence.Delegation.ProviderFailure
	}
	for _, item := range evidence.Items {
		if strings.HasPrefix(item.ID, "provider-failure:") && item.Status == StatusKnown {
			return item.Summary
		}
	}
	return ""
}
