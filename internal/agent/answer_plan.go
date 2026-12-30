package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// AnswerPlanToolName is the control tool a model calls to preflight the claims
// of its final answer before writing prose.
//
// The plan is not evidence and not a publication decision. It exists so the
// deterministic claim audits can name a missing read while the action surface
// is still open, instead of spending an answer turn on prose that the review
// will refuse afterwards.
const AnswerPlanToolName = "prepare_answer"

// Answer-plan bounds. They match the correction contract: a plan is a bounded
// preflight, not a second answer.
const (
	// MaxAnswerPlanClaims bounds the assertions one plan may name.
	MaxAnswerPlanClaims = 12
	// MaxAnswerPlanLimitations bounds the honest limitations one plan may name.
	MaxAnswerPlanLimitations = 6
	maxAnswerPlanClaimBytes  = 600
	// MaxAnswerPlanAttempts bounds how many refused plans may reopen the
	// investigation surface before the normal publication review takes over.
	// The plan tool is withheld until an observation is recorded, so each
	// counted retry follows new evidence rather than repeating the same
	// proposal. A plan that cannot converge must not become an infinite
	// preflight.
	MaxAnswerPlanAttempts = 3
	// MaxAnswerPlanArgumentAttempts bounds schema-invalid plan calls. They
	// never reach the claim audit, so the ordinary attempt counter cannot see
	// them; without this bound a model can repeat the same malformed control
	// call until the no-progress guard pauses an otherwise answerable task.
	MaxAnswerPlanArgumentAttempts = 2
)

// AnswerPlan is the model's declaration of what its final answer will assert
// and what it will leave honestly unverified.
//
// Claims are audited against the same evidence the answer review uses.
// Limitations are not audited as claims: they are the honest scope statements
// the final answer is allowed to make when the run's observations cannot
// establish a requested detail.
type AnswerPlan struct {
	// Claims are complete declarative sentences the answer intends to make.
	Claims []string
	// Limitations are facts the answer will explicitly leave unverified.
	Limitations []string
}

// AnswerPlanResult is the tool's structured outcome.
//
// Reviewed distinguishes a preflight the runtime actually audited from a plan
// recorded by a host that installed no plan review. Only a reviewed result may
// move the run's plan state.
type AnswerPlanResult struct {
	// Reviewed reports that the runtime audited the claims.
	Reviewed bool
	// Accepted reports that every declared claim is supported.
	Accepted bool
	// Claims is the number of assertions the plan declared.
	Claims int
	// Issues are the refused claims, bounded to the repair instruction limit.
	Issues []contract.GroundingIssue
	// Plan is the normalised declaration this result describes. An accepted
	// plan is returned so the loop can carry its exact claims into the answer
	// request; the model must compose from that ledger, not an earlier draft.
	Plan AnswerPlan
}

// ParseAnswerPlan validates and normalises the tool arguments.
//
// It is the one parser for the plan wire shape. The tool and every test use
// it, so a plan cannot be accepted by one path and rejected by another.
func ParseAnswerPlan(args map[string]any) (AnswerPlan, error) {
	if args == nil {
		return AnswerPlan{}, fmt.Errorf("claims are required")
	}
	claims, err := planStringList(args["claims"], "claims", MaxAnswerPlanClaims, maxAnswerPlanClaimBytes)
	if err != nil {
		return AnswerPlan{}, err
	}
	if len(claims) == 0 {
		return AnswerPlan{}, fmt.Errorf("claims must contain at least one declarative sentence")
	}
	limitations, err := planStringList(args["limitations"], "limitations", MaxAnswerPlanLimitations, maxAnswerPlanClaimBytes)
	if err != nil {
		return AnswerPlan{}, err
	}
	return AnswerPlan{Claims: claims, Limitations: limitations}, nil
}

// planStringList normalises one string list argument.
func planStringList(value any, name string, limit int, maxBytes int) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	var raw []string
	switch typed := value.(type) {
	case []string:
		raw = typed
	case []any:
		for index, entry := range typed {
			text, ok := entry.(string)
			if !ok {
				return nil, fmt.Errorf("%s[%d] must be a string", name, index)
			}
			raw = append(raw, text)
		}
	case string:
		text := strings.TrimSpace(typed)
		if text == "" {
			return nil, fmt.Errorf("%s must contain at least one entry", name)
		}
		// Some providers serialize a JSON array as a string instead of a
		// native array. Decode that wire shape rather than rejecting it: the
		// entries are still the model's claims, and the per-entry bounds
		// below remain the authority. A non-array string is one claim.
		if strings.HasPrefix(text, "[") {
			decoded, err := decodeEncodedStringList(text)
			if err != nil {
				return nil, fmt.Errorf("%s must be an array of strings: %v", name, err)
			}
			raw = decoded
		} else {
			raw = []string{text}
		}
	default:
		return nil, fmt.Errorf("%s must be an array of strings", name)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%s supports at most %d entries; %d were sent, so merge or drop the least load-bearing ones", name, limit, len(raw))
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for index, entry := range raw {
		text := strings.Join(strings.Fields(strings.TrimSpace(entry)), " ")
		if text == "" {
			continue
		}
		if len(text) > maxBytes {
			return nil, fmt.Errorf("%s[%d] is %d bytes (limit %d); state one sentence-sized claim — split it into separate entries or drop the coordinate listing", name, index, len(text), maxBytes)
		}
		if seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// decodeEncodedStringList decodes a JSON string carrying one or more string
// arrays. A real model emitted two concatenated arrays for a long claim list
// and once omitted the final "]" after a complete last string. Both shapes are
// still bounded JSON arrays of claims, not free text: every entry decodes as a
// string and then passes the same count and size checks as a native array.
func decodeEncodedStringList(text string) ([]string, error) {
	decode := func(input string) ([]string, error) {
		decoder := json.NewDecoder(strings.NewReader(input))
		var out []string
		for {
			var chunk []string
			err := decoder.Decode(&chunk)
			if err == io.EOF {
				return out, nil
			}
			if err != nil {
				return nil, err
			}
			out = append(out, chunk...)
		}
	}
	raw, err := decode(text)
	if err == nil {
		return raw, nil
	}
	// Recover only the unambiguous truncated-bracket shape: the last claim is
	// already a closed JSON string and only the outer "]" is missing. A cut in
	// the middle of a string still fails, so truncation cannot become a claim.
	if strings.HasSuffix(strings.TrimSpace(text), "\"") {
		if recovered, recErr := decode(text + "]"); recErr == nil {
			return recovered, nil
		}
	}
	return nil, err
}

// ReviewAnswerPlan runs the answer claim audit against the plan's assertions
// before any answer prose is published.
//
// It is a projection of the same deterministic audits FinalizeAnswer and the
// correction review use; it adds no second notion of truth. Limitations are
// excluded because they are honest scope statements, not claims. Requested
// deliverables are also excluded from the preflight: the final answer may
// honestly report a facet as unverified, and completion owns that gap. The
// preflight refuses only unsupported factual claims.
func ReviewAnswerPlan(intent contract.IntentContract, turns []Turn, plan AnswerPlan, provenance EvidenceProvenance) []contract.GroundingIssue {
	if intent.Kind != contract.ObjectiveInformational || len(plan.Claims) == 0 {
		return nil
	}
	candidate := strings.Join(plan.Claims, "\n\n")
	issues := dedupeGroundingIssues(auditAnswerClaims(intent, turns, candidate, provenance, GroundingLimits{}))
	claims := issues[:0]
	for _, issue := range issues {
		if isFacetIssue(issue) {
			// A missing or honestly unverified deliverable is a completion
			// gap, not a false claim. The final answer audit and completion
			// still require it to be stated; refusing the plan here would trap
			// the model between over-claiming and an unreachable preflight.
			continue
		}
		claims = append(claims, issue)
	}
	claims = append(claims, AssessDocumentationConflicts(candidate, provenance).Issues...)
	return usableRepairs(dedupeGroundingIssues(claims))
}

// AnswerPlanLedgerText renders the accepted claims as a bounded ledger the
// final answer must compose from. It is the one formatter for both the tool
// receipt and the answer-request directive; a second rendering could let the
// model see a different claim than the audit accepted.
func AnswerPlanLedgerText(plan AnswerPlan) (claims, limitations string) {
	var b strings.Builder
	for index, claim := range plan.Claims {
		if index > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(boundRepair(claim, maxAnswerPlanClaimBytes))
	}
	claims = b.String()
	b.Reset()
	for index, limitation := range plan.Limitations {
		if index > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(boundRepair(limitation, maxAnswerPlanClaimBytes))
	}
	limitations = b.String()
	if limitations == "" {
		limitations = "- none declared"
	}
	return claims, limitations
}

// RenderAnswerPlanLedger fills a host-supplied ledger template. The template
// is data from the prompt package, not a rule; the loop supplies only the
// accepted claims it audited.
func RenderAnswerPlanLedger(template string, plan AnswerPlan) string {
	template = strings.TrimSpace(template)
	if template == "" || len(plan.Claims) == 0 {
		return ""
	}
	claims, limitations := AnswerPlanLedgerText(plan)
	out := strings.ReplaceAll(template, "{{claims}}", claims)
	return strings.ReplaceAll(out, "{{limitations}}", limitations)
}

// ReviewAnswerPlanConformance checks the final prose against the accepted
// plan's documented claims. An accepted plan is a claim-strength contract, not
// merely a gate the prose may leave behind. When the plan declared a claim as
// documentation-attributed, the final answer may keep that attribution; it may
// not strengthen the same subject into an unattributed world fact.
func ReviewAnswerPlanConformance(turns []Turn, answer string, plan AnswerPlan) []contract.GroundingIssue {
	return reviewAnswerPlanConformance(turns, answer, plan, nil)
}

// ReviewAnswerPlanConformanceDocumented scopes the plan contract to the terms
// that are documentation-only in the run's provenance. A plan claim may be
// attributed at the sentence level and still contain source identifiers,
// filenames, and generic words; treating those as documented subjects made a
// source-observed `tree_sitter::{Node, Parser, Tree}` require README
// attribution. When the provenance set is empty, the run has no
// documentation-only subject and the plan imposes no attribution rule.
func ReviewAnswerPlanConformanceDocumented(turns []Turn, answer string, plan AnswerPlan, documentedTerms []string) []contract.GroundingIssue {
	docOnly := make(map[string]bool, len(documentedTerms))
	for _, term := range documentedTerms {
		term = strings.ToLower(strings.TrimSpace(term))
		if term != "" {
			docOnly[term] = true
		}
	}
	return reviewAnswerPlanConformance(turns, answer, plan, docOnly)
}

func reviewAnswerPlanConformance(turns []Turn, answer string, plan AnswerPlan, docOnly map[string]bool) []contract.GroundingIssue {
	if strings.TrimSpace(answer) == "" || len(plan.Claims) == 0 {
		return nil
	}
	// A term the plan also asserts from source or structure is not a
	// documentation-only subject. Without this subtraction, a README claim
	// such as "the README states the backend is fully implemented" made every
	// later use of the generic word "backend" require README attribution,
	// even when another accepted claim had observed the backend directly.
	observed := map[string]bool{}
	for _, claim := range plan.Claims {
		if hasAttribution(claim) {
			continue
		}
		for _, term := range planDocumentedTerms(claim) {
			observed[term] = true
		}
	}
	documented := map[string]string{} // term -> accepted claim
	for _, claim := range plan.Claims {
		if !hasAttribution(claim) {
			continue
		}
		for _, term := range planDocumentedTerms(claim) {
			if observed[term] {
				continue
			}
			if _, exists := documented[term]; !exists {
				documented[term] = claim
			}
		}
	}
	if len(documented) == 0 {
		return nil
	}
	if docOnly != nil {
		for term := range documented {
			if !docOnly[term] {
				delete(documented, term)
			}
		}
		if len(documented) == 0 {
			return nil
		}
	}
	var issues []contract.GroundingIssue
	seen := map[string]bool{}
	attributedSection := false
	previousAttributed := false
	for _, line := range strings.Split(answer, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if answerSectionHeading(trimmed) {
			attributedSection = hasAttribution(trimmed)
			previousAttributed = false
			continue
		}
		lineAttributed := hasAttribution(trimmed)
		for _, raw := range claimSentenceBoundary.Split(strings.TrimSpace(line), -1) {
			clause := strings.TrimSpace(raw)
			if clause == "" || answerUnitIsStructural(clause) || attributedSection || previousAttributed || hasAttribution(clause) {
				continue
			}
			if !planClauseStrengthensClaim(clause) {
				continue
			}
			term, accepted := planDocumentedTermIn(clause, documented)
			if term == "" || seen[clause+"\x00"+term] {
				continue
			}
			seen[clause+"\x00"+term] = true
			issues = append(issues, contract.GroundingIssue{
				Code:        "plan_claim_strengthened",
				Detail:      fmt.Sprintf("the accepted plan recorded %q as a documentation claim; the final answer states it without attribution", term),
				Claim:       clause,
				Location:    clause,
				Category:    "attribution",
				Requirement: "the accepted plan's wording or an observed source",
				Reference:   term,
				Action:      "use the accepted plan's wording: " + boundRepair(accepted, 240),
			})
			if len(issues) >= MaxRepairInstructions {
				return issues
			}
		}
		previousAttributed = lineAttributed
	}
	return issues
}

// answerSectionHeading reports a line that starts a new prose section. Both a
// Markdown heading and a bold-only label are section boundaries; treating the
// bold label as ordinary prose would carry an attribution into the next
// unrelated section.
func answerSectionHeading(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") {
		return true
	}
	return strings.HasPrefix(trimmed, "**") && strings.HasSuffix(trimmed, "**")
}

// planDocumentedTerms extracts the significant lower-case terms and proper
// names from one plan claim. ClaimTerms intentionally keeps only proper names
// and metrics; a documentation claim such as "local SQLite storage" needs the
// lower-case subject too.
func planDocumentedTerms(claim string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(term string) {
		term = strings.ToLower(strings.TrimSpace(term))
		if len(term) < 4 || genericClaimTerm(term) || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}
	for _, term := range ClaimTerms(claim) {
		add(term)
	}
	for _, raw := range strings.Fields(claim) {
		add(strings.Trim(raw, " \t\r\n.,;:!?()[]{}<>\"'`*_"))
	}
	return out
}

// planDocumentedTermIn finds the accepted documented term in a clause. It
// uses a word boundary so "storage" does not match "storefront" accidentally.
func planDocumentedTermIn(clause string, documented map[string]string) (term, claim string) {
	lower := strings.ToLower(clause)
	candidates := make([]string, 0, len(documented))
	for candidate := range documented {
		candidates = append(candidates, candidate)
	}
	// Prefer the most specific term so the repair names "sqlite" rather than
	// the weaker "local" when a clause contains both.
	sort.Slice(candidates, func(i, j int) bool {
		if len(candidates[i]) != len(candidates[j]) {
			return len(candidates[i]) > len(candidates[j])
		}
		return candidates[i] < candidates[j]
	})
	for _, candidate := range candidates {
		accepted := documented[candidate]
		if len(candidate) == 0 {
			continue
		}
		index := strings.Index(lower, candidate)
		for index >= 0 {
			before := index == 0 || !isTermRune(rune(lower[index-1]))
			after := index+len(candidate) >= len(lower) || !isTermRune(rune(lower[index+len(candidate)]))
			if before && after {
				return candidate, accepted
			}
			next := strings.Index(lower[index+1:], candidate)
			if next < 0 {
				break
			}
			index += next + 1
		}
	}
	return "", ""
}

// isTermRune reports whether r can continue a word. It is the boundary rule
// for documentation terms, kept local to the plan audit so it cannot disagree
// with the tokenizer used to build them.
func isTermRune(r rune) bool {
	return r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

var planClauseStrengthPattern = regexp.MustCompile(`(?i)\b(?:` +
	`everything|all|every|always|never|only|none|entirely|completely|solely|exclusively|` +
	`stor(?:e|es|ed|ing)|persist(?:s|ed|ing)?|uses?|used|using|consists?\s+of|` +
	`requires?|depends?\s+on|provides?|supports?` +
	`)\b`)

// planClauseStrengthensClaim reports a clause whose wording asserts a
// documented subject as a world fact rather than reporting the source that
// documents it. A negative clause is included: "there is no hosted service"
// strengthens an accepted "the README says there is no hosted service" unless
// the final clause keeps that attribution.
func planClauseStrengthensClaim(clause string) bool {
	return planClauseStrengthPattern.MatchString(clause) || len(negativeClaims(clause)) > 0
}

// answerPlanGateInput is the request surface the loop resolved before the
// pre-prose plan decision.
type answerPlanGateInput struct {
	// Built is the loop's constructed capability set. The gate looks up the
	// plan tool here: the answer-boundary closure has already removed it from
	// the surface the gate is deciding on.
	Built []Tool
	// Active is the surface this request would carry without the gate.
	Active []Tool
	// Evidence is the pre-closure surface a refused plan reopens.
	Evidence []Tool
	// BoundaryKnown states that the host can report whether this request is
	// the answer boundary. A host with a projector can; a host without one
	// cannot, and keeps the plan tool offered because the prose-withholding
	// path is its only way to ask for the preflight.
	BoundaryKnown bool
	// RequireAtBoundary states that the request may force the plan. A host
	// without a projector cannot state the boundary, so it never forces the
	// plan; the prose-withholding path asks for it instead.
	RequireAtBoundary bool
	Closed            bool
	ForceAnswer       bool
	Correcting        bool
	Terminal          bool
	PlanPassed        bool
	PlanAttempts      int
	HasGaps           bool
	ActionRequired    bool
}

// answerPlanGateDecision is the gate's effect on one request.
type answerPlanGateDecision struct {
	Active              []Tool
	Closed              bool
	ForceAnswer         bool
	ForcePlanChoice     bool
	ForceEvidenceChoice bool
	Applied             bool
	// Withheld is the reason the plan tool is not on this request's surface.
	// It is read back as the refusal text when a model names a capability the
	// gate withdrew, so the model reads why the plan is unavailable instead of
	// a generic "not offered in this stage".
	Withheld  string
	Reason    string
	Directive string
}

// answerPlanGate applies the pre-prose plan to one request's surface.
//
// It is the single decision for both hosts with a projector and hosts without
// one. The gate is not a projection feature: a refused plan must withhold
// itself and reopen the evidence surface either way, or the model can resubmit
// the identical unsupported plan until the run stalls.
func (l *Loop) answerPlanGate(in answerPlanGateInput) answerPlanGateDecision {
	out := answerPlanGateDecision{
		Active:      in.Active,
		Closed:      in.Closed,
		ForceAnswer: in.ForceAnswer,
	}
	if l == nil || l.cfg.AnswerPlanReview == nil {
		return out
	}
	planTool := toolNamed(in.Built, AnswerPlanToolName)
	withdraw := func(reason string) {
		active := withoutToolNamed(out.Active, AnswerPlanToolName)
		if len(active) == len(out.Active) {
			return
		}
		out.Active = active
		out.Closed = out.Closed || len(out.Active) == 0
		out.Applied = true
		out.Withheld = reason
		if out.Reason != "" {
			out.Reason += "; "
		}
		out.Reason += reason
	}
	// An accepted plan is the preflight's terminal success, not another
	// attempt. The remaining step is prose, so the tool must not return on a
	// later surface: a model that can resubmit an accepted ledger spends the
	// run replanning, and each accepted copy used to consume the window meant
	// to bound refusals.
	if in.PlanPassed {
		// A correction that reopened evidence tools is not a new answer
		// attempt: the review named a missing observation and the reopened
		// surface exists to obtain it. Closing the accepted plan over that
		// surface left the model with a directive to repair evidence but no
		// tool that could observe it, producing reasoning-only empty answers.
		if in.Correcting && !in.Closed && len(in.Active) > 0 {
			return out
		}
		// An informational answer plan is not a repository action. While the
		// objective still requires mutation or execution, keep the action
		// surface open: closing it after a truncated read or an early plan
		// would leave the model unable to finish the work.
		if in.ActionRequired {
			active := withoutToolNamed(in.Active, AnswerPlanToolName)
			if len(active) == 0 {
				active = withoutToolNamed(in.Evidence, AnswerPlanToolName)
			}
			out.Active = active
			out.Closed = len(active) == 0
			out.Applied = true
			out.Withheld = "the accepted answer plan cannot close the surface while repository work remains"
			if out.Reason != "" {
				out.Reason += "; "
			}
			out.Reason += out.Withheld
			return out
		}
		// The accepted plan is the preflight's terminal success: the only
		// remaining action is prose. Close the whole surface, not just the
		// plan tool, so an evidence call after acceptance cannot reopen
		// exploration or consume the answer turn.
		out.Active = nil
		out.Closed = true
		out.Applied = true
		out.Withheld = "the answer plan was accepted; the next output is the final answer"
		if out.Reason != "" {
			out.Reason += "; "
		}
		out.Reason += out.Withheld
		return out
	}
	if in.Terminal {
		return out
	}
	// A forced answer is a loop-owned recovery or the answer turn after a
	// terminal control observation. Re-arming the preflight would spend that
	// turn on a plan and leave the run with no prose answer.
	if in.ForceAnswer {
		return out
	}
	switch {
	case in.HasGaps && planTool != nil:
		// A refused plan owes an observation. Offering the plan tool again
		// lets the model repeat the same unsupported claims, and offering task
		// bookkeeping lets it satisfy a forced tool call without observing the
		// subject. Both return after an evidence call is recorded.
		active := in.Evidence
		if len(active) == 0 {
			active = withoutPlanTools(in.Built)
		}
		out.Active = active
		out.Closed = false
		out.ForceAnswer = false
		out.ForceEvidenceChoice = true
		out.Applied = true
		out.Reason = "answer plan refused; evidence surface reopened for the missing observations"
		out.Directive = strings.TrimSpace(l.cfg.AnswerPlanEvidenceRequest)
		return out
	case in.BoundaryKnown && !in.RequireAtBoundary && planTool != nil:
		// The plan is a preflight of the final claims, not an exploration
		// capability. Offering it while the evidence contract is still open
		// lets a model declare an answer the control plane has not authorized;
		// an accepted ledger then competes with the evidence frontier and the
		// model replans instead of observing. A host that cannot report its
		// boundary keeps the historical surface.
		withdraw("the evidence phase is not complete; the answer plan is offered only at the answer boundary")
		return out
	case in.RequireAtBoundary && planTool != nil &&
		in.PlanAttempts < MaxAnswerPlanAttempts:
		// The pre-prose claim declaration is the only action at this boundary.
		// Task-plan bookkeeping is guidance, not evidence, and offering it here
		// let a model spend its answer turn on a todo call that could not
		// change whether publication was allowed.
		out.Active = []Tool{planTool}
		out.Closed = false
		out.ForceAnswer = false
		out.ForcePlanChoice = true
		out.Applied = true
		out.Reason = "answer plan required before publication"
		out.Directive = strings.TrimSpace(l.cfg.AnswerPlanRequest)
		return out
	}
	if in.PlanAttempts >= MaxAnswerPlanAttempts && planTool != nil {
		// The preflight is spent. Leaving the plan tool on the surface let a
		// host without a projector resubmit the same refused plan for the rest
		// of the turn grant; the ordinary publication review owns the answer
		// from here.
		withdraw("answer plan attempt window is spent; publication review owns the answer")
	}
	return out
}

// AnswerPlanRefusal renders the bounded refusal the model sees when a plan
// cannot be accepted. It names the missing observations and the permitted
// repair actions, never a scheduler counter.
func AnswerPlanRefusal(issues []contract.GroundingIssue) string {
	repairs := usableRepairs(issues)
	if len(repairs) == 0 {
		return "answer plan refused: the runtime could not accept the declared claims. Gather the missing evidence or move an uncertain claim to limitations."
	}
	return "answer plan refused; the final answer may not assert these claims yet:\n" +
		RepairInstructions(repairs) +
		"\nGather each missing observation with the available tools, or move the claim to limitations with the honest gap. Do not write the final answer until the plan is accepted."
}

// dedupeGroundingIssues keeps one issue per code, claim, and detail. The
// grounding, provenance, and verification audits can name the same sentence;
// the plan refusal should not repeat it.
func dedupeGroundingIssues(issues []contract.GroundingIssue) []contract.GroundingIssue {
	out := make([]contract.GroundingIssue, 0, len(issues))
	seen := map[string]bool{}
	for _, issue := range issues {
		key := issue.Code + "\x00" + issue.Claim + "\x00" + issue.Detail
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, issue)
	}
	return out
}
