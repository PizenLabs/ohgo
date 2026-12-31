package contract

import "testing"

func TestConclusionModeSeparatesAnswersFromDefectVerdicts(t *testing.T) {
	answer := ConclusionModeFor(ObjectiveInformational, "Investigate this project and analyze what it is about")
	if answer != ConclusionAnswer {
		t.Fatalf("plain analysis mode = %q, want %q", answer, ConclusionAnswer)
	}
	if answer.Accepts(VerdictSafe) || answer.Accepts(VerdictBug) {
		t.Fatal("a general analysis admitted a defect verdict")
	}
	if !answer.Accepts(VerdictAnswered) || !answer.Accepts(VerdictPartial) {
		t.Fatal("a general analysis rejected its own outcome vocabulary")
	}

	defect := ConclusionModeFor(ObjectiveInformational, "Investigate the order flow and conclude SAFE, BUG, or UNRESOLVED")
	if defect != ConclusionDefect {
		t.Fatalf("failure investigation mode = %q, want %q", defect, ConclusionDefect)
	}
	if defect.Accepts(VerdictAnswered) || defect.Accepts(VerdictPartial) {
		t.Fatal("a defect investigation admitted an answer verdict")
	}
	if !defect.Accepts(VerdictSafe) || !defect.Accepts(VerdictBug) {
		t.Fatal("a defect investigation rejected its own outcome vocabulary")
	}

	// Both vocabularies retain UNRESOLVED: either objective can honestly fail
	// to reach a terminal finding.
	if !answer.Accepts(VerdictUnresolved) || !defect.Accepts(VerdictUnresolved) {
		t.Fatal("UNRESOLVED was not shared by both vocabularies")
	}
}

func TestConclusionModeIsEmptyOutsideInformationalObjectives(t *testing.T) {
	if mode := ConclusionModeFor(ObjectiveMutation, "fix the parser"); mode != "" {
		t.Fatalf("mutation mode = %q, want empty", mode)
	}
	if mode := ConclusionModeFor(ObjectiveExecution, "run the tests"); mode != "" {
		t.Fatalf("execution mode = %q, want empty", mode)
	}
}

func TestIsProvisionalConclusion(t *testing.T) {
	for _, text := range []string{
		"placeholder, not yet sufficient",
		"Preliminary only; investigation still in progress.",
		"not enough evidence to resolve the bypass question",
		"insufficient evidence",
		"investigation remains open",
	} {
		if !IsProvisionalConclusion(text) {
			t.Errorf("provisional marker was not recognized: %q", text)
		}
	}
	for _, text := range []string{
		"Reserve returns ErrInsufficientStock when stock is insufficient",
		"the handler is not complete but the bypass is reachable",
		"the order remains unresolved in this branch",
		"the implementation is incomplete for refunds",
	} {
		if IsProvisionalConclusion(text) {
			t.Errorf("final finding was misclassified as provisional: %q", text)
		}
	}
}

// A comprehensive review mentions bugs as one category and can ask for a
// verdict on contract conformance. That is an answer, not a request to decide
// whether one failure is production-reachable. Classifying it as a defect
// investigation made the answer vocabulary invalid and refused the review's
// terminal conclusion.
func TestComprehensiveReviewIsAnAnswerNotADefectVerdict(t *testing.T) {
	objective := `Perform a comprehensive engineering review of this repository. Cover correctness, security-relevant issues, performance, tests, and unsupported claims. Are there protocol or lifecycle bugs? Finish with a short verdict on whether this implementation meets its stated contract.`
	if mode := ConclusionModeFor(ObjectiveInformational, objective); mode != ConclusionAnswer {
		t.Fatalf("comprehensive review mode = %q, want %q", mode, ConclusionAnswer)
	}
}

// An investigation that asks for an issue list and a fix plan is a review
// checklist, not a failure-mode investigation. The checklist mentions "bugs",
// but the model's natural ANSWERED conclusion must be accepted instead of
// forcing a single BUG/SAFE verdict.
func TestIssueListAndPlanRequestIsAReviewAnswer(t *testing.T) {
	objective := "Investigate and list issues related to bugs and completeness, then write a plan to proceed with fixes"
	if mode := ConclusionModeFor(ObjectiveInformational, objective); mode != ConclusionAnswer {
		t.Fatalf("review checklist mode = %q, want %q", mode, ConclusionAnswer)
	}
}

// A specific defect investigation keeps the defect vocabulary.
func TestSpecificFailureInvestigationKeepsTheDefectVocabulary(t *testing.T) {
	for _, objective := range []string{
		"Investigate the failing checkout test and reproduce the bug.",
		"Determine whether this crash is production-reachable.",
		"Find the race condition in the session store.",
	} {
		if mode := ConclusionModeFor(ObjectiveInformational, objective); mode != ConclusionDefect {
			t.Errorf("objective %q mode = %q, want %q", objective, mode, ConclusionDefect)
		}
	}
}

// A robustness requirement is not a reported defect. The game prompt asked for
// malformed input to be rejected without crashing and for a failing-path test;
// treating that as a failure investigation demanded a pre-change reproduction
// that a greenfield build cannot have.
func TestRobustnessRequirementIsNotADefectInvestigation(t *testing.T) {
	objective := "Malformed input must be rejected per-message without crashing the connection or the process. " +
		"Add at least one failing-path test: a malformed WebSocket message is rejected and the server survives. " +
		"Sensible failure handling: port in use, invalid env, and unexpected disconnect."
	if mode := ConclusionModeFor(ObjectiveInformational, objective); mode != ConclusionAnswer {
		t.Fatalf("robustness requirements classified as %q, want %q", mode, ConclusionAnswer)
	}
}
