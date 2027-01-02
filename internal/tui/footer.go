package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// The footer glyphs are the terminal markers every settled turn carries. One
// glyph column names the state without colour, so the footer survives a
// monochrome terminal and a screenshot.
//
// Review uses U+25B2 BLACK UP-POINTING TRIANGLE, never U+26A0 WARNING SIGN.
// U+26A0 carries the Unicode Emoji property, so fontconfig on many Linux
// desktops resolves it to the colour-emoji font and a terminal that cannot
// draw colour glyphs shows a blank cell. U+25B2 is text-only like the rest of
// the status vocabulary (U+2713, U+2717, U+25CB, U+25CF).
const (
	footerVerifiedGlyph  = "✓"
	footerReviewGlyph    = "▲"
	footerCancelledGlyph = "○"

	footerCancelledLabel = "cancelled · turn interrupted by user"
)

// TurnFooterKind discriminates the one terminal status line a turn renders.
type TurnFooterKind string

const (
	// FooterVerified closes a turn whose post-turn verification passed with
	// no warnings and no unrecovered failure.
	FooterVerified TurnFooterKind = "verified"
	// FooterReview closes a turn that stopped at an evidence boundary. The
	// detail is the runtime's reason, never model prose.
	FooterReview TurnFooterKind = "review"
	// FooterCancelled closes a turn the user aborted.
	FooterCancelled TurnFooterKind = "cancelled"
)

// TurnFooter is the single terminal footer of a settled turn.
//
// A turn owns exactly one slot: the reducer renders either a review, a
// verified summary, or a cancellation, never two and never none. Detail is
// deterministic telemetry for a verified turn or the evidence reason for a
// review; it is never the model's closing sentence.
type TurnFooter struct {
	Kind   TurnFooterKind
	Detail string
	// Label overrides the default "verified" lemma on the clean footer. A
	// read-only ASK turn says "grounded" so the line does not imply a check or
	// runtime proof the authority never ran. Empty keeps "verified".
	Label string
	// Headline is the user-facing reason a review stopped. Detail remains the
	// technical evidence string for /task and the trace; the transcript never
	// prints it directly.
	Headline string
	// Progress is the bounded activity snapshot shown in a review handoff.
	Progress string
	// Next names the one or two recovery actions available to the user.
	Next string
	// PauseHandoff is the structured 3-tuple a review boundary emits: verified
	// artifacts, the missing-proof cause, and the minimal resume selector.
	// Empty for a non-review footer.
	PauseHandoff agent.PauseHandoff
	// Resolution classifies the settled outcome: RESOLVED, PARTIAL_WITH_GAPS,
	// or UNRESOLVED. Empty leaves the footer unchanged.
	Resolution string
	// AgentTx names the resolved per-run agent-tx boundary choice (for
	// example "agent-tx: off (single-file edit)") when the auto policy
	// evaluated this run. Empty leaves the footer unchanged.
	AgentTx string
	// PendingTx is the distinct pending shadow badge, e.g.
	// "tx pending (4 files, 4 typechanges)". It is separate from both the
	// run choice and a review verdict.
	PendingTx string
	// PendingTxID is the active transaction identifier paired with PendingTx.
	// It names the manual commit/abort commands; when only the count badge is
	// available the hint falls back safely.
	PendingTxID string
	// PendingTxIDs are all pending transaction ids (primary first). It lets
	// one unresolved transaction list stay actionable when multiple shadows
	// remain pending at turn end.
	PendingTxIDs []string
	// PendingTxForeign marks a pending shadow not owned by the current session.
	PendingTxForeign bool
}

// turnFacts is the bounded, observed evidence a verified footer may state.
//
// Only successful calls contribute change/read counts: a failed write changed
// nothing, and a refused call ran nothing. Call counts include every outcome,
// because the footer describes the turn's effort, not only its successes.
type turnFacts struct {
	calls   int
	changed []string
	read    []string
	checks  int
	// observations counts successful repository observation calls (read,
	// listing, search, structural, investigate) so a read-only/probe run does
	// not look idle merely because it read no file path directly.
	observations int
	// checkCalls counts check-shaped attempts, including failures. It is
	// progress evidence for a review; checks remains the verified count.
	checkCalls int
}

// collectTurnFacts folds a run's tool outcomes into footer telemetry.
func collectTurnFacts(turns []agent.Turn) turnFacts {
	var facts turnFacts
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			facts.calls++
			if outcome.Result.EnvelopeFragment != nil {
				// A staged fragment has not been applied: it is not a changed
				// file and not a check. The pause handoff reports the pending
				// fragment separately so a paused fragmented transaction is
				// not mistaken for applied work.
				continue
			}
			name := strings.ToLower(strings.TrimSpace(outcome.ToolName))
			if !outcome.Refused() {
				// A transaction receipt records real edits in the shadow even
				// when Mutates is false because the host is unchanged. Counting
				// only AffectedPaths made a six-file staged release report
				// "Edits: 0" in the boundary handoff.
				for _, change := range outcome.Result.StagedChanges {
					if path := strings.TrimSpace(change.Path); path != "" {
						facts.changed = appendUnique(facts.changed, path)
					}
				}
			}
			if name == "bash" {
				if outcome.Refused() {
					continue
				}
				// The edit journal attributes an opaque shell write to its
				// paths after the batch. The footer must count those changes:
				// a live run changed four files through shell/edits and the
				// footer reported only the one native edit.
				for _, path := range outcome.Result.AffectedPaths {
					if path = strings.TrimSpace(path); path != "" {
						facts.changed = appendUnique(facts.changed, path)
					}
				}
				command := footerStringArg(outcome.Args, "command")
				if command == "" {
					continue
				}
				if !isCheckCommand(command) {
					continue
				}
				facts.checkCalls++
				if outcome.Result.IsError {
					continue
				}
				facts.checks++
				continue
			}
			if name == "check" || name == "verify" {
				if !outcome.Refused() {
					facts.checkCalls++
				}
			}
			if outcome.Refused() || outcome.Result.IsError {
				continue
			}
			switch name {
			case "write", "edit", "delete":
				if path := footerPathArg(outcome.Args); path != "" {
					facts.changed = appendUnique(facts.changed, path)
				}
			case "read":
				facts.observations++
				if path := footerReadPath(outcome); path != "" {
					facts.read = appendUnique(facts.read, path)
				}
			case "ls", "glob", "grep", "structure", "targets", "investigate", "symbols", "graph", "refs":
				facts.observations++
			case "check":
				// Discovery is not a verified check. A successful run of the
				// repository's own command plan is.
				if strings.EqualFold(footerDetailString(outcome.Result.Details, "mode"), "run") &&
					strings.EqualFold(footerDetailString(outcome.Result.Details, "status"), "pass") {
					facts.checks++
				}
			case "verify":
				// The structured verifier sets Verifies only when the plan
				// reached readiness, its checks passed while the service was
				// alive, and cleanup completed.
				if outcome.Result.Verifies {
					facts.checks++
				}
			}
		}
	}
	return facts
}

// turnFooterForOutcome selects the one terminal footer from the runtime's own
// verdict. A paused or failed turn never claims verification merely because it
// returned without a loop error: its non-complete action is a review boundary.
//
// A cancelled turn is closed by TurnCancelled, which owns the same slot, so
// the boundary event returns no footer for it. A hard failure already
// published its error line and likewise leaves the slot to that report.
func turnFooterForOutcome(action taskAction, reason, reviewNotice string, loopErr error, turns []agent.Turn, authority string, proof agent.Proof) *TurnFooter {
	return turnFooterForOutcomeWithTask(action, reason, reviewNotice, loopErr, turns, authority, proof, "")
}

// turnFooterForOutcomeWithTask is the turn-footer derivation with the task
// identity needed by the review handoff's resume hint. The identity is
// presentation only; the verdict itself never depends on it.
func turnFooterForOutcomeWithTask(action taskAction, reason, reviewNotice string, loopErr error, turns []agent.Turn, authority string, proof agent.Proof, taskID string) *TurnFooter {
	if action == taskActionReview {
		if prefix := reviewWorkPrefix(proof); prefix != "" {
			detail := strings.TrimSpace(reviewNotice)
			if detail == "" {
				detail = strings.TrimSpace(reason)
			}
			if detail == "" {
				detail = "the answer was not published"
			}
			return reviewFooter(prefix+" · "+detail, turns, taskID)
		}
	}
	if notice := strings.TrimSpace(reviewNotice); notice != "" {
		return reviewFooter(notice, turns, taskID)
	}
	if loopErr != nil {
		return nil
	}
	switch action {
	case taskActionCompleteLimited:
		// The objective completed with an observation this runtime could not
		// produce. The footer stays a clean completion, and the deterministic
		// limitation is appended so the terminal line cannot read as an
		// unqualified proof.
		return verifiedFooterWithLimitation(turns, authority, reason)
	case taskActionComplete, taskActionPhaseComplete:
		return verifiedFooter(turns, authority)
	case taskActionReview:
		if detail := strings.TrimSpace(reason); detail != "" {
			return reviewFooter(detail, turns, taskID)
		}
	case taskActionPause, taskActionFail:
		if detail := strings.TrimSpace(reason); detail != "" {
			return reviewFooter(detail, turns, taskID)
		}
	}
	return nil
}

// reviewFooter builds the user-facing handoff. The technical detail stays in
// Detail for /task and the trace; the rendered transcript shows a natural
// explanation, a bounded activity snapshot, and the recovery path.
func reviewFooter(detail string, turns []agent.Turn, taskID string) *TurnFooter {
	return &TurnFooter{
		Kind:     FooterReview,
		Detail:   strings.TrimSpace(detail),
		Headline: reviewHeadline(detail),
		Progress: reviewProgress(turns),
		Next:     reviewNextFor(detail, taskID),
	}
}

// pauseHandoffFor builds the 3-tuple a review boundary carries: the observed
// work the turn can build on, the runtime's missing-proof cause, and the
// smallest command the durable task identity supports.
//
// The cause comes from agent.ClassifyPause over the durable conclusion and the
// observed turns, so the footer card, the durable conclusion, and the
// experience tag all name the same classification.
func pauseHandoffFor(conclusion *agent.RunConclusion, reason string, turns []agent.Turn, taskID, txID string) agent.PauseHandoff {
	facts := collectTurnFacts(turns)
	artifacts := make([]string, 0, len(facts.changed)+1)
	for _, path := range facts.changed {
		if name := footerPathTail(path); name != "" {
			artifacts = appendUnique(artifacts, name)
		}
	}
	if facts.checks > 0 {
		artifacts = append(artifacts, countLabel(facts.checks, "check")+" passed")
	}
	for _, staged := range pendingFragmentArtifacts(turns) {
		artifacts = appendUnique(artifacts, staged)
	}
	// Classify the three-state gap list once and attach it to the durable
	// conclusion; the handler is the only place that sees both the conclusion
	// and the observed turns.
	gaps := agent.AttachGaps(conclusion, turns)
	return agent.PauseHandoff{
		VerifiedArtifacts:     artifacts,
		MissingProofReason:    agent.ClassifyPause(conclusion, reason, turns),
		MinimalResumeSelector: minimalResumeSelector(taskID, txID),
		OpenGaps:              gaps.Entries,
	}
}

// pendingFragmentArtifacts reports the staged-but-unapplied fragments a pause
// hands off. A later completed call for the same transaction key clears the
// entry, so a pause after assembly does not keep reporting stale fragments.
func pendingFragmentArtifacts(turns []agent.Turn) []string {
	pending := map[string]string{}
	var order []string
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if frag := outcome.Result.EnvelopeFragment; frag != nil {
				label := fmt.Sprintf("%s fragment %d staged (%d bytes)", outcome.ToolName, frag.Index, frag.StagedBytes)
				if frag.Total > 0 {
					label = fmt.Sprintf("%s fragment %d/%d staged (%d bytes)", outcome.ToolName, frag.Index, frag.Total, frag.StagedBytes)
				}
				if _, seen := pending[frag.Key]; !seen {
					order = append(order, frag.Key)
				}
				pending[frag.Key] = label
				continue
			}
			if key := fragmentKeyFromDetails(outcome.Result.Details); key != "" {
				delete(pending, key)
			}
		}
	}
	out := make([]string, 0, len(order))
	for _, key := range order {
		if label, ok := pending[key]; ok {
			out = append(out, label)
		}
	}
	return out
}

// fragmentKeyFromDetails reads the transaction key a completed assembled call
// carries in its details payload.
func fragmentKeyFromDetails(details any) string {
	payload, ok := details.(map[string]any)
	if !ok {
		return ""
	}
	key, _ := payload["envelope_fragment_key"].(string)
	return strings.TrimSpace(key)
}

// minimalResumeSelector names the smallest command that continues the parked
// work: the durable task resume when one is attached, else the staged
// transaction commit, else the generic retry.
func minimalResumeSelector(taskID, txID string) string {
	if id := strings.TrimSpace(taskID); id != "" {
		return "/task resume " + shortTaskID(id)
	}
	if id := strings.TrimSpace(txID); id != "" {
		return "tx commit " + id
	}
	return "/retry"
}

// turnResolution classifies a review outcome from the durable verdict and
// observed work. A change with no check is PARTIAL_WITH_GAPS, not a dead end;
// a closed action surface with no verdict remains UNRESOLVED.
func turnResolution(proof agent.Proof, conclusion *agent.RunConclusion, turns []agent.Turn) string {
	if conclusion != nil {
		return string(conclusion.Resolution())
	}
	if proof.Tier != "" && proof.Tier != agent.ProofNone {
		return string(agent.ResolutionPartialWithGaps)
	}
	facts := collectTurnFacts(turns)
	if facts.checks == 0 && (len(facts.changed) > 0 || proof.Implemented || facts.checkCalls > 0) {
		return string(agent.ResolutionPartialWithGaps)
	}
	return string(agent.ResolutionUnresolved)
}

// isIncompleteToolCall reports whether a review detail or raw stop reason
// names a streamed tool call whose argument JSON never completed. The
// conclusion summary and the loop's TOOL_CALL_INCOMPLETE reason phrase the same
// event differently, so both shapes must reach the same operator handoff.
func isIncompleteToolCall(detail string) bool {
	lower := strings.ToLower(strings.TrimSpace(detail))
	return strings.Contains(lower, "tool_call_incomplete") ||
		strings.Contains(lower, "argument json is incomplete") ||
		strings.Contains(lower, "argument json exceeded") ||
		strings.Contains(lower, "arguments could not be decoded") ||
		strings.Contains(lower, "previous tool call did not complete")
}

// reviewNextFor names the recovery action the stop reason actually requires.
// A refused or failed edit is not repaired by resuming the same call; the user
// must approve it or the model must correct the target/anchor first.
func reviewNextFor(detail, taskID string) string {
	lower := strings.ToLower(strings.TrimSpace(detail))
	if isIncompleteToolCall(lower) {
		if id := strings.TrimSpace(taskID); id != "" {
			return "Resume with /task resume " + id + "; re-emit the call with complete arguments and split large writes into smaller edits · /new starts fresh"
		}
		return "Re-emit the call with complete arguments and split large writes into smaller edits · /retry · /new starts fresh"
	}
	if strings.Contains(lower, "blocked_env") || strings.Contains(lower, "staged in tx, ready for commit") {
		txID := transactionIDFromSummary(detail)
		if txID != "" {
			next := "Restore the missing prerequisite outside the change, then tx commit " + txID +
				" to apply the staged changes or tx abort " + txID + " to discard them"
			if id := strings.TrimSpace(taskID); id != "" {
				return next + " · /task resume " + id + " · /new starts fresh"
			}
			return next + " · /retry · /new starts fresh"
		}
		if id := strings.TrimSpace(taskID); id != "" {
			return "Restore the missing prerequisite outside the change, then /task resume " + id + " · /new starts fresh"
		}
		return "Restore the missing prerequisite outside the change, then /retry · /new starts fresh"
	}
	if strings.Contains(lower, "not applied") || strings.Contains(lower, "edit was refused") ||
		strings.Contains(lower, "approval rejected") || strings.Contains(lower, "consecutive turns of edit") {
		if id := strings.TrimSpace(taskID); id != "" {
			return "Approve the edit or correct the target and anchor, then /task resume " + id + " · /new starts fresh"
		}
		return "Approve the edit or correct the target and anchor, then /retry · /new starts fresh"
	}
	if strings.Contains(lower, "environment blocker") || strings.Contains(lower, "missing pre-existing path") {
		if id := strings.TrimSpace(taskID); id != "" {
			return "Restore the missing prerequisite outside the change, then /task resume " + id + " · /new starts fresh"
		}
		return "Restore the missing prerequisite outside the change, then /retry · /new starts fresh"
	}
	if strings.Contains(lower, "action surface was closed") || strings.Contains(lower, "final response") ||
		strings.Contains(lower, "answer boundary") || strings.Contains(lower, "closed boundary") {
		if id := strings.TrimSpace(taskID); id != "" {
			return "Run /task resume " + id + " to re-arm the work surface and answer step · /new starts fresh"
		}
		return "Run /task resume to re-arm the work surface and answer step · /new starts fresh"
	}
	if strings.Contains(lower, "verification was not established") || strings.Contains(lower, "verification did not establish") ||
		strings.Contains(lower, "verification was not completed") || strings.Contains(lower, "no verification check") {
		if id := strings.TrimSpace(taskID); id != "" {
			return "Run the required check on the changed target, then /task resume " + id + " · /new starts fresh"
		}
		return "Run the required check on the changed target, then /retry · /new starts fresh"
	}
	return reviewNext(taskID)
}

// stageBlockedNext replaces a tool-dependent recovery prompt when the task
// stage has closed the tool surface. The summary and pending transaction badge
// are already final; asking for a check no tool can run would be misleading.
func stageBlockedNext(detail, taskID string) string {
	return stageBlockedNextWithTx(detail, taskID, transactionIDFromSummary(detail))
}

// stageBlockedNextWithTx includes the pending transaction's resolution
// commands when the host knows its id. A blocked stage cannot run a follow-up
// check, so the user needs the transaction action rather than another tool
// prompt.
func stageBlockedNextWithTx(detail, taskID, txID string) string {
	lower := strings.ToLower(strings.TrimSpace(detail))
	blockedEnv := strings.Contains(lower, "environment blocker") ||
		strings.Contains(lower, "missing pre-existing path") ||
		strings.Contains(lower, "blocked_env") ||
		strings.Contains(lower, "staged in tx, ready for commit")
	lead := "No further tool can run in this blocked stage; review the summary and pending transaction"
	if blockedEnv {
		lead = "No further tool can run until the missing prerequisite outside the change is restored"
	}
	if id := strings.TrimSpace(txID); id != "" {
		if blockedEnv {
			lead += "; then tx commit " + id + " to apply the staged changes or tx abort " + id + " to discard them"
		} else {
			lead += " (" + id + ": tx commit " + id + " / tx abort " + id + ")"
		}
	}
	if id := strings.TrimSpace(taskID); id != "" {
		return lead + ", then /task resume " + id + " · /new starts fresh"
	}
	return lead + ", then /retry · /new starts fresh"
}

// transactionIDFromSummary extracts the canonical tx-* identifier from a
// runtime summary so review actions can name the exact commit/abort commands.
func transactionIDFromSummary(text string) string {
	var field strings.Builder
	consider := func() string {
		value := strings.Trim(field.String(), "-_")
		field.Reset()
		if strings.HasPrefix(value, "tx-") && len(value) > len("tx-") {
			return value
		}
		return ""
	}
	for _, r := range text {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9', r == '-', r == '_':
			field.WriteRune(r)
		default:
			if found := consider(); found != "" {
				return found
			}
		}
	}
	return consider()
}

// reviewHeadline translates an evidence-boundary reason into the one sentence
// a user needs. The technical reason is deliberately not rendered: reason
// codes belong to /task and the trace, not to the handoff.
func reviewHeadline(detail string) string {
	lower := strings.ToLower(strings.TrimSpace(detail))
	switch {
	case isIncompleteToolCall(lower):
		return "Paused — the previous tool call was incomplete, so nothing from it ran."
	case strings.Contains(lower, "blocked_env") || strings.Contains(lower, "staged in tx, ready for commit"):
		return "Blocked — the staged change passed its task check; full workspace verification is blocked by a pre-existing environment defect."
	case strings.Contains(lower, "not applied") || strings.Contains(lower, "edit was refused") ||
		strings.Contains(lower, "approval rejected") || strings.Contains(lower, "consecutive turns of edit"):
		return "Paused — the requested change was not applied: the edit was refused or failed."
	case strings.HasPrefix(lower, "baseline") || strings.Contains(lower, "baseline:") ||
		strings.Contains(lower, "pre-change baseline") || strings.Contains(lower, "additive behavior was not observed"):
		// A progress stall may mention "pre-change evidence" in its evidence
		// list; that is not a baseline conclusion. Match the baseline verdict's
		// own phrases so the footer does not relabel a progress stall.
		return "Paused — the agent kept checking but never established the required pre-change baseline."
	case strings.Contains(lower, "no meaningful task progress"):
		return "Paused — repeated checks did not move the task forward."
	case strings.Contains(lower, "repetitive") || strings.Contains(lower, "repeated status"):
		return "Paused — the model repeated status text without taking the offered action."
	case strings.Contains(lower, "turn limit") || strings.Contains(lower, "limit reached"):
		return "Paused — the turn limit was reached before the task finished."
	case strings.Contains(lower, "visual work verified"):
		return "Paused — the visual work was verified, but the answer was withheld for review."
	case strings.Contains(lower, "verified work"):
		return "Paused — the work was verified, but the answer was withheld for review."
	case strings.Contains(lower, "work implemented"):
		return "Paused — the work was implemented, but verification is missing."
	case strings.Contains(lower, "answer provenance"), strings.Contains(lower, "intent grounding"), strings.Contains(lower, "not published"):
		return "Paused — the answer did not meet the evidence bar, so it was withheld for review."
	case strings.Contains(lower, "guarded") || strings.Contains(lower, "authority") || strings.Contains(lower, "permission"):
		return "Paused — the workspace authority held the requested action."
	case strings.Contains(lower, "environment blocker"):
		return "Paused — verification is blocked by a pre-existing missing file outside the current change."
	case strings.Contains(lower, "final response") || strings.Contains(lower, "action surface was closed") ||
		strings.Contains(lower, "answer boundary") || strings.Contains(lower, "closed boundary"):
		return "Paused — the answer boundary closed before a final response was produced."
	case strings.Contains(lower, "verification"):
		return "Paused — verification did not establish the requested behavior."
	default:
		return "Paused — the turn stopped at an evidence boundary before completion."
	}
}

// reviewProgress is the bounded snapshot of what the turn actually did. It
// reads observed outcomes only; an empty turn states zeros rather than
// inventing activity.
func reviewProgress(turns []agent.Turn) string {
	facts := collectTurnFacts(turns)
	read := "0"
	if len(facts.read) > 0 {
		names := make([]string, 0, 3)
		for _, path := range facts.read {
			if len(names) == 3 {
				break
			}
			names = append(names, footerPathTail(path))
		}
		read = strings.Join(names, ", ")
		if len(facts.read) > len(names) {
			read += fmt.Sprintf(" (+%d)", len(facts.read)-len(names))
		}
	} else if facts.observations > 0 {
		read = fmt.Sprintf("0 files (%d observation(s))", facts.observations)
	}
	edits := "0"
	if len(facts.changed) > 0 {
		edits = countLabel(len(facts.changed), "file")
	}
	return fmt.Sprintf("Read: %s · Checks: %d · Edits: %s", read, facts.checkCalls, edits)
}

// footerPathTail shortens a path to the basename a progress line can name.
func footerPathTail(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = strings.ReplaceAll(path, "\\", "/")
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

// reviewNext names the recovery paths. A task with a durable identity resumes
// that identity; an unattached review keeps the generic retry path.
func reviewNext(taskID string) string {
	if id := strings.TrimSpace(taskID); id != "" {
		return "Refine the request, or /task resume " + id + " · /new starts fresh"
	}
	return "Refine the request, or /retry · /new starts fresh"
}

// reviewWorkPrefix names what the work established when a review withheld the
// answer.
//
// Only a rejected answer carries this prefix: a review for an unresolved work
// gap must not borrow the verified label from an earlier run. The tier is the
// same evidence completion read; this function only renders it.
func reviewWorkPrefix(proof agent.Proof) string {
	if proof.Answer != agent.AnswerRejected {
		return ""
	}
	switch proof.Tier {
	case agent.ProofVisualVerified:
		return "visual work verified"
	case agent.ProofBehaviorVerified:
		return "verified work"
	case agent.ProofImplemented:
		return "work implemented, verification missing"
	default:
		return ""
	}
}

// verifiedFooter derives the clean-turn footer from the run's own evidence.
//
// The summary is deliberately deterministic: counts of observed calls, files,
// and checks. It never reads the assistant's answer, so the footer cannot
// claim a completion the verifier did not observe, and the same run always
// renders the same line.
func verifiedFooter(turns []agent.Turn, authority string) *TurnFooter {
	return verifiedFooterWithLimitation(turns, authority, "")
}

// verifiedFooterWithLimitation is verifiedFooter plus the runtime-authored
// limitation a completed-limited objective carries. It never reads the model's
// answer: the limitation comes from the completion verdict.
func verifiedFooterWithLimitation(turns []agent.Turn, authority, limitation string) *TurnFooter {
	facts := collectTurnFacts(turns)
	parts := []string{countLabel(facts.calls, "tool call")}
	label := ""
	switch {
	case authority == workspace.Ask.String():
		// ASK cannot execute or mutate; "grounded" says the citation audit
		// passed without implying a runtime check the authority never ran.
		label = "grounded"
		parts = append(parts, "static analysis")
	case len(facts.changed) > 0:
		parts = append(parts, countLabel(len(facts.changed), "file")+" changed")
	case len(facts.read) > 0:
		parts = append(parts, countLabel(len(facts.read), "file")+" read")
	case authority == workspace.Build.String():
		parts = append(parts, "no files changed")
	default:
		parts = append(parts, "read-only analysis")
	}

	// "Verified" means the turn's claims passed the runtime's checks; it does
	// not mean the run understood the whole repository. When the structural
	// snapshot was partial, the footer says so, from the same summary the answer
	// review uses. The note is omitted when no structural observation exists:
	// an unobserved repository is unknown, not partial.
	if coverage := agent.ObserveStructuralCoverage(turns); coverage.Seen && !coverage.Complete() {
		parts = append(parts, structuralCoverageLabel(coverage))
	}

	switch {
	case authority == workspace.Ask.String():
		parts = append(parts, "provenance clean")
	case facts.checks == 0 && facts.checkCalls > 0:
		parts = append(parts, "checks incomplete")
	case facts.checks == 0:
		parts = append(parts, "no checks run")
	default:
		parts = append(parts, "all checks clean")
	}
	if limitation = strings.TrimSpace(limitation); limitation != "" {
		parts = append(parts, "limitation: "+limitation)
	}

	return &TurnFooter{Kind: FooterVerified, Detail: strings.Join(parts, " · "), Label: label}
}

// structuralCoverageLabel renders the footer's bounded coverage note. The
// counts are the producer's source-file accounting; a snapshot that reported
// neither a count nor a truncation is labeled partial rather than completed.
func structuralCoverageLabel(coverage agent.StructuralCoverage) string {
	if total := coverage.Parsed + coverage.Pending + coverage.Failed; total > 0 {
		return fmt.Sprintf("structural coverage %d/%d parsed", coverage.Parsed, total)
	}
	return "structural coverage partial"
}

// isCheckCommand recognizes a command whose success is verification evidence.
//
// Token matching, not substring matching, so a path such as build.log or a
// prose argument does not turn an unrelated command into a check.
func isCheckCommand(command string) bool {
	for _, field := range strings.Fields(strings.ToLower(command)) {
		switch strings.Trim(field, "'\"`") {
		case "test", "tests", "build", "vet", "lint", "typecheck", "tsc", "pytest", "golangci-lint", "--check":
			return true
		}
	}
	return false
}

// countLabel renders one count with a correct singular noun.
func countLabel(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// footerReadPath recovers the path from either the call arguments or the
// read result's details. Some hosts record only the result coordinate.
func footerReadPath(outcome agent.ToolOutcome) string {
	if path := footerPathArg(outcome.Args); path != "" {
		return path
	}
	return footerDetailString(outcome.Result.Details, "path")
}

// footerPathArg returns the first non-empty path argument.
func footerPathArg(args map[string]any) string {
	for _, key := range []string{"path", "file"} {
		if value := footerStringArg(args, key); value != "" {
			return value
		}
	}
	return ""
}

// footerStringArg returns one trimmed string argument.
func footerStringArg(args map[string]any, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

// footerDetailString returns one trimmed detail field. Producers use string
// aliases for status and mode, so the conversion goes through fmt rather than
// a string assertion that would silently miss them.
func footerDetailString(details any, key string) string {
	fields, ok := details.(map[string]any)
	if !ok {
		return ""
	}
	value, ok := fields[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

// appendUnique appends value when it is not already present.
func appendUnique(values []string, value string) []string {
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// footerRowRole selects the presentation tier of one handoff row.
type footerRowRole int

const (
	footerRoleStatus footerRowRole = iota
	footerRoleEvidence
	footerRoleAction
)

// footerRow is one render row and the hierarchy it belongs to.
type footerRow struct {
	text string
	role footerRowRole
}

// footerText renders the footer's logical form.
//
// A review's logical form is its natural headline; the full handoff and the
// technical Detail are separate surfaces. A verified footer with a pending
// transaction appends the manual commit/abort hint on the following logical
// line so one-line callers still see the actionable commands.
func footerText(footer *TurnFooter) string {
	if footer == nil {
		return ""
	}
	text := footerMainText(footer)
	if hint := pendingTxActionHint(footer); hint != "" {
		if text == "" {
			return hint
		}
		return text + "\n  " + hint
	}
	return text
}

// footerMainText is the footer's primary status line without the secondary
// pending-transaction action hint. Display rows render the hint separately so
// it can wrap and style independently.
func footerMainText(footer *TurnFooter) string {
	if footer == nil {
		return ""
	}
	switch footer.Kind {
	case FooterReview:
		headline := strings.TrimSpace(footer.Headline)
		if headline == "" {
			headline = reviewHeadline(footer.Detail)
		}
		return footerReviewGlyph + " " + sanitizeInline(headline)
	case FooterCancelled:
		text := footerCancelledGlyph + " " + footerCancelledLabel
		if pendingTx := strings.TrimSpace(sanitizeInline(footer.PendingTx)); pendingTx != "" {
			text += " · " + pendingTx
		}
		if agentTx := visibleFooterAgentTx(footer); agentTx != "" {
			text += " · " + agentTx
		}
		return text
	default:
		label := strings.TrimSpace(footer.Label)
		if label == "" {
			label = "verified"
		}
		detail := strings.TrimSpace(sanitizeInline(footer.Detail))
		if pendingTx := strings.TrimSpace(sanitizeInline(footer.PendingTx)); pendingTx != "" {
			if detail == "" {
				detail = pendingTx
			} else {
				detail += " · " + pendingTx
			}
		}
		if agentTx := visibleFooterAgentTx(footer); agentTx != "" {
			if detail == "" {
				detail = agentTx
			} else {
				detail += " · " + agentTx
			}
		}
		if detail == "" {
			return footerVerifiedGlyph + " " + label
		}
		return footerVerifiedGlyph + " " + label + " · " + detail
	}
}

// footerRows folds a footer to display rows with their hierarchy.
//
// A review is a handoff card: a natural headline, a bounded activity snapshot,
// and the recovery path. It is capped so a narrow terminal still reads as one
// status block rather than a page. Every other footer is a one-row status
// anchor, truncated with an ellipsis so a clean turn never grows the turn.
func footerRows(footer *TurnFooter, width int) []footerRow {
	if footer == nil {
		return nil
	}
	if footer.Kind != FooterReview {
		line := footerMainText(footer)
		var rows []footerRow
		if line != "" {
			if width > 0 {
				line = TruncateToWidth(line, width)
			}
			rows = append(rows, footerRow{text: line, role: footerRoleStatus})
		}
		if hint := pendingTxActionHint(footer); hint != "" {
			rows = append(rows, hangingRows("  ", hint, width, 2, footerRoleAction)...)
		}
		return rows
	}
	headline := strings.TrimSpace(footer.Headline)
	if headline == "" {
		headline = reviewHeadline(footer.Detail)
	}
	const maxReviewRows = 9
	rows := hangingRows(footerReviewGlyph+" ", sanitizeInline(headline), width, 2, footerRoleStatus)
	progressText := sanitizeInline(footer.Progress)
	if resolution := strings.TrimSpace(footer.Resolution); resolution != "" {
		if progressText != "" {
			progressText = resolution + " · " + progressText
		} else {
			progressText = resolution
		}
	}
	progress := hangingRows("  ", progressText, width, 2, footerRoleEvidence)
	handoff := hangingRows("  ", sanitizeInline(footer.PauseHandoff.Label()), width, 2, footerRoleEvidence)
	action := ""
	if strings.TrimSpace(footer.Next) != "" {
		action = "Next: " + sanitizeInline(footer.Next)
	}
	actionRows := hangingRows("  ", action, width, 2, footerRoleAction)
	// Status, progress, and recovery in reading order. If the narrow viewport
	// cannot hold all three, the progress detail yields before the recovery
	// path: the user can always ask /task for the full snapshot.
	if len(rows)+len(progress)+len(actionRows) <= maxReviewRows {
		rows = append(rows, progress...)
	}
	if len(rows)+len(handoff)+len(actionRows) <= maxReviewRows {
		rows = append(rows, handoff...)
	}
	if pendingTx := strings.TrimSpace(sanitizeInline(footer.PendingTx)); pendingTx != "" {
		pendingRows := hangingRows("  ", pendingTx, width, 2, footerRoleEvidence)
		if len(rows)+len(pendingRows)+len(actionRows) <= maxReviewRows {
			rows = append(rows, pendingRows...)
		}
	}
	var hintRows []footerRow
	if hint := pendingTxActionHint(footer); hint != "" {
		hintRows = hangingRows("  ", hint, width, 2, footerRoleAction)
	}
	if agentTx := visibleFooterAgentTx(footer); agentTx != "" {
		txRows := hangingRows("  ", agentTx, width, 2, footerRoleEvidence)
		if len(rows)+len(txRows)+len(actionRows)+len(hintRows) <= maxReviewRows {
			rows = append(rows, txRows...)
		}
	}
	if len(rows)+len(actionRows)+len(hintRows) <= maxReviewRows {
		rows = append(rows, hintRows...)
	}
	rows = append(rows, actionRows...)
	if len(rows) > maxReviewRows {
		rows = rows[:maxReviewRows]
	}
	return rows
}

// hangingRows wraps body under a prefix and marks every resulting row with the
// same hierarchy. Width zero means "do not wrap"; the caller is measuring
// logical rows rather than painting.
func hangingRows(prefix, body string, width, indent int, role footerRowRole) []footerRow {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	if width <= 0 {
		return []footerRow{{text: prefix + body, role: role}}
	}
	lines := wrapHanging(prefix, body, width, indent)
	rows := make([]footerRow, 0, len(lines))
	for _, line := range lines {
		rows = append(rows, footerRow{text: line, role: role})
	}
	return rows
}

// footerLines folds a footer to its display rows.
func footerLines(footer *TurnFooter, width int) []string {
	rows := footerRows(footer, width)
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.text
	}
	return out
}

// footerStyledLines renders the handoff with its visual hierarchy: the paused
// status takes the warning accent, evidence stays muted, and the next action
// takes the high-contrast foreground. The palette supplies the colours, so a
// theme change moves the whole card together.
func footerStyledLines(footer *TurnFooter, width int, pal *Palette) []string {
	rows := footerRows(footer, width)
	if len(rows) == 0 {
		return nil
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = footerRowStyle(footer, row.role, pal).Render(row.text)
	}
	return out
}

// footerRowStyle selects one row's tier. A verified footer keeps its quiet
// reference accent; a review uses warning for status, muted text for evidence,
// and the strong foreground for the action the user can take.
func footerRowStyle(footer *TurnFooter, role footerRowRole, pal *Palette) lipgloss.Style {
	if footer != nil && footer.Kind == FooterVerified {
		return pal.Footer
	}
	if footer != nil && footer.Kind == FooterCancelled {
		return pal.Notice
	}
	switch role {
	case footerRoleStatus:
		if pal != nil {
			return pal.Warning.Bold(true)
		}
	case footerRoleAction:
		if pal != nil {
			return pal.Strong
		}
	case footerRoleEvidence:
		if pal != nil {
			return pal.Muted
		}
	}
	return lipgloss.NewStyle()
}

// wrapHanging word-wraps body under a first-line prefix and a fixed
// continuation indent. The first row and continuation rows have different
// width budgets, so a shared WrapToWidth call cannot express this shape.
// Words longer than a row are hard-sliced rather than allowed to overflow.
func wrapHanging(prefix, body string, width, indent int) []string {
	if width <= 0 {
		return []string{prefix + body}
	}
	if indent < 0 {
		indent = 0
	}
	if indent > width-1 {
		indent = width - 1
	}
	continuation := strings.Repeat(" ", indent)
	line := prefix
	budget := width - CellWidth(prefix)
	used := 0
	hasBody := false
	var rows []string
	flush := func() {
		if !hasBody {
			return
		}
		rows = append(rows, line)
		line = continuation
		budget = width - CellWidth(continuation)
		used = 0
		hasBody = false
	}
	for _, word := range strings.Fields(body) {
		wordWidth := CellWidth(word)
		if hasBody && used+1+wordWidth <= budget {
			line += " " + word
			used += 1 + wordWidth
			continue
		}
		if !hasBody && wordWidth <= budget {
			line += word
			used = wordWidth
			hasBody = true
			continue
		}
		flush()
		if wordWidth <= budget {
			line += word
			used = wordWidth
			hasBody = true
			continue
		}
		for _, chunk := range sliceCells(word, budget) {
			if hasBody {
				flush()
			}
			line += chunk
			used = CellWidth(chunk)
			hasBody = true
		}
	}
	flush()
	if len(rows) == 0 {
		return []string{strings.TrimRight(prefix, " ")}
	}
	return rows
}

// pendingTxActionHint names the manual transaction resolution commands for any
// terminal footer whose shadow remains uncommitted. The footer's count badge
// stays the primary transaction counter; this hint adds the transaction ids
// when the host supplied them and a safe fallback note when only counts are
// present. When the footer's own Next action already carries every command,
// the hint is omitted so one instruction is not rendered twice.
func pendingTxActionHint(footer *TurnFooter) string {
	if footer == nil {
		return ""
	}
	badge := strings.TrimSpace(sanitizeInline(footer.PendingTx))
	id := strings.TrimSpace(sanitizeInline(footer.PendingTxID))
	ids := make([]string, 0, 1+len(footer.PendingTxIDs))
	seen := map[string]bool{}
	for _, value := range append([]string{id}, footer.PendingTxIDs...) {
		value = strings.TrimSpace(sanitizeInline(value))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		ids = append(ids, value)
	}
	if badge == "" && len(ids) == 0 {
		return ""
	}
	if len(ids) == 0 {
		return "tx commit <id> (apply) / tx abort <id> (discard) — pending tx id unavailable"
	}
	if next := strings.TrimSpace(footer.Next); next != "" {
		all := true
		for _, value := range ids {
			exact := "tx commit " + value + " (apply) / tx abort " + value + " (discard)"
			if !strings.Contains(next, exact) {
				all = false
				break
			}
		}
		if all {
			return ""
		}
	}
	actions := make([]string, 0, len(ids))
	for _, value := range ids {
		actions = append(actions, "tx commit "+value+" (apply) / tx abort "+value+" (discard)")
	}
	hint := strings.Join(actions, "; ")
	if footer.PendingTxForeign {
		hint = "foreign pending transaction · " + hint
	}
	return hint
}

// visibleFooterAgentTx returns the per-run choice unless the same footer
// already carries the canonical pending-transaction badge. One transaction
// state must not render twice.
func visibleFooterAgentTx(footer *TurnFooter) string {
	if footer == nil {
		return ""
	}
	if strings.TrimSpace(sanitizeInline(footer.PendingTx)) != "" {
		return ""
	}
	return strings.TrimSpace(sanitizeInline(footer.AgentTx))
}

// footerStyle selects the footer's base presentation tier.
//
// A verified turn takes the dim reference accent, a cancellation the muted
// notice tier, and a review the operational warning accent. The review's rows
// further separate evidence from the high-contrast next action in
// footerStyledLines.
func footerStyle(footer *TurnFooter, pal *Palette) lipgloss.Style {
	switch {
	case footer != nil && footer.Kind == FooterVerified:
		return pal.Footer
	case footer != nil && footer.Kind == FooterReview:
		return pal.Warning
	default:
		return pal.Notice
	}
}
