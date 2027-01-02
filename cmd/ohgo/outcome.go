package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/prompt"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/startup"
)

// runState is the honest terminal verdict a stateless execution path reports.
//
// It is deliberately coarser than the durable task lifecycle: a one-shot run
// has no task identity to resume, but it still must not present an evidence
// gap, a resource stop, or a refusal as success.
type runState string

const (
	// runCompleted means the Phase 4 contract was satisfied by observed
	// evidence.
	runCompleted runState = "COMPLETED"
	// runNeedsReview means the run stopped without enough evidence. It is
	// non-terminal and resumable in the interactive task path; a one-shot run
	// reports it rather than inventing continuity it does not have.
	runNeedsReview runState = "NEEDS_REVIEW"
	// runBlockedEnvironment means the staged change and its task check passed,
	// while a pre-existing workspace defect blocked full verification. It is a
	// distinct clean summary, not an unresolved failed-edit review.
	runBlockedEnvironment runState = "BLOCKED_ENV"
	// runPaused means a resource or interruption stopped the run before a
	// verdict could be reached.
	runPaused runState = "PAUSED"
	// runFailed means the run hit an execution failure, or an authority
	// refusal.
	runFailed runState = "FAILED"
	// runFailedInfrastructure means the provider environment prevented any
	// model work (authentication, unknown model, rate limit, unreachable
	// endpoint). The task is untouched and resumable; this is not a task
	// failure verdict.
	runFailedInfrastructure runState = "FAILED_INFRASTRUCTURE"
	// runCancelled means the user interrupted the process (SIGINT).
	runCancelled runState = "CANCELLED"
)

// Exit codes. They distinguish the outcomes scripts need to branch on without
// inventing a taxonomy per command: 0 success, 2 evidence review, 3 resource
// pause, 1 failure, and the conventional 130 for a SIGINT cancellation.
const (
	exitCompleted   = 0
	exitFailed      = 1
	exitNeedsReview = 2
	exitPaused      = 3
	exitCancelled   = 130
)

// runOutcome is the printable verdict and the process status it implies.
type runOutcome struct {
	State runState
	// Reason explains a non-success verdict in evidence terms.
	Reason string
	// Advisory is the non-blocking task-creation hint carried on a completed
	// run (for example a vague spec that a passing check resolved). It is
	// never printed as a review reason and never changes the exit code.
	Advisory string
	// Conclusion is the runtime-authored terminal semantic outcome when the
	// projection produced one. The durable headless task records it through
	// the same ReviewUnresolved transition the TUI uses.
	Conclusion *agent.RunConclusion
}

// newOutcome builds a verdict with its fixed exit status.
func newOutcome(state runState, reason string) runOutcome {
	return runOutcome{State: state, Reason: reason}
}

// exitCode maps the verdict to the process status.
func (o runOutcome) exitCode() int {
	switch o.State {
	case runCompleted:
		return exitCompleted
	case runNeedsReview, runBlockedEnvironment:
		return exitNeedsReview
	case runPaused:
		return exitPaused
	case runCancelled:
		return exitCancelled
	default:
		return exitFailed
	}
}

// line renders the one terminal line both headless paths print.
//
// A completion can carry a limitation as well as a reason; dropping it would
// hide the one fact the caller needs to know about a successful run.
func (o runOutcome) line() string {
	if o.Reason == "" {
		return string(o.State)
	}
	return string(o.State) + ": " + o.Reason
}

// headlessExit carries a non-success verdict to main without printing it twice.
// The verdict line has already reached stdout; main only needs the status.
type headlessExit struct {
	outcome runOutcome
}

// Error implements error.
func (e *headlessExit) Error() string { return e.outcome.line() }

// contextAuditEnabled reports whether the runtime should print projection
// decisions. It is an operator/debug switch, never a task input.
func contextAuditEnabled() bool {
	return debugSwitch("OHGO_DEBUG_CONTEXT")
}

// responseAuditEnabled reports whether the runtime should print the
// machine-readable response transaction. It is an operator/debug switch, never
// a task input.
func responseAuditEnabled() bool {
	return debugSwitch("OHGO_DEBUG_RESPONSE")
}

func debugSwitch(name string) bool {
	return envSwitch(name)
}

// envSwitch parses a boolean environment flag. It also carries approval-policy
// propagation to a child ohgo process: a delegated run must inherit the
// parent's approval mode or a noninteractive child declines every prompt.
func envSwitch(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// projectRun derives the stateless verdict from the shared evaluator.
//
// It is the one mapping used by `ohgo run` and the plain REPL. It never
// reimplements completion or the stop classification: agent.ClassifyRun owns
// the decision, and this function only projects the verdict into the exit-code
// vocabulary a script can branch on.
func projectRun(root string, sourceSyntax func(root string, paths []string) []agent.SourceSyntaxIssue, err error, turns []agent.Turn, intent contract.IntentContract, snapshot *agent.TargetSnapshot, resolver agent.StructuralResolver, deadlineExpired bool, evidenceReview string, provenance agent.EvidenceProvenance, mutations agent.MutationProvenance, unresolved []string, unresolvedFacets []string, verificationLimited string) runOutcome {
	if sourceSyntax == nil {
		sourceSyntax = tools.CheckSourceSyntax
	}
	input := agent.CompletionInput{
		Turns:                  turns,
		Root:                   root,
		SourceSyntax:           sourceSyntax,
		Contract:               intent,
		Snapshot:               snapshot,
		Resolver:               resolver,
		EvidenceReview:         evidenceReview,
		Provenance:             provenance,
		Mutations:              mutations,
		UnresolvedTargets:      unresolved,
		UnresolvedFacets:       unresolvedFacets,
		VerificationLimitation: verificationLimited,
	}

	// The claim issues behind a review verdict are durable-task data: the TUI
	// persists them with NeedsReview so a later turn repairs the named claims.
	// The headless shell reports a single verdict and reason per run, so they
	// are not duplicated into the exit vocabulary here.
	classified := agent.ClassifyRunOutcome(err, input, deadlineExpired)
	verdict, reason := classified.Verdict, classified.Reason
	switch verdict {
	case agent.RunCompleted:
		outcome := newOutcome(runCompleted, "")
		outcome.Advisory = classified.Advisory
		return outcome
	case agent.RunCompletedLimited:
		// The objective's observed result exists and the workspace cannot
		// verify it. That is a completion with a stated limitation, not a
		// review the user must resolve.
		outcome := newOutcome(runCompleted, reason)
		outcome.Advisory = classified.Advisory
		return outcome
	case agent.RunNeedsReview:
		if detail, blocked := agent.InteractionBlockedByEnvironment(reason, turns); blocked {
			outcome := newOutcome(runBlockedEnvironment, reason)
			outcome.Conclusion = &agent.RunConclusion{
				Status:  agent.ConclusionBlockedEnvironment,
				Reason:  agent.ConclusionEnvironmentBlocked,
				Summary: "The UI interaction check could not run because no browser runner is available: " + detail + ". Install a supported browser and resume the task.",
			}
			agent.AttachGaps(outcome.Conclusion, turns)
			return outcome
		}
		return newOutcome(runNeedsReview, reason)
	case agent.RunPaused:
		return newOutcome(runPaused, reason)
	case agent.RunCancelled:
		// Cancellation is authoritative: verified work is not completed after
		// the user interrupted the process.
		return newOutcome(runCancelled, reason)
	case agent.RunBlocked:
		// The objective needs a capability this runtime cannot provide. Nothing
		// ran, so it is reported with its own class instead of as a model
		// failure; a script still sees a non-zero exit.
		return newOutcome(runFailed, agent.RunBlocked.String()+": "+reason)
	case agent.RunFailedInfrastructure:
		// No model work happened; the provider environment failed. Report the
		// class explicitly so an operator can retry without mistaking it for a
		// task verdict.
		return newOutcome(runFailedInfrastructure, reason)
	default:
		return newOutcome(runFailed, reason)
	}
}

// refuseHeadless prints and returns the verdict for a route the active
// workspace refused. Authority is decided before the model, so this is a
// failure of the requested objective, not a model failure.
func refuseHeadless(out io.Writer, route workspace.Route) runOutcome {
	outcome := newOutcome(runFailed, route.Message())
	if out != nil {
		_, _ = fmt.Fprintln(out, outcome.line())
	}
	return outcome
}

// runHeadlessTurn executes one stateless turn through the same authority,
// budget, evidence, and completion path the TUI uses, then prints and returns
// the verdict.
//
// The turns are returned for the REPL's history and usage ledger; `ohgo run`
// ignores them. The bare helper stays stateless for embedders and tests; the
// production `ohgo run` and plain REPL entrypoints call
// runHeadlessTurnWithTask with the shared durable task controller.
func runHeadlessTurn(ctx context.Context, loop *agent.Loop, root string, out io.Writer, text string, history []agent.Message) (runOutcome, []agent.Turn) {
	return runHeadlessTurnAs(ctx, loop, root, out, text, history, "")
}

// runHeadlessTurnAs is runHeadlessTurn with the effective turn authority
// supplied by the router.
//
// The shape's authority must describe the authority the security gate is
// actually enforcing. Deriving it from the completion kind alone is wrong for
// an investigative turn delegated to FUZZ, and a state block that names BUILD
// while the gate is FUZZ is a false observation.
func runHeadlessTurnAs(ctx context.Context, loop *agent.Loop, root string, out io.Writer, text string, history []agent.Message, authority string) (runOutcome, []agent.Turn) {
	return runHeadlessTurnWithTask(ctx, loop, root, out, text, history, authority, nil)
}

// projectorOptions derives the projector's budgets from the model's capability
// fields and lets an explicit host setting override the verification bound. A
// model difference is a budget input, never permission to skip a check.
func projectorOptions(model ai.Model, verificationTurns int) cognition.ProjectorOptions {
	options := cognition.ScheduleForModel(model)
	if verificationTurns > 0 {
		options.VerificationTurns = verificationTurns
	}
	return options
}

// runHeadlessTurnWithTask is the headless entrypoint with the canonical task
// controller attached. The controller is the same durable state machine the
// TUI uses: it owns task identity, evidence, completion proof, and the terminal
// lifecycle. A nil host keeps the old stateless embedder path.
func runHeadlessTurnWithTask(ctx context.Context, loop *agent.Loop, root string, out io.Writer, text string, history []agent.Message, authority string, tasks *headlessTaskHost) (runOutcome, []agent.Turn) {
	return runHeadlessTurnWithSettings(ctx, loop, root, out, text, history, authority, tasks, 0, tools.CheckSourceSyntax)
}

// runHeadlessTurnWithSettings is runHeadlessTurnWithTask with the host's
// configured verification-boundary turn cap and final source syntax checker.
func runHeadlessTurnWithSettings(ctx context.Context, loop *agent.Loop, root string, out io.Writer, text string, history []agent.Message, authority string, tasks *headlessTaskHost, verificationTurns int, sourceSyntax func(root string, paths []string) []agent.SourceSyntaxIssue) (runOutcome, []agent.Turn) {
	previousUser, _ := agent.LastUserText(history)
	intent := headlessRequestContract(tasks, text, previousUser)
	resolver := structuralResolver(loop.Tools())

	// The request's semantic contract is installed for this turn only. It
	// narrows the action space (no invented mutation) and gives the completion
	// evaluator the entities and ambiguities the user actually stated.
	loop.SetGrounding(intent.Grounding)
	defer loop.SetGrounding(nil)
	// The answer-level review can spend one bounded correction turn. It uses
	// the same grounding and provenance assessments as completion, but it
	// cannot complete the run; the final verdict still comes from projectRun
	// after the loop stops. lastReport is declared here because the review
	// reads the projection that precedes the answer request.
	var lastReport agent.ProjectionReport
	haveReport := false
	provenanceOf := func() agent.EvidenceProvenance {
		if haveReport {
			return lastReport.Provenance
		}
		return agent.EvidenceProvenance{}
	}
	limitsOf := func() agent.GroundingLimits {
		if haveReport {
			return agent.LimitsFromReport(lastReport)
		}
		return agent.GroundingLimits{}
	}
	loop.SetInformationalReviews(intent, provenanceOf, limitsOf)
	loop.SetEvidenceGap(func() string {
		if haveReport {
			return lastReport.EvidenceReview()
		}
		return ""
	})
	loop.SetAnswerFinalizer(func(turns []agent.Turn, answer, gap string) agent.FinalizedAnswer {
		return agent.FinalizeAnswerWithLimits(intent, turns, answer, provenanceOf(), gap, limitsOf())
	})
	defer loop.ClearInformationalReviews()
	defer loop.SetEvidenceGap(nil)
	defer loop.SetAnswerFinalizer(nil)

	var snapshot *agent.TargetSnapshot
	// The shape needs pre-run existence for every named path, not only for a
	// change: an informational request that names an absent path otherwise
	// keeps target_state/target_content as an obligation no read can satisfy.
	// Capture is bounded and read-only; a symbol-only request pays only the
	// lookup it already implies.
	if root != "" && (intent.Kind == workspace.ObjectiveMutation || len(intent.Targets) > 0) {
		snapshot = agent.CaptureTargetsContext(ctx, root, intent, resolver)
	}

	// The stateless paths get the same task shape and evidence projection as
	// the TUI, but the evidence lives for this run only: a one-shot command is
	// explicitly non-durable and must not pretend to resume knowledge it did
	// not persist.
	authority = strings.ToLower(strings.TrimSpace(authority))
	switch authority {
	case "ask", "build", "fuzz":
	default:
		authority = "build"
		if intent.Kind == contract.ObjectiveInformational {
			authority = "ask"
		}
	}
	facts := cognition.ProbeFacts(root)
	if root != "" {
		facts.DirtyPaths = startup.DescribeGit(root).DirtyPaths
	}
	// The stateless path uses the same phase projection as the TUI: an
	// objective the active authority cannot perform is judged by the
	// informational phase it can produce, not by impossible evidence.
	shapeIntent, phaseDeferred := intent, false
	if parsed, err := workspace.Parse(authority); err == nil {
		if phase, deferred := workspace.PhaseContract(intent, parsed); deferred {
			shapeIntent, phaseDeferred = phase, true
		}
	}
	shape := cognition.BuildShape(shapeIntent, cognition.ShapeParams{
		Authority: authority,
		Phase:     phaseDeferred,
		Facts:     facts,
		Snapshot:  snapshot,
		Budget:    cognition.BudgetShapeFrom(loop.Budget().Snapshot()),
	})
	taskActive := false
	var taskBlocks []string
	evidence := cognition.NewEvidenceState()
	if tasks != nil && !cognition.ConversationalIntent(intent, authority, facts) {
		if tasks.begin(intent, snapshot) {
			taskActive = true
			taskBlocks = tasks.context()
			if shared := tasks.evidence(); shared != nil {
				evidence = shared
			}
		}
	}
	// The conclusion vocabulary belongs to this turn, like grounding. A plain
	// answer must not be recordable as SAFE/BUG; only a failure investigation
	// gets the defect verdicts.
	loop.SetConclusionMode(contract.ConclusionModeFor(shapeIntent.Kind, shapeIntent.Objective))
	defer loop.SetConclusionMode("")
	projector := cognition.NewProjector(shape, evidence, facts)
	projector.Options = projectorOptions(loop.Model(), verificationTurns)
	loop.SetProjectionHook(projector.Project)
	// A bare stateless run has no durable task checkpoint, but it still has
	// authoritative authority, objective, and contract. The production headless
	// host attaches the shared task controller; either way compaction
	// reconstructs from authoritative state rather than a model summary.
	compactionBaseline := cognition.CompactionProjection(shape, nil, "", "", taskBlocks)
	loop.SetCompactionProjection(func() (agent.ContextProjection, bool) {
		projection := cognition.CompactionProjection(shape, projector.Evidence, "", "", taskBlocks)
		if err := cognition.ValidateCompactionProjection(projection, compactionBaseline); err != nil {
			return agent.ContextProjection{}, false
		}
		return projection, true
	})
	defer loop.SetCompactionProjection(nil)
	loop.SetProjectionReportHook(func(report agent.ProjectionReport) {
		lastReport = report
		haveReport = true
		if contextAuditEnabled() {
			_, _ = fmt.Fprintln(os.Stderr, "[ohgo context]\n"+cognition.RenderAudit(report))
		}
	})
	defer loop.SetProjectionHook(nil)
	defer loop.SetProjectionReportHook(nil)

	user, mentionContext := resolveTurnMentions(root, text, loop.Model(), func(warning string) {
		_, _ = fmt.Fprintln(os.Stderr, "ohgo: "+warning)
	})
	runtimeBlocks := make([]string, 0, 2)
	if block := prompt.TaskContinuityBlock(taskBlocks); block != "" {
		runtimeBlocks = append(runtimeBlocks, block)
	}
	if strings.TrimSpace(mentionContext) != "" {
		runtimeBlocks = append(runtimeBlocks, mentionContext)
	}
	if len(runtimeBlocks) == 0 {
		loop.SetRuntimeContext(nil)
	} else {
		loop.SetRuntimeContext(runtimeBlocks)
	}
	request := append(append([]agent.Message(nil), history...), user)
	turns, err := loop.Run(ctx, request)
	// The loop returns the context error when it observes it; make the
	// cancellation authoritative even if the final provider call happened to
	// return cleanly at the same instant.
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}

	deadline := loop.Deadline()
	deadlineExpired := !deadline.IsZero() && !time.Now().Before(deadline)
	review := ""
	var provenance agent.EvidenceProvenance
	var unresolved []string
	var unresolvedFacets []string
	verificationLimited := ""
	if haveReport {
		review = lastReport.EvidenceReview()
		provenance = lastReport.Provenance
		unresolved = lastReport.Unresolved
		unresolvedFacets = lastReport.UnresolvedFacets
		verificationLimited = lastReport.VerificationLimited
	}
	// The journal is the host's own evidence for a shell mutation the command
	// text never named. The durable TUI folds it into the task evidence at the
	// turn boundary; the stateless path must do the same before completion, or
	// a real shell-only diff is invisible to the projection and the final
	// verdict reports "no change observed".
	mutations := loop.LastMutation()
	if mutations.Captured && !taskActive {
		position := agent.MutationTurnPosition(turns, mutations.Turn)
		if mutations.HasOutcomeIndex {
			position = mutations.OutcomeIndex + 1
		}
		projector.Evidence.ObserveJournal(mutations, position)
	}
	outcome := projectRun(root, sourceSyntax, err, turns, intent, snapshot, resolver, deadlineExpired, review, provenance, mutations, unresolved, unresolvedFacets, verificationLimited)
	if haveReport && lastReport.Conclusion != nil {
		conclusion := *lastReport.Conclusion
		agent.AttachGaps(&conclusion, turns)
		outcome.Conclusion = &conclusion
		if conclusion.Status == agent.ConclusionBlockedEnvironment {
			outcome.State = runBlockedEnvironment
			reason := strings.TrimSpace(conclusion.Summary)
			reason = strings.TrimSpace(strings.TrimPrefix(reason, "BLOCKED_ENV:"))
			if reason == "" {
				reason = "staged in tx, ready for commit pending env fix"
			}
			outcome.Reason = reason
		}
	}
	if taskActive {
		tasks.finish(outcome, turns, mutations)
	}
	if responseAuditEnabled() {
		audit := struct {
			Response       agent.ResponseAudit `json:"response"`
			EvidenceReview string              `json:"evidence_review,omitempty"`
			Completion     string              `json:"completion"`
			Turns          int                 `json:"turns"`
			ToolCalls      int                 `json:"tool_calls"`
		}{
			Response:       loop.LastResponseAudit(),
			EvidenceReview: review,
			Completion:     string(outcome.State),
			Turns:          len(turns),
			ToolCalls:      countToolCalls(turns),
		}
		if raw, marshalErr := json.Marshal(audit); marshalErr == nil {
			_, _ = fmt.Fprintln(os.Stderr, "[ohgo response] "+string(raw))
		}
	}
	if out != nil {
		_, _ = fmt.Fprintln(out, outcome.line())
		printPendingTxGuidance(ctx, out, loop.Tools())
	}
	recordDelegatedRunResult(outcome, turns, intent, err)
	return outcome, turns
}

// countToolCalls reports how many tool outcomes the run observed. It is audit
// data for the response report, not a budget decision.
func countToolCalls(turns []agent.Turn) int {
	total := 0
	for _, turn := range turns {
		total += len(turn.Results)
	}
	return total
}
