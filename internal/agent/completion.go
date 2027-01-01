package agent

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// deferredAnswerPattern matches a sentence that only announces an action the
// assistant still intends to take. It is the shape a model falls into when the
// runtime asks it to answer while it would rather keep exploring. Once the
// action surface is closed that promised observation cannot happen, so the
// sentence cannot be the result the user asked for.
//
// The verb list covers observation, execution, and change verbs: "I will add
// the animation" is as much a plan as "let me check". An explanatory lead ("let
// me summarise…") is an answer, and "let me know…" is a closing courtesy;
// neither is a deferred action.
var deferredAnswerPattern = regexp.MustCompile(
	`(?i)^(?:so|first|next|now)?[,:]?\s*(?:(?:let\s+me|let['’]s)|i(?:['’]ll|\s+will|\s+am\s+going\s+to|['’]m\s+going\s+to|\s+need\s+to)|we(?:['’]ll|\s+will|\s+are\s+going\s+to|['’]re\s+going\s+to))\s+(?:now\s+|first\s+|also\s+|quickly\s+|just\s+)?(?:go\s+ahead\s+and\s+)?(?:explore|check|look|inspect|read|search|find|list|examine|investigate|scan|try|run|gather|review|open|locate|analy[sz]e|probe|walk|use|start|serve|launch|spin|boot|host|test|verify|
		apply|add|update|edit|implement|change|modify|create|write|refactor|prepare|fix)\b`)

// actionAnnouncementPattern matches a bare progress line that announces work
// without stating a result: "Applying the smooth-motion edits now and
// re-verifying on the same target." It is the gerund/imperative form of
// deferredAnswerPattern, which requires a first-person subject.
//
// The forward marker ("now", "then", "next", "first", or a same-target re-run)
// is required so a result sentence such as "Running the check confirmed the row
// is centered" is not withheld as a plan. A substantive clause after a colon is
// still an answer; answerIsDeferredPlan applies that rule after this match.
var actionAnnouncementPattern = regexp.MustCompile(
	`(?i)^(?:now\s+|next\s+|then\s+)?(?:applying|adding|updating|editing|implementing|` +
		`changing|modifying|creating|writing|refactoring|preparing|building|running|re-?running|` +
		`verifying|checking|continuing|proceeding|working\s+on)\b[^.]{0,160}\b` +
		`(?:now|then|next|first|on\s+the\s+same\s+target|and\s+re-?verif)`)

// actionAnnouncementAfterStatusPattern catches the same announcement after a
// short status prefix: "Palette is in — now adding smooth animations and
// re-verifying on the same target." The prefix is bounded and the same forward
// marker is required, so a result sentence with no announced next action is not
// withheld.
var actionAnnouncementAfterStatusPattern = regexp.MustCompile(
	`(?i)^[^.]{0,80}\b(?:now|then|next)\s+(?:applying|adding|updating|editing|` +
		`implementing|changing|modifying|creating|writing|running|re-?running|` +
		`verifying|checking|continuing|proceeding)\b`)

// resultCuePattern names a past-tense or observational result. A sentence with
// one of these cues is reporting what happened, even when it opens with a
// runtime verb ("Applying the new palette, the page now shows…"). The
// gerund-only announcement patterns must not withhold such a result.
var resultCuePattern = regexp.MustCompile(
	`(?i)\b(?:passed|passes|failed|fails|confirmed|verified|shows?|renders?|` +
		`returns?|completed|fixed|applied|updated|changed|blocked|blocker|` +
		`unavailable|rate[- ]?limit(?:ed)?|cannot|can't|unable|refused|denied|` +
		`error|errors|missing)\b`)

// answerSentenceBoundary splits an answer into the clauses that must each be
// substantive. The separator requires whitespace so a period inside a path or
// a package name ("auth.go") does not turn one sentence into two. It is
// intentionally crude: this is a conservative completion gate, so
// under-splitting can only make the check less likely to reject.
var answerSentenceBoundary = regexp.MustCompile(`[.!?]+[ \t]+|\n+`)

// answerIsLabelOnly reports an answer whose only content is Markdown
// formatting and a short label: "- Project", "## Summary", or "**Status**".
// Such a message has no finding to review, and a model that truncates its
// response or a salvage pass that removes every substantive claim must not
// publish that shell as a completed answer.
func answerIsLabelOnly(answer string) bool {
	lines := strings.Split(strings.TrimSpace(answer), "\n")
	seen := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		seen = true
		if !answerLineIsLabelOnly(line) {
			return false
		}
	}
	return seen
}

// answerLineIsLabelOnly classifies one line of a label-only Markdown answer.
func answerLineIsLabelOnly(line string) bool {
	line = strings.TrimSpace(line)
	marked := false
	if strings.HasPrefix(line, "#") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		marked = true
	}
	for _, marker := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(line, marker) {
			line = strings.TrimSpace(strings.TrimPrefix(line, marker))
			marked = true
			break
		}
	}
	if cut := numberedListMarker(line); cut > 0 {
		line = strings.TrimSpace(line[cut:])
		marked = true
	}
	if len(line) >= 4 &&
		((strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**")) ||
			(strings.HasPrefix(line, "__") && strings.HasSuffix(line, "__"))) {
		line = strings.TrimSpace(line[2 : len(line)-2])
		marked = true
	}
	if cut := strings.IndexByte(line, ':'); cut >= 0 {
		if strings.TrimSpace(line[cut+1:]) != "" {
			return false
		}
		line = strings.TrimSpace(line[:cut])
	}
	if !marked || line == "" {
		return marked && line == ""
	}
	// Paths, identifiers with punctuation, and code are content even in a
	// one-item list; a bare word or two is a label without a finding.
	if strings.ContainsAny(line, "./\\`|()[]{}<>") {
		return false
	}
	return len(strings.Fields(line)) <= 2
}

// numberedListMarker returns the end of an ordered-list prefix such as "12. "
// or "3) ", or zero when line does not begin with one.
func numberedListMarker(line string) int {
	index := 0
	for index < len(line) && line[index] >= '0' && line[index] <= '9' {
		index++
	}
	if index == 0 || index >= len(line) {
		return 0
	}
	if (line[index] != '.' && line[index] != ')') || index+1 >= len(line) || line[index+1] != ' ' {
		return 0
	}
	return index + 2
}

// answerIsDeferredPlan reports whether the whole message only announces
// actions it has not performed. A clause that carries content after a colon is
// not a bare plan ("let me summarise: the project is a Go service"), and a
// message with any substantive clause is an answer.
func answerIsDeferredPlan(answer string) bool {
	clauses := answerSentenceBoundary.Split(strings.TrimSpace(answer), -1)
	seen := false
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		seen = true
		announcement := actionAnnouncementPattern.MatchString(clause) ||
			actionAnnouncementAfterStatusPattern.MatchString(clause)
		if !deferredAnswerPattern.MatchString(clause) && !announcement {
			return false
		}
		if announcement && resultCuePattern.MatchString(clause) {
			return false
		}
		if colon := strings.IndexByte(clause, ':'); colon >= 0 &&
			strings.TrimSpace(clause[colon+1:]) != "" {
			return false
		}
	}
	return seen
}

// executionIntentWithoutTool reports that a message consists only of a
// first-person promise to perform an action. The loop uses the same
// deterministic vocabulary as the completion gate: it never turns the prose
// into a call, only into a bounded request for the canonical call.
func executionIntentWithoutTool(text string) bool {
	return answerIsDeferredPlan(text)
}

// CompletionState is the runtime's verdict on whether a run reached its
// objective.
//
// It is deliberately not the model's stop reason: a model can stop cleanly
// after a failed call or without changing anything. Only evidence the runtime
// observed can move a task to COMPLETED.
type CompletionState string

// Completion states.
const (
	// CompletionComplete means the runtime observed the requested result:
	// no unrecovered failure, no work left mid-call, and any change was
	// followed by a successful verification.
	CompletionComplete CompletionState = "COMPLETED"
	// CompletionNeedsReview means the run ended without enough evidence to
	// call the objective complete. It is not a failure and not a completion:
	// a later turn may resolve it.
	CompletionNeedsReview CompletionState = "NEEDS_REVIEW"
	// CompletionCompletedLimited means the runtime observed the requested
	// change or execution and the workspace has no supported verification
	// command. The objective is satisfied; its verification is unavailable,
	// which is a limitation to report rather than a reason to keep searching.
	CompletionCompletedLimited CompletionState = "COMPLETED_LIMITED_VERIFICATION"
)

// Completion is a completion verdict with its evidence reason.
type Completion struct {
	// State is the verdict.
	State CompletionState
	// Reason explains a NEEDS_REVIEW verdict, in terms of observed evidence.
	Reason string
	// Limitation explains a COMPLETED_LIMITED_VERIFICATION verdict: what the
	// runtime could not verify and why. It is never a success claim for the
	// missing check; it states which observation is unavailable.
	Limitation string
	// Issues are the machine-readable grounding claims behind the reason.
	// They are empty unless the verdict came from the deterministic answer
	// audits, so a host can show exactly which claim to repair, what
	// evidence class it needs, and which action is permitted — data the flat
	// reason string already collapsed.
	Issues []contract.GroundingIssue
	// Proof is what the runtime actually established, separate from the
	// verdict. A completed change with a behavior check but no appearance
	// observation carries a behavior proof and names visual appearance as
	// missing; that is a limitation to report, not a failed fix.
	Proof Proof
	// Advisory is a non-blocking task-creation hint (for example a request
	// that named no verifiable acceptance criteria) carried only when the run
	// completed or completed with a limitation. It is never a review reason.
	Advisory string
}

// Complete reports whether the verdict is a terminal completion.
//
// A limited verification is complete: the objective's observed result exists
// and the missing observation is a property of the workspace, not of the work.
// Verified distinguishes the two for a host that wants to report the
// distinction.
func (c Completion) Complete() bool {
	return c.State == CompletionComplete || c.State == CompletionCompletedLimited
}

// Verified reports whether the completion is backed by a successful check.
func (c Completion) Verified() bool { return c.State == CompletionComplete }

// EvaluateCompletion derives a completion verdict from the turns a run
// produced.
//
// mutationIntent says the user's request clearly asked for a repository change.
// It is false for read-only and execution-only requests. Even when it is false,
// an observed mutation still requires verification: the runtime must not let a
// model mutate during a read request and then call the turn done.
//
// The rules are deliberately small and deterministic:
//
//   - an empty run, an execution error, or a final tool-calling turn is not
//     complete;
//   - a failed call must be followed by a successful call of the same tool or
//     by a successful verification, otherwise it remains a failure;
//   - a mutation request with no definite observed change is not complete;
//   - a change or an arbitrary process execution with no successful
//     verification after it is not complete.
func EvaluateCompletion(turns []Turn, mutationIntent bool) Completion {
	if len(turns) == 0 {
		return needsReview("the run produced no completed turn")
	}
	for _, turn := range turns {
		if turn.Err != nil {
			return needsReview("the run ended with an execution error: %v", turn.Err)
		}
	}
	last := turns[len(turns)-1]
	if outstandingCalls(last) > 0 {
		return needsReview("the run stopped with tool calls still outstanding")
	}
	if last.Assistant.ProtocolResidue {
		return needsReview("the model emitted serialized tool syntax that could not be normalized")
	}

	evidence := scanCompletionEvidence(turns, mutationIntent, false)
	if len(evidence.pendingFailures) > 0 {
		return needsReview("a tool call failed and no later success or verification recovered it: %s",
			pendingFailureNames(evidence.pendingFailures, evidence.pendingFailureClasses, evidence.pendingFailureLabels))
	}
	// Rejected invocations are not pending failures, but a run made only of
	// them observed nothing and answered nothing. Certifying it complete
	// would reward a loop of malformed proposals the runtime already refused.
	if !evidence.observed && evidence.rejected > 0 && strings.TrimSpace(last.Assistant.Text()) == "" {
		return needsReview("the runtime rejected every proposed invocation and the model did not submit a corrected action")
	}
	if mutationIntent && !evidence.mutated {
		return needsReview("the request asked for a repository change but no change was observed")
	}
	if !mutationIntent && evidence.mutated {
		// A read-only or execution-only request must not be called complete
		// after the run changed the repository. The workspace may have
		// authorized the call, but the objective did not.
		return needsReview("the request did not ask for a repository change but a change was observed")
	}
	if reason := stagedTypeChangeReason(evidence); reason != "" {
		return needsReview("%s", reason)
	}
	if evidence.stagedUnverified > 0 {
		return needsReview("%s", stagedUnverifiedReason(evidence))
	}
	if evidence.lastVerification < evidence.lastPotentialMutation {
		return needsReview("the repository change or execution was not followed by a successful verification")
	}
	return Completion{State: CompletionComplete}
}

// CompletionEvidence reports the definite mutation and verification evidence a
// run produced. It is used when a delegated child's result becomes the parent's
// tool outcome: the parent must see the child's change and whether the child
// verified it, rather than inheriting a clean-looking answer.
//
// mutationIntent controls whether an arbitrary process execution counts as a
// potential change that needs verification. It does not turn an execution into
// a definite mutation: a child that only ran tests did not change the
// repository, and the parent's mutation objective still needs a real change.
func CompletionEvidence(turns []Turn, mutationIntent bool) (mutated, verifiedAfterMutation bool) {
	evidence := scanCompletionEvidence(turns, mutationIntent, false)
	if !evidence.mutated {
		return false, false
	}
	return true, evidence.stagedUnverified == 0 && evidence.lastVerification >= evidence.lastPotentialMutation
}

// CompletionVerificationKinds reports the check kinds and observation classes
// of successful checks after the run's last potential mutation. A delegated
// child publishes them so its parent can report the child's verified outcome
// truthfully without re-running the same work.
func CompletionVerificationKinds(turns []Turn, mutationIntent bool) (checks, classes []string) {
	evidence := scanCompletionEvidence(turns, mutationIntent, false)
	seenCheck := map[string]bool{}
	seenClass := map[string]bool{}
	for _, record := range evidence.verificationsAfter(evidence.lastPotentialMutation) {
		if record.evidence == nil {
			continue
		}
		if check := string(record.evidence.EffectiveCheck()); check != "" && !seenCheck[check] {
			seenCheck[check] = true
			checks = append(checks, check)
		}
		if class := string(record.evidence.EffectiveClass()); class != "" && !seenClass[class] {
			seenClass[class] = true
			classes = append(classes, class)
		}
	}
	return checks, classes
}

type completionEvidence struct {
	// executed is a process that reached a successful terminal state, or a
	// successful verification (which is itself execution evidence). A started
	// but unfinished background job is not evidence.
	executed bool
	// runtimeObserved is a live project runtime that reached readiness, ran at
	// least one passing check, and stayed alive. It is the only evidence that
	// proves a runtime objective; an unrelated finished command is not.
	runtimeObserved bool
	// lastRuntime is the position of the last live-runtime observation. It is
	// behavioral evidence even when the tool did not carry a check record.
	lastRuntime int
	// mutated is a definite change: a write/edit/delete, or a shell command
	// classified as mutating.
	mutated bool
	// lastPotentialMutation is the last definite change, or (for a mutation
	// objective without a captured journal) the last arbitrary execution,
	// because an arbitrary process may have changed something the runtime
	// could not classify.
	lastPotentialMutation int
	// lastAmbiguousExecution is the last write-capable execution the runtime
	// could not classify. With a captured journal it does not reopen the
	// obligation by itself: the journal's tree identity must prove the run
	// ended in the checked state.
	lastAmbiguousExecution int
	// firstMutation is the first definite change, or a change the host's
	// journal attributed to the run. A defect diagnosis must precede it, not
	// merely the last edit, or a run could observe the defect after it had
	// already changed the target. A read-only probe is not a mutation; the
	// conservative verification debt uses lastPotentialMutation instead.
	firstMutation         int
	lastVerification      int
	pendingFailures       map[string]int
	pendingFailureClasses map[string]string
	// pendingFailureLabels carries the concrete failed check command/name so
	// a review reason cites it instead of only the tool capability.
	pendingFailureLabels map[string]string
	// unmetChecks names required checks skipped or failed without a recovery.
	unmetChecks []string
	// stagedTypeChanges maps an active transaction id to the exact staged
	// paths whose filesystem kind changed (symlink <-> regular).
	stagedTypeChanges map[string][]string
	// hostMutationPaths records attributed host changes so a task-specific
	// receipt can be gated by whether the changed paths are metadata-only.
	hostMutationPaths map[string]bool
	// mutationUnattributed records a host change whose path could not be named.
	// Such a change is never metadata-only.
	mutationUnattributed bool
	// untransactedMutation reports that at least one definite mutation was
	// performed outside an agent-tx transaction. The adversarial transaction
	// tier requires this to be false.
	untransactedMutation bool
	// terminalConclusion records a successful FINAL conclusion. A defect
	// investigation's deliverable is the conclusion; its failing check is the
	// observation, not an unmet post-change verification.
	terminalConclusion bool
	// observed reports that at least one call produced a usable result:
	// success, a negative observation, or a completed command. rejected
	// counts invocations the runtime refused or the capability rejected.
	// Together they distinguish "the run worked and answered" from "the
	// model only submitted rejected proposals", which the completion rule
	// must not certify even though a rejected call is not pending failure.
	observed bool
	rejected int
	// verifications records every successful check and the scope it covered.
	// The position is the outcome's index in the run, so a check that happened
	// before the last change can be excluded.
	verifications []verificationRecord
	// diagnoses records failed checks that observed a defect, with the same
	// target identity a later recovery must match.
	diagnoses []diagnosisRecord
	// candidates records the enumerated components a reference-bound task can
	// select. The list is an observation, never a selection.
	candidates []TargetCandidate
	// stagedUnverified counts active transactions whose staged changes have no
	// successful verification of the same shadow bytes. A later host check
	// cannot cover bytes that exist only in the shadow, and a commit or abort
	// retires the staged obligation instead of leaving a permanent veto.
	stagedUnverified int
	// transactions tracks staged transaction state across outcomes so a later
	// check, commit, or abort updates the transaction it belongs to instead of
	// accumulating a one-way failure count.
	transactions map[string]*transactionEvidence
	// delegated records a completed child-agent command with structured
	// completion evidence. A conductor delegates both repository mutation and
	// verification to that child; the parent must not require its own mutation
	// authority or verification after the child's change.
	delegated bool
	// delegationAttempted records any delegation command or background wait
	// the parent proposed, even a refused or failed launch.
	delegationAttempted bool
	// delegationProviderFailure and delegationFailure name the reason a child
	// did not complete. Provider failure is separate so a shell wrapper exit
	// zero cannot be mistaken for task success.
	delegationProviderFailure string
	delegationFailure         string
	// delegationChecks and delegationClasses are the child's successful
	// post-change verification kinds/classes from its structured result.
	delegationChecks  []string
	delegationClasses []string
}

// transactionEvidence tracks one transaction's staged changes and the last
// verification that observed those bytes.
type transactionEvidence struct {
	// changes are the latest staged change per repository-relative path.
	changes map[string]StagedChange
	// lastChange is the outcome position of the newest staged change.
	lastChange int
	// verified is the outcome position of a successful check bound to this
	// transaction's shadow, or -1 when no valid check exists.
	verified int
	// stale marks a previously valid verification receipt invalidated by a
	// concurrent host change (commit conflict). The shadow bytes were checked
	// against a host state that no longer exists, so the receipt cannot prove
	// the current run; only a new in-transaction verification or an abort/retire
	// clears it.
	stale bool
}

// diagnosisRecord is one failed observation of a target at a run position.
type diagnosisRecord struct {
	position int
	evidence *VerificationEvidence
}

// verificationRecord is one successful check at a run position.
type verificationRecord struct {
	position int
	evidence *VerificationEvidence
}

// scanCompletionEvidence walks the turns once, recording the last observed
// change and verification and which tool failures remain unrecovered.
//
// journalCaptured reports that the host's edit journal observed the run. A
// captured journal can bound a write-capable execution after a check: it pins
// the workspace identity at the check and at run end, and the completion
// evaluator compares them. Without it, the command's shape is the only
// evidence available.
//
// A failure is recovered by a later success of the same tool (a retry that
// worked) or by a successful verification (the final state was checked). A
// verification after a failure therefore clears every pending failure, while a
// failure with no later evidence stays pending.
func scanCompletionEvidence(turns []Turn, mutationIntent bool, journalCaptured bool) completionEvidence {
	evidence := completionEvidence{
		lastPotentialMutation:  -1,
		lastAmbiguousExecution: -1,
		firstMutation:          -1,
		lastVerification:       -1,
		lastRuntime:            -1,
		pendingFailures:        map[string]int{},
		pendingFailureClasses:  map[string]string{},
		pendingFailureLabels:   map[string]string{},
		stagedTypeChanges:      map[string][]string{},
		hostMutationPaths:      map[string]bool{},
		transactions:           map[string]*transactionEvidence{},
	}
	position := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if command := delegationCommandForOutcome(outcome); command != "" {
				evidence.observeDelegationOutcome(outcome, command)
			}
			if len(outcome.Result.Candidates) > 0 {
				for _, candidate := range outcome.Result.Candidates {
					duplicate := false
					for _, existing := range evidence.candidates {
						if existing.ID == candidate.ID {
							duplicate = true
							break
						}
					}
					if !duplicate {
						evidence.candidates = append(evidence.candidates, candidate)
					}
				}
			}
			if outcome.Result.Diagnosis != nil && !outcome.Refused() {
				evidence.diagnoses = append(evidence.diagnoses, diagnosisRecord{
					position: position,
					evidence: outcome.Result.Diagnosis,
				})
			}
			// Transaction lifecycle transitions are evidence independent of
			// whether the command succeeded: a failed command inside an
			// active transaction may still have staged bytes that require
			// repair, while a commit or abort retires that transaction's
			// staged obligation.
			txOutcome := outcome.Result.TransactionOutcome
			txID := strings.TrimSpace(outcome.Result.TransactionID)
			if txID == "" && len(outcome.Result.StagedChanges) > 0 {
				txID = strings.TrimSpace(outcome.Result.StagedChanges[0].TransactionID)
			}
			touchedTxs := make([]string, 0, 1)
			if !outcome.Refused() && !outcome.Result.Reused {
				if txOutcome == TransactionConflict && txID != "" {
					// Concurrent host drift invalidated the shadow receipt: the
					// bytes that were verified no longer describe the host state
					// the commit was judged against. Mark the receipt STALE so
					// it cannot satisfy completion until the transaction is
					// re-verified or retired.
					tx := evidence.transaction(txID)
					tx.stale = true
					tx.verified = -1
				}
				if !outcome.Result.IsError && (txOutcome == TransactionApplied || txOutcome == TransactionDiscarded) && txID != "" {
					delete(evidence.transactions, txID)
				}
				if txOutcome != TransactionApplied && txOutcome != TransactionDiscarded {
					for _, change := range outcome.Result.StagedChanges {
						changeTx := strings.TrimSpace(change.TransactionID)
						if changeTx == "" {
							changeTx = txID
						}
						if changeTx == "" {
							changeTx = "<unidentified>"
						}
						tx := evidence.transaction(changeTx)
						path := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(change.Path)), "./")
						if path == "" {
							continue
						}
						change.Path = path
						tx.changes[path] = change
						tx.lastChange = position
						touchedTxs = append(touchedTxs, changeTx)
					}
				}
			}
			if outcome.Result.IsError {
				if outcome.Result.AnswerRequired {
					// The runtime offered no tool because the surface closed
					// intentionally (an accepted answer plan or the answer
					// boundary). That is not a malformed invocation to repair.
					position++
					continue
				}
				// A malformed call never executed, so it is not an observation
				// that can contradict the objective. Counting it would let a
				// late continuation downgrade a proof the runtime already
				// holds; the missing-evidence rules still decide the objective
				// on its own terms.
				if outcome.Refused() || outcome.Result.Rejected() {
					evidence.rejected++
				} else if !outcome.Result.NegativeObservation() {
					evidence.pendingFailures[outcome.ToolName]++
					if class := strings.TrimSpace(outcome.Result.FailureClass); class != "" {
						evidence.pendingFailureClasses[outcome.ToolName] = class
					}
					if label := failedCheckLabel(outcome); label != "" {
						evidence.pendingFailureLabels[outcome.ToolName] = label
					} else if details, ok := outcome.Result.Details.(map[string]any); ok {
						if command := detailString(details, "command"); command != "" &&
							outcome.Result.FailureClass == ToolFailureVerification {
							evidence.pendingFailureLabels[outcome.ToolName] = command
						}
					}
					evidence.recordUnmetChecks(outcome)
				} else {
					evidence.observed = true
				}
				position++
				continue
			}
			evidence.observed = true
			evidence.recordUnmetChecks(outcome)
			if outcome.ToolName == "conclude" && !outcome.Result.IsError && !outcome.Refused() &&
				strings.EqualFold(detailString(outcome.Result.Details, "status"), "FINAL") {
				evidence.terminalConclusion = true
			}

			// Staged changes are definite changes in the transaction shadow,
			// but they enter the run-level mutation scalars only after the
			// scan, so an abort cannot leave a phantom mutation behind. A
			// commit is a host mutation at its own position.
			txBound := txOutcome != "" || outcome.Result.TransactionID != "" || len(touchedTxs) > 0
			authMutates := outcome.Authorization != nil && outcome.Authorization.Mutates && !txBound
			definite := outcome.Result.Mutates || authMutates || txOutcome == TransactionApplied
			if definite {
				evidence.mutated = true
				evidence.lastPotentialMutation = position
				if !txBound {
					evidence.untransactedMutation = true
				}
				if evidence.firstMutation < 0 {
					evidence.firstMutation = position
				}
				paths := make([]string, 0, len(outcome.Result.AffectedPaths)+1)
				for _, path := range outcome.Result.AffectedPaths {
					if cleaned := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(path)), "./"); cleaned != "" {
						paths = append(paths, cleaned)
					}
				}
				if len(paths) == 0 {
					if path := outcomePath(outcome); path != "" {
						paths = append(paths, path)
					}
				}
				if len(paths) == 0 {
					evidence.mutationUnattributed = true
				} else {
					for _, path := range paths {
						evidence.hostMutationPaths[path] = true
					}
				}
			}
			verificationAccepted := outcome.Result.Verifies
			if verificationAccepted && outcome.Result.Verification != nil &&
				outcome.Result.Verification.TaskSpecific && !evidence.metadataOnlyMutation() {
				// A repository check script only proves metadata-only work. A
				// code or asset edit still requires a standard recognized check.
				verificationAccepted = false
			}
			if definite {
				// The mutation block above already recorded the change.
			} else if mutationIntent && outcome.Result.Executes && !outcome.ReadOnly() &&
				!outcome.Result.Observation && !verificationAccepted &&
				txOutcome == "" && len(outcome.Result.StagedChanges) == 0 {
				// Without a captured journal the runtime cannot prove this
				// process did not change the repository, so a mutation
				// objective must verify after it. A read-only authorization is
				// the exception: the sandbox prevented a write, so an
				// investigation execution (FUZZ probing the service) does not
				// create a verification debt. A transaction receipt already
				// accounts for what changed, so it is not ambiguous.
				evidence.lastAmbiguousExecution = position
				if !journalCaptured {
					// A captured journal is the authority on what changed, but
					// it only records the net diff: it cannot order a change
					// against the check. The completion evaluator compares the
					// journal's verification and run-end identities, which is
					// the proof the conservative command-shape rule stands in
					// for here.
					evidence.lastPotentialMutation = position
				}
			}
			if outcome.Result.Executes && outcome.Result.Finished {
				evidence.executed = true
			}
			if outcome.Result.Runtime != nil {
				// The live runtime observation is stronger than a finished
				// command and is the only evidence a runtime objective accepts.
				evidence.runtimeObserved = true
				evidence.lastRuntime = position
				evidence.executed = true
			}
			if verificationAccepted {
				// A successful check proves a process ran and completed even
				// when the tool cannot report an Executes/Finished pair (a
				// delegated child, for example).
				evidence.executed = true
				evidence.lastVerification = position
				evidence.verifications = append(evidence.verifications, verificationRecord{
					position: position,
					evidence: outcome.Result.Verification,
				})
				// Bind the check to the transaction shadow it observed. A
				// host check (empty TransactionID) never marks a staged
				// transaction verified. A compound command that staged and
				// checked in one outcome verifies its own staged changes.
				txVerifyID := ""
				if outcome.Result.Verification != nil {
					txVerifyID = strings.TrimSpace(outcome.Result.Verification.TransactionID)
				}
				if txVerifyID != "" {
					tx := evidence.transaction(txVerifyID)
					if position >= tx.lastChange {
						tx.verified = position
						tx.stale = false
					}
				} else if len(touchedTxs) > 0 {
					for _, id := range touchedTxs {
						tx := evidence.transaction(id)
						if position >= tx.lastChange {
							tx.verified = position
							tx.stale = false
						}
					}
				}
				// A successful verification is evidence that the final state
				// is sound, so earlier failures no longer block completion.
				evidence.pendingFailures = map[string]int{}
				evidence.pendingFailureClasses = map[string]string{}
				evidence.pendingFailureLabels = map[string]string{}
				evidence.unmetChecks = nil
			}
			if evidence.pendingFailures[outcome.ToolName] > 0 {
				// Any later success of the same capability supersedes its
				// earlier failures. Keeping a count would make two probes of
				// different coordinates require two successes, so a model that
				// recovered once would still be reported as unrecovered.
				delete(evidence.pendingFailures, outcome.ToolName)
				delete(evidence.pendingFailureClasses, outcome.ToolName)
				delete(evidence.pendingFailureLabels, outcome.ToolName)
			}
			position++
		}
	}
	// An active staged transaction is a definite observed change in the
	// candidate workspace. If its changed bytes were not verified after the
	// latest change, it remains one review boundary; if they were, the normal
	// scalar ordering (lastVerification >= lastPotentialMutation) holds.
	for id, tx := range evidence.transactions {
		if len(tx.changes) == 0 {
			continue
		}
		if tx.verified < tx.lastChange {
			evidence.stagedUnverified++
		}
		for path, change := range tx.changes {
			if change.IsTypeChange() {
				evidence.stagedTypeChanges[id] = append(evidence.stagedTypeChanges[id], path)
			}
		}
		if paths := evidence.stagedTypeChanges[id]; len(paths) > 0 {
			evidence.stagedTypeChanges[id] = uniqueSorted(paths)
		}
		evidence.mutated = true
		if tx.lastChange > evidence.lastPotentialMutation {
			evidence.lastPotentialMutation = tx.lastChange
		}
		if evidence.firstMutation < 0 || tx.lastChange < evidence.firstMutation {
			evidence.firstMutation = tx.lastChange
		}
	}
	if len(evidence.stagedTypeChanges) == 0 {
		evidence.stagedTypeChanges = nil
	}
	return evidence
}

// metadataOnlyMutation reports whether every currently active change is
// release/documentation metadata. Active transaction paths are read from the
// live transaction map so an abort retires them before the decision.
func (e completionEvidence) metadataOnlyMutation() bool {
	if e.mutationUnattributed {
		return false
	}
	paths := make([]string, 0, len(e.hostMutationPaths)+2)
	for path := range e.hostMutationPaths {
		paths = append(paths, path)
	}
	for _, tx := range e.transactions {
		if tx == nil {
			continue
		}
		for path := range tx.changes {
			paths = append(paths, path)
		}
	}
	return MetadataOnlyPaths(paths)
}

// transaction returns the evidence record for id, creating it on first use.
func (e *completionEvidence) transaction(id string) *transactionEvidence {
	if e.transactions == nil {
		e.transactions = map[string]*transactionEvidence{}
	}
	tx, ok := e.transactions[id]
	if !ok {
		tx = &transactionEvidence{changes: map[string]StagedChange{}, lastChange: -1, verified: -1}
		e.transactions[id] = tx
	}
	return tx
}

// stagedUnverifiedReason names why an active transaction still blocks
// completion. A commit conflict explicitly reports the stale receipt; every
// other case is the ordinary unverified shadow.
func stagedUnverifiedReason(e completionEvidence) string {
	ids := make([]string, 0, len(e.transactions))
	for id := range e.transactions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		tx := e.transactions[id]
		if tx != nil && tx.stale {
			return fmt.Sprintf("agent-tx transaction %s verification receipt is STALE after a commit conflict; the transaction remains active and must be re-verified in its shadow or aborted (tx abort %s)", id, id)
		}
	}
	for _, id := range ids {
		tx := e.transactions[id]
		if tx == nil || tx.verified >= tx.lastChange || len(tx.changes) == 0 {
			continue
		}
		paths := make([]string, 0, len(tx.changes))
		for path := range tx.changes {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		return fmt.Sprintf("agent-tx transaction %s holds staged changes not verified inside the transaction: %s; verify the staged changes in its shadow or abort before commit (tx abort %s)",
			id, strings.Join(paths, ", "), id)
	}
	return "an active agent-tx transaction holds staged changes that were not verified inside the transaction; verify the staged changes in its shadow or commit it and re-check the host"
}

// stagedTypeChangeReason names every active transaction whose staged files
// include a symlink/file typechange, with the exact paths and remediation.
func stagedTypeChangeReason(e completionEvidence) string {
	if len(e.stagedTypeChanges) == 0 {
		return ""
	}
	ids := make([]string, 0, len(e.stagedTypeChanges))
	for id := range e.stagedTypeChanges {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		paths := e.stagedTypeChanges[id]
		if len(paths) == 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf(
			"agent-tx transaction %s staged typechange on %s: symlink materialized as a regular file; discard or restore the symlinks before commit (tx abort %s)",
			id, strings.Join(paths, ", "), id))
	}
	return strings.Join(parts, "; ")
}

// stagedTransactionForPath returns the active transaction holding a staged
// path, or "" when the path is not a current shadow change.
func stagedTransactionForPath(e completionEvidence, path string) string {
	path = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(path)), "./")
	if path == "" {
		return ""
	}
	ids := make([]string, 0, len(e.transactions))
	for id := range e.transactions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		tx := e.transactions[id]
		if tx == nil {
			continue
		}
		if _, ok := tx.changes[path]; ok {
			return id
		}
	}
	return ""
}

// observedExecutionEvidence reports whether the run observed a process
// execution or a check/runtime result, rather than only reading source. A
// defect verdict without this evidence is a candidate finding, not a proven
// production-reachable defect. A refused call and a discovery-only check do
// not count: neither executed the behaviour the verdict is about.
func observedExecutionEvidence(turns []Turn) bool {
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.Refused() {
				continue
			}
			result := outcome.Result
			if result.Executes || result.Finished || result.Verifies ||
				result.Runtime != nil || result.Diagnosis != nil {
				return true
			}
			if outcome.ToolName == "check" {
				mode := strings.ToLower(strings.TrimSpace(detailString(result.Details, "mode")))
				status := strings.ToUpper(strings.TrimSpace(detailString(result.Details, "status")))
				if mode == "run" && status != "" && status != "NOT_RUN" &&
					status != "DISCOVERED" && status != "UNAVAILABLE" {
					return true
				}
			}
		}
	}
	return false
}

// terminalDefectVerdict returns the latest terminal SAFE/BUG conclusion. A
// later terminal conclusion (for example UNRESOLVED) supersedes an earlier
// defect verdict, so only the newest terminal record decides.
func terminalDefectVerdict(turns []Turn) (contract.ConclusionVerdict, bool) {
	for i := len(turns) - 1; i >= 0; i-- {
		for j := len(turns[i].Results) - 1; j >= 0; j-- {
			outcome := turns[i].Results[j]
			if outcome.ToolName != "conclude" || outcome.Result.IsError || outcome.Refused() {
				continue
			}
			status := strings.ToUpper(strings.TrimSpace(detailString(outcome.Result.Details, "status")))
			if status != "FINAL" {
				continue
			}
			verdict := contract.ConclusionVerdict(strings.ToUpper(strings.TrimSpace(
				detailString(outcome.Result.Details, "verdict"))))
			if verdict == contract.VerdictSafe || verdict == contract.VerdictBug {
				return verdict, true
			}
			return "", false
		}
	}
	return "", false
}

// staticDefectVerdict reports a SAFE/BUG conclusion recorded from static
// review only: no successful execution or reproduction was observed.
func staticDefectVerdict(turns []Turn) (contract.ConclusionVerdict, bool) {
	verdict, ok := terminalDefectVerdict(turns)
	if !ok || observedExecutionEvidence(turns) {
		return "", false
	}
	return verdict, true
}

// delegationCommandForOutcome returns the delegation command a bash, check,
// verify, or wait outcome belongs to, or "" for ordinary calls.
func delegationCommandForOutcome(outcome ToolOutcome) string {
	switch outcome.ToolName {
	case "bash", "check", "verify":
		command := detailString(outcome.Args, "command")
		if command == "" {
			command = detailString(outcome.Result.Details, "command")
		}
		if contract.DelegationCommand(command) {
			return command
		}
	case "wait":
		command := detailString(outcome.Result.Details, "command")
		if contract.DelegationCommand(command) {
			return command
		}
	}
	return ""
}

// observeDelegationOutcome records the child's structured or textual result
// independent of the shell wrapper's exit status. A fresh delegation attempt
// supersedes the prior one; only a completed structured verdict sets delegated.
func (e *completionEvidence) observeDelegationOutcome(outcome ToolOutcome, command string) {
	e.delegationAttempted = true
	e.delegated = false
	e.delegationProviderFailure = ""
	e.delegationFailure = ""
	e.delegationChecks = nil
	e.delegationClasses = nil
	if outcome.Refused() || outcome.Result.Rejected() {
		e.delegationFailure = "the delegated child launch was refused"
		return
	}
	if reason := contract.ProviderFailureReason(outcome.Result.Text); reason != "" {
		e.delegationProviderFailure = reason
		e.delegationFailure = "provider failure: " + reason
	}
	if result, ok := contract.DelegatedResultFromDetails(outcome.Result.Details); ok {
		if result.ProviderFailure {
			reason := result.ProviderFailureReason
			if reason == "" {
				reason = "provider unavailable"
			}
			e.delegationProviderFailure = reason
			e.delegationFailure = "provider failure: " + reason
			return
		}
		if !result.OK || !strings.EqualFold(result.State, "COMPLETED") {
			reason := strings.TrimSpace(result.Reason)
			if reason == "" {
				reason = strings.TrimSpace(result.State)
			}
			if reason == "" {
				reason = "child reported no completion"
			}
			e.delegationFailure = reason
			return
		}
		if outcome.Result.IsError {
			e.delegationFailure = "child reported completion but the command exited failed"
			return
		}
		if outcome.Result.Executes && !outcome.Result.Finished {
			e.delegationFailure = "the delegated child was launched but has not completed"
			return
		}
		if result.Mutated && !result.Verified {
			e.delegationFailure = "the delegated child reported a change without successful verification"
			return
		}
		if e.delegationProviderFailure != "" {
			return
		}
		e.delegated = true
		e.delegationChecks = append([]string(nil), result.VerificationChecks...)
		e.delegationClasses = append([]string(nil), result.VerificationClasses...)
		return
	}
	if outcome.Result.IsError {
		reason := strings.TrimSpace(firstLineText(outcome.Result.Text))
		if reason == "" {
			reason = "child command failed"
		}
		e.delegationFailure = reason
		return
	}
	if outcome.Result.Executes && !outcome.Result.Finished {
		e.delegationFailure = "the delegated child was launched but has not completed"
		return
	}
	// No structured child verdict: a shell exit zero is not completion
	// evidence for delegated engineering work.
	e.delegationFailure = "the delegated child finished without structured completion evidence"
}

// firstLineText returns the first non-empty line, bounded for the reason.
func firstLineText(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			if len(trimmed) > 200 {
				trimmed = trimmed[:200]
			}
			return trimmed
		}
	}
	return ""
}

// applyMutationProvenance merges the host's journal evidence into the turn
// scan.
//
// A shell command such as "npx create-next-app ." can change the repository
// without the tool being able to report the resulting paths, so the turn scan
// cannot see a definite mutation. The journal captured the actual diff; that is
// runtime evidence of a change, not a model claim. The mutation position is the
// start of the turn whose batch first could mutate, so a check that ran before
// that turn cannot satisfy the verification obligation.
func applyMutationProvenance(evidence *completionEvidence, turns []Turn, provenance MutationProvenance) {
	if evidence == nil || !provenance.Captured {
		return
	}
	changes := repositoryChanges(provenance.Changes)
	if len(changes) == 0 {
		return
	}
	evidence.mutated = true
	position := MutationTurnPosition(turns, provenance.Turn)
	if provenance.HasOutcomeIndex {
		// The mutation's own run position is stable. A turn index is not: the
		// turn list may be compacted by the time completion runs, which used
		// to move the journal before a baseline check that actually preceded
		// it.
		position = provenance.OutcomeIndex
	}
	if position > evidence.lastPotentialMutation {
		evidence.lastPotentialMutation = position
	}
	// An explicit mutation outcome is the authoritative position. The journal
	// is opened before the first call that *can* mutate, which can be an
	// earlier read-only verify; moving the change back to that boundary would
	// put it before a baseline that actually preceded the write.
	if evidence.firstMutation < 0 {
		evidence.firstMutation = position
	}
}

// MutationTurnPosition returns the run position of the first outcome in a
// turn. It lets the host record journal evidence at the same observation order
// the completion evaluator uses.
func MutationTurnPosition(turns []Turn, turn int) int {
	if turn <= 0 {
		return 0
	}
	position := 0
	for index, item := range turns {
		if index >= turn {
			break
		}
		position += len(item.Results)
	}
	return position
}

// outstandingCalls counts the last turn's results that represent work the run
// left undone. A refusal is a control decision: the call did not run and the
// runtime did not leave it pending, so it is never outstanding. Counting it
// would make an answered turn undecidable forever merely because the model
// proposed one action the runtime had already closed.
func outstandingCalls(turn Turn) int {
	count := 0
	for _, outcome := range turn.Results {
		if outcome.Refused() || outcome.Result.Rejected() {
			// Neither ran. A refusal is a control decision and a malformed
			// call never reached the capability, so neither leaves work
			// outstanding.
			continue
		}
		count++
	}
	return count
}

func needsReview(format string, args ...any) Completion {
	return Completion{State: CompletionNeedsReview, Reason: fmt.Sprintf(format, args...)}
}

// needsReviewIssues is needsReview with the machine-readable claims behind
// the verdict. The issues come from the assessment that produced the reason,
// never a second audit.
func needsReviewIssues(issues []contract.GroundingIssue, format string, args ...any) Completion {
	return Completion{State: CompletionNeedsReview, Reason: fmt.Sprintf(format, args...), Issues: issues}
}

// SpecAdvisoryMissingAcceptance is the default non-blocking task-creation
// advisory for a mutation request that names no verifiable target or check.
const SpecAdvisoryMissingAcceptance = "the request does not name a verifiable target or behavioural check"

// SpecAdvisory returns the task-creation advisory for a contract, or "" when
// the request already names a verifiable target or behavioural check. It is a
// non-blocking hint: once a passing check follows an in-scope change the task
// completes and the advisory never drives a NEEDS_REVIEW boundary.
func SpecAdvisory(intent contract.IntentContract) string {
	if intent.Kind != contract.ObjectiveMutation || !intent.Ambiguous {
		return ""
	}
	for _, issue := range intent.Issues {
		if trimmed := strings.TrimSpace(issue); trimmed != "" {
			return trimmed
		}
	}
	return SpecAdvisoryMissingAcceptance
}

// unpublishedAnswerReason states why a non-empty turn is not an answer.
//
// It names the publication decision, not the model's prose: a rejected
// candidate may look complete, but the review refused it and no host could
// present it. The rejected review is the control plane's own boundary and is
// safe to show; a superseded candidate stays internal and is described only as
// an uncommitted correction.
func unpublishedAnswerReason(turn Turn) string {
	switch turn.Answer {
	case AnswerRejected:
		if review := strings.TrimSpace(turn.AnswerReview); review != "" {
			return "the answer was not published: " + review
		}
		return "the answer was not published: the publication review refused it"
	case AnswerSuperseded:
		return "the final candidate was replaced by an internal correction and was not committed"
	case AnswerNarration:
		return "the run ended with narration, not a committed answer"
	default:
		return "the run produced no committed answer"
	}
}

// rejectedDraftIssues returns the claim findings of a terminal refusal.
//
// Completion still needs the exact claims for NEEDS_REVIEW; the review already
// attached them to the draft, so re-auditing refused prose or reporting only a
// prose reason would lose the machine-readable boundary the task records.
func rejectedDraftIssues(turn Turn) []contract.GroundingIssue {
	if turn.Answer != AnswerRejected || turn.Draft == nil {
		return nil
	}
	return turn.Draft.ReviewIssues()
}

// pendingFailureVetoes reports whether an unrecovered tool failure still
// invalidates the answer.
//
// The evidence review is the runtime's statement that the objective's required
// observations are missing. When it is non-empty, every pending failure is part
// of that gap and must veto. When it is empty, the evidence contract is
// satisfied: an unavailable alternative provider is a real failure worth
// reporting, but it did not prevent the proof, so it cannot veto the answer.
// Verification and runtime failures stay hard vetoes because they contradict
// the final state the proof depends on, not merely one acquisition path. A
// control refusal (authorization, invalid arguments, correction budget) never
// ran and is excluded earlier as a rejection, not a pending failure.
//
// An informational objective with no required verification is different for
// one class: a `verify` call used as a probe observes the artifact and fails
// precisely when the defect exists. A review that demonstrates a traversal
// produces "verification: FAIL" as its finding; treating that as an
// unrecovered failure withheld the review that found the bug. Runtime and
// capability failures still veto: they may have prevented the evidence the
// answer needs. The evidence review remains authoritative about whether the
// answer's claims are supported.
func pendingFailureVetoes(evidence completionEvidence, evidenceReview string, intent contract.IntentContract) bool {
	observationalProbe := intent.Kind == contract.ObjectiveInformational &&
		len(intent.Verification) == 0
	diagnosticConclusion := evidence.terminalConclusion &&
		(intent.Kind == contract.ObjectiveExecution || intent.Kind == contract.ObjectiveInformational)
	if strings.TrimSpace(evidenceReview) != "" {
		if observationalProbe && onlyVerificationProbeFailures(evidence) {
			return false
		}
		return true
	}
	for tool, class := range evidence.pendingFailureClasses {
		switch class {
		case ToolFailureVerification:
			if observationalProbe && tool == "verify" {
				continue
			}
			if diagnosticConclusion {
				continue
			}
			return true
		case ToolFailureInsufficient, ToolFailureRuntime:
			return true
		}
	}
	return false
}

// onlyVerificationProbeFailures reports that every pending failure is a
// failed `verify` call. The tool name matters: a failed bash test run is a
// capability or runtime observation the answer may need to account for, while
// a `verify` probe is the runtime's own check and its failure can be the
// finding. A mixed failure set is not an observation the review can publish
// around.
func onlyVerificationProbeFailures(evidence completionEvidence) bool {
	if len(evidence.pendingFailureClasses) == 0 {
		return false
	}
	for tool, class := range evidence.pendingFailureClasses {
		if tool != "verify" || class != ToolFailureVerification {
			return false
		}
	}
	return true
}

// SourceSyntaxIssue is one parser-backed final verification failure for a
// changed source file. The agent kernel owns this contract; the host owns the
// parser implementation through CompletionInput.SourceSyntax.
type SourceSyntaxIssue struct {
	// Path is the repository-relative file coordinate.
	Path string
	// Parser names the parser that rejected the file.
	Parser string
	// Detail is a bounded source-free diagnostic.
	Detail string
}

// CompletionInput is the evidence a task-aware completion decision uses.
//
// Turns are observations from the loop. The contract is the bounded expectation
// extracted from the user's request. Snapshot is the pre-run state of the
// contract targets; Resolver is the existing structural index used to
// re-locate symbols after the run. None of these can authorize execution.
type CompletionInput struct {
	// Turns are the completed loop turns.
	Turns []Turn
	// Contract is the user intent contract.
	Contract contract.IntentContract
	// Snapshot is the pre-run target state, or nil when none was captured.
	Snapshot *TargetSnapshot
	// Resolver locates symbols and packages after the run.
	Resolver StructuralResolver
	// Root is the workspace root, used when no snapshot carries one.
	Root string
	// EvidenceReview is an optional runtime evidence verdict. A non-empty
	// value means the cognitive layer judged the evidence insufficient,
	// conflicting, or blocked at the last request. It can only downgrade a
	// completion; the completion evaluator still owns the final decision.
	EvidenceReview string
	// PriorChange reports that the durable task already recorded a current
	// observed change before this run. A resumed turn that only verifies that
	// change must not be refused as "no change was observed"; the durable
	// completion boundary still requires the verification to follow the change
	// and cover the contract. It can only enable that boundary, never complete
	// the objective by itself.
	PriorChange bool
	// Mutations is the run-level workspace mutation evidence captured by the
	// host's edit journal. It attributes a shell mutation whose paths the
	// command text cannot reveal. It is runtime evidence, never model output,
	// and an empty Captured=false value must stay unattributed.
	//
	// When Captured is true the journal also bounds a write-capable execution
	// after the last check. It pins VerifiedTree at the check and FinalTree at
	// run end; equal identities prove nothing changed after the check, and an
	// unclassified execution that changed an already-expected path reopens the
	// obligation when they differ. Without a captured journal the command's
	// write capability is the only evidence available, so any write-capable
	// execution still owes a later check.
	Mutations MutationProvenance
	// Provenance summarizes what kind of evidence the run can truthfully rely
	// on. It can only downgrade completion: an explicit external requirement
	// that was never observed, or a documentation-only claim presented as an
	// implementation fact, is a review boundary.
	Provenance EvidenceProvenance
	// UnresolvedTargets names symbol or package targets the runtime looked for
	// and established this repository does not contain. The projection
	// downgraded those requirements after its bounded acquisition budget; the
	// evaluator must agree, or the same heuristic target becomes a review
	// boundary after it stopped being an obligation.
	UnresolvedTargets []string
	// UnresolvedFacets names the evidence facets the runtime established are
	// unobtainable from the offered capabilities. The projection records them
	// at request time; the evaluator reads that state so an answer that names
	// the facet as UNKNOWN is the completed limitation, not a review.
	UnresolvedFacets []string
	// VerificationLimitation is non-empty when the run established that the
	// workspace has no supported verification command. It is the control
	// plane's observation, never model text: completion reports the change
	// with a limited verification instead of demanding a check that cannot
	// run.
	VerificationLimitation string
	// SourceSyntax is the host's parser-backed final syntax check for the
	// changed source paths. It is a finalization gate, not a per-edit refusal:
	// the host may skip unsupported languages and missing files, and the
	// kernel reports only concrete parser rejections as a review reason.
	SourceSyntax func(root string, paths []string) []SourceSyntaxIssue
}

// Alignment is the bounded semantic verdict.
type Alignment string

// Alignment values.
const (
	// AlignmentNotApplicable means the request had no mutation or check that
	// needs a semantic judgement.
	AlignmentNotApplicable Alignment = "not_applicable"
	// AlignmentAligned means deterministic evidence matches the contract.
	AlignmentAligned Alignment = "aligned"
	// AlignmentUncertain means the evidence cannot establish alignment.
	AlignmentUncertain Alignment = "uncertain"
	// AlignmentMisaligned means the evidence contradicts the contract.
	AlignmentMisaligned Alignment = "misaligned"
)

// Assessment is the semantic layer's result. It is untrusted interpretation of
// deterministic evidence: it can only downgrade completion, never authorize an
// action or stand in for a missing target change.
type Assessment struct {
	// Alignment is the verdict.
	Alignment Alignment
	// Rationale explains the verdict in evidence terms.
	Rationale string
	// Evidence is the bounded evidence set the verdict used.
	Evidence []string
}

// BehavioralEvidence is what the successful checks actually covered.
type BehavioralEvidence struct {
	// RequiredScopes are the package directories the contract and targets
	// require the checks to cover.
	RequiredScopes []string
	// CoveredScopes are the required scopes a successful check covered.
	CoveredScopes []string
	// MissingScopes are the required scopes no successful check covered.
	MissingScopes []string
	// Verifications counts successful checks after the last change.
	Verifications int
	// StaticVerifications, TestVerifications, and BehavioralVerifications
	// partition those checks by what they actually observed. A static check
	// can close a build/scope requirement; only a behavioral check can support
	// a claim about runtime behavior.
	StaticVerifications     int
	TestVerifications       int
	BehavioralVerifications int
	// Satisfied reports whether every behavioural requirement was met.
	Satisfied bool
	// LayoutProofMissing reports that a passing behavioral check did not
	// establish the requested rendered layout outcome or the changed rendered
	// surface. It is not ProofBehaviorVerified even though a check passed.
	LayoutProofMissing bool
	// DiagnosisRequired reports that the contract states a defect and must
	// therefore bind the recovery to a pre-change failing observation.
	DiagnosisRequired bool
	// DiagnosisSatisfied reports whether a failing observation of the same
	// target preceded the change.
	DiagnosisSatisfied bool
	// DiagnosedTargets are the distinct targets observed failing before the
	// change, for audit and review.
	DiagnosedTargets []string
	// DiagnosisDetail explains a missing or mismatched causal link.
	DiagnosisDetail string
	// BaselineRequired reports that the contract adds a behavior that did not
	// exist, so the same target must be observed lacking it before the change.
	BaselineRequired bool
	// BaselineSatisfied reports whether a pre-change failure of the requested
	// behavior was observed on the target the post-change check recovered.
	BaselineSatisfied bool
	// BaselineDetail explains a missing or mismatched baseline observation.
	BaselineDetail string
	// Detail explains a failure.
	Detail string
}

// pendingFailureNames renders the tools with unrecovered failures so the
// review reason names the capability and, when known, the exact failed check
// command or name instead of saying only "a tool call".
func pendingFailureNames(failures map[string]int, classes, labels map[string]string) string {
	names := make([]string, 0, len(failures))
	for name, count := range failures {
		label := name
		if detail := strings.TrimSpace(labels[name]); detail != "" {
			if !strings.Contains(detail, name) {
				label += " (" + detail + ")"
			} else {
				label = detail
			}
		}
		if class := strings.TrimSpace(classes[name]); class != "" {
			label += " [" + class + "]"
		}
		if count > 1 {
			label += fmt.Sprintf(" x%d", count)
		}
		names = append(names, label)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// failedCheckLabel extracts the concrete failed check command or name from a
// tool outcome when the producer recorded one.
func failedCheckLabel(outcome ToolOutcome) string {
	if outcome.Result.Diagnosis != nil {
		if command := strings.TrimSpace(outcome.Result.Diagnosis.Command); command != "" {
			return command
		}
	}
	details, ok := outcome.Result.Details.(map[string]any)
	if !ok {
		return ""
	}
	if outcome.ToolName == "check" || outcome.ToolName == "verify" {
		if names := checkDetailNames(details, true); len(names) > 0 {
			return strings.Join(names, ", ")
		}
		if verification, ok := details["verification"].(map[string]any); ok {
			if names := checkDetailNames(verification, true); len(names) > 0 {
				return strings.Join(names, ", ")
			}
		}
	}
	if command := detailString(details, "command"); command != "" {
		return command
	}
	return ""
}

// recordUnmetChecks records concrete check names whose status is skipped,
// unavailable, or failed so a required-check review can cite them.
func (e *completionEvidence) recordUnmetChecks(outcome ToolOutcome) {
	if outcome.ToolName != "check" && outcome.ToolName != "verify" {
		return
	}
	details, ok := outcome.Result.Details.(map[string]any)
	if !ok {
		return
	}
	names := checkDetailNames(details, false)
	if len(names) == 0 {
		if verification, ok := details["verification"].(map[string]any); ok {
			names = checkDetailNames(verification, false)
		}
	}
	if len(names) == 0 {
		if status := strings.ToUpper(strings.TrimSpace(detailString(details, "status"))); status != "" &&
			status != "PASS" && status != "PASSED" && status != "OK" {
			if command := detailString(details, "command"); command != "" {
				names = append(names, command)
			} else if outcome.ToolName != "" {
				names = append(names, outcome.ToolName)
			}
		}
	}
	for _, name := range names {
		e.unmetChecks = appendUniqueString(e.unmetChecks, name)
	}
}

// checkDetailNames extracts the commands/names of checks whose status is not
// PASS. failedOnly narrows the result to explicit FAIL entries for the failure
// reason; otherwise skipped/skipped-precondition/unavailable/NOT_RUN entries
// are included too.
func checkDetailNames(details map[string]any, failedOnly bool) []string {
	raw, ok := details["checks"]
	if !ok {
		raw = details["evidence"]
	}
	var names []string
	switch raw.(type) {
	case []map[string]any, []any:
	default:
		return nil
	}
	add := func(item map[string]any) {
		status := strings.ToUpper(strings.TrimSpace(detailString(item, "status")))
		if status == "" || status == "PASS" || status == "PASSED" || status == "OK" {
			return
		}
		if failedOnly && status != "FAIL" && status != "FAILED" {
			return
		}
		label := detailString(item, "command")
		if label == "" {
			label = detailString(item, "name")
		}
		if label == "" {
			label = detailString(item, "target")
		}
		if label == "" {
			label = detailString(item, "kind")
		}
		if label != "" {
			names = append(names, label)
		}
	}
	switch list := raw.(type) {
	case []map[string]any:
		for _, item := range list {
			add(item)
		}
	case []any:
		for _, entry := range list {
			if item, ok := entry.(map[string]any); ok {
				add(item)
			}
		}
	}
	return names
}

// finalSourceSyntaxIssue renders the host's parser-backed final source check
// as one bounded review reason. It is a finalization gate: unsupported files
// are not returned by the host, and a parser rejection blocks completion with
// the path, parser identity, and first located diagnostic.
func finalSourceSyntaxIssue(check func(string, []string) []SourceSyntaxIssue, root string, paths []string) string {
	if check == nil || strings.TrimSpace(root) == "" || len(paths) == 0 {
		return ""
	}
	issues := check(root, paths)
	if len(issues) == 0 {
		return ""
	}
	sorted := append([]SourceSyntaxIssue(nil), issues...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	const maxNamed = 5
	parts := make([]string, 0, min(len(sorted), maxNamed)+1)
	for index, issue := range sorted {
		if index >= maxNamed {
			parts = append(parts, fmt.Sprintf("(+%d more)", len(sorted)-maxNamed))
			break
		}
		path := strings.TrimSpace(issue.Path)
		if path == "" {
			path = "changed source"
		}
		detail := strings.TrimSpace(issue.Detail)
		if detail == "" {
			detail = "parser rejected the source"
		}
		if parser := strings.TrimSpace(issue.Parser); parser != "" {
			detail = parser + ": " + detail
		}
		parts = append(parts, path+": "+detail)
	}
	return "parser-backed final verification rejected changed source: " + strings.Join(parts, "; ")
}

// EvaluateTaskCompletion derives a completion verdict from a task contract and
// runtime evidence.
//
// It extends EvaluateCompletion: the run-shape and failure rules are identical,
// and the evidence scan is shared. The additions are deterministic target
// checks, verification-scope matching, and a bounded semantic assessment that
// can only downgrade the result. Semantic uncertainty is always NEEDS_REVIEW.
//
// The answer input is the final turn's published text (Turn.AnswerText), not
// every word the model emitted: a candidate the publication gate withheld may
// still exist in the turn for audit and repair, but it cannot satisfy the
// answer condition.
func EvaluateTaskCompletion(input CompletionInput) Completion {
	if len(input.Turns) == 0 {
		return needsReview("the run produced no completed turn")
	}
	for _, turn := range input.Turns {
		if turn.Err != nil {
			return needsReview("the run ended with an execution error: %v", turn.Err)
		}
	}
	last := input.Turns[len(input.Turns)-1]
	if outstandingCalls(last) > 0 {
		return needsReview("the run stopped with tool calls still outstanding")
	}
	if last.Assistant.ProtocolResidue {
		return needsReview("the model emitted serialized tool syntax that could not be normalized")
	}
	// The answer is the turn's published prose, not every word the model
	// emitted. A candidate the publication gate withheld keeps its raw text for
	// audit and repair; treating that text as the answer here certified a
	// completion for prose no host was allowed to show.
	answer := last.AnswerText()

	intent := input.Contract
	if intent.Kind == "" {
		return needsReview("no intent contract was supplied")
	}
	evidence := scanCompletionEvidence(input.Turns, intent.Kind == contract.ObjectiveMutation, input.Mutations.Captured)
	applyMutationProvenance(&evidence, input.Turns, input.Mutations)
	suppressedUnrelatedFailure := false
	if len(evidence.pendingFailures) > 0 {
		root := input.Root
		if input.Snapshot != nil && input.Snapshot.Root != "" {
			root = input.Snapshot.Root
		}
		if unrelatedCheckFailure(root, input.Turns, input.Snapshot, input.Mutations, evidence) {
			suppressedUnrelatedFailure = true
		} else if pendingFailureVetoes(evidence, input.EvidenceReview, input.Contract) {
			return needsReview("a tool call failed and no later success or verification recovered it: %s",
				pendingFailureNames(evidence.pendingFailures, evidence.pendingFailureClasses, evidence.pendingFailureLabels))
		}
	}
	// A symlink/materialization typechange in an active transaction shadow is
	// an objective side-effect hazard independent of contract ambiguity. It
	// drives a concrete review reason with the exact paths and remediation.
	if reason := stagedTypeChangeReason(evidence); reason != "" {
		return needsReview("%s", reason)
	}
	// A conditional mutation starts in the investigation phase. Until a change
	// is actually observed (or a durable prior change exists), the turn is
	// judged as the answer the request asked for first, not as a failed change.
	// The original contract is restored for the mutation branch and still owns
	// target, verification, and grounding rules once a change exists.
	deferredPhase := intent.Kind == contract.ObjectiveMutation &&
		intent.ConditionalMutation && !evidence.mutated && !input.PriorChange
	effective := intent
	if deferredPhase {
		effective = intent.InformationalPhase()
	}
	specAdvisory := SpecAdvisory(effective)
	delegatedRun := contract.DelegatedExecutionRequested(effective.Objective)
	if delegatedRun {
		switch {
		case !evidence.delegationAttempted:
			return needsReview("the delegated engineering agent was not launched")
		case evidence.delegationProviderFailure != "":
			return needsReview("the delegated run was blocked by a provider failure: %s", evidence.delegationProviderFailure)
		case evidence.delegationFailure != "":
			return needsReview("the delegated run did not complete: %s", evidence.delegationFailure)
		case !evidence.delegated:
			return needsReview("the delegated run ended without required child completion evidence")
		}
	}
	if effective.Kind == contract.ObjectiveMutation && !evidence.mutated && !input.PriorChange {
		return needsReview("the request asked for a repository change but no change was observed")
	}
	if effective.Kind == contract.ObjectiveInformational && !effective.Deferred &&
		contract.ImperativeActionRequested(effective.Objective) &&
		!evidence.executed && !evidence.delegated && !evidence.runtimeObserved {
		// The model may describe the action, admit it was not performed, and
		// publish that prose, but a description is not the requested state
		// transition. This is the defense for a legacy or misclassified
		// informational contract; the classifier now routes the directive as
		// execution, which makes the same requirement explicit earlier.
		return needsReview("the request asked for an action to be performed; no successful execution was observed")
	}
	if effective.Kind == contract.ObjectiveExecution &&
		effective.ExecutionMode == contract.ExecutionRuntime && !evidence.runtimeObserved {
		// "Run this project" is not proven by any process that finished. The
		// environment probe that satisfied an earlier classifier ("node -v &&
		// npm -v") is real execution, but it is not the requested execution.
		// A clean stop, a model claim, and a successful exit code are all
		// insufficient without an observed live runtime.
		return needsReview("the request asked to run the project's runtime but no live runtime observation was made; " +
			"launch the project's entry point and observe it reach readiness and answer a check")
	}
	if effective.Kind == contract.ObjectiveExecution && len(effective.Verification) == 0 && !evidence.executed {
		// A clean model stop is not execution evidence. A started background
		// job is not finished execution evidence either: its outcome is only
		// known when wait observes it.
		return needsReview("the request asked for execution but no successful execution was observed")
	}
	if effective.Kind == contract.ObjectiveInformational && strings.TrimSpace(answer) == "" {
		// A genuinely empty message keeps its original empty-answer reason. A
		// message that exists but was withheld is a publication decision, and
		// the completion verdict must agree with what the host could show.
		if strings.TrimSpace(last.Assistant.Text()) == "" {
			return needsReview("the request asked for an answer but the final assistant message was empty")
		}
		reason := unpublishedAnswerReason(last)
		if issues := rejectedDraftIssues(last); len(issues) > 0 {
			return needsReviewIssues(issues, "%s", reason)
		}
		return needsReview("%s", reason)
	}
	// Performance is a stated quality with no producing capability. It can
	// never become a successful check, so it is recorded as the completion's
	// limitation after every mandatory, measurable requirement is evaluated.
	// Returning a review here forced an unresolvable boundary even when the
	// change and its required check had succeeded.
	unmeasurable := unmeasurableObservation(effective.Verification)
	if effective.Kind == contract.ObjectiveInformational && answerIsDeferredPlan(answer) {
		// A plan is not a result. The model says "let me check…" because it
		// intends to keep acting; on a closed surface that action is refused,
		// so accepting the sentence would report a completion the user never
		// saw. This is narrower than relevance judging: it only rejects a
		// message whose every clause is an unperformed observation.
		return needsReview("the request asked for an answer but the final assistant message only announces a further action")
	}
	if evidence.stagedUnverified > 0 {
		return needsReview("%s", stagedUnverifiedReason(evidence))
	}
	limited := strings.TrimSpace(input.VerificationLimitation)
	// Verification is outstanding when the last successful check does not
	// follow the last change, or when an execution objective requires a check
	// and none ran. The position rule matters: a workspace can gain a check
	// command as part of the change itself, so a NOT_RUN observed before the
	// change is not proof that the final state cannot be checked.
	diagnosticConclusion := effective.Kind == contract.ObjectiveExecution && evidence.terminalConclusion
	delegated := evidence.delegated && delegatedRun
	if delegated && strings.TrimSpace(answer) == "" {
		return needsReview("the delegated run ended without a report; evaluate the child result before completing")
	}
	// A journal receipt proves the final source state is the one a passing
	// check observed: VerifiedTree is the source identity captured at that
	// check and FinalTree the run-end source identity. Equality is state
	// evidence, so an opaque execution or a build-output rewrite after the
	// check does not reopen the verification obligation.
	receiptCurrent := input.Mutations.Captured && input.Mutations.VerifiedTree != "" &&
		input.Mutations.VerifiedTree == input.Mutations.FinalTree
	verificationOutstanding := (evidence.lastVerification < evidence.lastPotentialMutation ||
		(effective.Kind == contract.ObjectiveExecution && len(effective.Verification) > 0 &&
			evidence.lastVerification < 0)) && !diagnosticConclusion && !delegated &&
		!receiptCurrent
	if verificationOutstanding {
		if limited == "" {
			after := evidence.lastPotentialMutation
			if after < 0 {
				after = 0
			}
			limited = verificationLimitation(input.Turns, after)
		}
		if limited == "" {
			if len(evidence.unmetChecks) > 0 {
				return needsReview("required check did not pass: %s", strings.Join(evidence.unmetChecks, ", "))
			}
			return needsReview("the repository change or execution was not followed by a successful verification")
		}
		// "No supported check command" is a property of the workspace's test
		// tooling, not of a rendered or animated outcome. It cannot stand in
		// for an observation the outcome requires: a workspace with no build
		// command is not evidence that a page loops. An unmeasurable quality
		// (timing, frame cost) is not such an obligation: no check command
		// could have established it, so the completion records it instead.
		if required := requiredObservationClass(measurableRequirements(effective.Verification)); required != "" {
			return needsReview("the request's outcome requires a %s observation, and no supported verification command cannot establish it", string(required))
		}
	} else {
		limited = ""
	}
	if input.Mutations.Captured && evidence.lastVerification >= 0 && !delegated &&
		evidence.lastAmbiguousExecution > evidence.lastVerification &&
		!receiptCurrent {
		// A write-capable execution ran after the check and its source receipt
		// does not match the run-end state. An unpinned identity is not proof
		// that the source files are still the checked state.
		return needsReview("a write-capable execution ran after the last successful check and the workspace is not the checked state; run the check again")
	}
	groundedExecutionMutation := effective.Kind != contract.ObjectiveMutation &&
		effective.Grounding != nil && effective.Grounding.MutationIntent
	if effective.Kind != contract.ObjectiveMutation && !groundedExecutionMutation &&
		evidence.mutated && !delegated {
		// The phase contract must not hide a change the request did not ask
		// for. A conditional contract still names the mutation, so this only
		// fires for a genuinely informational/execution objective.
		return needsReview("the request did not ask for a repository change but a change was observed")
	}

	root := input.Root
	if input.Snapshot != nil && input.Snapshot.Root != "" {
		root = input.Snapshot.Root
	}
	observedPaths := ObservedMutationPathsWithProvenance(root, input.Turns, input.Snapshot, input.Mutations)
	stagedChanges := StagedChangesFromTurns(input.Turns)
	resolvedTargets := ResolveAbsentNamedTargets(input.Snapshot, observedPaths)
	scoped := WithResolvedTargetScope(effective, resolvedTargets)
	acceptance := AssessAcceptance(scoped.Acceptance, root, observedPaths)
	redactionIssue := redactionPlaceholderIssue(root, observedPaths, input.Turns, input.Mutations)
	parseIssue := finalSourceSyntaxIssue(input.SourceSyntax, root, observedPaths)
	var interactionIssue string
	if !contractRequiresInteraction(effective.Verification) {
		interactionIssue = statefulUIInteractionIssue(root, observedPaths, evidence, input.Turns, input.Mutations)
	}

	var structural StructuralEvidence
	if effective.Kind == contract.ObjectiveMutation && len(effective.Targets) > 0 {
		if input.Snapshot != nil {
			structural = CheckTargetsWithStaged(input.Snapshot, input.Resolver, stagedChanges)
			structural.Checks = ApplyResolvedTargets(structural.Checks, resolvedTargets)
		} else {
			structural = TargetEvidenceWithoutSnapshot(effective)
		}
		structural = dropUnresolvedSemanticTargets(structural, unresolvedTargets(input, effective))
	}
	var classified []ClassifiedMutation
	if !delegated {
		classified = ClassifyMutations(root, input.Turns, scoped, input.Snapshot, input.Mutations)
	}
	for _, mutation := range classified {
		switch mutation.Class {
		case MutationUnexpected, MutationOutsideWorkspace:
			structural.Unexpected = append(structural.Unexpected, mutation.Path)
		case MutationUnattributed:
			structural.Unattributed = append(structural.Unattributed, mutation.Path)
		}
	}
	structural.Unexpected = uniqueSorted(structural.Unexpected)
	structural.Unattributed = uniqueSorted(structural.Unattributed)
	behavioral := AssessBehavior(scoped, input.Snapshot, evidence,
		goSourceDirectories(observedPaths))
	// A rendered layout change that alters an intrinsic-size element (a
	// canvas, image, video, or iframe) must observe that element rendered, not
	// only a neighboring container. The passing check must also keep its
	// rendered aspect ratio aligned with its intrinsic dimensions, or the
	// content is visibly stretched even when the container fits.
	if len(effective.LayoutOutcomes) > 0 && behavioral.Satisfied {
		surfaces := RequiredRenderedSurfaces(root, observedPaths, input.Turns)
		reason := AssessRenderedSurfaces(surfaces,
			passingLayoutEvidence(evidence.verificationsAfter(evidence.lastPotentialMutation)))
		if reason != "" {
			behavioral.Satisfied = false
			behavioral.LayoutProofMissing = true
			if behavioral.Detail != "" {
				behavioral.Detail += "; "
			}
			behavioral.Detail += reason
		}
	}
	assessment := AssessAlignment(scoped, structural, behavioral)
	if limited != "" {
		// Verification is unavailable, so the behavioural oracle cannot be
		// evaluated. The observed change is the alignment evidence that
		// remains; a genuine contradiction (an unexpected or outside-scope
		// change, or an unsatisfied named path target) is still reported
		// through structural and the reason list below.
		limitedIntent := scoped
		limitedIntent.Ambiguous = false
		limitedBehavioral := behavioral
		limitedBehavioral.Satisfied = true
		assessment = AssessAlignment(limitedIntent, structural, limitedBehavioral)
		if assessment.Alignment == AlignmentUncertain {
			assessment.Alignment = AlignmentAligned
			assessment.Rationale = "an observed change is the objective's evidence; verification is limited"
		}
	}

	var reasons []string
	if effective.Kind == contract.ObjectiveMutation && len(effective.Targets) > 0 {
		for _, issue := range structural.Issues {
			reasons = append(reasons, "target evidence is incomplete: "+issue)
		}
		for _, check := range structural.Checks {
			if check.Status == TargetSemantic {
				// Semantic targets are judged by mutation and verification
				// evidence, not by a matching changed path.
				continue
			}
			if check.Status != TargetSatisfied {
				reasons = append(reasons, check.Detail)
			}
		}
	}
	if len(structural.Unexpected) > 0 && !groundedExecutionMutation {
		unexpected := make([]string, 0, len(structural.Unexpected))
		for _, path := range structural.Unexpected {
			if txID := stagedTransactionForPath(evidence, path); txID != "" {
				unexpected = append(unexpected, fmt.Sprintf(
					"%s (staged in agent-tx %s; discard or restore before commit, tx abort %s)",
					path, txID, txID))
				continue
			}
			unexpected = append(unexpected, path)
		}
		reasons = append(reasons, "observed change outside the requested scope: "+
			strings.Join(unexpected, ", "))
	}
	if len(structural.Unattributed) > 0 {
		reasons = append(reasons, "observed change could not be attributed to a path: "+
			strings.Join(structural.Unattributed, ", "))
	}
	if !behavioral.Satisfied && limited == "" {
		reasons = append(reasons, behavioral.Detail)
	}
	if !acceptance.Satisfied {
		reasons = append(reasons, acceptance.Detail)
	}
	if redactionIssue != "" {
		reasons = append(reasons, redactionIssue)
	}
	if parseIssue != "" {
		reasons = append(reasons, parseIssue)
	}
	if interactionIssue != "" {
		reasons = append(reasons, interactionIssue)
	}
	if assessment.Alignment == AlignmentUncertain || assessment.Alignment == AlignmentMisaligned {
		reasons = append(reasons, assessment.Rationale)
		for _, item := range assessment.Evidence {
			already := false
			for _, reason := range reasons {
				if strings.Contains(reason, item) {
					already = true
					break
				}
			}
			if !already {
				reasons = append(reasons, "evidence: "+item)
			}
		}
	}
	// The proof boundary is independent of the verdict. Compute it once so a
	// review can still show what the run actually established: a visual claim
	// the evidence does not support is a review, but the fix behind it may be
	// implemented and behaviorally verified.
	proof := assessProof(effective, input.Turns, evidence, answer, input.PriorChange)
	if behavioral.BaselineRequired && !behavioral.BaselineSatisfied {
		// The post-change behavior was observed, but not attributed to the
		// requested addition. Reporting BEHAVIOR_VERIFIED here would show the
		// exact contradiction the completion verdict refuses: a check that
		// proves some behavior ran, presented as proof of the change.
		proof = unattributedBehaviorProof(proof)
	}
	if behavioral.LayoutProofMissing {
		// A passing check on an unrelated element is not proof of the
		// requested rendered layout outcome; the change is implemented, the
		// behavior claim is not verified.
		proof = unverifiedLayoutProof(proof)
	}
	if !acceptance.Satisfied {
		// The requested concrete artifact (for example the exact link URL) was
		// not observed in the changed source. The change may be implemented,
		// but the check that ran did not confirm the artifact the request
		// supplied.
		proof = unverifiedAcceptanceProof(proof)
	}
	if last.Answer == AnswerRejected {
		// The publication gate refused the final candidate. A completed
		// verdict would contradict the answer the user can see (nothing), and
		// the rejected draft carries the exact claims the gate refused.
		verdict := needsReview("%s", unpublishedAnswerReason(last))
		if issues := rejectedDraftIssues(last); len(issues) > 0 {
			verdict = needsReviewIssues(issues, "%s", unpublishedAnswerReason(last))
		}
		verdict.Proof = proof
		return verdict
	}
	if len(reasons) > 0 {
		verdict := needsReview("%s", strings.Join(orderedUnique(reasons), "; "))
		verdict.Proof = proof
		return verdict
	}
	// Semantic integrity comes before the model's claim of success. A
	// deterministic answer check can veto completion even when every
	// structural target and verification passed: an unsupported global
	// negative conclusion is not a completed objective.
	grounding := AssessGroundingWithLimits(effective, input.Turns, answer,
		GroundingLimits{UnresolvedFacets: input.UnresolvedFacets})
	if !grounding.Pass() {
		review := needsReviewIssues(grounding.Issues, "intent grounding: %s", grounding.Reason())
		review.Proof = proof
		return review
	}
	// A defect verdict whose own answer recommends verifying its central
	// claim is not a settlement. This backstop covers a host that installed no
	// grounding contract for the objective.
	if issue := staticDefectVerdictIssue(input.Turns, answer); issue != nil {
		review := needsReviewIssues([]contract.GroundingIssue{*issue}, "intent grounding: %s", issue.Detail)
		review.Proof = proof
		return review
	}
	if claims := AssessVerificationClaims(effective, input.Turns, answer); !claims.Pass() {
		review := needsReviewIssues(claims.Issues, "verification claim: %s", claims.Reason())
		review.Proof = proof
		return review
	}
	provenance := AssessAnswerProvenance(effective, answer, input.Provenance)
	if !provenance.Pass() {
		review := needsReviewIssues(provenance.Issues, "answer provenance: %s", provenance.Reason())
		review.Proof = proof
		return review
	}
	if input.Provenance.ExternalRequired && !input.Provenance.ExternalObserved {
		// A request that explicitly needs external knowledge is not complete
		// because a local answer exists. The required capability either
		// produced an observation or the task is a review.
		return needsReview("the request required external knowledge but no external observation succeeded")
	}
	if input.Provenance.RequireAttribution {
		// A broad repository account can make an exclusive file-count claim.
		// When the run's own glob or listing observed more files than the
		// answer claims, the answer contradicts its evidence; completion must
		// not claim a result the user can see is false.
		if issue := inventoryClaimIssue(root, answer, input.Turns); issue != "" {
			return needsReview("%s", issue)
		}
		// The finalizer already runs this audit; completion is the backstop
		// for a host that published without it.
		if _, detail := inventoryScopeIssue(answer, input.Turns); detail != "" {
			return needsReview("%s", detail)
		}
	}
	if review := strings.TrimSpace(input.EvidenceReview); review != "" &&
		(!suppressedUnrelatedFailure || !behavioral.Satisfied) {
		// The cognitive layer is authoritative about what evidence it has.
		// A model answering while the runtime still reports missing evidence
		// is a guess, not a proven completion. The one exception is a review
		// caused solely by a failed check in untouched packages after an
		// affected-scope proof already satisfied the contract.
		verdict := needsReview("%s", review)
		verdict.Proof = proof
		return verdict
	}
	// Every mandatory, measurable requirement passed. Each remaining gap is a
	// non-blocking limitation: an unavailable workspace check, a quality no
	// capability measures, or an appearance observation the request never
	// required. They are recorded together, because a later turn can close none
	// of them.
	var limitations []string
	if limited != "" {
		limitations = append(limitations, limited)
	}
	if unmeasurable != "" {
		limitations = append(limitations, unmeasurableLimitation(unmeasurable))
	}
	if proof.VisualMissing() {
		limitations = append(limitations, visualLimitation(proof))
	}
	// A rendered layout change that rested on an incomplete structural
	// observation cannot claim full coverage: the pending source files are
	// exactly where hardcoded coordinates coupled to the changed surface live.
	if effective.Kind == contract.ObjectiveMutation && len(effective.LayoutOutcomes) > 0 {
		if coverage := ObserveStructuralCoverage(input.Turns); coverage.Seen && !coverage.Complete() {
			limitations = append(limitations, fmt.Sprintf(
				"structural coverage is incomplete (%s); the rendered change was not checked against a complete structural view",
				coverage.Gap()))
		}
	}
	if effective.Kind == contract.ObjectiveInformational {
		if verdict, ok := staticDefectVerdict(input.Turns); ok {
			limitations = append(limitations, fmt.Sprintf(
				"the %s verdict is a candidate finding (static, unverified): no execution or reproduction was observed", verdict))
		}
	}
	if len(limitations) > 0 {
		return Completion{
			State:      CompletionCompletedLimited,
			Limitation: strings.Join(limitations, "; "),
			Proof:      proof,
			Advisory:   specAdvisory,
		}
	}
	return Completion{State: CompletionComplete, Proof: proof, Advisory: specAdvisory}
}

// verificationLimitation reports the control plane's "no supported check"
// observation when it happened after the last potential mutation.
//
// It reads the check capability's own result payload, never model prose. The
// position rule matters: a workspace can gain a check command as part of the
// change itself, so a NOT_RUN observed before the change is not proof that the
// final state cannot be checked.
func verificationLimitation(turns []Turn, mutatedAt int) string {
	if mutatedAt < 0 {
		return ""
	}
	position := 0
	lastGap := -1
	lastStatus := ""
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if !outcome.Result.IsError && !outcome.Result.Verifies &&
				(outcome.ToolName == "check" || outcome.ToolName == "verify") {
				details, _ := outcome.Result.Details.(map[string]any)
				status, _ := details["status"].(string)
				switch strings.ToUpper(strings.TrimSpace(status)) {
				case "NOT_RUN", "UNAVAILABLE":
					lastGap = position
					lastStatus = strings.ToUpper(strings.TrimSpace(status))
				}
			}
			position++
		}
	}
	if lastGap >= mutatedAt {
		if lastStatus == "UNAVAILABLE" {
			return "the verification command could not start because required tooling is unavailable in this workspace"
		}
		return "no supported verification command was discovered for this workspace"
	}
	return ""
}

// unresolvedTargets returns the named symbol and package targets the runtime
// established are absent.
//
// The projection's own downgrade is authoritative when the host supplies it;
// otherwise the same bounded rule is derived from the run's structural misses
// so a host that does not project (a subagent) still reaches the same verdict.
func unresolvedTargets(input CompletionInput, intent contract.IntentContract) map[string]bool {
	out := map[string]bool{}
	for _, value := range input.UnresolvedTargets {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out[value] = true
		// The projection reports a limitation as "requirement: reason", and a
		// coordinate requirement carries the inferred target in its key. A
		// run whose structural capability cannot look the target up has no
		// miss turn from which to derive the bare name, so the evaluator must
		// read the requirement shape it is handed.
		if rest, ok := strings.CutPrefix(value, "target_coordinates:"); ok {
			name, _, _ := strings.Cut(rest, ":")
			if name = strings.TrimSpace(name); name != "" {
				out[name] = true
			}
		}
	}
	misses := map[string]int{}
	for _, turn := range input.Turns {
		for _, outcome := range turn.Results {
			if !outcome.Refused() && !outcome.Result.IsError && structuralLookupMiss(outcome) {
				for _, target := range intent.Targets {
					if target.Kind != contract.TargetSymbol && target.Kind != contract.TargetPackage {
						continue
					}
					if outcomeNamesArgument(outcome, target.Value) {
						misses[target.Value]++
					}
				}
			}
		}
	}
	for value, count := range misses {
		if count >= contract.MaxTargetLookupMisses {
			out[value] = true
		}
	}
	return out
}

// structuralLookupMiss reports a completed structural lookup that found
// nothing. The structured status field is authoritative. The text fallback
// keeps an MCP-provided symbols capability on the same rule without keying on
// a vendor tool name, but a shell command, file read, external fetch, or
// generic replay can print "status: not_found" as model-authored text and is
// never a structural lookup.
func structuralLookupMiss(outcome ToolOutcome) bool {
	if !repositoryObservation(outcome) {
		return false
	}
	details, _ := outcome.Result.Details.(map[string]any)
	status, _ := details["status"].(string)
	if strings.EqualFold(strings.TrimSpace(status), "not_found") {
		return true
	}
	if outcome.Result.Executes || outcome.Result.Mutates || outcome.Result.Reused {
		return false
	}
	switch outcome.ToolName {
	case "bash", "check", "verify", "read", "ls", "glob", "grep",
		"web_fetch", "search", "browser", "browser_live", "mcp_call",
		"mcp_read", "mcp_list", "recall", "retrieve", "targets",
		"render_chart", "wait", "write", "edit", "delete":
		return false
	}
	return strings.Contains(strings.ToLower(outcome.Result.Text), "status: not_found")
}

// outcomeNamesArgument reports whether the call named one target value.
func outcomeNamesArgument(outcome ToolOutcome, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for _, raw := range outcome.Args {
		if text, ok := raw.(string); ok && strings.EqualFold(strings.TrimSpace(text), value) {
			return true
		}
	}
	details, _ := outcome.Result.Details.(map[string]any)
	for _, key := range []string{"name", "query", "selector", "value", "symbol"} {
		if text, ok := details[key].(string); ok && strings.EqualFold(strings.TrimSpace(text), value) {
			return true
		}
	}
	return strings.Contains(outcome.Result.Text, value)
}

// dropUnresolvedSemanticTargets rewrites the checks and issues for a named
// coordinate the runtime established is not in this repository. The target
// described the objective, not a coordinate the change had to touch, so it
// stops being a review boundary.
func dropUnresolvedSemanticTargets(evidence StructuralEvidence, unresolved map[string]bool) StructuralEvidence {
	if len(unresolved) == 0 {
		return evidence
	}
	for i := range evidence.Checks {
		check := &evidence.Checks[i]
		if !unresolved[check.Target.Value] {
			continue
		}
		if check.Target.Kind != contract.TargetSymbol && check.Target.Kind != contract.TargetPackage {
			continue
		}
		check.Status = TargetSemantic
		check.Detail = fmt.Sprintf(
			"%q is not a coordinate this repository contains; treated as not applicable", check.Target.Value)
	}
	if len(evidence.Issues) > 0 {
		kept := evidence.Issues[:0]
		for _, issue := range evidence.Issues {
			drop := false
			for value := range unresolved {
				if strings.Contains(issue, value) {
					drop = true
					break
				}
			}
			if !drop {
				kept = append(kept, issue)
			}
		}
		evidence.Issues = kept
	}
	return evidence
}

// verificationNeed is one check the contract requires: a scope (empty for a
// generic check), the kind of check that can satisfy it, and the observation
// class the check must provide.
//
// The class is deliberately separate from the check kind. A test command and a
// browser measurement can both be "any" checks, but only the latter observes a
// rendered loop. Completion matching on kind alone let a build certify a
// behavioural outcome.
type verificationNeed struct {
	scope       string
	check       contract.VerificationCheck
	class       VerificationClass
	observation contract.Observation
	tier        contract.VerificationTier
	adversarial contract.AdversarialKind
}

// adversarialNeedSatisfiedWithoutRecord evaluates the negative properties the
// runtime already knows from its own evidence: whether any mutation escaped
// the requested scope and whether every mutation was transaction-bound. These
// are adversarial-tier proofs produced by runtime accounting rather than a
// separate tool call; secret leakage and negative assertions still require
// explicit adversarial evidence from a check.
func adversarialNeedSatisfiedWithoutRecord(need verificationNeed, evidence completionEvidence, intent contract.IntentContract, snapshot *TargetSnapshot) bool {
	if need.tier != contract.TierAdversarial {
		return false
	}
	switch need.adversarial {
	case contract.AdversarialScope:
		return mutationWithinRequestedScope(evidence, intent, snapshot)
	case contract.AdversarialTransaction:
		return !evidence.untransactedMutation
	default:
		return false
	}
}

// mutationWithinRequestedScope reports whether every attributed host mutation
// stayed inside the contract's mutation scope. A mutation that could not be
// attributed to a path fails the property: it cannot prove containment.
func mutationWithinRequestedScope(evidence completionEvidence, intent contract.IntentContract, snapshot *TargetSnapshot) bool {
	workspaceScoped, files, dirs := mutationScopeForIntent(intent, snapshot)
	if workspaceScoped {
		return true
	}
	if evidence.mutationUnattributed {
		return false
	}
	allowedPath := func(path string) bool {
		clean := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(path)), "./")
		if clean == "" || files[clean] {
			return true
		}
		for _, dir := range dirs {
			dir = strings.Trim(filepath.ToSlash(strings.TrimSpace(dir)), "/")
			if dir == "" || dir == "." || clean == dir || strings.HasPrefix(clean, dir+"/") {
				return true
			}
		}
		return false
	}
	for path := range evidence.hostMutationPaths {
		if !allowedPath(path) {
			return false
		}
	}
	for _, tx := range evidence.transactions {
		for path := range tx.changes {
			if !allowedPath(path) {
				return false
			}
		}
	}
	return true
}

// requirementNeedsInteraction reports the one observation that ordinary
// rendered checks cannot establish. Geometry and appearance prove what the
// page looks like, never that a control performed its transition.
func requirementNeedsInteraction(need verificationNeed) bool {
	return need.observation == contract.ObserveInteraction
}

// recordProvesInteraction reports a state-transition proof: the browser
// tool's assertion after a dispatched interaction, or a declared scripted
// check with an interaction assertion. A page, geometry, motion, or
// appearance observation on the same selector is a different subject.
func recordProvesInteraction(evidence *VerificationEvidence) bool {
	if evidence == nil {
		return false
	}
	return evidence.Target.ProvesInteraction()
}

// unmeasurableObservation returns a required observation no capability in
// this runtime can produce, or "".
func unmeasurableObservation(requirements []contract.VerificationRequirement) contract.Observation {
	for _, requirement := range requirements {
		if requirement.Observation == contract.ObservePerformance {
			return requirement.Observation
		}
	}
	return ""
}

// measurableRequirements returns the contract's verification requirements this
// runtime can actually produce evidence for.
//
// A performance requirement is unmeasurable by construction: no capability
// samples frame timing, latency, or load cost. Keeping it in the mandatory set
// made the evaluator demand an observation that cannot exist, so a run with a
// successful change and check still ended in NEEDS_REVIEW. Dropping it here
// does not weaken the contract: the completion records it as a limitation, and
// the claim audit still refuses an answer that asserts the timing was measured.
func measurableRequirements(requirements []contract.VerificationRequirement) []contract.VerificationRequirement {
	out := make([]contract.VerificationRequirement, 0, len(requirements))
	for _, requirement := range requirements {
		if requirement.Observation == contract.ObservePerformance {
			continue
		}
		out = append(out, requirement)
	}
	return out
}

// unmeasurableLimitation states the quality the runtime could not observe.
//
// It is runtime-authored limitation text, never a success claim: the answer may
// report the requested change and its checks, and this sentence names the
// property no capability measured.
func unmeasurableLimitation(observation contract.Observation) string {
	if observation == contract.ObservePerformance {
		return "the request asks for a timing or performance observation (frame timing, latency, or load cost); " +
			"no capability in this runtime measures it"
	}
	return "the request asks for a " + string(observation) + " observation; no capability in this runtime measures it"
}

// visualLimitation states the appearance gap a completed fix carries when the
// request only asked for the result, not a visual verification.
func visualLimitation(proof Proof) string {
	limitation := "visual appearance was not directly observed"
	if proof.BehaviorVerified {
		return limitation + "; implementation and behavior passed"
	}
	return limitation + "; the change was verified only statically"
}

// requiredObservationClass returns the strongest observation class the
// contract's requirements demand, or "" when none names a modality.
func requiredObservationClass(requirements []contract.VerificationRequirement) contract.Observation {
	best := contract.Observation("")
	for _, requirement := range requirements {
		if requirement.Observation == contract.ObserveVisual {
			// Appearance is independent of the motion ladder. If the request
			// asks for it, it is the class no ordinary check command can
			// establish, so a limited-verification reason must name it.
			return contract.ObserveVisual
		}
		if requirement.Observation.Rank() > best.Rank() {
			best = requirement.Observation
		}
	}
	return best
}

// AssessBehavior matches successful checks to the contract's scopes and check
// kinds.
//
// changedDirs are the packages the run actually changed. They let a targetless
// behavioural objective ("fix the failing tests") be bounded by the code that
// changed instead of by any check anywhere in the repository.
func AssessBehavior(intent contract.IntentContract, snapshot *TargetSnapshot, evidence completionEvidence, changedDirs []string) BehavioralEvidence {
	result := BehavioralEvidence{Satisfied: true}
	// An informational objective produces an answer, not a checked change.
	// Its contract may name a Go path because the question is about that file,
	// but that does not turn the path into a verification scope. Requiring a
	// build/test after "what package is declared here?" was a false review.
	if intent.Kind == contract.ObjectiveInformational {
		return result
	}
	if intent.Kind == contract.ObjectiveExecution && evidence.terminalConclusion {
		// The run closed a defect investigation with a terminal conclusion.
		// The failing check is the diagnosis the conclusion rests on; the
		// answer's claims are still audited separately.
		result.Detail = "the terminal conclusion is the deliverable"
		return result
	}
	after := evidence.verificationsAfter(evidence.lastPotentialMutation)
	result.Verifications = len(after)
	for _, record := range after {
		class := VerificationStatic
		if record.evidence != nil {
			class = record.evidence.EffectiveClass()
		}
		switch class {
		case VerificationBehavioral, VerificationVisual, VerificationMotion, VerificationLoop, VerificationCoverage:
			result.BehavioralVerifications++
		case VerificationTest:
			result.TestVerifications++
		default:
			result.StaticVerifications++
		}
	}

	var needs []verificationNeed
	for _, requirement := range measurableRequirements(intent.Verification) {
		need := verificationNeed{
			check:       requirement.EffectiveCheck(),
			class:       ObservationClass(requirement.Observation),
			observation: requirement.Observation,
			tier:        requirement.EffectiveTier(),
			adversarial: requirement.EffectiveAdversarial(),
		}
		if requirement.Kind == contract.VerifyScope {
			need.scope = requirement.Scope
		}
		needs = append(needs, need)
	}
	primary := primaryVerificationCheck(intent.Verification)
	for _, scope := range targetVerificationScopes(intent, snapshot) {
		needs = append(needs, verificationNeed{scope: scope, check: primary})
	}
	needs = uniqueNeeds(needs)

	if len(after) == 0 {
		switch {
		case intent.Kind == contract.ObjectiveMutation:
			result.Satisfied = false
			result.Detail = "no successful verification followed the last change"
			return result
		case len(needs) > 0:
			result.Satisfied = false
			result.Detail = "the requested check did not run successfully"
			return result
		}
	}

	for _, need := range needs {
		scopes := []string{need.scope}
		if need.scope == "*" && len(changedDirs) > 0 {
			// A wildcard from a targetless behavioural objective is bounded by
			// the packages the run changed. With no attributable change, it
			// still means the whole repository.
			scopes = changedDirs
		}
		for _, scope := range scopes {
			covered := false
			for _, record := range after {
				if !CheckCovers(record.evidence.EffectiveCheck(), need.check) {
					continue
				}
				// The check must have observed the property the contract
				// requires. A passing build says nothing about a rendered loop,
				// and a movement sample cannot prove the seam closes. An empty
				// requirement accepts any successful check.
				if need.class != VerificationStatic &&
					!record.evidence.EffectiveClass().CoversClass(need.class) {
					continue
				}
				if !record.evidence.SatisfiesTier(need.tier, need.adversarial) {
					continue
				}
				if requirementNeedsInteraction(need) && !recordProvesInteraction(record.evidence) {
					continue
				}
				if scope == "" || record.evidence.Covers(scope) {
					covered = true
					break
				}
			}
			if !covered && adversarialNeedSatisfiedWithoutRecord(need, evidence, intent, snapshot) {
				covered = true
			}
			label := verificationNeedLabel(scope, need)
			if scope != "" {
				result.RequiredScopes = append(result.RequiredScopes, label)
			}
			if covered {
				if scope != "" {
					result.CoveredScopes = append(result.CoveredScopes, label)
				}
			} else {
				result.MissingScopes = append(result.MissingScopes, label)
			}
		}
	}
	result.RequiredScopes = uniqueSorted(result.RequiredScopes)
	result.CoveredScopes = uniqueSorted(result.CoveredScopes)
	result.MissingScopes = uniqueSorted(result.MissingScopes)
	if len(result.MissingScopes) > 0 {
		result.Satisfied = false
		result.Detail = "the successful verification did not cover " +
			strings.Join(result.MissingScopes, ", ")
	}
	// A rendered layout outcome is proven by measured geometry, not by any
	// passing behavioral verdict. A containment check of one overlay element
	// does not prove that the surface the request asked to expand grew, so the
	// outcome keeps the task in verification until the evidence asserts it.
	if len(intent.LayoutOutcomes) > 0 && len(after) > 0 {
		reason := AssessLayoutOutcomes(
			intent.LayoutOutcomes,
			passingLayoutEvidence(after),
			baselineLayoutEvidence(evidence.diagnoses, evidence.firstMutation))
		if reason != "" {
			result.Satisfied = false
			result.LayoutProofMissing = true
			if result.Detail != "" {
				result.Detail += "; "
			}
			result.Detail += reason
		}
	}
	if intent.DiagnosisRequired || intent.BaselineRequired {
		// A defect and an added behavior share one causal shape: a failing
		// observation of the target before the change, then a recovery on that
		// same target. A defect states the failure; an addition states that
		// the behavior was absent. Only the review wording differs.
		baseline := intent.BaselineRequired && !intent.DiagnosisRequired
		causal := assessDiagnosis(intent, evidence, after, needs, baseline)
		if baseline {
			result.BaselineRequired = true
			result.BaselineSatisfied = causal.ok
			result.BaselineDetail = causal.detail
		} else {
			result.DiagnosisRequired = true
			result.DiagnosisSatisfied = causal.ok
			result.DiagnosedTargets = causal.targets
			result.DiagnosisDetail = causal.detail
		}
		if !causal.ok {
			result.Satisfied = false
			if result.Detail != "" {
				result.Detail += "; "
			}
			result.Detail += causal.detail
		}
	}
	return result
}

// diagnosisAssessment is the outcome of matching a pre-change failure to the
// post-change recovery.
type diagnosisAssessment struct {
	ok      bool
	targets []string
	detail  string
}

// assessDiagnosis enforces the causal link between a stated defect or an added
// behavior and the change that claims to produce it.
//
// The contract's own observation class is the minimum. A static build cannot
// diagnose a rendered gap, and a coverage success on a healthy sibling cannot
// recover a different target. The required chain is:
//
//	failing observation of target T before the first change
//	→ change
//	→ successful observation of the same target T
//
// Multiple distinct targets failing before the change is ambiguous: the
// request did not identify which one to repair, so selecting one is not
// evidence for the user's proposition.
//
// baseline selects the additive wording. It does not weaken the chain: an
// addition is only proven when the same target was observed lacking the
// behavior before the change, so a pre-existing effect cannot be presented as
// the requested addition.
func assessDiagnosis(intent contract.IntentContract, evidence completionEvidence, after []verificationRecord, needs []verificationNeed, baseline bool) diagnosisAssessment {
	required := ObservationClass(requiredObservationClass(measurableRequirements(intent.Verification)))
	if required == "" || required.Rank() <= VerificationStatic.Rank() {
		// A test check with no explicit observation still has a failing test as
		// its natural diagnosis. A build/static repair is not observable as a
		// pre-change failure by the current capabilities.
		for _, need := range needs {
			if need.check == contract.CheckTest {
				required = VerificationTest
				break
			}
		}
	}
	if required == "" || required.Rank() <= VerificationStatic.Rank() {
		return diagnosisAssessment{ok: true}
	}
	// A rendered or runtime defect must be reproduced before the change. A
	// test/command defect is enforced only when the run actually observed a
	// failing check: a green suite may mean the defect is untested, and the
	// runtime cannot invent a failing test as if the repository had one.
	hard := required.CoversClass(VerificationBehavioral)
	// Only checks that satisfy one of the contract's needs can be the
	// recovery boundary. A stronger incidental check elsewhere is not the
	// objective's proof.
	successTargets := map[string]string{}
	successEvidence := map[string]*VerificationEvidence{}
	successClass := false
	for _, record := range after {
		if record.evidence == nil || !record.evidence.EffectiveClass().CoversClass(required) {
			continue
		}
		for _, need := range needs {
			if !CheckCovers(record.evidence.EffectiveCheck(), need.check) {
				continue
			}
			if need.class != VerificationStatic && !record.evidence.EffectiveClass().CoversClass(need.class) {
				continue
			}
			if !record.evidence.SatisfiesTier(need.tier, need.adversarial) {
				continue
			}
			successClass = true
			if !record.evidence.Target.Empty() {
				key := record.evidence.Target.Key()
				successTargets[key] = record.evidence.Target.Label()
				successEvidence[key] = record.evidence
			}
			break
		}
	}
	if !baseline {
		if issue := candidateArbitrationIssue(intent, hard, evidence, after, successTargets); issue != "" {
			return diagnosisAssessment{ok: false, detail: issue}
		}
	}
	// A negative target constraint is part of the request. A recovery on a
	// component the user explicitly excluded is not the requested repair, even
	// when the same-target chain is otherwise valid.
	for key := range successTargets {
		for _, excluded := range contract.ExcludedTargetNames(intent.Objective) {
			if strings.Contains(strings.ToLower(key), excluded) {
				return diagnosisAssessment{
					ok:     false,
					detail: "the request explicitly excluded " + excluded + "; the successful observation was on that target",
				}
			}
		}
	}
	if len(successTargets) == 0 {
		if successClass && hard {
			// The successful observation cannot bind the recovery to a target,
			// so it cannot prove which object was repaired.
			return diagnosisAssessment{
				ok:     false,
				detail: "the successful " + strings.ToLower(string(required)) + " observation did not identify a target; use a selector or command target",
			}
		}
		// The behavioural requirement already fails; do not replace its
		// concrete reason with a diagnosis message.
		return diagnosisAssessment{ok: true}
	}
	if evidence.firstMutation < 0 {
		// A resumed verification-only turn has no change of its own. The
		// durable task boundary owns the prior diagnosis and recovery; this
		// run-level evaluator cannot inspect evidence from a previous run and
		// must not invent a failure for a turn that only re-checked it.
		return diagnosisAssessment{ok: true}
	}
	if reason := referenceBindingIssue(intent, hard, evidence, successTargets, successEvidence); reason != "" {
		return diagnosisAssessment{ok: false, detail: reason}
	}
	failedBefore := map[string]string{}
	failedAfter := map[string]string{}
	failedBeforeTargets := map[string]TargetIdentity{}
	failedAfterTargets := map[string]TargetIdentity{}
	scopedForDiagnosis := scopedCandidates(intent, evidence.candidates)
	filterDiagnosisScope := len(scopedForDiagnosis) < len(evidence.candidates)
	if referenceScopeApplies(intent, scopedForDiagnosis, evidence.candidates) {
		scopedForDiagnosis = referenceScopedCandidates(evidence, scopedForDiagnosis)
		filterDiagnosisScope = true
	}
	for _, diagnosis := range evidence.diagnoses {
		if diagnosis.evidence == nil || diagnosis.evidence.Target.Empty() ||
			!diagnosis.evidence.EffectiveClass().CoversClass(required) ||
			(filterDiagnosisScope && !diagnosisInScope(diagnosis.evidence, scopedForDiagnosis)) {
			continue
		}
		target := diagnosis.evidence.Target
		if diagnosis.position < evidence.firstMutation {
			failedBefore[target.Key()] = target.Label()
			failedBeforeTargets[target.Key()] = target
		} else {
			failedAfter[target.Key()] = target.Label()
			failedAfterTargets[target.Key()] = target
		}
	}
	// A passing check that asserts the diagnosed selectors plus additional
	// surfaces still re-observes the diagnosed target. Exact key equality
	// would reject that richer recovery check and force a weaker assertion.
	coveredFailure := func(successKey string, labels map[string]string, targets map[string]TargetIdentity) (string, bool) {
		if label, ok := labels[successKey]; ok {
			return label, true
		}
		success := successEvidence[successKey]
		if success == nil {
			return "", false
		}
		for key, label := range labels {
			if failed, ok := targets[key]; ok && success.Target.Covers(failed) {
				return label, true
			}
		}
		return "", false
	}
	targets := make([]string, 0, len(failedBefore))
	for _, label := range failedBefore {
		targets = append(targets, label)
	}
	sort.Strings(targets)
	if len(failedBefore) == 0 {
		if !baseline && referenceReviewPass(intent, evidence, required) {
			// The reference image is the defect evidence; a pass on the
			// narrowed check is the review trigger, not a missing diagnosis.
			return diagnosisAssessment{ok: true}
		}
		if !hard {
			// No failing test/command was observed before or after. A green
			// suite is not a reproduced defect, so this is not a causal failure;
			// the post-change check remains the contract's requirement.
			return diagnosisAssessment{ok: true}
		}
		// A defect observed only after the change is not a reproduction; it is
		// a symptom the change created or left behind. The additive form is
		// the same mistake: a behavior measured only after the change cannot
		// be distinguished from one that already existed.
		for _, label := range failedAfter {
			for successKey := range successTargets {
				if matched, ok := coveredFailure(successKey, failedAfter, failedAfterTargets); ok && matched == label {
					if baseline {
						return diagnosisAssessment{
							ok:      false,
							targets: []string{label},
							detail:  "the requested " + strings.ToLower(string(required)) + " behavior on " + label + " was observed only after the change; observe the target lacking it before editing",
						}
					}
					return diagnosisAssessment{
						ok:      false,
						targets: []string{label},
						detail:  "the defect on " + label + " was observed only after the change; reproduce it before editing",
					}
				}
			}
		}
		success := sortedLabels(successTargets)
		if baseline {
			return diagnosisAssessment{
				ok:     false,
				detail: "the request asks to add a " + strings.ToLower(string(required)) + " behavior, but no failing observation of " + strings.Join(success, ", ") + " preceded the change; observe the target lacking the behavior before changing it",
			}
		}
		return diagnosisAssessment{
			ok:     false,
			detail: "the request states a defect, but no failing " + strings.ToLower(string(required)) + " observation preceded the change; reproduce the defect on " + strings.Join(success, ", ") + " before fixing it",
		}
	}
	if len(failedBefore) > 1 {
		if baseline {
			return diagnosisAssessment{
				ok:      false,
				targets: targets,
				detail:  "multiple distinct targets lacked the requested behavior before the change (" + strings.Join(targets, "; ") + "); the request does not identify which one to add it to",
			}
		}
		return diagnosisAssessment{
			ok:      false,
			targets: targets,
			detail:  "multiple distinct targets failed before the change (" + strings.Join(targets, "; ") + "); the request does not identify which one to repair",
		}
	}
	for key := range successTargets {
		if _, ok := coveredFailure(key, failedBefore, failedBeforeTargets); ok {
			return diagnosisAssessment{ok: true, targets: targets}
		}
	}
	observation := "failing"
	if baseline {
		observation = "pre-change"
	}
	return diagnosisAssessment{
		ok:      false,
		targets: targets,
		detail: "the " + observation + " observation was on " + strings.Join(targets, ", ") +
			"; the successful observation was on " + strings.Join(sortedLabels(successTargets), ", ") +
			"; completion requires the same target",
	}
}

// sortedLabels returns the distinct labels in a stable order.
func sortedLabels(values map[string]string) []string {
	out := make([]string, 0, len(values))
	for _, label := range values {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// targetVerificationScopes derives the directories a successful check must
// cover from the Go targets. Explicit requirements are handled separately.
func targetVerificationScopes(intent contract.IntentContract, snapshot *TargetSnapshot) []string {
	var scopes []string
	if snapshot == nil {
		for _, target := range intent.Targets {
			if target.Kind == contract.TargetPath {
				if dir := goDirectory(target.Value); dir != "" {
					scopes = append(scopes, dir)
				}
			}
		}
		return uniqueSorted(scopes)
	}
	for _, entry := range snapshot.Entries {
		switch entry.Target.Kind {
		case contract.TargetPath:
			if dir := goDirectory(entry.Target.Value); dir != "" {
				scopes = append(scopes, dir)
			}
		case contract.TargetSymbol:
			for _, state := range entry.Symbols {
				if dir := goDirectory(state.Location.Path); dir != "" {
					scopes = append(scopes, dir)
				}
			}
		case contract.TargetPackage:
			for _, state := range entry.Files {
				if dir := goDirectory(state.Path); dir != "" {
					scopes = append(scopes, dir)
				}
			}
		}
	}
	return uniqueSorted(scopes)
}

// primaryVerificationCheck picks the most specific check kind the request
// named, for the target-derived scopes. A request that only says "verify" uses
// CheckAny.
func primaryVerificationCheck(requirements []contract.VerificationRequirement) contract.VerificationCheck {
	for _, requirement := range requirements {
		if check := requirement.EffectiveCheck(); check != contract.CheckAny {
			return check
		}
	}
	return contract.CheckAny
}

// uniqueNeeds removes duplicate scope/check pairs while preserving order.
func uniqueNeeds(needs []verificationNeed) []verificationNeed {
	seen := map[verificationNeed]bool{}
	var out []verificationNeed
	for _, need := range needs {
		if !seen[need] {
			seen[need] = true
			out = append(out, need)
		}
	}
	return out
}

// verificationLabel names one requirement in a review reason.
func verificationLabel(scope string, check contract.VerificationCheck) string {
	if scope == "" {
		return "a " + string(check) + " check"
	}
	if check == contract.CheckAny {
		return scope
	}
	return scope + " (" + string(check) + ")"
}

// tierRequirementLabel names a non-default evidence tier in review wording.
// Empty for invariant requirements so legacy messages stay unchanged.
func tierRequirementLabel(need verificationNeed) string {
	switch need.tier {
	case contract.TierTemporal:
		return "a bounded temporal observation (a settled polling window)"
	case contract.TierAdversarial:
		switch need.adversarial {
		case contract.AdversarialSecrets:
			return "adversarial evidence that no secret leaked"
		case contract.AdversarialScope:
			return "adversarial evidence that no change escaped the requested scope"
		case contract.AdversarialTransaction:
			return "adversarial evidence that no mutation occurred outside a transaction"
		case contract.AdversarialNegative:
			return "a passed adversarial negative assertion"
		default:
			return "adversarial evidence"
		}
	default:
		return ""
	}
}

// verificationNeedLabel names the check and the observation class it must
// provide, so a review says what was missing rather than only that something
// was.
func verificationNeedLabel(scope string, need verificationNeed) string {
	if tierLabel := tierRequirementLabel(need); tierLabel != "" {
		if scope != "" {
			return tierLabel + " covering " + scope
		}
		return tierLabel
	}
	label := verificationLabel(scope, need.check)
	if need.class == "" || need.class == VerificationStatic {
		return label
	}
	observation := strings.ToLower(string(need.class))
	if scope == "" {
		return "a " + observation + " observation"
	}
	return label + " with " + observation + " evidence"
}

// AssessAlignment is the bounded semantic layer. It runs after deterministic
// evidence has been collected and can only downgrade a completion verdict.
func AssessAlignment(intent contract.IntentContract, structural StructuralEvidence, behavioral BehavioralEvidence) Assessment {
	assessment := Assessment{Alignment: AlignmentNotApplicable}
	add := func(text string) {
		if len(assessment.Evidence) < 8 {
			assessment.Evidence = append(assessment.Evidence, text)
		}
	}

	switch intent.Kind {
	case contract.ObjectiveInformational:
		if len(structural.Unexpected) > 0 {
			assessment.Alignment = AlignmentMisaligned
			assessment.Rationale = "the request was informational but the run changed the repository"
			add("unexpected change: " + strings.Join(structural.Unexpected, ", "))
			return assessment
		}
		assessment.Rationale = "the request asked for information; no mutation assessment is required"
		return assessment

	case contract.ObjectiveExecution:
		if len(structural.Unexpected) > 0 &&
			(intent.Grounding == nil || !intent.Grounding.MutationIntent) {
			assessment.Alignment = AlignmentMisaligned
			assessment.Rationale = "the request asked for execution only but the run changed the repository"
			add("unexpected change: " + strings.Join(structural.Unexpected, ", "))
			return assessment
		}
		if len(intent.Verification) > 0 {
			if !behavioral.Satisfied {
				assessment.Alignment = AlignmentUncertain
				assessment.Rationale = firstNonEmptyString(behavioral.Detail,
					"the requested check did not provide the evidence the request named")
				add(behavioral.Detail)
				if len(behavioral.MissingScopes) > 0 {
					add("missing verification scope: " + strings.Join(behavioral.MissingScopes, ", "))
				}
				return assessment
			}
			assessment.Alignment = AlignmentAligned
			assessment.Rationale = "the requested check ran successfully"
			add(fmt.Sprintf("verification count: %d", behavioral.Verifications))
			if len(behavioral.CoveredScopes) > 0 {
				add("verification covered: " + strings.Join(behavioral.CoveredScopes, ", "))
			}
			return assessment
		}
		assessment.Rationale = "the request asked for execution without a completion check"
		return assessment
	}

	// Mutation objective.
	for _, issue := range structural.Issues {
		assessment.Alignment = AlignmentUncertain
		assessment.Rationale = "target evidence is incomplete: " + issue
		add(issue)
	}
	for _, check := range structural.Checks {
		switch check.Status {
		case TargetSatisfied:
			add("satisfied: " + string(check.Target.Kind) + " " + check.Target.Value)
			continue
		case TargetSemantic:
			// A technology or repository target describes the result and the
			// scope. It is not a changed path, and requiring its name in a
			// filename would be a false target.
			add("semantic objective: " + string(check.Target.Kind) + " " + check.Target.Value)
			continue
		case TargetUnresolved:
			assessment.Alignment = AlignmentUncertain
			assessment.Rationale = firstNonEmptyString(check.Detail, "a target could not be verified")
			add(check.Detail)
			continue
		default:
			assessment.Alignment = AlignmentMisaligned
			assessment.Rationale = firstNonEmptyString(check.Detail, "the observed change did not match the request")
			add(check.Detail)
		}
	}
	if len(structural.Unexpected) > 0 {
		assessment.Alignment = AlignmentMisaligned
		assessment.Rationale = "the run changed a path outside the requested target scope"
		add("unexpected: " + strings.Join(structural.Unexpected, ", "))
	}
	if len(structural.Unattributed) > 0 {
		assessment.Alignment = AlignmentUncertain
		assessment.Rationale = "a mutation could not be attributed to a path"
		add("unattributed: " + strings.Join(structural.Unattributed, ", "))
	}
	if assessment.Alignment != AlignmentNotApplicable {
		return assessment
	}
	if intent.Ambiguous {
		if !behavioral.Satisfied {
			assessment.Alignment = AlignmentUncertain
			assessment.Rationale = firstNonEmptyString(behavioral.Detail,
				"the successful verification required for an ambiguous request was not observed")
			if len(behavioral.MissingScopes) > 0 {
				add("missing verification scope: " + strings.Join(behavioral.MissingScopes, ", "))
			}
			return assessment
		}
		// The missing acceptance criteria are a non-blocking task-creation
		// advisory. Once a change is followed by a passing check and no
		// structural drift is observed, the advisory does not downgrade
		// completion to review.
		assessment.Alignment = AlignmentAligned
		assessment.Rationale = "the request named no target, but the observed change was verified and within workspace scope"
		return assessment
	}
	if len(intent.Targets) == 0 && !intent.BehavioralObjective {
		assessment.Alignment = AlignmentUncertain
		assessment.Rationale = "the request does not name a target or a behavioural oracle"
		return assessment
	}
	if !behavioral.Satisfied {
		assessment.Alignment = AlignmentUncertain
		assessment.Rationale = firstNonEmptyString(behavioral.Detail, "the verification evidence is incomplete")
		if len(behavioral.MissingScopes) > 0 {
			add("missing verification scope: " + strings.Join(behavioral.MissingScopes, ", "))
		}
		return assessment
	}
	if len(structural.Checks) == 0 && !intent.BehavioralObjective {
		assessment.Alignment = AlignmentUncertain
		assessment.Rationale = "no target evidence was captured for the requested change"
		return assessment
	}
	assessment.Alignment = AlignmentAligned
	assessment.Rationale = "the observed change matched the requested target and the verification covered it"
	if len(behavioral.RequiredScopes) > 0 {
		add("required verification scopes: " + strings.Join(behavioral.RequiredScopes, ", "))
	}
	if len(behavioral.CoveredScopes) > 0 {
		add("verification covered: " + strings.Join(behavioral.CoveredScopes, ", "))
	}
	return assessment
}

// verificationsAfter returns successful checks at or after a run position.
func (e completionEvidence) verificationsAfter(position int) []verificationRecord {
	if e.stagedUnverified > 0 {
		return nil
	}
	var out []verificationRecord
	for _, record := range e.verifications {
		if record.position >= position {
			out = append(out, record)
		}
	}
	return out
}

// goDirectory maps a Go source path to the package directory a check must
// cover. It returns "" for a non-Go target.
func goDirectory(value string) string {
	value = filepath.ToSlash(strings.TrimSpace(value))
	if !strings.HasSuffix(value, ".go") {
		return ""
	}
	dir := filepath.ToSlash(filepath.Dir(value))
	if dir == "" || dir == "." {
		return "."
	}
	return dir
}

// goSourceDirectories returns the unique package directories of changed Go
// files. A non-Go change contributes no package scope.
func goSourceDirectories(paths []string) []string {
	var dirs []string
	for _, path := range paths {
		if dir := goDirectory(path); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return uniqueSorted(dirs)
}

func uniqueSorted(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func orderedUnique(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// maxReviewClauses bounds a review reason to the distinct findings a person
// can act on in one footer.
const maxReviewClauses = 3

// CompactReviewReason keeps the first distinct clauses of a verifier reason.
//
// It never clips a clause mid-sentence: a partial finding reads as a different
// claim from the one the runtime made. The cap is therefore applied only at a
// semicolon boundary, and duplicate clauses are dropped case-insensitively so
// repeated evidence does not crowd out a new violation.
func CompactReviewReason(reason string) string {
	clauses := make([]string, 0, maxReviewClauses)
	seen := make(map[string]bool, maxReviewClauses)
	for _, raw := range strings.Split(reason, ";") {
		clause := strings.TrimSpace(raw)
		if clause == "" {
			continue
		}
		key := strings.ToLower(strings.Join(strings.Fields(clause), " "))
		if seen[key] {
			continue
		}
		seen[key] = true
		clauses = append(clauses, clause)
		if len(clauses) == maxReviewClauses {
			break
		}
	}
	return strings.Join(clauses, "; ")
}

// referenceBindingIssue validates a reference-bound target selection. It
// returns "" only when the recovery names an enumerated candidate and the
// reference artifact the request attached.
//
// A reference image is not machine-interpreted here. The runtime proves the
// binding is among the enumerated candidates, uses the reference the user
// supplied, and is consistent with any component the request names. It does
// not pretend to see the image itself.
func referenceBindingIssue(intent contract.IntentContract, hard bool, evidence completionEvidence, targets map[string]string, records map[string]*VerificationEvidence) string {
	if !hard {
		return ""
	}
	reference := contract.ReferenceImage(intent.Objective)
	if reference == "" {
		return ""
	}
	if len(evidence.candidates) == 0 {
		return "the request attaches a reference but no target candidates were enumerated; run targets and bind the component before completing"
	}
	var issue string
	for key, record := range records {
		if record == nil {
			continue
		}
		candidate, matchIssue := matchingCandidate(evidence.candidates, record.Target)
		if matchIssue != "" {
			issue = matchIssue
			continue
		}
		if record.CandidateID == "" {
			issue = "the successful observation did not bind a candidate id; pass candidate=<id> and reference=<artifact> to verify"
			continue
		}
		if record.CandidateID != candidate.ID {
			issue = "the successful observation bound candidate " + record.CandidateID +
				" but its target matches " + candidate.ID
			continue
		}
		if !contract.SameReference(record.Reference, reference) {
			issue = "the successful observation is not bound to the request's reference " + reference
			continue
		}
		if namedIssue := namedCandidateIssue(intent, evidence.candidates, candidate); namedIssue != "" {
			issue = namedIssue
			continue
		}
		_ = targets[key]
		return ""
	}
	if issue != "" {
		return issue
	}
	return "the successful observation did not match an enumerated target candidate"
}

// matchingCandidate returns the one enumerated candidate whose selector is the
// observed target. Exact selector identity wins; a unique substring match is
// accepted because a check may use a more specific selector than the source
// rule.
func matchingCandidate(candidates []TargetCandidate, target TargetIdentity) (TargetCandidate, string) {
	if target.Empty() {
		return TargetCandidate{}, "the successful observation did not name a target"
	}
	primary := strings.TrimSpace(target.Primary)
	var exact []TargetCandidate
	var contained []TargetCandidate
	for _, candidate := range candidates {
		selector := strings.TrimSpace(candidate.Selector)
		if selector == "" {
			continue
		}
		if strings.EqualFold(selector, primary) {
			exact = append(exact, candidate)
			continue
		}
		if strings.Contains(strings.ToLower(target.Key()), strings.ToLower(selector)) {
			contained = append(contained, candidate)
		}
	}
	switch {
	case len(exact) == 1:
		return exact[0], ""
	case len(exact) > 1:
		return TargetCandidate{}, "multiple enumerated candidates share the observed selector " + primary
	case len(contained) == 1:
		return contained[0], ""
	case len(contained) > 1:
		return TargetCandidate{}, "the observed target matches multiple enumerated candidates; select one candidate id"
	default:
		return TargetCandidate{}, "the observed target " + target.Label() + " does not match any enumerated candidate"
	}
}

// namedCandidateIssue rejects a binding that contradicts a component the
// request names. Named constraints are lexical: the subject must appear in the
// candidate's selector or label, and two matching candidates are ambiguous.
func namedCandidateIssue(intent contract.IntentContract, candidates []TargetCandidate, selected TargetCandidate) string {
	if intent.Grounding == nil {
		return ""
	}
	excluded := map[string]bool{}
	for _, name := range contract.ExcludedTargetNames(intent.Objective) {
		excluded[strings.ToLower(name)] = true
	}
	var named []string
	for _, value := range namedTopicValues(intent) {
		if excluded[value] {
			continue
		}
		named = append(named, value)
	}
	if len(named) == 0 {
		return ""
	}
	// A name that matches no enumerated candidate describes the artifact, not
	// a selector. The reference image selects the target; only a name that
	// matches a candidate is an authoritative constraint.
	var candidateNames []string
	for _, value := range named {
		for _, candidate := range candidates {
			if strings.Contains(candidateSearchText(candidate), value) {
				candidateNames = append(candidateNames, value)
				break
			}
		}
	}
	if len(candidateNames) == 0 {
		return ""
	}
	selectedText := candidateSearchText(selected)
	selectedNamed := false
	for _, value := range candidateNames {
		if strings.Contains(selectedText, value) {
			selectedNamed = true
			break
		}
	}
	if !selectedNamed {
		return "the bound candidate " + selected.Selector + " does not match the request's named subject " + strings.Join(candidateNames, ", ")
	}
	var matching []TargetCandidate
	for _, candidate := range candidates {
		text := candidateSearchText(candidate)
		blocked := false
		for name := range excluded {
			if strings.Contains(text, name) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		for _, value := range candidateNames {
			if strings.Contains(text, value) {
				matching = append(matching, candidate)
				break
			}
		}
	}
	if len(matching) > 1 {
		labels := make([]string, 0, len(matching))
		for _, candidate := range matching {
			labels = append(labels, candidate.Selector)
		}
		sort.Strings(labels)
		return "multiple enumerated candidates match the request's named subject (" +
			strings.Join(labels, ", ") + "); the reference must identify one"
	}
	return ""
}

func candidateSearchText(candidate TargetCandidate) string {
	return candidate.SearchText()
}

// scopedCandidates narrows the enumeration to the components the request
// names. An unrelated animated component is not part of this objective; a
// named component is. When no enumerated candidate matches a named entity, the
// enumeration remains the relevant set (the name may describe the artifact,
// not a selector).
func scopedCandidates(intent contract.IntentContract, candidates []TargetCandidate) []TargetCandidate {
	names := namedTopicValues(intent)
	if len(names) == 0 {
		return candidates
	}
	excluded := map[string]bool{}
	for _, name := range contract.ExcludedTargetNames(intent.Objective) {
		excluded[strings.ToLower(name)] = true
	}
	var matching []TargetCandidate
	for _, candidate := range candidates {
		text := candidateSearchText(candidate)
		blocked := false
		for name := range excluded {
			if strings.Contains(text, name) {
				blocked = true
				break
			}
		}
		if blocked {
			continue
		}
		for _, name := range names {
			if strings.Contains(text, name) {
				matching = append(matching, candidate)
				break
			}
		}
	}
	if len(matching) == 0 {
		return candidates
	}
	return matching
}

// referenceScopedCandidates narrows a broad enumeration to the structural role
// of the component the model bound to the reference. A page can have twenty
// animated elements; a closed-loop row request is about the row, not the
// ambient orbs and carets. The first reference-bound observation is the model's
// selection; the runtime does not invent a role it never observed.
func referenceScopedCandidates(evidence completionEvidence, candidates []TargetCandidate) []TargetCandidate {
	role := ""
	position := int(^uint(0) >> 1)
	consider := func(record verificationRecord) {
		if record.evidence == nil || record.evidence.Reference == "" ||
			record.evidence.CandidateID == "" || record.position >= position {
			return
		}
		for _, candidate := range candidates {
			if candidate.ID != record.evidence.CandidateID {
				continue
			}
			if candidate.Role != "" {
				role = candidate.Role
				position = record.position
			}
			return
		}
	}
	for _, diagnosis := range evidence.diagnoses {
		consider(verificationRecord(diagnosis))
	}
	for _, record := range evidence.verifications {
		consider(record)
	}
	if role == "" {
		return candidates
	}
	var scoped []TargetCandidate
	for _, candidate := range candidates {
		if candidate.Role == role {
			scoped = append(scoped, candidate)
		}
	}
	if len(scoped) == 0 {
		return candidates
	}
	return scoped
}

// referenceBoundCandidate returns the candidate the model bound to the
// reference first. A same-role sibling may be worth reporting as a second
// failing target, but it is not an observation obligation: the first binding
// is the model's selection.
func referenceBoundCandidate(evidence completionEvidence, candidates []TargetCandidate) string {
	bound := ""
	position := int(^uint(0) >> 1)
	consider := func(record verificationRecord) {
		if record.evidence == nil || record.evidence.Reference == "" ||
			record.evidence.CandidateID == "" || record.position >= position {
			return
		}
		for _, candidate := range candidates {
			if candidate.ID == record.evidence.CandidateID {
				bound = candidate.ID
				position = record.position
				return
			}
		}
	}
	for _, diagnosis := range evidence.diagnoses {
		consider(verificationRecord(diagnosis))
	}
	for _, record := range evidence.verifications {
		consider(record)
	}
	return bound
}

// referenceReviewPass reports a reference-bound pre-change pass on the first
// candidate the model bound. The reference image is the defect evidence; a
// pass on the narrowed check is the review trigger, not a no-defect verdict.
func referenceReviewPass(intent contract.IntentContract, evidence completionEvidence, required VerificationClass) bool {
	scoped := scopedCandidates(intent, evidence.candidates)
	if !referenceScopeApplies(intent, scoped, evidence.candidates) {
		return false
	}
	reference := contract.ReferenceImage(intent.Objective)
	if reference == "" {
		return false
	}
	bound := referenceBoundCandidate(evidence, evidence.candidates)
	if bound == "" {
		bound = firstObservedCandidate(evidence, evidence.candidates)
	}
	if bound == "" {
		return false
	}
	for _, record := range evidence.verifications {
		if record.position >= evidence.firstMutation || record.evidence == nil {
			continue
		}
		if record.evidence.CandidateID != bound ||
			record.evidence.Reference == "" ||
			!contract.SameReference(record.evidence.Reference, reference) ||
			!record.evidence.EffectiveClass().CoversClass(required) {
			continue
		}
		return true
	}
	return false
}

// referenceScopeApplies reports whether the reference image may select the
// target. A named topic that matches an enumerated candidate is authoritative;
// a name that matches none leaves the full enumeration, and the reference must
// scope it rather than demand a sweep of every animation.
func referenceScopeApplies(intent contract.IntentContract, scoped, all []TargetCandidate) bool {
	return contract.ReferenceImage(intent.Objective) != "" && len(scoped) == len(all)
}

// firstObservedCandidate returns the first candidate any check observed. It is
// the fallback selection when the successful observation omitted the explicit
// candidate/reference binding.
func firstObservedCandidate(evidence completionEvidence, candidates []TargetCandidate) string {
	best := ""
	position := int(^uint(0) >> 1)
	consider := func(record verificationRecord) {
		if record.evidence == nil || record.position >= position {
			return
		}
		for _, candidate := range candidates {
			if record.evidence.CandidateID != "" && candidate.ID != record.evidence.CandidateID {
				continue
			}
			if record.evidence.CandidateID == "" && !evidenceMatchesCandidate(record.evidence, candidate) {
				continue
			}
			best = candidate.ID
			position = record.position
			return
		}
	}
	for _, diagnosis := range evidence.diagnoses {
		consider(verificationRecord(diagnosis))
	}
	for _, record := range evidence.verifications {
		consider(record)
	}
	return best
}

// namedTopicValues returns the non-optional topic entities in the request.
func namedTopicValues(intent contract.IntentContract) []string {
	if intent.Grounding == nil {
		return nil
	}
	var out []string
	for _, entity := range intent.Grounding.Entities {
		if entity.Optional || entity.Kind != contract.EntityTopic {
			continue
		}
		if value := strings.ToLower(strings.TrimSpace(entity.Value)); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func diagnosisInScope(evidence *VerificationEvidence, candidates []TargetCandidate) bool {
	if len(candidates) == 0 {
		return true
	}
	for _, candidate := range candidates {
		if evidenceMatchesCandidate(evidence, candidate) {
			return true
		}
	}
	return false
}

// candidateArbitrationIssue enforces the pre-mutation candidate decision.
//
// Every enumerated candidate must have been observed on the contract's defect
// class before the first change. Exactly one may fail. A healthy candidate or
// an ambiguity is not a target the model may pick; the runtime reports it.
func candidateArbitrationIssue(intent contract.IntentContract, hard bool, evidence completionEvidence, after []verificationRecord, successTargets map[string]string) string {
	if !hard || len(evidence.candidates) == 0 {
		return ""
	}
	candidates := scopedCandidates(intent, evidence.candidates)
	obligation := ""
	if referenceScopeApplies(intent, candidates, evidence.candidates) {
		candidates = referenceScopedCandidates(evidence, candidates)
		obligation = referenceBoundCandidate(evidence, candidates)
		if obligation == "" {
			obligation = firstObservedCandidate(evidence, candidates)
		}
	}
	required := ObservationClass(requiredObservationClass(measurableRequirements(intent.Verification)))
	if required == "" || !required.CoversClass(VerificationBehavioral) {
		return ""
	}
	if evidence.firstMutation < 0 {
		return ""
	}
	var failed, unobserved []string
	for _, candidate := range candidates {
		failedCandidate := false
		healthyCandidate := false
		for _, diagnosis := range evidence.diagnoses {
			if diagnosis.position >= evidence.firstMutation ||
				!diagnosis.evidence.EffectiveClass().CoversClass(required) ||
				!evidenceMatchesCandidate(diagnosis.evidence, candidate) {
				continue
			}
			failedCandidate = true
			break
		}
		if !failedCandidate {
			for _, record := range evidence.verifications {
				if record.position >= evidence.firstMutation ||
					!record.evidence.EffectiveClass().CoversClass(required) ||
					!evidenceMatchesCandidate(record.evidence, candidate) {
					continue
				}
				healthyCandidate = true
				break
			}
		}
		switch {
		case failedCandidate:
			failed = append(failed, candidate.Selector)
		case healthyCandidate:
		default:
			// A same-role sibling is a candidate for arbitration, not an
			// observation obligation. Only the candidate the model bound to
			// the reference first must be observed before the change.
			if obligation == "" || candidate.ID == obligation {
				unobserved = append(unobserved, candidate.ID+" "+candidate.Selector)
			}
		}
	}
	if len(unobserved) > 0 {
		if obligation != "" {
			return "the reference-bound candidate must be observed before the change; still unobserved: " +
				strings.Join(unobserved, ", ")
		}
		return "every enumerated candidate must be observed before the change; still unobserved: " +
			strings.Join(unobserved, ", ")
	}
	if len(failed) == 0 {
		if referenceReviewPass(intent, evidence, required) {
			// The reference image is the defect evidence; a pass on the
			// narrowed check is the review trigger, not a no-defect verdict.
			return ""
		}
		return "no enumerated candidate reproduced the defect; a change is not justified"
	}
	if len(failed) > 1 {
		return "multiple enumerated candidates reproduced the defect (" +
			strings.Join(failed, ", ") + "); the request does not identify which one to repair"
	}
	unique := ""
	for _, candidate := range candidates {
		if candidate.Selector == failed[0] {
			unique = candidate.Selector
			break
		}
	}
	// The recovery must be the same proposition, not merely the same selector.
	// A strict diagnosis (maxGap=0) and a looser success (maxGap=32) are
	// different targets; widening the tolerance did not repair the defect.
	for _, diagnosis := range evidence.diagnoses {
		if diagnosis.position >= evidence.firstMutation ||
			!diagnosis.evidence.EffectiveClass().CoversClass(required) ||
			!strings.EqualFold(strings.TrimSpace(diagnosis.evidence.Target.Primary), unique) {
			continue
		}
		key := diagnosis.evidence.Target.Key()
		if _, ok := successTargets[key]; ok {
			return ""
		}
	}
	return "the only failing candidate was " + unique + ", but the recovery was observed on a different target or claim"
}

func evidenceMatchesCandidate(evidence *VerificationEvidence, candidate TargetCandidate) bool {
	if evidence == nil {
		return false
	}
	if evidence.CandidateID != "" && evidence.CandidateID == candidate.ID {
		return true
	}
	return strings.Contains(strings.ToLower(evidence.Target.Key()), strings.ToLower(candidate.Selector))
}
