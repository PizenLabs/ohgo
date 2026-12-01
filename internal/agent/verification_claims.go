package agent

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// Verification claims are the answer-side counterpart to verification
// evidence classes.
//
// A check can prove that files build, that a test passed, or that a live page
// rendered. Those are not interchangeable: a static build or source assertion
// cannot establish that an animation moves, a page scrolls, or a service
// behaves as claimed. This audit rejects an observation claim that no
// behavioral check followed. It is deterministic and claim-scoped; completion
// still owns the final verdict and the evidence ledger still owns the facts.

// runtimeRenderingPattern names an observation a live HTTP or browser check
// can support: the page rendered, served, loaded, or displayed the content the
// check asserted.
var runtimeRenderingPattern = regexp.MustCompile(
	`(?i)\b(?:renders?|rendered|rendering|serves?|served|responding|responds|` +
		`loads?|loaded|shows?|shown|displayed\s+as|displays\s+as)\b`)

// performanceClaimPattern names a claim about timing or resource use. No
// verification class measures frame timing, latency, or load cost, so these
// stay unverified no matter how many motion or geometry samples passed.
var performanceClaimPattern = regexp.MustCompile(
	`(?i)\b(?:jank(?:y|iness)?|no\s+lag|without\s+(?:any\s+)?lag|smooth(?:ly)?|` +
		`fps|frame\s+rate|latency|fast(?:er)?|slow(?:er)?|performance)\b`)

// motionClaimPattern names movement over time. A rendered snapshot cannot
// establish it; a sampled animation timeline (VerificationMotion) can.
var motionClaimPattern = regexp.MustCompile(
	`(?i)\b(?:moves?|moving|scrolls?|scrolled|animates?|animating|` +
		`slides?|sliding|plays?|playing|has\s+motion)\b`)

// loopClaimPattern names a continuous cycle: the animation repeats and the
// seam closes. Only a loop-class observation measured the cycle boundary.
var loopClaimPattern = regexp.MustCompile(
	`(?i)\b(?:loops?|looping|repeats?|repeating|cycles?|cycling|` +
		`continuously|endlessly|non-?stop|seamless(?:ly)?|closed[\s-]+loop|` +
		`wraps?\s+around)\b`)

// seamClaimPattern names the boundary defect a continuity claim promises to
// avoid. It is only a loop claim when the same sentence also claims motion: a
// static layout can sit flush with no gap without any cycle being measured.
// gapClaimPattern is the spatial half of a continuity claim: the row has no
// hole at any phase. A measured cycle does not establish it; only sampled
// coverage does.
var gapClaimPattern = regexp.MustCompile(
	`(?i)(?:\b(?:loop|scroll|marquee|carousel|animation|continuous(?:ly)?|moving)\b[^.]{0,120}` +
		`\b(?:no|without|zero|free\s+of)\s+(?:visible\s+)?(?:gap|seam|hole|blank|empty\s+space)\b)|` +
		`(?:\b(?:no|without|zero|free\s+of)\s+(?:visible\s+)?(?:gap|seam|hole|blank|empty\s+space)\b` +
		`[^.]{0,120}\b(?:loop|scroll|marquee|carousel|animation|continuous(?:ly)?|moving)\b)`)

var seamClaimPattern = regexp.MustCompile(
	`(?i)\b(?:without\s+(?:a\s+)?(?:gap|jump|break|reset)|no\s+(?:visible\s+)?(?:gap|jump|break|reset))\b`)

// runtimePagePattern catches a present-tense observation whose subject is the
// running artifact. "The page shows the cards" is runtime behavior; "the card
// shows a title" describes markup and stays an implementation claim.
var runtimePagePattern = regexp.MustCompile(
	`(?i)\b(?:the|this)\s+(?:page|site|section|app|application|server|service|project|runtime)\b` +
		`[^.\n]{0,100}\b(?:shows?|shown|displays?|displayed|loads?|loaded|running|runs?|works?|working)\b`)

// runtimeStatePattern is the narrow claim a live runtime observation supports:
// the process is up, ready, or running. It does not support a behavior verb
// such as "scrolls" or "renders".
var runtimeStatePattern = regexp.MustCompile(
	`(?i)\b(?:is|are|was|were|stays?|remains?)\s+(?:running|up|ready|live|serving)\b|` +
		`\b(?:runs|running|serving)\b`)

// AssessVerificationClaims checks whether a mutation or execution answer
// claims observed behavior that the run's verification class cannot support.
//
// A rendering claim needs behavioral evidence after the last change. Movement
// needs a sampled timeline (VerificationMotion), and continuity needs a
// measured cycle boundary (VerificationLoop). A test run is not a live
// observation, and a static build or shell assertion is weaker still. The
// audit is intentionally conservative: implementation statements that do not
// use an observation verb are left to the existing source and target audits.
func AssessVerificationClaims(intent contract.IntentContract, turns []Turn, answer string) contract.GroundingAssessment {
	assessment := contract.GroundingAssessment{Verdict: contract.GroundingPass}
	if intent.Kind != contract.ObjectiveMutation && intent.Kind != contract.ObjectiveExecution {
		return assessment
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return assessment
	}
	evidence := scanCompletionEvidence(turns, intent.Kind == contract.ObjectiveMutation, false)
	runtimeObserved := evidence.lastRuntime >= evidence.lastPotentialMutation

	seen := map[string]bool{}
	for _, raw := range claimSentenceBoundary.Split(answer, -1) {
		sentence := strings.TrimSpace(raw)
		if sentence == "" || claimIsNonAssertive(sentence) || claimIsBounded(sentence) ||
			claimIsDocumentationAttributed(sentence) || claimIsRetraction(sentence) {
			continue
		}
		rendering := runtimeRenderingPattern.MatchString(sentence)
		motion := motionClaimPattern.MatchString(sentence)
		coverage := gapClaimPattern.MatchString(sentence)
		loop := loopClaimPattern.MatchString(sentence) ||
			(motion && seamClaimPattern.MatchString(sentence))
		performance := performanceClaimPattern.MatchString(sentence)
		page := runtimePagePattern.MatchString(sentence)
		if !rendering && !motion && !loop && !coverage && !performance && !page {
			continue
		}
		if runtimeObserved && runtimeStatePattern.MatchString(sentence) &&
			!rendering && !motion && !loop && !coverage && !performance {
			// "The service is running" is exactly what a live runtime
			// observation proves, even without an HTTP/browser assertion.
			continue
		}
		requirement := "behavioral verification"
		action := "run a live or browser check that exercises the reported behavior, or qualify the claim as unverified"
		detail := "the answer claims observed behavior (%q), but no behavioral check followed the last change; " +
			"a static build, static analysis, or test-only check cannot establish runtime behavior"
		switch {
		case performance:
			// Performance has no evidence class yet. Say so instead of
			// letting a motion or geometry sample imply it.
			requirement = "a measurement of the claimed timing or performance"
			action = "remove the timing or performance claim, or state it as unverified"
			detail = "the answer claims timing or performance (%q) that no verification class measures; " +
				"a geometry sample and a rendered snapshot cannot establish it"
		case coverage:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationCoverage) {
				requirement = "sampled coverage of the moving row"
				action = "add cover and items to a browser verify motion check and sample the whole cycle, " +
					"or state the claim as unverified"
				detail = "the answer claims the row has no gap (%q) but no check sampled the viewport at each phase; " +
					"a closed cycle alone can leave a visible hole"
			} else {
				continue
			}
		case loop:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationLoop) {
				requirement = "a full motion cycle measured at its seam"
				action = "add motion sampling to a browser verify check with repeat set to the repeated unit, " +
					"or state the claim as unverified"
				detail = "the answer claims a continuous loop (%q) but no check measured a complete motion cycle; " +
					"a movement sample alone cannot establish that the seam closes"
			} else {
				continue
			}
		case motion:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationMotion) {
				requirement = "a sampled animation timeline"
				action = "add motion sampling to a browser verify check (`motion.selector`) that runs the animation, " +
					"or state the claim as unverified"
				detail = "the answer claims motion (%q) but no check sampled the animation; " +
					"a rendered snapshot or a static assertion cannot establish movement"
			} else {
				continue
			}
		default:
			if behavioralVerificationAfter(evidence, evidence.lastPotentialMutation) {
				// The rendering claim is exactly what the behavioral check
				// observed.
				continue
			}
		}
		claim := boundedClaim(sentence)
		if seen[claim] {
			continue
		}
		seen[claim] = true
		issue := contract.GroundingIssue{
			Code:        "unsupported_behavioral_claim",
			Detail:      fmt.Sprintf(detail, claim),
			Claim:       claim,
			Category:    "verification",
			Requirement: requirement,
			Action:      action,
		}
		assessment.Issues = append(assessment.Issues, issue)
		assessment.Reasons = append(assessment.Reasons, issue.Detail)
		if len(assessment.Issues) >= MaxRepairInstructions {
			break
		}
	}
	if len(assessment.Issues) > 0 {
		assessment.Verdict = contract.GroundingReview
	}
	return assessment
}

// behavioralVerificationAfter reports whether a live/browser check followed
// the last potential change.
func behavioralVerificationAfter(evidence completionEvidence, after int) bool {
	for _, record := range evidence.verificationsAfter(after) {
		if record.evidence != nil && record.evidence.Class.Behavioral() {
			return true
		}
	}
	return false
}

// classedVerificationAfter reports whether a check of at least this class
// followed the last potential change. Motion and loop observations are newer
// than behavioral ones, so an older snapshot must not satisfy them.
func classedVerificationAfter(evidence completionEvidence, after int, required VerificationClass) bool {
	for _, record := range evidence.verificationsAfter(after) {
		if record.evidence == nil {
			continue
		}
		if record.evidence.Class.CoversClass(required) {
			return true
		}
	}
	return false
}
