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
// check asserted. "shows" is deliberately absent: it also names the git
// subcommand and a markup attribute, and the page-subject form is handled by
// runtimePagePattern.
var runtimeRenderingPattern = regexp.MustCompile(
	`(?i)\b(?:renders|rendered|serves|served|responding|responds|` +
		`loads|loaded|displayed\s+as|displays\s+as)\b`)

// testPassClaimPattern names an asserted test outcome. It needs a test-class
// verification after the last change; a static build is not a test run, and a
// model sentence is not evidence that one happened.
var testPassClaimPattern = regexp.MustCompile(
	`(?i)\b(?:all\s+)?(?:tests?|test\s+suite|suite)\b[^.\n]{0,40}\b(?:pass(?:es|ed)?|(?:are|is)\s+green|succeed(?:s|ed)?)\b`)

// buildPassClaimPattern names an asserted build, lint, or static-analysis
// outcome. It needs a build-class check (or a test run) after the last change.
var buildPassClaimPattern = regexp.MustCompile(
	`(?i)\b(?:build|lint|vet|static\s+analysis)\b[^.\n]{0,40}\b(?:pass(?:es|ed)?|(?:are|is)\s+green|succeed(?:s|ed)?|clean)\b`)

// checkPassClaimPattern names an asserted generic check outcome. Any observed
// verification after the last change supports it: the sentence does not name
// the check kind, so a passing behavioral or static check is the same claim.
var checkPassClaimPattern = regexp.MustCompile(
	`(?i)\bchecks?\b[^.\n]{0,40}\b(?:pass(?:es|ed)?|(?:are|is)\s+green|succeed(?:s|ed)?|clean)\b`)

// performanceClaimPattern names an unconditional claim about timing or
// resource use. No verification class measures frame timing, latency, or load
// cost, so these stay unverified no matter how many motion or geometry samples
// passed.
//
// The bare word "performance" is absent: a report section titled
// "Performance" that accounts for tool calls or elapsed time asserts nothing
// about the artifact, and auditing the heading withheld a truthful report.
// An evaluated performance statement matches performanceEvaluationPattern.
//
// "Smooth" is deliberately absent: a static edge can look smooth without any
// timing measurement. Only smoothness attached to motion, a running process,
// or frame timing is a performance claim; see smoothPerformancePattern.
var performanceClaimPattern = regexp.MustCompile(
	`(?i)\b(?:jank(?:y|iness)?|no\s+lag|without\s+(?:any\s+)?lag|` +
		`fps|frame\s+rate|latency)\b`)

// performanceEvaluationPattern names a quality judgement about performance,
// as opposed to a section label or a run-accounting heading: "performance is
// good", "load time improved", "it improved performance". Only the evaluated
// form asserts something a verification class would have to measure.
var performanceEvaluationPattern = regexp.MustCompile(
	`(?i)\bperformance\b[^.\n]{0,40}\b(?:is|was|remains?|feels?|looks?|seems?|became|got)\b\s+` +
		`(?:very\s+|much\s+|significantly\s+|noticeably\s+|more\s+)?` +
		`(?:good|great|excellent|poor|bad|better|worse|faster|slower|smooth(?:er)?|janky|laggy|acceptable|improved|degraded|optimized|tuned)\b|` +
		`\b(?:improve[sd]?|degrade[sd]?|regress(?:ed|es)?|optimize[sd]?|tune[sd]?)\b[^.\n]{0,40}\bperformance\b|` +
		`\bperformance\b[^.\n]{0,40}\b(?:improve[sd]?|degrade[sd]?|regress(?:ed|es)?|optimiz(?:e|ed|es)|tun(?:e|ed|es))\b`)

// performanceAdjectivePattern names fast/slow only when a process verb or a
// comparison makes the adjective a timing claim. A character trait ("Sable
// (rogue/fast)") is a stat, not a measured latency, and withholding a finished
// game answer for it is a false negative.
var performanceAdjectivePattern = regexp.MustCompile(
	`(?i)\b(?:fast(?:er)?|slow(?:er)?)\s+(?:than|compared\s+to)\b|` +
		`\b(?:loads?|runs?|renders?|responds?|starts?|is|are|was|were|feels?|plays?)\s+` +
		`(?:very\s+|really\s+|quite\s+)?(?:fast|slow)\b`)

// smoothPerformancePattern names smoothness that actually describes motion or
// a running process. Without one of those subjects, "smooth" is a surface
// quality the appearance verifier can observe.

// implementationClaimPattern names an edit report ("Changed the accent and
// added a smooth motion effect") rather than an observation of the rendered
// result. Smoothness in an implementation sentence restates what was added;
// it is not a claim that frame timing was measured.
var implementationClaimPattern = regexp.MustCompile(
	`(?i)^\s*(?:[-*•]\s*)?(?:i\s+)?(?:changed|updated|added|implemented|created|applied|replaced|adjusted|modified|extended|set|wrote)\b`)

// runtimeMotionVerbPattern names a sentence that asserts the runtime motion
// itself, not the edit that produced it. A leading implementation report may
// name a smooth effect; if it also says the result runs/animates/scrolls, the
// observation is still a claim.
var runtimeMotionVerbPattern = regexp.MustCompile(
	`(?i)\b(?:runs?|running|animates?|animating|scrolls?|scrolling|plays?|playing|loops?|looping|loads?|loading)\b`)

// performanceLimitationPattern names an explicit statement that timing was not
// measured. "No frame-time or FPS measurement was performed" is the opposite
// of a performance claim; that sentence withheld a complete game answer.
var performanceLimitationPattern = regexp.MustCompile(
	`(?i)\b(?:no|not|without|did\s+not|didn't|never)\b[^.\n]{0,100}` +
		`\b(?:frame[- ]?time|fps|frame\s+rate|motion[- ]?sampling|profiler|performance|latency)\b` +
		`[^.\n]{0,80}\b(?:measurement|measured|measure|sampled|sampling|profiled|profiling|performed|collected|run)\b`)

var smoothPerformancePattern = regexp.MustCompile(
	`(?i)(?:` +
		`\b(?:runs?|running|animat(?:e|es|ed|ing|ion)|scrolls?|scrolling|scrolled|` +
		`plays?|playing|motion|frames?|fps|loops?|looped|looping|transitions?|` +
		`loads?|loading)\b[^.]{0,30}\bsmooth(?:ly|er|est)?\b` +
		`|` +
		`\bsmooth(?:ly|er|est)?\b[^.]{0,30}\b(?:runs?|running|animat(?:e|es|ed|ing|ion)|` +
		`scrolls?|scrolling|scrolled|plays?|playing|motion|frames?|fps|loops?|` +
		`looped|looping|transitions?|loads?|loading)\b` +
		`)`)

// unambiguousMotionPattern names movement over time that has no common
// second sense. A rendered snapshot cannot establish it; a sampled animation
// timeline (VerificationMotion) can.
var unambiguousMotionPattern = regexp.MustCompile(
	`(?i)\b(?:scrolls?|scrolled|animates?|animating|` +
		`slides?|sliding|has\s+motion)\b`)

// playbackMotionPattern names "plays" only when a media subject makes it a
// claim about time. "Play is enabled" and "the play button" describe the game
// phase or its control, not an animation; treating the bare verb as motion
// withheld a valid input-transport answer whose only "play" referred to the
// playing phase.
var playbackMotionPattern = regexp.MustCompile(
	`(?i)(?:\b(?:animation|video|clip|scene|demo|trailer|timeline|loop)\b` +
		`[^.]{0,40}\bplays?\b)|(?:\bplays?\b[^.]{0,40}` +
		`\b(?:animation|video|clip|scene|demo|trailer|timeline|loop)\b)`)

// moveClaimPattern names the ambiguous movement verb. "Move" is also the
// ordinary noun for a layout or source transformation ("an uncommitted move of
// the hero out of <main>", "a move into its own stage"), so the word alone is
// not evidence that the answer claims observed motion; motionClaim requires a
// cue from motionCuePattern.
var moveClaimPattern = regexp.MustCompile(`(?i)\b(?:moves?|moving|moved)\b`)

// motionCuePattern names the context that makes "move" a claim about movement
// over time: a direction or destination, a repeated path, an animation subject,
// a rate, or an interaction that drives the motion. A layout edit ("moved the
// hero out of <main>") has none of these.
var motionCuePattern = regexp.MustCompile(
	`(?i)(?:` +
		`\b(?:across|along|around|forward|backward|upward|downward|leftward|rightward|sideways)\b` +
		`|\b(?:up|down|left|right)\b` +
		`|\b(?:back\s+and\s+forth|in\s+and\s+out|up\s+and\s+down|side\s+to\s+side|to\s+and\s+fro)\b` +
		`|\b(?:into|out\s+of)\s+(?:view|the\s+viewport|frame)\b` +
		`|\b(?:animation|animated|animates?|transition|keyframes?|carousel|marquee|ticker|` +
		`scroll(?:s|ed|ing)?|slides?|sliding|motion|loop(?:s|ing)?)\b` +
		`|\b(?:smooth(?:ly)?|continuously|seamlessly)\b` +
		`|\bon\s+(?:hover|scroll|click|drag|load)\b` +
		`|\b\d+(?:\.\d+)?\s*(?:px|rem|em|%|deg)?\s*(?:per|\/)\s*(?:second|sec|s)\b` +
		`)`)

// observedMotionPattern names a reported observation of change over time:
// a sentence that says it observed something changing/moving during an
// animation or transition. The bare verb "changed" is not motion, so the cue
// must name the animation or timeline being observed.
var observedMotionPattern = regexp.MustCompile(
	`(?i)\b(?:observed|observe|saw|seen|watched|detected)\b[^.\n]{0,50}` +
		`\b(?:changing|changed|changes|moving|moved|moves|animating|animated|animation|` +
		`scrolling|scrolled|transitioning|transitioned)\b[^.\n]{0,60}` +
		`\b(?:animation|animate|animated|animating|motion|transition|scroll|frames?|timeline|loop|loop(?:ing)?)\b`)

// visibleMotionPattern names a reported visible change over time: counters
// that visibly tick, elements that slide or fade on screen. A visibility
// adverb plus a movement verb is an observation of a transition, not a bare
// state description.
var visibleMotionPattern = regexp.MustCompile(
	`(?i)\b(?:visibly|on[-\s]?screen|in\s+view)\b[^.\n]{0,40}` +
		`\b(?:tick(?:ed|s|ing)?|count(?:ed|s|ing)?\s+(?:up|down)|chang(?:ed|es|ing)|mov(?:ed|es|ing)|` +
		`animat(?:ed|es|ing)|scroll(?:ed|s|ing)|slid(?:e|es|ing)?|fad(?:ed|es|ing)|flash(?:ed|es|ing)|` +
		`puls(?:ed|es|ing)|bounc(?:ed|es|ing)|rotat(?:ed|es|ing))\b`)

// countedMotionPattern names counters or numbers that ticked or counted up.
// "The hero counters visibly ticked" is a motion observation even when the
// sentence names no animation at all.
var countedMotionPattern = regexp.MustCompile(
	`(?i)\b(?:counters?|numbers?|odometer)\b[^.\n]{0,30}\b(?:tick(?:ed|s|ing)?|count(?:ed|s|ing)?\s+(?:up|down))\b`)

// scrollAnimationPattern names an animation attached to an interaction or
// scroll event. The event names when the motion runs; only a sampled timeline
// establishes that it ran.
var scrollAnimationPattern = regexp.MustCompile(
	`(?i)\b(?:animated|animates?|animating|motion)\b[^.\n]{0,20}\bon\s+(?:scroll|load|hover|click|view|mount)\b|` +
		`\bon\s+(?:scroll|load|hover|click|view|mount)\b[^.\n]{0,20}\banimat(?:ed|es?|ing)\b`)

// motionClaim reports whether a sentence claims movement over time. Only the
// ambiguous "move" needs a cue; every other motion verb is unambiguous.
func motionClaim(sentence string) bool {
	if patternAffirmed(sentence, unambiguousMotionPattern) {
		return true
	}
	if patternAffirmed(sentence, playbackMotionPattern) {
		return true
	}
	if patternAffirmed(sentence, observedMotionPattern) {
		return true
	}
	if patternAffirmed(sentence, visibleMotionPattern) ||
		patternAffirmed(sentence, countedMotionPattern) ||
		patternAffirmed(sentence, scrollAnimationPattern) {
		return true
	}
	return patternAffirmed(sentence, moveClaimPattern) && motionCuePattern.MatchString(sentence)
}

// claimNegatorPattern matches a negation that governs the following phrase. It
// is used on the text between a clause boundary and a positive pattern's match,
// so "no repeated animation unit was declared" is not read as a claim that the
// animation repeats.
var claimNegatorPattern = regexp.MustCompile(
	`(?i)\b(?:no|not|never|without|zero|none|neither|nor|cannot|rather\s+than|instead\s+of|as\s+opposed\s+to|unlike)\b|\b\w+n['’]t\b`)

// patternAffirmed reports whether re matches somewhere in text where the match
// is not negated within its own clause. A negated mention is a limitation, not
// an assertion of the matched behavior.
func patternAffirmed(text string, re *regexp.Regexp) bool {
	if re == nil {
		return false
	}
	for _, loc := range re.FindAllStringIndex(text, -1) {
		if !claimNegatedAt(text, loc[0]) {
			return true
		}
	}
	return false
}

// claimNegatedAt reports whether a negator governs the text immediately before
// one match. Only the current clause counts: an earlier clause's negation
// cannot withdraw a later assertion. The connective split keeps "did not run
// and the loop repeats" from turning the second, positive clause negative.
func claimNegatedAt(text string, at int) bool {
	if at <= 0 {
		return false
	}
	start := 0
	if index := strings.LastIndexAny(text[:at], ";:,"); index >= 0 {
		start = index + 1
	}
	window := strings.ToLower(text[start:at])
	for _, separator := range []string{" but ", " though ", " while ", " yet ", " and "} {
		if index := strings.LastIndex(window, separator); index >= 0 {
			window = window[index+len(separator):]
		}
	}
	return claimNegatorPattern.MatchString(window)
}

// loopClaimPattern names a continuous cycle: the animation repeats and the
// seam closes. Only a loop-class observation measured the cycle boundary.
// "Seamless" is not here: a static surface can be seamless without any cycle,
// so it becomes a continuity claim only when the same sentence claims motion.
var loopClaimPattern = regexp.MustCompile(
	`(?i)\b(?:loops?|looping|repeats?|repeating|cycles?|cycling|` +
		`continuously|endlessly|non-?stop|closed[\s-]+loop|` +
		`wraps?\s+around)\b`)

// motionRemovalPattern names a removal of a motion effect: the expected
// outcome is a static element, which a motion absence observation supports
// instead of a measured cycle.
var motionRemovalPattern = regexp.MustCompile(
	`(?i)\b(?:remov(?:e|ed|es|ing)|disabl(?:e|ed|es|ing)|delet(?:e|ed|es|ing)|` +
		`eliminat(?:e|ed|es|ing)|strip(?:ped|s|ping)?|drop(?:ped|s|ping)?|clear(?:ed|s|ing)?)\b`)

// codeLoopPattern names a program loop, not an animation loop. A game loop,
// event loop, or "loop over the files" is implementation work; requiring a
// sampled visual cycle for it withheld a completed game answer.
var codeLoopPattern = regexp.MustCompile(
	`(?i)\b(?:game|event|server|render|request|message|main|update|tick|` +
		`simulation|network|read|write|retry|feedback|control|lifecycle)[\s-]+loops?\b|` +
		`\bloops?\s+(?:over|through|until)\b|` +
		`\b(?:for|while)\s+loops?\b`)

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
	`(?i)\b(?:without\s+(?:a\s+)?(?:gap|jump|break|reset)|` +
		`no\s+(?:visible\s+)?(?:gap|jump|break|reset)|seamless(?:ly)?)\b`)

// runtimePagePattern catches a present-tense observation whose subject is the
// running artifact. "The page shows the cards" is runtime behavior; "the card
// shows a title" describes markup and stays an implementation claim.
var runtimePagePattern = regexp.MustCompile(
	`(?i)\b(?:the|this)\s+(?:page|site|section|app|application|server|service)\b` +
		`[^.\n]{0,100}\b(?:shows?|shown|displays?|displayed|loads?|loaded|running|runs?|works?|working)\b`)

// runtimeStatePattern is the narrow claim a live runtime observation supports:
// the process is up, ready, or running. It does not support a behavior verb
// such as "scrolls" or "renders".
var runtimeStatePattern = regexp.MustCompile(
	`(?i)\b(?:is|are|was|were|stays?|remains?)\s+(?:running|up|ready|live|serving)\b|` +
		`\b(?:runs|running|serving)\b`)

// Visual claims are the answer-side counterpart to the VISUAL evidence class.
//
// A VISUAL observation proves the compositing geometry the browser resolved
// (fade width, centre opacity, edge symmetry). It does not prove that the
// answer actually looked at the page, and it does not prove an aesthetic
// judgement such as "polished" or "beautiful". This audit keeps the answer
// from claiming either.

// visualObservationPattern names the answer asserting that it observed the
// rendered appearance. A bare observation verb plus a surface ("the page looks
// correct") is often a behavioural statement, so the caller requires a quality,
// an aesthetic judgement, or explicit visual framing before treating a sentence
// as an appearance claim.
var visualObservationPattern = regexp.MustCompile(
	`(?i)\b(?:looks?|looking|appears?|appearing)\b`)

// explicitVisualFramingPattern names a sentence that tells the reader it is
// reporting sight rather than inference: "visually", "by eye", "on screen",
// "the rendered appearance".
var explicitVisualFramingPattern = regexp.MustCompile(
	`(?i)(?:` +
		`\bvisually\b|\bby\s+eye\b|\bto\s+the\s+eye\b|\bwith\s+the\s+eye\b` +
		`|\bon[-\s]?screen\b` +
		`|\brendered\s+(?:appearance|result|surface|output)\b` +
		`|\bvisual(?:ly)?\s+(?:appearance|effect|result|look)\b` +
		`|\b(?:verified|checked|inspected|observed)\b[^.]{0,30}` +
		`\b(?:visually|appearance|by\s+eye|on[-\s]?screen)\b` +
		`)`)

// visualSurfacePattern names a rendered surface or a property the appearance
// verifier measures. It gates an observation verb so "the plan looks good" is
// not read as a visual claim.
var visualSurfacePattern = regexp.MustCompile(
	`(?i)\b(?:edge(?:s|d)?|border(?:s|ed)?|fade[ds]?|fading|gradient|glow|` +
		`shadow(?:s|ed)?|corner(?:s|ed)?|opacity|transparen(?:t|cy)|contrast|` +
		`colou?r|palette|background|surface|appearance|styl(?:e|ing)|mask|` +
		`overlay|blur|viewport|page|layout|design|interface|ui|card(?:s)?)\b`)

// visualQualityPattern names surface qualities the appearance verifier can
// constrain. "Subtle" is measurable as a bounded transition width, "balanced"
// as left/right symmetry, and "opaque" as centre alpha; they are not
// aesthetic superlatives.
var visualQualityPattern = regexp.MustCompile(
	`(?i)\b(?:subtle|soft(?:er|ly|en(?:ed)?)?|smooth(?:er|ly)?|balanced|` +
		`symmetr(?:ic|ical|y)|clean(?:er)?|crisp(?:er)?|sharp(?:er)?|harsh|` +
		`muted|vibrant|opaque|noticeable|seamless(?:ly)?)\b`)

// aestheticQualifierPattern names a judgement about the result that resolved
// compositing style cannot establish. These stay unsupported even when a
// VISUAL observation exists.
var aestheticQualifierPattern = regexp.MustCompile(
	`(?i)\b(?:beautiful|gorgeous|stunning|elegant|exquisite|breathtaking|` +
		`polished|professional|premium|luxurious|immaculate|flawless(?:ly)?|` +
		`pixel[-\s]?perfect|eye[-\s]?catching|delightful)\b`)

// visualHedgePattern names a prediction or hope, not an observation. "The
// edges should look soft" is a design intent; only an indicative sentence is a
// claim about the rendered result.
var visualHedgePattern = regexp.MustCompile(
	`(?i)\b(?:should|would|might|may|could|will)\s+(?:now\s+)?` +
		`(?:look|appear|be|have|render|fade|soften|improve|feel)\b`)

// visualCausativePattern names the implementation's intended effect ("the mask
// makes the edges look soft") rather than an observation of the result.
var visualCausativePattern = regexp.MustCompile(
	`(?i)\b(?:makes?|made|making|gives?|gave|giving|creates?|created|` +
		`produces?|produced)\b[^.]{0,30}\b(?:look|appear|feel)\b`)

// visualAppearanceClaim reports a sentence that asserts something about the
// rendered appearance.
//
//   - an aesthetic judgement ("polished", "beautiful") is visual whenever it is
//     attributed to a surface or an observation;
//   - a measurable quality ("subtle", "soft", "balanced") is visual when an
//     observation verb frames it, so "the cards have a soft fade" stays an
//     implementation description;
//   - explicit framing ("visually", "by eye", "on screen") plus a surface is
//     visual regardless of the quality word.
//
// The caller excludes hedged, causative, and request-restating sentences.
func visualAppearanceClaim(sentence string) bool {
	surface := visualSurfacePattern.MatchString(sentence)
	observes := patternAffirmed(sentence, visualObservationPattern)
	framing := patternAffirmed(sentence, explicitVisualFramingPattern)
	switch {
	case patternAffirmed(sentence, aestheticQualifierPattern):
		return surface || observes || framing
	case patternAffirmed(sentence, visualQualityPattern):
		return observes || framing
	default:
		return framing && surface
	}
}

// visualClaimRestatesRequest reports a sentence that restates the objective
// instead of asserting a result. "You asked me to soften the edges" is not a
// claim that they are soft.
func visualClaimRestatesRequest(sentence string) bool {
	lower := strings.ToLower(strings.TrimSpace(sentence))
	for _, prefix := range []string{
		"you asked", "the request is", "the request was", "the task is",
		"the task was", "the goal is", "the goal was", "the objective is",
		"the objective was",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// claimFileSubjectPattern names a sentence whose subject is a source or test
// file: a markdown bullet that starts with a path and a colon or dash. Such a
// sentence describes the implementation, not the running artifact. A test-file
// bullet saying it "loads the real InputTransport" and counts "loop" frames is
// not a claim that the page loops; auditing it as runtime motion withheld a
// valid optimization answer. A delivered-file bullet ("script.js — scroll
// reveal, animated counters") is the same implementation description.
var claimFileSubjectPattern = regexp.MustCompile(
	`(?i)^\s*(?:[-*•]\s*)?(?:\*\*)?` + "`?" +
		`(?:[\w.-]+/)*[\w-]+(?:\.[\w-]+)*\.(?:ts|tsx|js|mjs|cjs|css|html|go|py|rs|java|md)` + "`?" +
		`\s*(?:\([^)]*\))?(?:\*\*)?\s*(?::|[—–-]\s)`)

// AssessVerificationClaims checks whether a mutation or execution answer
// claims observed behavior that the run's verification class cannot support.
//
// A rendering claim needs behavioral evidence after the last change. Movement
// needs a sampled timeline (VerificationMotion), and continuity needs a
// measured cycle boundary (VerificationLoop). An appearance observation needs
// VerificationVisual, and an aesthetic judgement is refused even then because
// resolved compositing style cannot establish it. A test run is not a live
// observation, and a static build or shell assertion is weaker still. The
// audit is intentionally conservative: implementation statements that do not
// use an observation verb are left to the existing source and target audits.
func AssessVerificationClaims(intent contract.IntentContract, turns []Turn, answer string) contract.GroundingAssessment {
	assessment := contract.GroundingAssessment{Verdict: contract.GroundingPass}
	if intent.Kind != contract.ObjectiveMutation && intent.Kind != contract.ObjectiveExecution {
		return assessment
	}
	answer = stripFencedCode(strings.TrimSpace(answer))
	if answer == "" {
		return assessment
	}
	evidence := scanCompletionEvidence(turns, intent.Kind == contract.ObjectiveMutation, false)
	runtimeObserved := evidence.lastRuntime >= evidence.lastPotentialMutation

	seen := map[string]bool{}
	for _, raw := range claimSentenceBoundary.Split(answer, -1) {
		sentence := strings.TrimSpace(raw)
		if sentence == "" || claimIsNonAssertive(sentence) || claimIsBounded(sentence) ||
			claimIsDocumentationAttributed(sentence) || claimIsRetraction(sentence) ||
			claimFileSubjectPattern.MatchString(sentence) {
			continue
		}
		// An explicit limitation label suppresses behavior-observation claims
		// (the caveat describes what was not exercised), never a success claim:
		// "Limitation: all tests passed" is still audited as a test claim.
		caveat := claimIsScopeCaveat(sentence)
		// A command or symbol quoted inline is literal text, not a prose
		// claim. Without this, "`git show v0.1.4:internal/update/changelog.json`"
		// is read as a rendered-page observation.
		prose := stripInlineCode(sentence)
		// A README/documentation objective changes no runtime surface; its
		// summary describes the source it documented. Static check claims are
		// still audited below, but a source description's rendering/page word
		// is not a browser-observation claim.
		documentation := documentationMutation(intent)
		rendering := !caveat && !documentation && patternAffirmed(prose, runtimeRenderingPattern)
		plainMotion := !caveat && motionClaim(prose)
		removalMotion := !caveat && motionRemovalPattern.MatchString(prose) &&
			!codeLoopPattern.MatchString(prose) &&
			(patternAffirmed(prose, loopClaimPattern) || plainMotion)
		motion := plainMotion || removalMotion
		coverage := !caveat && gapClaimPattern.MatchString(prose)
		loop := !caveat && !codeLoopPattern.MatchString(prose) && !removalMotion &&
			(patternAffirmed(prose, loopClaimPattern) ||
				(motion && patternAffirmed(prose, seamClaimPattern)))
		implementationSmooth := implementationClaimPattern.MatchString(prose) &&
			!runtimeMotionVerbPattern.MatchString(prose) &&
			!performanceClaimPattern.MatchString(prose)
		performance := !implementationSmooth && !performanceLimitationPattern.MatchString(prose) &&
			(performanceClaimPattern.MatchString(prose) ||
				performanceEvaluationPattern.MatchString(prose) ||
				performanceAdjectivePattern.MatchString(prose) ||
				smoothPerformancePattern.MatchString(prose))
		page := !caveat && !documentation && patternAffirmed(prose, runtimePagePattern)
		testPass := patternAffirmed(prose, testPassClaimPattern)
		buildPass := patternAffirmed(prose, buildPassClaimPattern)
		checkPass := patternAffirmed(prose, checkPassClaimPattern)
		// A hedged or causative sentence states the implementation's intent,
		// and a restatement of the request is not a result. Neither is an
		// appearance observation, so they are excluded from the visual half
		// without weakening the motion and performance checks.
		visual := !caveat && visualAppearanceClaim(prose) &&
			!visualClaimRestatesRequest(prose) &&
			!visualHedgePattern.MatchString(prose) &&
			!visualCausativePattern.MatchString(prose)
		if !rendering && !motion && !loop && !coverage && !performance && !page && !visual &&
			!testPass && !buildPass && !checkPass {
			continue
		}
		if runtimeObserved && runtimeStatePattern.MatchString(prose) &&
			!rendering && !motion && !loop && !coverage && !performance && !visual {
			// "The service is running" is exactly what a live runtime
			// observation proves, even without an HTTP/browser assertion.
			continue
		}
		requirement := "behavioral verification"
		action := "run a live or browser check that exercises the reported behavior, or qualify the claim as unverified"
		detail := "the answer claims observed behavior (%q), but no behavioral check followed the last change; " +
			"a static build, static analysis, or test-only check cannot establish runtime behavior"
		code := "unsupported_behavioral_claim"
		switch {
		case testPass:
			if !checkKindAfter(evidence, evidence.lastPotentialMutation, contract.CheckTest) &&
				!evidence.delegatedCheckCovers(contract.CheckTest) {
				code = "unsupported_test_claim"
				requirement = "a test run"
				action = "run the repository's tests, or state that they were not run"
				detail = "the answer claims a passing test outcome (%q), but no test run followed the last change; " +
					"a build or static check cannot establish that tests passed"
			} else {
				continue
			}
		case buildPass:
			if !checkKindAfter(evidence, evidence.lastPotentialMutation, contract.CheckBuild) &&
				!evidence.delegatedCheckCovers(contract.CheckBuild) {
				code = "unsupported_check_claim"
				requirement = "a build, lint, or test run"
				action = "run the repository's check command, or state that it was not run"
				detail = "the answer claims a passing build or static check (%q), but no build, lint, or test check followed the last change"
			} else {
				continue
			}
		case checkPass:
			if (evidence.stagedUnverified > 0 || evidence.lastVerification < evidence.lastPotentialMutation) && !evidence.delegatedVerified() {
				code = "unsupported_check_claim"
				requirement = "a successful check"
				action = "run the check, or state that it was not run"
				detail = "the answer claims a passing check (%q), but no successful verification followed the last change"
			} else {
				continue
			}
		case performance:
			// Performance has no evidence class yet. Say so instead of
			// letting a motion or geometry sample imply it.
			requirement = "a measurement of the claimed timing or performance"
			action = "remove the timing or performance claim, or state it as unverified"
			detail = "the answer claims timing or performance (%q) that no verification class measures; " +
				"a geometry sample and a rendered snapshot cannot establish it"
		case coverage:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationCoverage) &&
				!evidence.delegatedClassCovers(VerificationCoverage) {
				requirement = "sampled coverage of the moving row"
				action = "add cover and items to a browser verify motion check and sample the whole cycle, " +
					"or state the claim as unverified"
				detail = "the answer claims the row has no gap (%q) but no check sampled the viewport at each phase; " +
					"a closed cycle alone can leave a visible hole"
			} else {
				continue
			}
		case loop:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationLoop) &&
				!evidence.delegatedClassCovers(VerificationLoop) {
				requirement = "a full motion cycle measured at its seam"
				action = "add motion sampling to a browser verify check with repeat set to the repeated unit, " +
					"or state the claim as unverified"
				detail = "the answer claims a continuous loop (%q) but no check measured a complete motion cycle; " +
					"a movement sample alone cannot establish that the seam closes"
			} else {
				continue
			}
		case motion:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationMotion) &&
				!evidence.delegatedClassCovers(VerificationMotion) {
				requirement = "a sampled animation timeline"
				action = "add motion sampling to a browser verify check (`motion.selector`) that runs the animation, " +
					"or state the claim as unverified"
				detail = "the answer claims motion (%q) but no check sampled the animation; " +
					"a rendered snapshot or a static assertion cannot establish movement"
				if removalMotion {
					requirement = "a motion absence observation"
					action = "run a browser verify motion check with motion.expect set to absent on the element, " +
						"or state the removal as unverified"
					detail = "the answer claims an animation was removed (%q) but no motion check observed the element static; " +
						"a source edit or static assertion cannot establish the absence"
				}
			} else {
				continue
			}
		case visual:
			if !classedVerificationAfter(evidence, evidence.lastPotentialMutation, VerificationVisual) &&
				!evidence.delegatedClassCovers(VerificationVisual) {
				code = "unsupported_visual_claim"
				requirement = "a rendered appearance observation"
				action = "run a browser verify appearance check on the changed surface, " +
					"or state that the appearance was not directly observed"
				detail = "the answer claims an observed rendered appearance (%q) but no appearance check followed the last change; " +
					"a behavioral or static check proves the page ran, not how the surface looked"
			} else if aestheticQualifierPattern.MatchString(prose) {
				code = "unmeasured_visual_qualifier"
				requirement = "a measurement of the claimed aesthetic quality"
				action = "state the measured property (fade width, symmetry, opacity) instead, " +
					"or qualify the aesthetic judgement as subjective"
				detail = "the answer makes an aesthetic claim (%q) that resolved-style appearance evidence cannot establish; " +
					"the appearance class measures compositing geometry, not whether the result is polished or beautiful"
			} else {
				continue
			}
		default:
			if behavioralVerificationAfter(evidence, evidence.lastPotentialMutation) ||
				evidence.delegatedClassCovers(VerificationBehavioral) {
				// The rendering claim is exactly what the behavioral check
				// observed, including a delegated child's reported check.
				continue
			}
		}
		claim := boundedClaim(sentence)
		if seen[claim] {
			continue
		}
		seen[claim] = true
		issue := contract.GroundingIssue{
			Code:        code,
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

// documentationMutation reports a mutation objective whose deliverable is
// documentation rather than a runtime surface. A README summary describes
// source; it does not claim a browser observation of the page.
func documentationMutation(intent contract.IntentContract) bool {
	if intent.Kind != contract.ObjectiveMutation {
		return false
	}
	lower := strings.ToLower(intent.Objective)
	for _, marker := range []string{"readme", "documentation", "docs/", "docs ", "license"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// delegatedVerified reports whether a completed delegated child returned
// successful verification evidence the parent can cite.
func (e completionEvidence) delegatedVerified() bool {
	return e.delegated && (len(e.delegationChecks) > 0 || len(e.delegationClasses) > 0)
}

// delegatedCheckCovers reports whether a completed delegated child's
// structured verification evidence supports the claimed check kind.
func (e completionEvidence) delegatedCheckCovers(required contract.VerificationCheck) bool {
	if !e.delegated {
		return false
	}
	for _, raw := range e.delegationChecks {
		if CheckCovers(contract.VerificationCheck(strings.ToLower(strings.TrimSpace(raw))), required) {
			return true
		}
	}
	return false
}

// delegatedClassCovers reports whether a completed delegated child's
// structured verification evidence reached the required observation class.
func (e completionEvidence) delegatedClassCovers(required VerificationClass) bool {
	if !e.delegated {
		return false
	}
	for _, raw := range e.delegationClasses {
		if VerificationClass(strings.ToUpper(strings.TrimSpace(raw))).CoversClass(required) {
			return true
		}
	}
	return false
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

// checkKindAfter reports whether a check of this kind followed the last
// potential change. A test claim needs a test run; a build/lint claim accepts a
// test run because passing tests also compile the package. An unclassified
// legacy verification carries no kind and therefore cannot support either
// specific claim.
func checkKindAfter(evidence completionEvidence, after int, required contract.VerificationCheck) bool {
	for _, record := range evidence.verificationsAfter(after) {
		if record.evidence == nil {
			continue
		}
		if CheckCovers(record.evidence.EffectiveCheck(), required) {
			return true
		}
	}
	return false
}
