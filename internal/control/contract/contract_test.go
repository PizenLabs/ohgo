package contract

import (
	"strings"
	"testing"
)

// OperationFor is the only bridge between the target scope list and the
// per-target direction. A missing mapping must be ChangeAny, never a guessed
// delete/create.
func TestOperationForUsesExpectedChangeOrDefaultsToAny(t *testing.T) {
	target := Target{Kind: TargetPath, Value: "note.txt"}
	contract := IntentContract{
		Targets: []Target{target},
		ExpectedChanges: []ExpectedChange{{
			Target:    target,
			Operation: ChangeModify,
		}},
	}
	if got := contract.OperationFor(target); got != ChangeModify {
		t.Errorf("OperationFor(%+v) = %s, want modify", target, got)
	}
	if got := contract.OperationFor(Target{Kind: TargetPath, Value: "other.txt"}); got != ChangeAny {
		t.Errorf("OperationFor(unknown) = %s, want any", got)
	}
}

// An unset check field is the permissive generic check; a typed requirement is
// never silently widened or narrowed by a zero value.
func TestVerificationRequirementEffectiveCheck(t *testing.T) {
	if got := (VerificationRequirement{}).EffectiveCheck(); got != CheckAny {
		t.Fatalf("zero check = %s, want any", got)
	}
	if got := (VerificationRequirement{Check: CheckTest}).EffectiveCheck(); got != CheckTest {
		t.Fatalf("test check = %s, want test", got)
	}
}

// A whole-change prohibition is the same limit whether it is written as a
// contraction or in full. A prohibition on one named object is not a
// no-repository-change request and must stay available to a mutation contract.
func TestNoMutationRequestedRecognizesWholeChangeLimits(t *testing.T) {
	limited := []string{
		"Actually don't change anything. Explain the current architecture.",
		"Do not change anything; just answer.",
		"Do not modify anything. Describe the parser.",
		"Leave the code alone and describe it.",
		"Without modifying anything, explain the parser.",
		"Do not modify files. Survey the modules.",
		"Do not change any files; report the drift.",
		"Survey the repository without editing files.",
	}
	for _, text := range limited {
		if !NoMutationRequested(text) {
			t.Errorf("NoMutationRequested(%q) = false, want true", text)
		}
	}
	scoped := []string{
		"Do not change the API; add a new endpoint.",
		"Do not modify styles.css; update script.js.",
		"Don't change anything else; only the palette is in scope.",
		"Fix it without changing the tests.",
		"",
	}
	for _, text := range scoped {
		if NoMutationRequested(text) {
			t.Errorf("NoMutationRequested(%q) = true, want a scoped instruction", text)
		}
	}
}

// Observation strength is not a single ladder with timing at the top. A loop
// measurement implies movement and a live observation, and coverage implies a
// loop; timing is a separate property. Neither a cycle, a covered cycle, nor a
// snapshot says anything about frame cost, and a performance sample says
// nothing about whether the page loops or stays covered.
func TestObservationCoversOnlyCompatibleProperties(t *testing.T) {
	covers := []struct{ observed, required Observation }{
		{ObserveLoop, ObserveMotion}, {ObserveLoop, ObserveBehavioral},
		{ObserveLoop, ObserveTest}, {ObserveMotion, ObserveBehavioral},
		{ObserveBehavioral, ObserveTest}, {ObservePerformance, ObservePerformance},
		{ObserveCoverage, ObserveLoop}, {ObserveCoverage, ObserveMotion},
		{ObserveCoverage, ObserveBehavioral}, {ObserveCoverage, ObserveTest},
	}
	for _, tc := range covers {
		if !tc.observed.Covers(tc.required) {
			t.Errorf("%s should cover %s", tc.observed, tc.required)
		}
	}
	denied := []struct{ observed, required Observation }{
		{ObserveTest, ObserveBehavioral}, {ObserveBehavioral, ObserveMotion},
		{ObserveMotion, ObserveLoop}, {ObserveLoop, ObserveCoverage},
		{ObserveMotion, ObserveCoverage}, {ObserveLoop, ObservePerformance},
		{ObserveCoverage, ObservePerformance}, {ObservePerformance, ObserveLoop},
		{ObservePerformance, ObserveCoverage}, {ObservePerformance, ObserveBehavioral},
	}
	for _, tc := range denied {
		if tc.observed.Covers(tc.required) {
			t.Errorf("%s must not cover %s", tc.observed, tc.required)
		}
	}
}

func TestExcludedTargetNamesReadsNegativeTargetConstraints(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"Fix the projects row; the ticker is already correct; do not change it.", []string{"ticker"}},
		{"Update the header, do not change the footer.", []string{"footer"}},
		{"Change the carousel without touching the ticker.", []string{"ticker"}},
		{"Ensure the tests pass.", nil},
	}
	for _, tc := range cases {
		got := ExcludedTargetNames(tc.text)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Fatalf("ExcludedTargetNames(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// The macOS screenshot name uses a narrow no-break space before PM. A model
// commonly normalizes it to an ordinary space; the binding must still match.
func TestSameReferenceNormalizesUnicodeWhitespace(t *testing.T) {
	artifact := "Screenshot 2026-11-28 at 5.06.31\u202fPM.png"
	arg := "Screenshot 2026-11-28 at 5.06.31 PM.png"
	if !SameReference(artifact, arg) {
		t.Fatalf("SameReference(%q, %q) = false, want true", artifact, arg)
	}
	if !SameReference(`@"`+artifact+`"`, arg) {
		t.Fatal("quoted and @-prefixed artifact did not match")
	}
}

func TestReferenceArtifactsExtractsQuotedAndBareImages(t *testing.T) {
	got := ReferenceArtifacts(`Fix the row. @"Screenshot 2026-11-28 at 5.06.31 PM.png" @notes.md`)
	if len(got) != 2 || got[0] != "Screenshot 2026-11-28 at 5.06.31 PM.png" || got[1] != "notes.md" {
		t.Fatalf("references = %v", got)
	}
	if ReferenceImage("no reference") != "" {
		t.Fatal("a plain request acquired an image reference")
	}
	if !SameReference("./reference.png", "reference.png") || SameReference("a.png", "b.png") {
		t.Fatal("reference comparison is unstable")
	}
}
