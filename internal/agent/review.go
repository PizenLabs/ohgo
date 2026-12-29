package agent

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// ReviewInformationalAnswer is the answer-level gate a host installs on the
// loop for an informational or investigative turn.
//
// It is deliberately narrower than completion: it can ask for a bounded,
// claim-level corrected answer, but it cannot prove a mutation, grant
// authority, or publish a result. The final verdict still comes from
// EvaluateTaskCompletion after the loop stops. A mutation objective is not
// reviewed here because its correction is a real change plus a check, not a
// rewritten sentence.
func ReviewInformationalAnswer(intent contract.IntentContract, turns []Turn, answer string) string {
	return ReviewInformationalAnswerWithLimits(intent, turns, answer, GroundingLimits{})
}

// ReviewInformationalAnswerWithLimits is ReviewInformationalAnswer with the
// runtime's projection-time limitations.
func ReviewInformationalAnswerWithLimits(intent contract.IntentContract, turns []Turn, answer string, limits GroundingLimits) string {
	if intent.Kind != contract.ObjectiveInformational {
		return ""
	}
	if strings.TrimSpace(answer) == "" || answerIsLabelOnly(answer) {
		return "the answer contains no project finding"
	}
	if answerIsDeferredPlan(answer) {
		// A promise to keep investigating is not a finding. The loop already
		// withholds it from the transcript; this review spends the one
		// correction window on the answer the user actually asked for.
		return "the previous message only announces a further action; state the answer from the evidence already observed"
	}
	if reason := answerReferencesWithheldDraft(turns, answer); reason != "" {
		return reason
	}
	assessment := AssessGroundingWithLimits(intent, turns, answer, limits)
	if !assessment.Pass() {
		if reason := strings.TrimSpace(assessment.Reason()); reason != "" {
			return reason
		}
		return "the answer does not satisfy the request's evidence contract"
	}
	if consistency := AssessConclusionConsistency(limits.RecordedVerdict, answer); len(consistency) > 0 {
		return consistency[0].Detail
	}
	return ""
}

// withheldDraftReviewReason is the one review boundary for an answer that
// treats a superseded candidate as delivered. The loop recognizes it so the
// correction is admitted as a new lifecycle failure even when the answer's
// factual claims are the same ones the first review already named.
const withheldDraftReviewReason = "the previous candidate answer was withheld and was not delivered; write the complete answer from the evidence, not a confirmation of an earlier analysis"

// answerReferencesWithheldDraft reports a short answer that treats a
// superseded candidate as delivered. The model keeps the draft in its live
// context so it can repair the named claims; that draft was never shown to the
// user. A final answer that points at "the analysis above" would publish a
// reference to content the user cannot see, so it is a review boundary rather
// than an answer. A committed answer in the same run makes the reference
// legitimate, and a long answer is presumed to carry its own substance.
func answerReferencesWithheldDraft(turns []Turn, answer string) string {
	text := strings.TrimSpace(answer)
	if len(turns) == 0 || text == "" || len(text) > 1200 {
		return ""
	}
	withheld := false
	for _, turn := range turns[:len(turns)-1] {
		switch turn.Answer {
		case AnswerSuperseded:
			withheld = true
		case AnswerCommitted:
			return ""
		}
	}
	if !withheld {
		return ""
	}
	lower := strings.ToLower(text)
	for _, marker := range []string{
		"the analysis above",
		"the analysis provided above",
		"the summary above",
		"as summarized above",
		"as described above",
		"the previous analysis",
		"my previous answer",
		"the previous answer",
		"i already produced",
		"i already gave",
		"i already provided",
		"i already answered",
	} {
		if strings.Contains(lower, marker) {
			return withheldDraftReviewReason
		}
	}
	return ""
}

// ReviewInformationalRepairs returns the claim-level repairs for a rejected
// informational answer.
//
// It is a projection of the same deterministic audits the review runs:
// grounding and the required facets. It never re-audits the answer with a
// second rule set, and it never widens what a repair may claim. A host installs
// it next to AnswerReview so the correction request can name the claims instead
// of asking for a full rewrite.
func ReviewInformationalRepairs(intent contract.IntentContract, turns []Turn, answer string) []contract.GroundingIssue {
	return ReviewInformationalRepairsWithLimits(intent, turns, answer, GroundingLimits{})
}

// ReviewInformationalRepairsWithLimits is ReviewInformationalRepairs with the
// runtime's projection-time limitations.
func ReviewInformationalRepairsWithLimits(intent contract.IntentContract, turns []Turn, answer string, limits GroundingLimits) []contract.GroundingIssue {
	if intent.Kind != contract.ObjectiveInformational || strings.TrimSpace(answer) == "" {
		return nil
	}
	// AssessGrounding already includes the required-facet audit at its end;
	// appending it again would name the same claim twice and spend two repair
	// instructions on one gap.
	repairs := AssessGroundingWithLimits(intent, turns, answer, limits).Repairs()
	return append(repairs, AssessConclusionConsistency(limits.RecordedVerdict, answer)...)
}

// SetInformationalRepairs installs the claim-level planner for one
// informational contract. It is the host-facing convenience over
// SetAnswerRepairs: the planner is still the review's own audit.
func (l *Loop) SetInformationalRepairs(intent contract.IntentContract) {
	if l == nil {
		return
	}
	l.cfg.AnswerRepairs = func(turns []Turn, answer string) []contract.GroundingIssue {
		return ReviewInformationalRepairs(intent, turns, answer)
	}
}

// ClearInformationalRepairs removes the claim-level planner.
func (l *Loop) ClearInformationalRepairs() {
	if l != nil {
		l.cfg.AnswerRepairs = nil
	}
}

// answerReviewReason runs the installed answer review, if any.
//
// An open plan is reviewed before the answer is published. The plan is the
// model's own guidance, not evidence, so this can only ask for reconciliation:
// the correction turn keeps the plan tool even after the evidence allowance is
// spent. Without this gate a model could answer from a plan it had not closed,
// and the durable task would then refuse a completion the model could no longer
// reach.
func (l *Loop) answerReviewReason(turns []Turn) string {
	if l == nil || len(turns) == 0 {
		return ""
	}
	reason := ""
	if l.cfg.AnswerReview != nil {
		answer := turns[len(turns)-1].Assistant.Text()
		reason = strings.TrimSpace(l.cfg.AnswerReview(turns, answer))
	}
	if issues := l.answerPlanConformance(turns); len(issues) > 0 {
		conformance := "the final answer left the accepted plan's claim strength: " +
			boundRepair(issues[0].Detail, 120) + "; " + boundRepair(issues[0].Action, 120)
		if reason == "" {
			return conformance
		}
		return reason + "; " + conformance
	}
	return reason
}

// verificationOutstandingReason reports a repository change the last successful
// check did not cover. It is empty for an informational run, when nothing
// changed, or when a later check established the changed tree.
func (l *Loop) verificationOutstandingReason(ctx context.Context, turns []Turn) string {
	if l == nil || l.cfg.Grounding == nil || !l.cfg.Grounding.MutationIntent {
		return ""
	}
	mutated, verified := CompletionEvidence(turns, true)
	if !mutated || verified {
		return ""
	}
	if l.receiptCurrent(ctx, turns) {
		// The last passing check observed this exact source state. A trailing
		// arbitrary execution or a build output rewrite changed no source file,
		// so re-running the check would repeat work without adding proof.
		return ""
	}
	reason := "a repository change followed the last successful verification"
	if provenance := l.LastMutation(); len(provenance.Changes) > 0 {
		paths := make([]string, 0, len(provenance.Changes))
		for _, change := range provenance.Changes {
			if path := strings.TrimSpace(change.Path); path != "" {
				paths = append(paths, path)
			}
		}
		if len(paths) > 0 {
			reason += " (" + strings.Join(paths, ", ") + ")"
		}
	}
	return reason + "; re-run the check that covers the changed target"
}

// receiptCurrent reports that the last passing check recorded a source
// receipt equal to the workspace's current source identity.
//
// It is the receipt half of verification invalidation: position alone cannot
// tell whether an unrecognized execution changed the source files, so the
// review asks the journal for the current identity. Equality proves the check
// still covers the state; a failed or absent identity falls back to the
// conservative positional rule.
func (l *Loop) receiptCurrent(ctx context.Context, turns []Turn) bool {
	if l == nil || l.cfg.Journal == nil {
		return false
	}
	identifier, ok := l.cfg.Journal.(SourceIdentifier)
	if !ok {
		return false
	}
	receipt := ""
	for _, record := range scanCompletionEvidence(turns, true, false).verifications {
		if record.evidence != nil && record.evidence.SourceHash != "" {
			receipt = record.evidence.SourceHash
		}
	}
	if receipt == "" {
		receipt = l.VerifiedTree()
	}
	if receipt == "" {
		return false
	}
	current, err := identifier.SourceIdentity(ctx)
	if err != nil || current == "" {
		return false
	}
	return current == receipt
}

// verificationContinuationDirective renders the one bounded re-verification
// request. An empty host directive disables the nudge rather than inventing
// wording at the call site.
func (l *Loop) verificationContinuationDirective(ctx context.Context, turns []Turn) string {
	if l == nil {
		return ""
	}
	reason := l.verificationOutstandingReason(ctx, turns)
	if reason == "" {
		return ""
	}
	return completionReviewDirective(l.cfg.VerificationContinuationRequest, reason)
}

// testRequestPattern names a request whose acceptance includes tests. It is
// deliberately explicit: a general "review" or "implement" prompt does not
// impose a test check, while a named test command or test suite does.
var testRequestPattern = regexp.MustCompile(
	`(?i)\b(?:npm|pnpm|yarn|bun)\s+(?:run\s+)?test\b|` +
		`\bgo\s+test\b|\bpytest\b|\bvitest\b|\bcargo\s+test\b|` +
		`\bmake\s+test\b|\btest\s+suite\b|\btests?\b`)

// testCheckContinuationDirective asks for the missing structured test check
// before an answer is published. The last definite change is the position a
// test check must follow; an execution such as the check itself is not a
// change and must not move the boundary.
func (l *Loop) testCheckContinuationDirective(turns []Turn) string {
	if l == nil || l.cfg.TestCheckContinuationRequest == "" ||
		l.cfg.Grounding == nil || !l.cfg.Grounding.MutationIntent {
		return ""
	}
	if !testRequestPattern.MatchString(l.cfg.Grounding.Objective) {
		return ""
	}
	lastChange := -1
	position := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			definite := outcome.Result.Mutates ||
				(outcome.Authorization != nil && outcome.Authorization.Mutates)
			if definite {
				lastChange = position
			}
			position++
		}
	}
	if lastChange < 0 {
		return ""
	}
	for _, record := range scanCompletionEvidence(turns, true, false).verifications {
		if record.position > lastChange && record.evidence != nil &&
			record.evidence.EffectiveCheck() == contract.CheckTest {
			return ""
		}
	}
	return completionReviewDirective(l.cfg.TestCheckContinuationRequest,
		"the request names tests and no structured test check followed the final change")
}

// answerPlanLedgerReason renders the accepted plan ledger for the next
// request. It is empty before a plan is accepted or when the host installed no
// ledger directive.
func (l *Loop) answerPlanLedgerReason() string {
	if l == nil || !l.planAccepted {
		return ""
	}
	return RenderAnswerPlanLedger(l.cfg.AnswerPlanLedgerRequest, l.acceptedPlan)
}

// hostAnswerReviewReason runs only the host's answer review, without the
// open-plan or accepted-plan conformance audits. It distinguishes a
// claim-strength revision (the plan owns the wording) from a host finding that
// may need evidence.
func (l *Loop) hostAnswerReviewReason(turns []Turn) string {
	if l == nil || l.cfg.AnswerReview == nil || len(turns) == 0 {
		return ""
	}
	return strings.TrimSpace(l.cfg.AnswerReview(turns, turns[len(turns)-1].Assistant.Text()))
}

// conformanceOnly reports a rejected answer whose only blocking findings are
// accepted-plan claim-strength issues. No observation is missing in that case:
// the repair is prose that restores the plan's attribution.
func conformanceOnly(repairs []contract.GroundingIssue, hostReason string) bool {
	if hostReason != "" || len(repairs) == 0 {
		return false
	}
	for _, issue := range repairs {
		if issue.Code != "plan_claim_strengthened" {
			return false
		}
	}
	return true
}

// conformanceRevisionDirective renders the answer-only revision for a
// claim-strength mismatch. The accepted plan's wording is carried in the
// repair lines, so the model does not need a tool to reconstruct it.
func (l *Loop) conformanceRevisionDirective(issues []contract.GroundingIssue, reason string) string {
	if l == nil {
		return ""
	}
	template := strings.TrimSpace(l.cfg.ConformanceRevisionRequest)
	if template == "" {
		template = strings.TrimSpace(l.cfg.CorrectionAnswerRequest)
	}
	if template == "" {
		return ""
	}
	return strings.NewReplacer(
		"{{count}}", strconv.Itoa(len(issues)),
		"{{repairs}}", RepairInstructions(issues),
		"{{reason}}", strings.TrimSpace(reason),
	).Replace(template)
}

// finalizedRevisionDirective renders the answer-only revision for a candidate
// the finalizer refused. The audit findings name the claims; the surface stays
// closed, so the model restates the answer from observations already in hand.
func (l *Loop) finalizedRevisionDirective(issues []contract.GroundingIssue, reason string) string {
	if l == nil {
		return ""
	}
	base := strings.TrimSpace(l.cfg.CorrectionAnswerRequest)
	if base == "" {
		return ""
	}
	repairs := usableRepairs(issues)
	if len(repairs) == 0 {
		return ""
	}
	return base + "\n\n" + RepairInstructions(repairs) + "\n\nAudit reason: " + strings.TrimSpace(reason)
}

// answerRepairs runs the installed claim-level planner and the accepted-plan
// conformance audit. The plan audit is deterministic and independent of the
// host; it cannot be disabled by a host that supplied no AnswerRepairs hook.
func (l *Loop) answerRepairs(turns []Turn) []contract.GroundingIssue {
	if l == nil || len(turns) == 0 {
		return nil
	}
	var issues []contract.GroundingIssue
	if l.cfg.AnswerRepairs != nil {
		answer := turns[len(turns)-1].Assistant.Text()
		issues = append(issues, l.cfg.AnswerRepairs(turns, answer)...)
	}
	issues = append(issues, l.answerPlanConformance(turns)...)
	return issues
}

// answerPlanConformance projects the accepted plan against the final prose.
// It only runs after a reviewed plan was accepted; a run without a plan keeps
// the ordinary answer audit unchanged.
func (l *Loop) answerPlanConformance(turns []Turn) []contract.GroundingIssue {
	if l == nil || !l.planAccepted || len(turns) == 0 {
		return nil
	}
	answer := turns[len(turns)-1].Assistant.Text()
	if l.answerProvenance != nil {
		provenance := l.answerProvenance()
		return ReviewAnswerPlanConformanceDocumented(turns, answer, l.acceptedPlan, provenance.DocumentationTerms)
	}
	return ReviewAnswerPlanConformance(turns, answer, l.acceptedPlan)
}

// answerPassesReview evaluates a candidate text without mutating the run's
// turns. It is used when a fallback repair restores valid claims from the
// strongest draft: the restored text must pass the same audit before commit.
func (l *Loop) answerPassesReview(turns []Turn, text string) bool {
	if len(turns) == 0 {
		return false
	}
	candidate := append([]Turn(nil), turns...)
	candidate[len(candidate)-1].Assistant = replaceAssistantText(
		candidate[len(candidate)-1].Assistant, text)
	reason := l.answerReviewReason(candidate)
	if strings.TrimSpace(reason) == "" {
		return true
	}
	return !blocksPublication(l.answerRepairs(candidate))
}

// adoptAnswerText replaces the candidate prose in both the turn and the live
// conversation. The model's next request and the host's projection must see the
// same semantic answer; otherwise a repair could be reviewed as one text and
// replayed as another.
func adoptAnswerText(turns []Turn, live *[]Message, text string) {
	if len(turns) == 0 {
		return
	}
	last := &turns[len(turns)-1]
	last.Assistant = replaceAssistantText(last.Assistant, text)
	replaceLiveAssistant(live, last.Assistant)
}

// replaceLiveAssistant updates the most recent assistant message in the live
// conversation. A turn that executed tools has tool results after its assistant
// message, so replacing the slice's last element would overwrite evidence.
func replaceLiveAssistant(live *[]Message, message ai.AssistantMessage) {
	if live == nil {
		return
	}
	for index := len(*live) - 1; index >= 0; index-- {
		if _, ok := (*live)[index].(AssistantMessage); ok {
			(*live)[index] = AssistantMessage{Message: message}
			return
		}
	}
}

// correctionDirective renders the one bounded correction for a rejected
// answer. It prefers the claim-level list and falls back to the prose reason.
// The latest user request is included so the withheld reply is named when the
// conversation already contains an earlier published answer.
func (l *Loop) correctionDirective(turns []Turn, reason string, preserved []string, request string) string {
	if l == nil {
		return ""
	}
	directive := completionRepairDirectiveWithPreserved(
		l.cfg.RepairRequest,
		l.cfg.CompletionReviewRequest,
		reason,
		l.answerRepairs(turns),
		preserved,
		l.correctionToolBudget(),
	)
	return appendWithheldDraftContext(directive, turns, request)
}

// appendWithheldDraftContext names the reply a correction is about. "The
// previous answer was withheld" is ambiguous in a multi-turn conversation: a
// weak model repaired an older published how-to answer after its reply to a
// follow-up was withheld. Naming the current request and the withheld draft's
// opening keeps the repair target unambiguous.
func appendWithheldDraftContext(directive string, turns []Turn, request string) string {
	directive = strings.TrimSpace(directive)
	if directive == "" || len(turns) == 0 {
		return directive
	}
	draft := condensedExcerpt(turns[len(turns)-1].Assistant.Text(), 160)
	if draft == "" {
		return directive
	}
	request = condensedExcerpt(request, 120)
	var sb strings.Builder
	sb.WriteString(directive)
	sb.WriteString("\n\nWithheld reply context: ")
	if request != "" {
		fmt.Fprintf(&sb, "your reply to the latest user message %q was withheld; ", request)
	} else {
		sb.WriteString("your latest reply was withheld; ")
	}
	fmt.Fprintf(&sb, "the withheld draft began %q. Repair this reply, not an earlier answer.", draft)
	return sb.String()
}

// condensedExcerpt bounds a prompt or candidate to one readable line. It is
// repair context, never evidence.
func condensedExcerpt(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if line, _, ok := strings.Cut(text, "\n"); ok && strings.TrimSpace(line) != "" {
		text = line
	}
	text = strings.Join(strings.Fields(text), " ")
	return boundRepair(text, limit)
}

// remainingCorrectionCalls is the allowance the next correction request may
// spend. It is zero outside a correction window.
func (l *Loop) remainingCorrectionCalls() int {
	if l == nil || !l.correctionActive.Load() {
		return 0
	}
	remaining := l.correctionActionLimit() - int(l.correctionCalls.Load())
	if remaining < 0 {
		return 0
	}
	return remaining
}

// correctionActionLimit is the allowance frozen when the current correction
// window opened. A zero limit means no window has opened in this run, so the
// caller gets the desired budget for the current plan.
func (l *Loop) correctionActionLimit() int {
	if l == nil {
		return DefaultCorrectionToolCalls
	}
	if limit := l.correctionLimit.Load(); limit > 0 {
		return int(limit)
	}
	return l.correctionToolBudget()
}

// correctionToolBudget returns the action allowance for one correction.
//
// An explicit CorrectionToolCalls is the host's bound and wins. The default is
// deliberately independent of model-authored plan state: a stale todo list
// must not enlarge or shrink an evidence-repair allowance.
func (l *Loop) correctionToolBudget() int {
	if l == nil {
		return DefaultCorrectionToolCalls
	}
	if l.cfg.CorrectionToolCalls > 0 {
		return l.cfg.CorrectionToolCalls
	}
	return DefaultCorrectionToolCalls
}

// completionReviewDirective renders the one correction instruction. An empty
// template means the host did not authorize a correction turn, so the rejected
// answer is returned to the completion evaluator instead.
func completionReviewDirective(template, reason string) string {
	template = strings.TrimSpace(template)
	reason = strings.TrimSpace(reason)
	if template == "" || reason == "" {
		return ""
	}
	return strings.ReplaceAll(template, "{{reason}}", reason)
}

// boundRepair truncates a repair field without splitting a UTF-8 rune.
func boundRepair(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || len(text) <= limit {
		return text
	}
	if limit <= 3 {
		return strings.ToValidUTF8(text[:limit], "")
	}
	return strings.ToValidUTF8(text[:limit-3], "") + "..."
}

// MaxRepairInstructions bounds the claims one correction may name. More than a
// handful is a rewritten answer, not a bounded repair, and a long list invites
// another full investigation.
const MaxRepairInstructions = 5

// MaxAnswerRevisions bounds the prose-only revisions for a claim-strength
// mismatch against the accepted plan. The revision needs no observation, but
// it is still bounded so a model that refuses to restate the accepted wording
// cannot loop.
const MaxAnswerRevisions = 1

// MaxAnswerCorrections bounds the correction requests for one answer
// lifecycle. A repair can introduce a new unsupported claim; the next review
// must be allowed to repair it or the one correction silently publishes
// nothing. The bound stays small, and a correction is admitted only when the
// review names a different claim set (answerRepairKey), so this cannot become a
// retry loop.
const MaxAnswerCorrections = 2

// blocksPublication reports whether a review's issues are factual claims that
// must not be published. A review with no claim list is a prose rejection (a
// plan or an empty answer), which is also not publishable. A facet gap is a
// completion gap the answer may honestly state, so it does not block
// publication; the finalizer's Approved gate still runs.
func blocksPublication(issues []contract.GroundingIssue) bool {
	if len(issues) == 0 {
		return true
	}
	for _, issue := range issues {
		if !isFacetIssue(issue) {
			return true
		}
	}
	return false
}

// maxAnswerReviewReason bounds the review boundary a host may show under a
// refused answer. It is one sentence, not the claim list: the durable task
// owns the bounded machine-readable issues.
const maxAnswerReviewReason = 160

// answerRejectionReason renders the one-line boundary for a terminal refusal.
// The review prose wins because it is the audit's own wording; otherwise the
// first claim names what was not established. It never formats a counter,
// candidate number, or scheduler state, so a host can show it verbatim.
func answerRejectionReason(reason string, issues []contract.GroundingIssue) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		for _, issue := range issues {
			if detail := strings.TrimSpace(issue.Detail); detail != "" {
				reason = detail
				break
			}
			if claim := strings.TrimSpace(issue.Claim); claim != "" {
				reason = fmt.Sprintf("the evidence review did not support %q", claim)
				break
			}
		}
	}
	if reason == "" {
		reason = "the evidence review did not approve this answer"
	}
	return boundRepair(strings.Join(strings.Fields(reason), " "), maxAnswerReviewReason)
}

// answerRepairKey identifies the claims a review rejected. It is the progress
// signal for correction admission: a different set may earn the next pass,
// while the same set terminates at review.
func answerRepairKey(issues []contract.GroundingIssue, reason string) string {
	reason = strings.TrimSpace(reason)
	if len(issues) == 0 {
		return reason
	}
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		parts = append(parts, strings.TrimSpace(issue.Code)+"\x00"+strings.TrimSpace(issue.Claim))
	}
	sort.Strings(parts)
	return strings.Join(parts, "\x01")
}

// RepairRequest is the bounded semantic repair contract for one answer
// revision. It is the only repair state a model receives: the target claims,
// why they failed, the claims that are already valid, and the permitted
// actions. Scheduler counters and candidate identifiers stay out of it.
type RepairRequest struct {
	// TargetClaims are the review findings that must be repaired.
	TargetClaims []contract.GroundingIssue
	// Reason is the audit's own prose boundary.
	Reason string
	// PreservedClaims are independently supported sentences the revision must
	// keep. They are context, not new evidence.
	PreservedClaims []string
	// AllowedActions are the permitted repair operations.
	AllowedActions []string
}

// RepairActions returns the permitted actions named by a repair list. VERIFY is
// always available: every other action is a weaker alternative when evidence
// cannot be acquired.
func RepairActions(repairs []contract.GroundingIssue) []string {
	actions := []string{"VERIFY"}
	seen := map[string]bool{"VERIFY": true}
	for _, repair := range repairs {
		action := strings.ToUpper(strings.TrimSpace(repair.Action))
		switch {
		case strings.Contains(action, "ATTRIBUT") || repair.Category == "attribution":
			action = "ATTRIBUTE"
		case strings.Contains(action, "WEAKEN") || strings.Contains(action, "QUALIF") ||
			strings.Contains(action, "NARROW") || strings.Contains(action, "BOUND"):
			action = "WEAKEN"
		case strings.Contains(action, "REMOVE") || strings.Contains(action, "DELETE"):
			action = "REMOVE"
		default:
			continue
		}
		if !seen[action] {
			seen[action] = true
			actions = append(actions, action)
		}
	}
	// REMOVE is always permitted: an unsupported assertion the bounded
	// investigation cannot establish must never be published.
	if !seen["REMOVE"] {
		actions = append(actions, "REMOVE")
	}
	return actions
}

// PreservedClaimsBlock renders the valid claims a revision must keep. It is
// bounded like the repair list: preservation is a contract over the answer's
// assertions, not a request to repeat the entire draft.
func PreservedClaimsBlock(claims []string) string {
	lines := make([]string, 0, len(claims))
	seen := map[string]bool{}
	for _, claim := range claims {
		claim = strings.Join(strings.Fields(claim), " ")
		if claim == "" || seen[claim] {
			continue
		}
		seen[claim] = true
		lines = append(lines, "- "+boundRepair(claim, 180))
		if len(lines) >= MaxPreservedClaims {
			break
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "Already supported claims that must survive this repair:\n" + strings.Join(lines, "\n")
}

// MaxPreservedClaims bounds the preservation contract carried to the model.
const MaxPreservedClaims = 12

// completionRepairDirective renders the claim-level correction. It falls back
// to the prose directive when the run has no structured repairs or the host did
// not install a repair template.
//
// Repairs are capped and each line is bounded, so a correction request is
// proportional to the unresolved claims rather than to the answer length. The
// original reason is retained at the end: it is the audit's own wording and the
// fallback if the model ignores the structured list.
func completionRepairDirective(template, fallback, reason string, repairs []contract.GroundingIssue, budget int) string {
	return completionRepairDirectiveWithPreserved(template, fallback, reason, repairs, nil, budget)
}

// completionRepairDirectiveWithPreserved renders the same directive with the
// valid claims a revision must carry forward. The model sees semantic repair
// requirements, never a scheduler allowance.
func completionRepairDirectiveWithPreserved(template, fallback, reason string, repairs []contract.GroundingIssue, preserved []string, budget int) string {
	reason = strings.TrimSpace(reason)
	repairs = usableRepairs(repairs)
	if reason == "" || len(repairs) == 0 {
		return completionReviewDirective(fallback, reason)
	}
	template = strings.TrimSpace(template)
	if template == "" {
		return completionReviewDirective(fallback, reason)
	}
	if budget < 0 {
		budget = 0
	}
	return strings.NewReplacer(
		"{{count}}", strconv.Itoa(len(repairs)),
		"{{budget}}", strconv.Itoa(budget),
		"{{repairs}}", RepairInstructions(repairs),
		"{{preserved}}", PreservedClaimsBlock(preserved),
		"{{actions}}", strings.Join(RepairActions(repairs), ", "),
		"{{reason}}", reason,
	).Replace(template)
}

// usableRepairs caps the list and drops entries without a repairable claim.
func usableRepairs(repairs []contract.GroundingIssue) []contract.GroundingIssue {
	out := make([]contract.GroundingIssue, 0, MaxRepairInstructions)
	for _, repair := range repairs {
		if strings.TrimSpace(repair.Category) == "" || strings.TrimSpace(repair.Detail) == "" {
			continue
		}
		out = append(out, repair)
		if len(out) >= MaxRepairInstructions {
			break
		}
	}
	return out
}

// RepairInstructions renders one bounded line per claim. It is the single
// formatter for machine-readable repair instructions: the run's correction
// directive, a resumed task's orientation, and the human review surface all
// render the same line for the same issue, so no consumer re-derives a
// second format for the same data.
func RepairInstructions(repairs []contract.GroundingIssue) string {
	lines := make([]string, 0, len(repairs))
	for index, repair := range repairs {
		var line strings.Builder
		fmt.Fprintf(&line, "%d. [%s] ", index+1, boundRepair(repair.Category, 24))
		if claim := strings.TrimSpace(repair.Claim); claim != "" {
			line.WriteString("\"")
			line.WriteString(boundRepair(claim, 90))
			line.WriteString("\"")
		} else if reference := strings.TrimSpace(repair.Reference); reference != "" {
			line.WriteString(boundRepair(reference, 90))
		} else if detail := strings.TrimSpace(repair.Detail); detail != "" {
			line.WriteString(boundRepair(detail, 120))
		} else {
			line.WriteString("unresolved claim")
		}
		if requirement := strings.TrimSpace(repair.Requirement); requirement != "" {
			line.WriteString(" — required: ")
			line.WriteString(boundRepair(requirement, 80))
		}
		if action := strings.TrimSpace(repair.Action); action != "" {
			line.WriteString("; action: ")
			line.WriteString(boundRepair(action, 120))
		}
		// The detail carries the permitted repair wording for a claim class
		// (for example "0 test files were reported" for a static inventory).
		// Without it the generic action names the boundary but not what the
		// audit will accept, and a model rewords the same claim until the
		// bounded plan attempts are spent.
		if detail := strings.TrimSpace(repair.Detail); detail != "" {
			line.WriteString("; detail: ")
			line.WriteString(boundRepair(detail, 260))
		}
		if location := strings.TrimSpace(repair.Location); location != "" {
			line.WriteString("; at: ")
			line.WriteString(boundRepair(location, 140))
		}
		lines = append(lines, line.String())
	}
	return strings.Join(lines, "\n")
}

// ReviewInformationalAnswerWithProvenance adds the documentation-only claim
// audit to the pre-answer review. The provenance is the last projection's
// evidence summary, so the model can attribute a documented term or inspect the
// source before the answer is published instead of learning the boundary only
// from the completion veto.
func ReviewInformationalAnswerWithProvenance(intent contract.IntentContract, turns []Turn, answer string, provenance EvidenceProvenance) string {
	return ReviewInformationalAnswerWithProvenanceAndLimits(intent, turns, answer, provenance, GroundingLimits{})
}

// ReviewInformationalAnswerWithProvenanceAndLimits is the provenance review
// with the runtime's projection-time limitations.
func ReviewInformationalAnswerWithProvenanceAndLimits(intent contract.IntentContract, turns []Turn, answer string, provenance EvidenceProvenance, limits GroundingLimits) string {
	if reason := ReviewInformationalAnswerWithLimits(intent, turns, answer, limits); reason != "" {
		return reason
	}
	if intent.Kind != contract.ObjectiveInformational || strings.TrimSpace(answer) == "" {
		return ""
	}
	if assessment := AssessAnswerProvenance(intent, answer, provenance); !assessment.Pass() {
		return assessment.Reason()
	}
	if assessment := AssessDocumentationConflicts(answer, provenance); !assessment.Pass() {
		return assessment.Reason()
	}
	return ""
}

// ReviewInformationalRepairsWithProvenance is the claim-level projection of the
// combined review. It uses the same audits and adds no new rule.
func ReviewInformationalRepairsWithProvenance(intent contract.IntentContract, turns []Turn, answer string, provenance EvidenceProvenance) []contract.GroundingIssue {
	return ReviewInformationalRepairsWithProvenanceAndLimits(intent, turns, answer, provenance, GroundingLimits{})
}

// ReviewInformationalRepairsWithProvenanceAndLimits is the provenance repair
// review with the runtime's projection-time limitations.
func ReviewInformationalRepairsWithProvenanceAndLimits(intent contract.IntentContract, turns []Turn, answer string, provenance EvidenceProvenance, limits GroundingLimits) []contract.GroundingIssue {
	repairs := ReviewInformationalRepairsWithLimits(intent, turns, answer, limits)
	if intent.Kind != contract.ObjectiveInformational || strings.TrimSpace(answer) == "" {
		return repairs
	}
	repairs = append(repairs, AssessAnswerProvenance(intent, answer, provenance).Repairs()...)
	return append(repairs, AssessDocumentationConflicts(answer, provenance).Repairs()...)
}

// SetInformationalReviews installs the combined answer review and its
// claim-level planner for one informational contract. provenance is evaluated
// at review time; it is the host's last projection summary, never model text.
func (l *Loop) SetInformationalReviews(intent contract.IntentContract, provenance func() EvidenceProvenance, limits func() GroundingLimits) {
	if l == nil {
		return
	}
	summary := func() EvidenceProvenance {
		if provenance == nil {
			return EvidenceProvenance{}
		}
		return provenance()
	}
	limitSet := func() GroundingLimits {
		if limits == nil {
			return GroundingLimits{}
		}
		return limits()
	}
	l.answerProvenance = summary
	if intent.Kind != contract.ObjectiveInformational {
		// A mutation answer is judged by the same deterministic gate the host
		// runs after the turn. Installing it here gives the model one bounded
		// correction before an unsupported claim becomes NEEDS_REVIEW.
		l.cfg.AnswerReview = func(turns []Turn, answer string) string {
			audit := FinalizeAnswerWithLimits(intent, turns, answer, summary(), "", limitSet()).Audit
			if audit.Approved() {
				return ""
			}
			return AnswerAuditReview(audit.Issues)
		}
		l.cfg.AnswerRepairs = func(turns []Turn, answer string) []contract.GroundingIssue {
			return FinalizeAnswerWithLimits(intent, turns, answer, summary(), "", limitSet()).Audit.Issues
		}
		l.cfg.AnswerPlanReview = nil
		return
	}
	l.cfg.AnswerReview = func(turns []Turn, answer string) string {
		// The projection's frontier verdict outranks the prose audit. A model
		// can write a plausible, internally consistent answer before the
		// evidence that establishes it exists; that is a premature candidate,
		// not a result. The correction request reopens the surface and names
		// the missing requirement.
		if intent.Kind == contract.ObjectiveInformational {
			if gap := l.evidenceGap(); gap != "" {
				return "the runtime still lacks required evidence: " + gap
			}
		}
		return ReviewInformationalAnswerWithProvenanceAndLimits(intent, turns, answer, summary(), limitSet())
	}
	l.cfg.AnswerRepairs = func(turns []Turn, answer string) []contract.GroundingIssue {
		return ReviewInformationalRepairsWithProvenanceAndLimits(intent, turns, answer, summary(), limitSet())
	}
	l.cfg.AnswerPlanReview = nil
	if intent.Kind == contract.ObjectiveInformational {
		// A mutation or execution answer is judged by target and verification
		// evidence, not by a prose claim preflight. Installing the plan audit
		// there would spend a turn on a control tool with nothing to decide.
		l.cfg.AnswerPlanReview = func(turns []Turn, plan AnswerPlan) []contract.GroundingIssue {
			issues := ReviewAnswerPlan(intent, turns, plan, summary())
			claims := strings.Join(plan.Claims, "\n")
			issues = append(issues, AssessConclusionConsistency(limitSet().RecordedVerdict, claims)...)
			// The plan preflight audits claims; the completion gate audits the
			// evidence frontier. An accepted plan tells the model to stop
			// calling tools, so accepting it while the frontier is still open
			// guarantees the answer is withdrawn immediately afterwards. Refuse
			// the plan and reopen the evidence surface instead.
			if gap := l.evidenceGap(); gap != "" {
				// Put the frontier first: the repair list is capped, and a
				// claim issue must not hide the reason the plan cannot be
				// accepted at all.
				issues = append([]contract.GroundingIssue{evidenceFrontierIssue(gap)}, issues...)
			}
			return dedupeGroundingIssues(issues)
		}
	}
}

// evidenceFrontierIssue turns the projection's evidence gap into a plan
// refusal. It is not a claim issue: the plan's claims may all be supported
// while the objective still lacks a required observation. Naming the frontier
// keeps the preflight and completion from disagreeing about whether the
// evidence phase is complete.
func evidenceFrontierIssue(gap string) contract.GroundingIssue {
	return contract.GroundingIssue{
		Code:        "unsupported_evidence_frontier",
		Detail:      "the runtime still lacks required evidence: " + gap,
		Category:    "evidence",
		Requirement: "the evidence frontier the objective names",
		Action:      "gather the missing observation named above before writing the answer",
	}
}

// ClearInformationalReviews removes the answer callbacks.
func (l *Loop) ClearInformationalReviews() {
	if l == nil {
		return
	}
	l.cfg.AnswerReview = nil
	l.cfg.AnswerRepairs = nil
	l.cfg.AnswerPlanReview = nil
	l.answerProvenance = nil
}

// SetAnswerPlanReview installs only the pre-prose plan audit. Hosts normally
// use SetInformationalReviews; this seam exists for a host with its own answer
// review that still wants the evidence preflight.
func (l *Loop) SetAnswerPlanReview(review func(turns []Turn, plan AnswerPlan) []contract.GroundingIssue) {
	if l == nil {
		return
	}
	l.cfg.AnswerPlanReview = review
}

// evidenceGap reads the host's current frontier verdict. It is empty when no
// evidence source is installed or the frontier is satisfied.
func (l *Loop) evidenceGap() string {
	if l == nil || l.cfg.EvidenceGap == nil {
		return ""
	}
	return strings.TrimSpace(l.cfg.EvidenceGap())
}
