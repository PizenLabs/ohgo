package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// A repair pass that gains workspace evidence must not be told to preserve an
// earlier "I can't determine..." abstention verbatim. The strongest draft's
// valid claims exclude abstentions, so the repair directive contains only
// actual supported factual claims.
func TestRepairPreservationExcludesEpistemicAbstention(t *testing.T) {
	ledger := answerLedger{}
	abstention := "I can't determine the service's fallback binding from general knowledge; " +
		"it's workspace/config-specific. Answering would require reading the service source " +
		"or configuration to see the fallback chain."
	issues := []contract.GroundingIssue{{
		Code:        "unsupported_facet_missing",
		Detail:      "the answer does not report references",
		Claim:       "references",
		Category:    "citation",
		Requirement: "source content for the cited path",
		Action:      "read the source and report the reference",
	}}
	ledger.observe(abstention, issues)
	for _, claim := range ledger.preserved() {
		lower := strings.ToLower(claim)
		if strings.Contains(lower, "can't determine") || strings.Contains(lower, "general knowledge") ||
			strings.Contains(lower, "would require reading") {
			t.Fatalf("abstention entered the preservation list: %q", claim)
		}
	}
	directive := completionRepairDirectiveWithPreserved(
		"Preserved:\n{{preserved}}\nRepairs:\n{{repairs}}",
		"repair",
		"the answer does not report the expected reference",
		issues,
		ledger.preserved(),
		1,
	)
	if strings.Contains(directive, "I can't determine") ||
		strings.Contains(directive, "general knowledge") ||
		strings.Contains(directive, "would require reading") {
		t.Fatalf("repair directive forced a superseded abstention:\n%s", directive)
	}
	repaired := ledger.observe(
		"The built-in fallback binding is `example/model-1` (`internal/example/config.go:12`).",
		nil,
	)
	if len(repaired.ValidClaims()) == 0 {
		t.Fatal("verified factual claim was not preserved after repair")
	}
	if strings.Contains(strings.Join(ledger.preserved(), "\n"), "general knowledge") {
		t.Fatalf("superseded abstention survived into preserved claims: %v", ledger.preserved())
	}
}

// Removal must be exact: splitting and rejoining without a repair reproduces
// the answer byte for byte, including fenced code and list spacing.
func TestSplitAnswerUnitsReconstructsExactly(t *testing.T) {
	const answer = "# Project\n\nFirst fact. Second fact!\n\n```go\nx := 1\n```\n\n- one\n- two\n"
	units := splitAnswerUnits(answer)
	var rebuilt strings.Builder
	for _, unit := range units {
		rebuilt.WriteString(unit.Text)
		rebuilt.WriteString(unit.Sep)
	}
	if rebuilt.String() != answer {
		t.Fatalf("reconstruction differs:\nwant %q\ngot  %q", answer, rebuilt.String())
	}
}

// A review failure marks only the claim it names. Every other claim keeps its
// proven state and text, which is the invariant the whole repair lifecycle
// rests on.
func TestAnswerDraftScopesReviewFailureToTheNamedClaim(t *testing.T) {
	const answer = "The module is ohgo. The entry point is main.go. The project uses HTMX."
	issue := contract.GroundingIssue{
		Code:     "unsupported_documentation_claim",
		Detail:   "the answer presents documentation-only term htmx as an observed repository fact",
		Claim:    "HTMX",
		Location: "The project uses HTMX.",
		Category: "attribution",
	}
	draft := newAnswerDraft(1, 0, answer, []contract.GroundingIssue{issue})
	if len(draft.Claims) != 3 {
		t.Fatalf("claims = %d, want 3", len(draft.Claims))
	}
	if draft.Claims[0].State != ClaimProven || draft.Claims[1].State != ClaimProven {
		t.Fatalf("unrelated claims were invalidated: %+v", draft.Claims)
	}
	if draft.Claims[2].State != ClaimRepairRequired {
		t.Fatalf("target claim state = %s, want REPAIR_REQUIRED", draft.Claims[2].State)
	}
	if got := len(draft.ValidClaims()); got != 2 {
		t.Fatalf("valid claims = %d, want 2", got)
	}
	if got := len(draft.RepairClaims()); got != 1 {
		t.Fatalf("repair claims = %d, want 1", got)
	}
}

// The deterministic fallback removes only the rejected sentence. Headings,
// surviving claims, and their spacing remain intact.
func TestSalvageDraftRemovesOnlyTheRejectedClaim(t *testing.T) {
	const answer = "# Project\n\nThe module is ohgo. The project uses HTMX. The entry point is main.go."
	issue := contract.GroundingIssue{
		Code:     "unsupported_documentation_claim",
		Claim:    "HTMX",
		Location: "The project uses HTMX.",
		Category: "attribution",
	}
	draft := newAnswerDraft(1, 0, answer, []contract.GroundingIssue{issue})
	text, salvaged, ok := salvageDraft(draft)
	if !ok {
		t.Fatal("salvage refused a claim it could locate")
	}
	if strings.Contains(text, "HTMX") {
		t.Fatalf("salvage kept the rejected claim:\n%s", text)
	}
	for _, keep := range []string{"# Project", "The module is ohgo.", "The entry point is main.go."} {
		if !strings.Contains(text, keep) {
			t.Fatalf("salvage lost %q:\n%s", keep, text)
		}
	}
	if len(salvaged.ValidClaims()) != 2 {
		t.Fatalf("salvaged valid claims = %d, want the two surviving facts", len(salvaged.ValidClaims()))
	}
}

// Salvage must not publish a shell heading when it removed every substantive
// claim: the remaining label is not a finding.
func TestSalvageRejectsLabelOnlyRemainder(t *testing.T) {
	const answer = "# Project\nHTMX is used."
	draft := newAnswerDraft(1, 0, answer, []contract.GroundingIssue{{
		Code: "unsupported_documentation_claim", Claim: "HTMX", Location: "HTMX is used.",
		Category: "attribution", Requirement: "source or attribution",
		Detail: "HTMX is not observed", Action: "remove or support the claim",
	}})
	if _, _, ok := salvageDraft(draft); ok {
		t.Fatal("salvage returned a label-only remainder as an answer")
	}
}

// Removing a clause after a semicolon must remove the connector too. The
// observed investigation answer ended "…`.gitignore`; no tests or package
// configuration were found." Review rejected the second clause; salvage left
// "…`.gitignore`; ## Purpose", gluing the next heading onto a dangling
// semicolon. The rejection is the clause, not the punctuation that joined it.
func TestSalvageDraftRemovesAClauseConnectorAtAHeading(t *testing.T) {
	const answer = "## Data and architecture\n\n" +
		"The repository contains only the main HTML, CSS, JavaScript, favicon, and `.gitignore`; " +
		"no tests or package configuration were found.\n\n" +
		"## Purpose\n\n" +
		"Its goal is to showcase the owner's work.\n"
	draft := newAnswerDraft(1, 0, answer, []contract.GroundingIssue{{
		Code:     "unsupported_negative_conclusion",
		Claim:    "test",
		Location: "The repository contains only the main HTML, CSS, JavaScript, favicon, and `.gitignore`; no tests or package configuration were found.",
		Category: "absence",
	}})
	text, salvaged, ok := salvageDraft(draft)
	if !ok {
		t.Fatal("salvage refused a claim it could locate")
	}
	if strings.Contains(text, "no tests") {
		t.Fatalf("salvage kept the rejected clause:\n%s", text)
	}
	if strings.Contains(text, "; ##") || strings.Contains(text, "`.gitignore`;") {
		t.Fatalf("salvage left a dangling clause connector:\n%s", text)
	}
	if !strings.Contains(text, "`.gitignore`.\n\n## Purpose") {
		t.Fatalf("salvage did not preserve the sentence and heading boundary:\n%s", text)
	}
	if !strings.Contains(text, "## Data and architecture") {
		t.Fatalf("salvage lost the preceding section:\n%s", text)
	}
	if got := len(salvaged.ValidClaims()); got == 0 {
		t.Fatal("salvage kept no valid claims")
	}
}

// An unlocated finding cannot be repaired by deleting a guessed sentence.
func TestSalvageDraftRefusesAnUnlocatedFinding(t *testing.T) {
	draft := newAnswerDraft(1, 0, "The module is ohgo. It is small.", []contract.GroundingIssue{{
		Code:   "answer_review",
		Detail: "the answer does not satisfy the request's evidence contract",
	}})
	if text, _, ok := salvageDraft(draft); ok {
		t.Fatalf("salvage guessed a sentence for an unlocated finding: %q", text)
	}
}

// A facet gap is a completion gap, not a false claim. It must not invalidate a
// sentence or make deterministic repair unsafe.
func TestAnswerDraftDoesNotInvalidateClaimsForAFacetGap(t *testing.T) {
	draft := newAnswerDraft(1, 0, "The module is ohgo. Tests: not inspected.", []contract.GroundingIssue{{
		Code:     "required_facet_tests",
		Category: "facet",
		Claim:    "tests",
		Detail:   "the requested test inventory is not established",
	}})
	if got := len(draft.RepairClaims()); got != 0 {
		t.Fatalf("facet gap invalidated %d claims", got)
	}
	if got := len(draft.ValidClaims()); got != 2 {
		t.Fatalf("valid claims = %d, want both sentences", got)
	}
	if len(draft.FacetIssues) != 1 {
		t.Fatalf("facet issues = %d, want 1", len(draft.FacetIssues))
	}
}

// A preservation check recognises a reworded but still-present claim, and
// reports a claim the revision dropped.
func TestMissingClaimsRecognizesRewordedAndDroppedClaims(t *testing.T) {
	best := newAnswerDraft(1, 0,
		"The project stores its sessions in SQLite. The CLI is built with cobra. The watcher tracks changes.", nil)
	missing := missingClaims(best, "The project stores sessions in SQLite. The CLI is built with cobra.")
	if len(missing) != 1 || !strings.Contains(missing[0].Text, "watcher") {
		t.Fatalf("missing = %+v, want only the watcher claim", missing)
	}
}
