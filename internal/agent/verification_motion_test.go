package agent

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func motionClaimIntent() contract.IntentContract {
	return contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Make the project row loop continuously",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
}

// A "no gap" continuity claim needs sampled coverage, not merely a measured
// cycle. A closed cycle can leave a visible hole, so only COVERAGE supports
// the spatial half of the sentence.
func TestCoverageClaimRequiresSampledCoverage(t *testing.T) {
	intent := motionClaimIntent()
	answer := "The projects row now loops continuously with no gap."
	for _, class := range []VerificationClass{VerificationBehavioral, VerificationMotion, VerificationLoop} {
		turns := []Turn{mutationTurn(), classedVerification(class, contract.CheckAny)}
		if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
			t.Fatalf("%s evidence published a coverage claim: %+v", class, assessment)
		}
	}
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationLoop, contract.CheckAny),
		classedVerification(VerificationCoverage, contract.CheckAny),
	}
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("sampled coverage did not support the claim: %+v", assessment.Reasons)
	}
}

// Movement needs a sampled timeline, not a rendered snapshot. A loop sample is
// stronger and also supports it.
func TestMotionClaimRequiresSampledTimeline(t *testing.T) {
	intent := motionClaimIntent()
	answer := "The cards slide across the row."
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
		t.Fatalf("a snapshot published a motion claim: %+v", assessment)
	}
	turns = []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a motion sample did not support the claim: %+v", assessment.Reasons)
	}
}

// A version-control command quoted inline is not an observed page behavior.
// "git show" contains a verb the rendering classifier would otherwise read as
// a runtime claim, and withdrawing a correct answer for it is a false
// negative. The page-subject form must still be treated as runtime behavior.
func TestGitShowCommandIsNotARenderingClaim(t *testing.T) {
	intent := behavioralMutationContract()
	turns := []Turn{mutationTurn(), classedVerification(VerificationStatic, contract.CheckAny)}
	answer := "The diff against the prior commit (`git diff` / `git show v0.1.4:internal/update/changelog.json`) is the version record."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a git command was read as a rendering claim: %+v", assessment)
	}
	if assessment := AssessVerificationClaims(intent, turns, "The page shows the project cards."); assessment.Pass() {
		t.Fatal("the page-subject show claim was not treated as runtime behavior")
	}
}

// A loop sample proves continuity, not speed. Performance wording must still be
// refused, so the two claim classes cannot be collapsed into one another.
func TestPerformanceClaimNeedsItsOwnMeasurement(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationLoop, contract.CheckAny)}
	assessment := AssessVerificationClaims(intent, turns, "The row loops smoothly with no lag.")
	if assessment.Pass() {
		t.Fatalf("a loop sample published a performance claim: %+v", assessment)
	}
	if !strings.Contains(strings.ToLower(assessment.Reasons[0]), "performance") {
		t.Fatalf("reason = %q, want the performance boundary", assessment.Reasons)
	}
}

// The reported failure mode: a correct loop fix and a passing measurement of
// the cycle must publish. Before the loop class existed, this exact answer was
// withdrawn and the task ended as review. The benchmark later showed that a
// cycle alone still permits a gap, so the answer now needs sampled coverage.
func TestVerifiedCoverageAnswerCompletes(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationCoverage, contract.CheckAny),
		answerTurn("The projects row now loops continuously with no gap."),
	}
	verdict := EvaluateTaskCompletion(CompletionInput{Turns: turns, Contract: intent})
	if !verdict.Complete() {
		t.Fatalf("sampled coverage did not complete: state=%s reason=%s", verdict.State, verdict.Reason)
	}
}

// The runtime-state exception covers "the service is running", not a quality
// adjective attached to it. "Running smoothly" is a performance claim, and a
// live process does not measure it.
func TestRuntimeStateExceptionDoesNotCoverPerformance(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		{Results: []ToolOutcome{toolOutcome("verify", Result{
			Text:         "verification: PASS",
			Executes:     true,
			Finished:     true,
			Verifies:     true,
			Verification: &VerificationEvidence{Class: VerificationBehavioral},
			Runtime:      &RuntimeEvidence{Command: "npm run dev", URL: "http://127.0.0.1:3000", PID: 1, Checks: 1},
		})}},
	}
	assessment := AssessVerificationClaims(intent, turns, "The page is running smoothly.")
	if assessment.Pass() {
		t.Fatalf("a live process published a performance claim: %+v", assessment)
	}
}

// A static layout can sit flush with no gap without any cycle being measured.
// The seam wording is a continuity claim only when the same sentence claims
// motion; otherwise geometry is the evidence the claim actually needs.
func TestSpatialGapSentenceIsNotAContinuityClaim(t *testing.T) {
	intent := motionClaimIntent()
	layout := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, layout, "The cards now sit flush with no gap."); !assessment.Pass() {
		t.Fatalf("a static layout claim demanded a measured cycle: %+v", assessment.Reasons)
	}
	seam := []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, seam, "The carousel scrolls without a gap."); assessment.Pass() {
		t.Fatalf("a motion seam claim passed without a measured cycle: %+v", assessment)
	}
}

// "Move" is also the ordinary noun for a layout or source transformation. The
// reported failure: an answer describing an uncommitted move of a block in the
// markup was audited as a claim that something moved over time, so a passing
// geometry check could not publish it. A repository move is an implementation
// statement, not a motion observation.
func TestLayoutMoveSentenceIsNotAMotionClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationVisual, contract.CheckAny)}
	answer := `One note: the working tree already contained a partial uncommitted move of the hero out of <main>; ` +
		`I built on that and gave it the id="hero" anchor.`
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a layout move was audited as rendered motion: %+v", assessment.Reasons)
	}
}

// The cue requirement must not weaken real motion claims: "move" with a
// direction still needs a sampled timeline.
func TestDirectionalMoveStillRequiresSampledTimeline(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, "The hero moves across the viewport on load."); assessment.Pass() {
		t.Fatalf("a directional move published without a motion sample: %+v", assessment.Reasons)
	}
	turns = append(turns, classedVerification(VerificationMotion, contract.CheckAny))
	if assessment := AssessVerificationClaims(intent, turns, "The hero moves across the viewport on load."); !assessment.Pass() {
		t.Fatalf("a motion sample did not support a directional move: %+v", assessment.Reasons)
	}
}

// The request itself asks for smooth motion. Reporting that the requested
// effect was added is implementation evidence, not a claim that the runtime
// measured smoothness; only an observed motion sentence needs the performance
// boundary.
func TestImplementationSmoothMotionEffectIsNotAPerformanceClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationMotion, contract.CheckAny),
	}
	answer := "Changed the main accent color to red across styles.css, script.js, and favicon.svg, and added a smooth floating motion effect to the previously static .hero__title-accent element via a new title-accent-float keyframe animation. A browser motion check confirmed .hero__title-accent now animates across sampled frames (PASS).\n\n• Added smooth motion effects in styles.css:"
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("implementation smooth motion was refused: %+v", assessment)
	}
}

// A limitation that names the unmeasured timing property is bounded evidence,
// not an unsupported performance claim. The sentence explicitly observes what
// the motion check did and did not establish.
func TestBoundedTimingLimitationIsNotWithdrawn(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationMotion, contract.CheckAny),
	}
	answer := "The verification observed that .eyebrow__line moved across sampled frames, but it did not measure animation timing smoothness, frame timing, or performance. Those timing/performance qualities remain unverified."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("bounded timing limitation was refused: %+v", assessment)
	}
}

// A report section titled "Performance" that accounts for the run is not a
// claim about the artifact's timing. The acceptance report format requires
// that heading; auditing the heading itself withheld a truthful report.
func TestReportAccountingHeadingIsNotAPerformanceClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationMotion, contract.CheckAny),
	}
	answer := "The verification observed that .eyebrow__line moved across sampled frames; timing was not measured.\n\n" +
		"### Performance and efficiency\n\n" +
		"- browser calls: 6\n- elapsed time: 4.5s\n- unnecessary calls observed: 0"
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("run accounting was audited as a performance claim: %+v", assessment)
	}
}

// The evaluated form is still a claim: an unmeasured "performance is good"
// must not publish. Narrowing the heading does not narrow the assertion.
func TestEvaluatedPerformanceClaimStillNeedsReview(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{
		mutationTurn(),
		classedVerification(VerificationMotion, contract.CheckAny),
	}
	if assessment := AssessVerificationClaims(intent, turns, "The page performance is good."); assessment.Pass() {
		t.Fatal("an evaluated performance claim published without a measurement")
	}
	if assessment := AssessVerificationClaims(intent, turns, "The change improved performance."); assessment.Pass() {
		t.Fatal("an improved-performance claim published without a measurement")
	}
}

// "Play" in the playing phase or the play control is not animation. The bare
// verb used to require a motion sample, so a valid input-transport answer that
// said "when play is enabled" was withheld.
func TestPlayPhaseIsNotAMotionClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationStatic, contract.CheckAny)}
	answer := "The client now sends an input frame on change and a 1 s keepalive; polling runs through inputTransport.poll(), and reset() runs when play is enabled."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("the playing phase was audited as motion: %+v", assessment.Reasons)
	}
}

// A media subject restores the motion reading: a video that plays needs a
// sampled timeline.
func TestMediaPlaybackStillRequiresMotion(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationStatic, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, turns, "The intro video plays on the menu."); assessment.Pass() {
		t.Fatal("media playback published without a motion sample")
	}
	turns = append(turns, classedVerification(VerificationMotion, contract.CheckAny))
	if assessment := AssessVerificationClaims(intent, turns, "The intro video plays on the menu."); !assessment.Pass() {
		t.Fatalf("a motion sample did not support media playback: %+v", assessment.Reasons)
	}
}

// A bullet that describes a test file is implementation evidence, not a
// runtime observation. The file's subject made the sentence's "loads" and
// "loop" words look like a page-motion claim.
func TestTestFileDescriptionIsNotARuntimeClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationStatic, contract.CheckAny)}
	answer := "- **`test/input-transport.test.ts` (6368 bytes, new):** Loads the real `InputTransport` with a fake send and virtual clock, then counts frames for idle and active play."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a test-file description was audited as runtime motion: %+v", assessment.Reasons)
	}
}

// A server game loop is a program loop, not a visual cycle. The benchmark
// answer described the authoritative game loop and was withheld as an
// unmeasured animation loop.
func TestServerGameLoopIsNotAnAnimationLoop(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	answer := "- Implemented the server game loop and rules: per-connection WebSocket sessions, validation, enemy AI, and restart."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a server game loop was audited as animation: %+v", assessment.Reasons)
	}
}

// A character trait is not a measured timing claim. The game answer listed
// "Sable (rogue/fast)" and was withheld as an unmeasured performance claim.
func TestCharacterTraitIsNotAPerformanceClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	answer := "- Roster: Bram (knight/tank), Sable (rogue/fast), and Lyra (mage/ranged)."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a character stat was audited as measured timing: %+v", assessment.Reasons)
	}
	// A process adjective still needs timing evidence.
	if assessment := AssessVerificationClaims(intent, turns, "The page loads fast."); assessment.Pass() {
		t.Fatalf("a runtime speed claim passed without timing evidence: %+v", assessment)
	}
}

// A comparative smoothness claim is still a performance claim. The accent is
// yellow is supported by the change; "smoother and faster" was not measured by
// the motion sample and must be refused.
func TestComparativeSmoothnessStillNeedsTimingEvidence(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	answer := "The accent is yellow and the motion is now smoother and faster."
	if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
		t.Fatalf("a comparative speed claim passed with only a motion sample: %+v", assessment)
	}
}

// An explicit limitation is not a performance claim. The game answer said no
// frame-time, FPS, or profiler measurement was performed; that honesty must
// publish.
func TestPerformanceLimitationIsNotAPerformanceClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	answer := "- **Performance/timing:** No frame-time, FPS, motion-sampling, or profiler measurement was performed."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("an explicit performance limitation was withheld: %+v", assessment.Reasons)
	}
	// A positive "no FPS drop" remains a performance claim; it is not a
	// statement that timing went unmeasured.
	if assessment := AssessVerificationClaims(intent, turns, "No FPS drop was observed."); assessment.Pass() {
		t.Fatalf("a positive no-drop claim passed without timing evidence: %+v", assessment)
	}
}

// A contrast names what the implementation does not use. "Canvas rendering
// rather than a CSS animation loop" is not a claim that the page loops; the
// loop noun is negated by the contrast.
func TestRatherThanCSSAnimationLoopIsNotALoopClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	answer := "The game uses canvas rendering rather than a CSS animation loop, so no motion is defined in CSS."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a contrasted CSS loop was audited as animation: %+v", assessment.Reasons)
	}
}

// Removing an animation is a motion outcome supported by a static observation,
// not a continuity claim that needs a measured loop cycle.
func TestRemovedAnimationClaimNeedsMotionAbsenceEvidence(t *testing.T) {
	intent := contract.IntentContract{
		Kind:                contract.ObjectiveMutation,
		Objective:           "Remove the looping animation from the work item",
		BehavioralObjective: true,
		Verification:        []contract.VerificationRequirement{{Kind: contract.VerifyAny}},
	}
	answer := "Removed the looping animation from .work-item."
	withoutCheck := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, withoutCheck, answer); assessment.Pass() {
		t.Fatalf("a static/behavioral check published an animation-removal claim: %+v", assessment)
	}
	withCheck := []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, withCheck, answer); !assessment.Pass() {
		t.Fatalf("a motion absence observation did not support the removal claim: %+v", assessment.Reasons)
	}
}

// A preview instruction is not an observation claim. The sentence names the
// artifact ("the site") and the command to run; the rendering classifier read
// "run" as runtime behavior and withdrew a correct answer.
func TestPreviewInstructionIsNotARenderingClaim(t *testing.T) {
	intent := behavioralMutationContract()
	turns := []Turn{mutationTurn(), classedVerification(VerificationStatic, contract.CheckAny)}
	answer := "Next step: replace the placeholder email.\n\nTo preview the site locally, run:\n\npython3 -m http.server 8765 --bind 127.0.0.1\n\nThen open http://127.0.0.1:8765/index.html."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a preview instruction was read as a rendering claim: %+v", assessment.Reasons)
	}
}

// A delivered-file bullet describes the implementation, not observed motion.
// Auditing its "scroll-reveal" and "animated counters" wording as a motion
// claim withheld a correct portfolio answer.
func TestDeliveredFileBulletIsNotAMotionClaim(t *testing.T) {
	intent := motionClaimIntent()
	turns := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	answer := "- **`script.js`** — mobile-menu toggle, scroll-reveal behavior, animated counters, contribution filtering, dynamic footer year, and copy-email functionality."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a file-content bullet was read as a motion claim: %+v", assessment.Reasons)
	}
}

// A reported observation of change during an animation is a motion claim even
// without a motion verb the old pattern named; a rendered snapshot cannot
// establish it. A sampled timeline can.
func TestObservedAnimationChangeRequiresMotionSample(t *testing.T) {
	intent := motionClaimIntent()
	answer := "The hero counters were also observed changing during their animation, showing that the JavaScript executed."
	snapshot := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, snapshot, answer); assessment.Pass() {
		t.Fatal("a rendered snapshot published an observed animation change")
	}
	sampled := []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	if assessment := AssessVerificationClaims(intent, sampled, answer); !assessment.Pass() {
		t.Fatalf("a motion sample did not support the observation: %+v", assessment.Reasons)
	}
}

// A live browser open/observe is an observation of the current document, so
// its behavioral evidence must support a rendered-content claim made from it.
func TestBrowserPageObservationSupportsRenderingClaim(t *testing.T) {
	intent := behavioralMutationContract()
	turns := []Turn{
		mutationTurn(),
		{Results: []ToolOutcome{{
			ToolName: "browser_live",
			Result: Result{
				Text:     "title: Jay Motto — AI Engineer",
				Verifies: true,
				Verification: &VerificationEvidence{
					Command: "browser_live open",
					Class:   VerificationBehavioral,
					Target:  TargetIdentity{Kind: "browser", Primary: "http://127.0.0.1:8765/index.html", Modality: "page"},
				},
			},
		}}},
	}
	answer := "The observed title was “Jay Motto — AI Engineer,” and the rendered content included Jay Motto, OpenCode, Docker, and Pi agent."
	if assessment := AssessVerificationClaims(intent, turns, answer); !assessment.Pass() {
		t.Fatalf("a live page observation did not support its rendering claim: %+v", assessment.Reasons)
	}
}

// A browser observation made before a later edit is stale evidence for the
// final state and must not support a rendering claim after the mutation.
func TestBrowserPageObservationIsStaleAfterLaterMutation(t *testing.T) {
	intent := behavioralMutationContract()
	open := Turn{Results: []ToolOutcome{{
		ToolName: "browser_live",
		Result: Result{
			Text:     "title: Jay Motto — AI Engineer",
			Verifies: true,
			Verification: &VerificationEvidence{
				Command: "browser_live open",
				Class:   VerificationBehavioral,
				Target:  TargetIdentity{Kind: "browser", Primary: "http://127.0.0.1:8765/index.html", Modality: "page"},
			},
		},
	}}}
	turns := []Turn{mutationTurn(), open, mutationTurn()}
	answer := "The rendered content included Jay Motto, OpenCode, Docker, and Pi agent."
	if assessment := AssessVerificationClaims(intent, turns, answer); assessment.Pass() {
		t.Fatal("a browser observation before a later mutation supported a rendering claim")
	}
	verdict := EvaluateTaskCompletion(CompletionInput{
		Turns:    append(turns, answerTurn("Updated the page.")),
		Contract: intent,
	})
	if verdict.Complete() {
		t.Fatal("a browser observation before a later mutation satisfied completion")
	}
}

// Paraphrased motion observations ("counters visibly ticked", "animated on
// scroll") must not bypass the sampled-timeline requirement. A smoothness
// judgement remains a performance claim that even a motion sample cannot
// establish.
func TestMotionParaphrasesNeedMotionSample(t *testing.T) {
	intent := motionClaimIntent()
	snapshot := []Turn{mutationTurn(), classedVerification(VerificationBehavioral, contract.CheckAny)}
	for _, answer := range []string{
		"The counters visibly ticked on load.",
		"The cards are animated on scroll.",
	} {
		if assessment := AssessVerificationClaims(intent, snapshot, answer); assessment.Pass() {
			t.Fatalf("paraphrase %q passed with only a rendered snapshot", answer)
		}
	}
	sampled := []Turn{mutationTurn(), classedVerification(VerificationMotion, contract.CheckAny)}
	for _, answer := range []string{
		"The counters visibly ticked on load.",
		"The cards are animated on scroll.",
	} {
		if assessment := AssessVerificationClaims(intent, sampled, answer); !assessment.Pass() {
			t.Fatalf("paraphrase %q was refused with motion evidence: %+v", answer, assessment.Reasons)
		}
	}
	if assessment := AssessVerificationClaims(intent, sampled, "The hero section is smoothly animated on scroll."); assessment.Pass() {
		t.Fatal("a smoothness claim passed without timing evidence")
	}
}
