package agent

import (
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// VerificationScope is one package directory a successful check covered.
//
// It is produced by the tool that ran the command, from the command's own
// arguments, so the completion evaluator can tell "the tests for the package I
// changed passed" from "some other package's tests passed".
type VerificationScope struct {
	// Path is the repository-relative directory, "." for the module root.
	Path string
	// Recursive reports that the command covered subdirectories too.
	Recursive bool
	// All reports that the command covered every package in the repository.
	All bool
}

// Covers reports whether the scope includes the required directory.
func (s VerificationScope) Covers(required string) bool {
	if required == "" {
		return false
	}
	if s.All {
		return true
	}
	if required == "*" {
		return false
	}
	if s.Path == required {
		return true
	}
	if required == "." {
		return s.Path == "."
	}
	if s.Recursive && s.Path != "" && s.Path != "." {
		return strings.HasPrefix(required, s.Path+"/")
	}
	return false
}

// RuntimeEvidence records that an execution capability started the project's
// runtime, observed it reach its declared ready state, ran at least one check
// against the live process, and saw it stay alive for the observation.
//
// It exists because an exit code is not a running application. A command that
// finished successfully ("node -v", "npm -v") is execution evidence for a
// command objective, never for "run this project". Completion for a runtime
// objective requires this observation instead.
type RuntimeEvidence struct {
	// Command is the exact service command that was launched.
	Command string
	// URL is the discovered or checked address, when one was observed.
	URL string
	// PID is the service process the runtime owned and cleaned up.
	PID int
	// Checks is how many checks passed while the service was alive.
	Checks int
}

// VerificationClass is what a successful check actually observed.
//
// It is deliberately coarser than the check kind: a build, vet run, and a
// shell assertion all observe a static property, while a test executes code
// and a live service or browser check observes runtime behavior. The class is
// a property of the evidence, never a confidence level, and it lets the answer
// audit refuse a behavioral claim that only a static check supports.
type VerificationClass string

// Verification classes, ordered from weakest to strongest observation.
const (
	// VerificationStatic is a build, static analysis, or source assertion. It
	// proves a property of the files, not that the code behaved.
	VerificationStatic VerificationClass = "STATIC"
	// VerificationTest is a test run. It proves the exercised code path
	// completed, which is stronger than a static property but still not a
	// live application observation.
	VerificationTest VerificationClass = "TEST"
	// VerificationBehavioral is a live service or browser observation. It
	// supports a claim about runtime state and rendered content.
	VerificationBehavioral VerificationClass = "BEHAVIORAL"
	// VerificationVisual is a live observation of the resolved rendered
	// appearance: the compositing a visitor sees (an edge fade, opacity,
	// border, or color). A behavioral observation proves the page rendered; it
	// does not prove how the surface looked, so appearance is a separate class.
	//
	// VISUAL is one visual sub-class, not a complete visual oracle:
	//
	//   - computed-style appearance (this class: resolved mask/opacity geometry)
	//   - rendered geometry (layout boxes, overlap, clipping)
	//   - pixel observation (not implemented)
	//   - interaction/render observation (not implemented)
	//
	// Text overlap, clipped shadows, z-index occlusion, image distortion, font
	// rendering, and animation frames are outside this class. A VISUAL pass
	// must never be reported as proof that every visual defect is absent.
	VerificationVisual VerificationClass = "VISUAL"
	// VerificationMotion is a live observation of a property sampled across
	// an animation timeline. It supports a claim that something moved, which a
	// single rendered snapshot cannot establish.
	VerificationMotion VerificationClass = "MOTION"
	// VerificationLoop is a motion observation whose cycle boundary was
	// measured against a declared repeated unit: the translation over one
	// iteration equals that unit's size. It supports a claim that a motion
	// repeats continuously.
	VerificationLoop VerificationClass = "LOOP"
	// VerificationCoverage is a loop observation whose sampled phases also
	// proved the repeated items cover the viewport without an excessive gap.
	// A cycle alone cannot support a "no gap" claim.
	VerificationCoverage VerificationClass = "COVERAGE"
	// VerificationPerformance is a timing or resource measurement. No current
	// capability produces it; the class exists so a performance requirement is
	// representable and cannot be satisfied by motion or geometry evidence.
	VerificationPerformance VerificationClass = "PERFORMANCE"
)

// EffectiveClass returns Class, or VerificationStatic when the field is unset.
//
// The zero value predates the distinction. Treating it as static is the
// conservative reading: legacy evidence can support a build or source claim,
// never a behavioral one.
func (c VerificationClass) EffectiveClass() VerificationClass {
	switch c {
	case VerificationPerformance, VerificationCoverage, VerificationBehavioral,
		VerificationVisual, VerificationMotion, VerificationLoop, VerificationTest, VerificationStatic:
		return c
	default:
		return VerificationStatic
	}
}

// Rank orders classes by observational strength for selecting the strongest
// evidence a verification plan produced.
func (c VerificationClass) Rank() int {
	switch c.EffectiveClass() {
	case VerificationPerformance:
		return 8
	case VerificationCoverage:
		return 7
	case VerificationLoop:
		return 6
	case VerificationMotion:
		return 5
	case VerificationVisual:
		return 4
	case VerificationBehavioral:
		return 3
	case VerificationTest:
		return 2
	default:
		return 1
	}
}

// Behavioral reports whether the class observed runtime behavior. Motion and
// loop observations are strictly stronger than a behavioral snapshot, so they
// satisfy every behavioral requirement. A visual observation is a live
// rendered observation, so it also satisfies the behavioral class.
func (c VerificationClass) Behavioral() bool {
	switch c.EffectiveClass() {
	case VerificationBehavioral, VerificationVisual, VerificationMotion, VerificationLoop, VerificationCoverage:
		return true
	default:
		return false
	}
}

// Loops reports whether the class measured a complete motion cycle.
func (c VerificationClass) Loops() bool {
	switch c.EffectiveClass() {
	case VerificationLoop, VerificationCoverage:
		return true
	default:
		return false
	}
}

// ObservationClass maps the contract's required observation to the evidence
// class that satisfies it.
//
// It is the one bridge between the completion contract's vocabulary and the
// execution observation model. Callers compare ranks, never enum order.
func ObservationClass(observation contract.Observation) VerificationClass {
	switch observation {
	case contract.ObservePerformance:
		return VerificationPerformance
	case contract.ObserveCoverage:
		return VerificationCoverage
	case contract.ObserveLoop:
		return VerificationLoop
	case contract.ObserveMotion:
		return VerificationMotion
	case contract.ObserveBehavioral:
		return VerificationBehavioral
	case contract.ObserveInteraction:
		// An interaction is a live behavioural observation; the distinction
		// from a plain rendering check lives in the verification target's
		// modality, not in a second class. The completion matcher requires an
		// interaction-specific target for this observation.
		return VerificationBehavioral
	case contract.ObserveVisual:
		return VerificationVisual
	case contract.ObserveTest:
		return VerificationTest
	default:
		return VerificationStatic
	}
}

// CoversClass reports whether this observation can establish the required
// class. Performance and appearance are separate properties, never a stronger
// motion sample.
func (c VerificationClass) CoversClass(required VerificationClass) bool {
	observed := c.EffectiveClass()
	if required == VerificationVisual {
		// Appearance is only established by an appearance observation. A
		// motion sample, a loop measurement, or a rendered behavioral check
		// says the page ran, not how the surface looked.
		return observed == VerificationVisual
	}
	if observed == VerificationPerformance || required == VerificationPerformance {
		return observed == required
	}
	return observed.Rank() >= required.Rank()
}

// SatisfiesObservation reports whether this observation can establish the
// contract's required modality.
func (c VerificationClass) SatisfiesObservation(observation contract.Observation) bool {
	return c.CoversClass(ObservationClass(observation))
}

// TargetIdentity is the stable identity of the object a check observed.
//
// A completion claim is about an object, not about the strength of an
// observation. A page can contain two carousels: a coverage check on the
// healthy one is strong evidence for the wrong proposition. The target is
// derived from the check's own arguments (selectors, URL, command), never from
// model prose, and is carried on both a failing diagnosis and the later
// passing check so the evaluator can require the same object.
//
// The identity names the subject under test: family, modality, primary
// selector/URL/command, and viewport set. Sample counts, tolerances, and
// assertion thresholds are excluded because they change how precisely the same
// subject was observed, not which subject it is. A different selector,
// viewport, or modality is a different identity.
type TargetIdentity struct {
	// Kind is the observation family: browser, http, or command.
	Kind string `json:"kind,omitempty"`
	// Primary is the component's primary selector, URL path, or command. It is
	// the identity that must match across the diagnosis and the recovery.
	Primary string `json:"primary,omitempty"`
	// Modality is the check family within Kind: motion, visual, geometry, or
	// page. A geometry assertion and a motion sample on the same selector are
	// different observations, so they must not share an identity.
	Modality string `json:"modality,omitempty"`
	// Viewport is the normalized, sorted viewport set the check observed. An
	// identity observed at 1280x800 is not the same observation as one at
	// 390x844; changing the sampling threshold while keeping the viewport is.
	Viewport string `json:"viewport,omitempty"`
	// Supporting names selectors and thresholds that describe how the same
	// component was observed. It is descriptive evidence, not identity:
	// sample counts, tolerances, and max-gap knobs are deliberately excluded
	// from Key so a stricter post-change check still matches its baseline.
	Supporting string `json:"supporting,omitempty"`
}

// Empty reports whether the check named no object.
func (t TargetIdentity) Empty() bool {
	return strings.TrimSpace(t.Kind) == "" && strings.TrimSpace(t.Primary) == ""
}

// ProvesInteraction reports whether this target names a state-transition
// observation. Two producers exist and stay distinct by Kind:
//
//   - Kind "browser", Modality "interaction": the runtime's live browser tool
//     asserted a transition after dispatching an act.
//   - Kind "script", Modality "interaction": a declared deterministic script
//     check (Playwright, Node, or shell with explicit assertions) exited zero;
//     the script authored the assertion, so the evidence is labeled scripted
//     rather than presented as a runtime-observed DOM transition.
//
// Geometry, appearance, motion, and a page-open observation are different
// subjects and never prove interaction.
func (t TargetIdentity) ProvesInteraction() bool {
	if strings.TrimSpace(t.Modality) != "interaction" {
		return false
	}
	switch strings.TrimSpace(t.Kind) {
	case "browser", "script":
		return true
	default:
		return false
	}
}

// Key returns the comparable identity. Two checks observed the same target
// only when their keys are equal. The key is the subject: observation family,
// modality, primary selector/URL/command, and viewport set. Sampling counts,
// tolerances, thresholds, timeouts, and supporting selectors are excluded
// because changing them changes how precisely the same object was observed,
// not which object it is.
func (t TargetIdentity) Key() string {
	if t.Empty() {
		return ""
	}
	return strings.Join([]string{
		strings.TrimSpace(t.Kind),
		strings.TrimSpace(t.Modality),
		strings.TrimSpace(t.Primary),
		strings.TrimSpace(t.Viewport),
	}, "\x00")
}

// Covers reports whether this observation includes every component another
// observation named. Same family, modality, and viewport are required; a
// browser check that asserts the diagnosed selector plus additional surfaces
// still observes the diagnosed target, so a recovery check may grow its
// selector set without breaking the causal link.
func (t TargetIdentity) Covers(other TargetIdentity) bool {
	if strings.TrimSpace(t.Kind) != strings.TrimSpace(other.Kind) ||
		strings.TrimSpace(t.Modality) != strings.TrimSpace(other.Modality) {
		return false
	}
	if strings.TrimSpace(t.Viewport) != strings.TrimSpace(other.Viewport) {
		if strings.TrimSpace(other.Viewport) == "" ||
			!commaListCovers(t.Viewport, other.Viewport) {
			return false
		}
	}
	if t.Primary == other.Primary {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(t.Kind), "browser") {
		return false
	}
	return commaListCovers(t.Primary, other.Primary)
}

// commaListCovers reports whether a comma-separated identity list contains
// every item of another non-empty list. Selectors and viewport sets share this
// form; order is not significant.
func commaListCovers(covering, required string) bool {
	if strings.TrimSpace(required) == "" {
		return false
	}
	present := map[string]bool{}
	for _, item := range strings.Split(covering, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			present[trimmed] = true
		}
	}
	for _, item := range strings.Split(required, ",") {
		trimmed := strings.TrimSpace(item)
		if trimmed != "" && !present[trimmed] {
			return false
		}
	}
	return true
}

// TargetKeyCovers reports whether a recorded target key observes every
// component of another key. It is the serialized form of TargetIdentity.Covers
// used by the durable completion boundary, where only the key is retained.
func TargetKeyCovers(successKey, failedKey string) bool {
	if strings.TrimSpace(successKey) == "" || strings.TrimSpace(failedKey) == "" {
		return false
	}
	if successKey == failedKey {
		return true
	}
	successParts := strings.Split(successKey, "\x00")
	failedParts := strings.Split(failedKey, "\x00")
	if len(successParts) != 4 || len(failedParts) != 4 {
		return false
	}
	success := TargetIdentity{
		Kind: successParts[0], Modality: successParts[1],
		Primary: successParts[2], Viewport: successParts[3],
	}
	failed := TargetIdentity{
		Kind: failedParts[0], Modality: failedParts[1],
		Primary: failedParts[2], Viewport: failedParts[3],
	}
	return success.Covers(failed)
}

// Label renders the target for a review reason.
func (t TargetIdentity) Label() string {
	if t.Empty() {
		return "an unnamed target"
	}
	primary := strings.TrimSpace(t.Primary)
	if primary == "" {
		primary = "unnamed"
	}
	return strings.TrimSpace(t.Kind) + " " + primary
}

// TemporalEvidence records a bounded observation window for a temporal check.
//
// A temporal requirement is not satisfied by a single discrete assertion: the
// producer must name when the window opened and closed, the timeout that bound
// it, how many polls ran, and that the observed state settled before the
// window expired. This is what lets an async UI transition be re-probed instead
// of reported as a flaky failure.
type TemporalEvidence struct {
	// StartedAt is when the bounded observation began.
	StartedAt time.Time `json:"startedAt"`
	// EndedAt is when the settled observation finished.
	EndedAt time.Time `json:"endedAt"`
	// TimeoutMS is the declared bound in milliseconds. It must be positive.
	TimeoutMS int64 `json:"timeoutMs"`
	// Polls is how many observations ran inside the window.
	Polls int `json:"polls"`
	// Settled reports that the expected state held before the window expired.
	Settled bool `json:"settled"`
	// From and To describe the initial and final observed state, when known.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// Valid reports whether the evidence is a bounded, settled observation.
func (t *TemporalEvidence) Valid() bool {
	if t == nil || t.StartedAt.IsZero() || t.EndedAt.IsZero() || t.TimeoutMS <= 0 || t.Polls < 1 {
		return false
	}
	if t.EndedAt.Before(t.StartedAt) || !t.Settled {
		return false
	}
	return t.EndedAt.Sub(t.StartedAt) <= time.Duration(t.TimeoutMS)*time.Millisecond
}

// AdversarialEvidence records a negative check: the producer attempted the
// forbidden condition and observed it absent.
type AdversarialEvidence struct {
	// Kind names the negative property proved.
	Kind contract.AdversarialKind `json:"kind,omitempty"`
	// Passed reports that the forbidden condition was observed absent.
	Passed bool `json:"passed"`
	// Detail is the bounded, human-readable observation.
	Detail string `json:"detail,omitempty"`
}

// Proves reports whether this evidence establishes the required negative
// property. A requirement with AdversarialAny (or empty) accepts any passed
// adversarial check; a specific kind must match.
func (a *AdversarialEvidence) Proves(kind contract.AdversarialKind) bool {
	if a == nil || !a.Passed {
		return false
	}
	if kind == "" || kind == contract.AdversarialAny {
		return true
	}
	return a.Kind == kind
}

// VerificationTierSatisfied reports whether evidence with these tier fields
// establishes the required tier. It is the one matching rule shared by the
// completion evaluator and the projection so the two cannot disagree.
//
// Invariant accepts any valid stable evidence (including settled temporal or
// passed adversarial evidence, because a finished window/negative check is
// also a stable fact). Temporal requires a valid bounded window. Adversarial
// requires a passed negative check whose kind matches.
func VerificationTierSatisfied(tier contract.VerificationTier, adversarial contract.AdversarialKind, temporal *TemporalEvidence, negative *AdversarialEvidence) bool {
	if tier == "" {
		tier = contract.TierInvariant
	}
	switch tier {
	case contract.TierInvariant:
		if temporal != nil && !temporal.Valid() {
			return false
		}
		if negative != nil && !negative.Passed {
			return false
		}
		return true
	case contract.TierTemporal:
		return temporal != nil && temporal.Valid()
	case contract.TierAdversarial:
		return negative != nil && negative.Proves(adversarial)
	default:
		return false
	}
}

// LayoutEvidence is the measured geometry a browser check evaluated: the
// selectors it asserted, their predicates, and the bounding boxes the probe
// observed at each viewport. It lets completion verify the requested layout
// outcome (a size change, a fit relation) instead of accepting a behavioral
// verdict that only measured an unrelated element.
type LayoutEvidence struct {
	// Viewports are the measured CSS viewport keys ("1280x800").
	Viewports []string `json:"viewports,omitempty"`
	// Assertions are the geometry assertions the check evaluated.
	Assertions []LayoutAssertion `json:"assertions,omitempty"`
	// Rects are the bounding boxes the probe observed for the measured
	// selectors.
	Rects []LayoutRect `json:"rects,omitempty"`
}

// LayoutAssertion is one geometry assertion from a browser check. A zero
// tolerance and empty edge follow the verify tool's defaults; the measured
// proof reads only the fields the assertion set.
type LayoutAssertion struct {
	Selector     string   `json:"selector"`
	Edge         string   `json:"edge,omitempty"`
	RelativeTo   string   `json:"relativeTo,omitempty"`
	RelativeEdge string   `json:"relativeEdge,omitempty"`
	Within       string   `json:"within,omitempty"`
	Tolerance    float64  `json:"tolerance,omitempty"`
	Min          *float64 `json:"min,omitempty"`
	Max          *float64 `json:"max,omitempty"`
}

// LayoutRect is one measured element box in CSS pixels.
type LayoutRect struct {
	Viewport string  `json:"viewport,omitempty"`
	Selector string  `json:"selector"`
	Left     float64 `json:"left"`
	Top      float64 `json:"top"`
	Right    float64 `json:"right"`
	Bottom   float64 `json:"bottom"`
	Width    float64 `json:"width"`
	Height   float64 `json:"height"`
}

// Clone returns a deep copy so a persisted evidence source and a live check
// cannot alias the same measurements.
func (e *LayoutEvidence) Clone() *LayoutEvidence {
	if e == nil {
		return nil
	}
	out := &LayoutEvidence{
		Viewports:  append([]string(nil), e.Viewports...),
		Assertions: make([]LayoutAssertion, len(e.Assertions)),
		Rects:      append([]LayoutRect(nil), e.Rects...),
	}
	for i, assertion := range e.Assertions {
		copied := assertion
		if assertion.Min != nil {
			value := *assertion.Min
			copied.Min = &value
		}
		if assertion.Max != nil {
			value := *assertion.Max
			copied.Max = &value
		}
		out.Assertions[i] = copied
	}
	return out
}

// VerificationEvidence records what a check actually checked.
//
// Scopes may be empty for a recognised check whose package arguments the
// runtime cannot interpret. Empty scope is not proof of coverage: the
// completion evaluator treats it as an unscoped check, which can satisfy a
// generic requirement but not a specific target scope.
//
// Target is the object identity. It is empty only for legacy or command checks
// whose producer could not name one; a fix that requires a diagnosis must carry
// it on both sides of the change.
type VerificationEvidence struct {
	// Layout is present when the check evaluated browser geometry assertions.
	// It carries the measured proof completion reads for rendered layout
	// outcomes.
	Layout *LayoutEvidence `json:"layout,omitempty"`
	// Command is the exact command that ran.
	Command string
	// Check is the kind of check the command performed. The zero value means
	// CheckAny.
	Check contract.VerificationCheck
	// Class is what the check observed. The zero value means
	// VerificationStatic.
	Class VerificationClass
	// Tier names the evidence tier the producer recorded: invariant (or
	// empty for legacy), temporal, or adversarial. Tier matching reads the
	// Temporal/Adversarial fields directly so evidence can be both.
	Tier contract.VerificationTier `json:"tier,omitempty"`
	// Temporal is present when the check observed a bounded window or polled
	// until the state settled.
	Temporal *TemporalEvidence `json:"temporal,omitempty"`
	// Adversarial is present when the check proved a negative property.
	Adversarial *AdversarialEvidence `json:"adversarial,omitempty"`
	// Scopes are the package directories the command named.
	Scopes []VerificationScope
	// Target is the object the check observed.
	Target TargetIdentity `json:"target,omitempty"`
	// CandidateID is the enumerated candidate the check explicitly bound, or
	// empty when the check named only a selector.
	CandidateID string `json:"candidateId,omitempty"`
	// Reference is the reference artifact the binding was made against.
	Reference string `json:"reference,omitempty"`
	// SourceHash is the source-workspace identity the runtime captured when
	// the check passed, when a journal provided one. It is the verification
	// receipt: a later state with the same source hash is still the state this
	// check observed, even if an arbitrary execution or build output changed
	// in between.
	SourceHash string `json:"sourceHash,omitempty"`
	// TransactionID names the active transaction shadow the check observed,
	// when one existed. Empty means the host workspace. A transaction-bound
	// check proves the staged bytes and never silently stands in for a host
	// mutation applied later.
	TransactionID string `json:"transactionId,omitempty"`
	// TaskSpecific marks a repository-local check script receipt (for example
	// scripts/release.sh check). It satisfies verification only when the
	// changed paths are metadata-only; code and asset edits require a standard
	// recognized check.
	TaskSpecific bool `json:"taskSpecific,omitempty"`
}

// EffectiveClass returns Class, or VerificationStatic when the field is unset.
func (v *VerificationEvidence) EffectiveClass() VerificationClass {
	if v == nil {
		return VerificationStatic
	}
	return v.Class.EffectiveClass()
}

// EffectiveCheck returns Check, or CheckAny when the field is unset.
func (v *VerificationEvidence) EffectiveCheck() contract.VerificationCheck {
	if v == nil || v.Check == "" {
		return contract.CheckAny
	}
	return v.Check
}

// EffectiveTier returns the recorded tier, or the tier implied by the evidence
// fields, defaulting to TierInvariant for legacy evidence.
func (v *VerificationEvidence) EffectiveTier() contract.VerificationTier {
	if v == nil {
		return contract.TierInvariant
	}
	if v.Tier != "" && v.Tier.Valid() {
		return v.Tier
	}
	if v.Temporal != nil {
		return contract.TierTemporal
	}
	if v.Adversarial != nil {
		return contract.TierAdversarial
	}
	return contract.TierInvariant
}

// SatisfiesTier reports whether this evidence establishes the required tier.
//
// A nil evidence pointer is a legacy successful check that carried no
// structured verification record; it satisfies the invariant tier only, never
// temporal or adversarial.
func (v *VerificationEvidence) SatisfiesTier(tier contract.VerificationTier, adversarial contract.AdversarialKind) bool {
	if v == nil {
		return tier == "" || tier == contract.TierInvariant
	}
	return VerificationTierSatisfied(tier, adversarial, v.Temporal, v.Adversarial)
}

// CheckCovers reports whether a provided check kind satisfies a requirement.
//
// A passing test is also evidence that the package builds, so it covers a build
// requirement. A build is not evidence that tests pass. Vet and test are
// different checks and do not substitute for each other.
func CheckCovers(provided, required contract.VerificationCheck) bool {
	if provided == "" {
		provided = contract.CheckAny
	}
	if required == "" {
		required = contract.CheckAny
	}
	switch required {
	case contract.CheckAny:
		return true
	case contract.CheckTest:
		return provided == contract.CheckTest
	case contract.CheckBuild:
		return provided == contract.CheckBuild || provided == contract.CheckTest
	case contract.CheckVet:
		return provided == contract.CheckVet
	default:
		return false
	}
}

// Covers reports whether this check covered the required directory.
//
// A wildcard requirement asks for repository-level evidence. An unscoped
// check (a live browser/HTTP observation or a non-Go check) declares no
// narrower package scope, so it cannot contradict the wildcard and covers it.
// It still never covers an explicit package directory.
func (v *VerificationEvidence) Covers(required string) bool {
	if v == nil {
		return false
	}
	if required == "*" && len(v.Scopes) == 0 {
		return true
	}
	for _, scope := range v.Scopes {
		if scope.Covers(required) {
			return true
		}
	}
	return false
}
