package cognition

import (
	"sort"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// ProofStatus is how one acceptance criterion currently stands.
type ProofStatus string

// Acceptance criterion statuses.
const (
	// ProofSatisfied means current runtime evidence already establishes the
	// criterion; another check would add no proof.
	ProofSatisfied ProofStatus = "SATISFIED"
	// ProofPending means the criterion is still missing evidence.
	ProofPending ProofStatus = "PENDING"
	// ProofUnmeasurable means the requested property cannot be produced by a
	// current capability. It is reported as a limitation, not a failed check.
	ProofUnmeasurable ProofStatus = "UNMEASURABLE"
	// ProofAdvisory marks a non-blocking task-creation hint. An ambiguous
	// contract that named no verifiable acceptance criteria is advisory, not a
	// proof obligation: a verified in-scope change clears it.
	ProofAdvisory ProofStatus = "ADVISORY"
)

// ProofCriterion is one acceptance condition of the task's completion
// contract, mapped to the evidence that satisfies it and the exact proof still
// missing.
//
// It is a projection, never authority: the completion evaluator still decides
// PROVEN, and a criterion cannot grant a capability or widen the request. Its
// purpose is to make the evidence-to-criterion mapping explicit to the model
// before another action, so a satisfied condition is not re-proved and an
// unsatisfied one names the one check that closes it.
type ProofCriterion struct {
	// Key is the stable criterion identity.
	Key string `json:"key"`
	// Requirement is the observable condition in evidence terms.
	Requirement string `json:"requirement"`
	// Status is satisfied, pending, or unmeasurable.
	Status ProofStatus `json:"status"`
	// Evidence names the runtime observation that satisfied it, when any.
	Evidence string `json:"evidence,omitempty"`
	// Next is the exact remaining proof or next action, when pending.
	Next string `json:"next,omitempty"`
}

// Line renders one bounded criterion for the runtime state briefing and audit.
func (c ProofCriterion) Line() string {
	marker := "[ ]"
	switch c.Status {
	case ProofSatisfied:
		marker = "[x]"
	case ProofUnmeasurable:
		marker = "[~]"
	case ProofAdvisory:
		marker = "[i]"
	}
	line := marker + " " + bound(c.Requirement, 180)
	if evidence := strings.TrimSpace(c.Evidence); evidence != "" {
		line += " — " + bound(evidence, 220)
	}
	if next := strings.TrimSpace(c.Next); next != "" {
		line += "; next: " + bound(next, 260)
	}
	return line
}

// AcceptanceLedger derives the task's acceptance criteria and their current
// proof status from the contract shape and observed execution.
//
// It answers the three questions a model otherwise re-derives in prose: which
// acceptance criterion does existing evidence satisfy, what exact proof
// remains, and whether the request even has an acceptance contract. A satisfied
// criterion carries the observation that closed it; a pending one carries the
// concrete next proof. It never marks the task complete.
func AcceptanceLedger(shape TaskShape, execution ExecutionState, evidence *EvidenceState) []ProofCriterion {
	if shape.Kind != contract.ObjectiveMutation && shape.Kind != contract.ObjectiveExecution {
		return nil
	}
	var criteria []ProofCriterion
	if shape.ContractAmbiguous {
		issue := "the request does not name a verifiable target or behavioural check"
		for _, entry := range shape.ContractIssues {
			if trimmed := strings.TrimSpace(entry); trimmed != "" {
				issue = trimmed
				break
			}
		}
		criterion := ProofCriterion{
			Key:         "acceptance_contract",
			Requirement: "no explicit acceptance criterion (spec advisory)",
			Status:      ProofAdvisory,
			Evidence:    issue,
			Next: "make the smallest in-scope change and run a passing check; " +
				"ask the user only if the scope is genuinely ambiguous, and do not invent acceptance criteria or widen scope",
		}
		if execution.Mutated && (execution.VerifiedAfterMutation || execution.VerifiedAfterExecution) {
			criterion.Evidence = issue + " (verified in-scope change with a passing check)"
			criterion.Next = ""
		}
		criteria = append(criteria, criterion)
	}
	switch shape.Kind {
	case contract.ObjectiveMutation:
		criteria = append(criteria, mutationAcceptance(shape, execution)...)
		criteria = append(criteria, layoutAcceptance(shape, execution)...)
		criteria = append(criteria, acceptanceCriteria(shape, execution, evidence)...)
	case contract.ObjectiveExecution:
		criteria = append(criteria, executionAcceptance(shape, execution)...)
	}
	anchor := execution.LastMutation
	after := "the last change"
	if shape.Kind == contract.ObjectiveExecution {
		anchor = execution.LastExecution
		after = "the execution"
	}
	for _, requirement := range shape.Verification {
		criteria = append(criteria, verificationCriterion(shape, requirement, execution, evidence, anchor, after))
	}
	return criteria
}

// mutationAcceptance lists the target/change conditions of a mutation
// objective.
func mutationAcceptance(shape TaskShape, execution ExecutionState) []ProofCriterion {
	var out []ProofCriterion
	change := ProofCriterion{
		Key:         "mutation_observed",
		Requirement: "a repository change matching the request is observed",
		Status:      ProofPending,
		Next:        "apply the requested change with edit/write",
	}
	if execution.Mutated {
		change.Status = ProofSatisfied
		change.Next = ""
		change.Evidence = "a repository change was observed"
		if len(execution.MutatedPaths) > 0 {
			change.Evidence = "changed " + strings.Join(execution.MutatedPaths, ", ")
		}
	}
	out = append(out, change)
	if targetlessDefect(shape) {
		criterion := ProofCriterion{
			Key:         "hypothesis",
			Requirement: "a concrete target and reproduced defect are established before the change",
			Status:      ProofPending,
		}
		if execution.Diagnosed {
			criterion.Status = ProofSatisfied
			targets := targetLabels(execution.DiagnosisTargets)
			criterion.Evidence = "defect reproduced with a failing observation"
			if len(targets) > 0 {
				criterion.Evidence += " on " + strings.Join(targets, ", ")
			}
		} else {
			criterion.Next = "name a specific file or symbol and reproduce the defect with a failing test or check before editing"
		}
		out = append(out, criterion)
	}
	for _, path := range shape.Mutation.Paths {
		criterion := ProofCriterion{
			Key:         "target_state:" + path,
			Requirement: path + " changed in the requested direction",
			Status:      ProofPending,
			Next:        "complete the requested change to " + path,
		}
		if containsString(execution.MutatedPaths, path) {
			criterion.Status = ProofSatisfied
			criterion.Next = ""
			criterion.Evidence = path + " was observed changed"
		}
		out = append(out, criterion)
	}
	required := requiredObservation(shape)
	class := agent.ObservationClass(required)
	if shape.BaselineRequired && required != "" && required != contract.ObservePerformance &&
		required.Rank() >= contract.ObserveBehavioral.Rank() {
		criterion := ProofCriterion{
			Key:         "baseline:" + string(required),
			Requirement: "the target was observed lacking the requested " + string(required) + " behavior before the change",
			Status:      ProofPending,
		}
		if execution.DiagnosedClassBeforeMutation(class) {
			criterion.Status = ProofSatisfied
			targets := targetLabels(execution.DiagnosisTargetsBeforeMutation(class))
			criterion.Evidence = "pre-change lack of " + string(required) + " behavior was observed"
			if len(targets) > 0 {
				criterion.Evidence += " on " + strings.Join(targets, ", ")
			}
		} else if execution.Mutated {
			criterion.Next = "the baseline was not observed before the change and cannot be reconstructed " +
				"after it; report the addition as unverified rather than claiming attribution"
		} else {
			criterion.Next = nextEvidenceFor(execution, "baseline:"+string(required))
		}
		out = append(out, criterion)
	}
	if shape.DiagnosisRequired && required != "" && required != contract.ObservePerformance &&
		required.Rank() >= contract.ObserveBehavioral.Rank() {
		criterion := ProofCriterion{
			Key:         "diagnosis:" + string(required),
			Requirement: "the stated defect was reproduced with a failing " + string(required) + " observation before the change",
			Status:      ProofPending,
		}
		if execution.DiagnosedClass(class) {
			criterion.Status = ProofSatisfied
			targets := targetLabels(execution.DiagnosisTargetsFor(class))
			criterion.Evidence = "defect reproduced on " + string(required) + " before the change"
			if len(targets) > 0 {
				criterion.Evidence += " on " + strings.Join(targets, ", ")
			}
		} else {
			criterion.Next = "reproduce the stated defect with a failing " + string(required) +
				" check on the target before changing it"
		}
		out = append(out, criterion)
	}
	return out
}

// layoutAcceptance lists the measured rendered proof each requested layout
// outcome needs after the change.
func layoutAcceptance(shape TaskShape, execution ExecutionState) []ProofCriterion {
	if len(shape.LayoutOutcomes) == 0 {
		return nil
	}
	passing := executionLayoutPassing(execution)
	baseline := executionLayoutBaseline(execution)
	out := make([]ProofCriterion, 0, len(shape.LayoutOutcomes))
	for _, outcome := range shape.LayoutOutcomes {
		criterion := ProofCriterion{
			Key:         "layout:" + string(outcome),
			Requirement: agent.LayoutOutcomeRequirement(outcome),
			Status:      ProofPending,
			Next:        layoutOutcomeNext(outcome),
		}
		if agent.LayoutOutcomeSatisfied(outcome, passing, baseline) {
			criterion.Status = ProofSatisfied
			criterion.Next = ""
			criterion.Evidence = layoutOutcomeEvidence(outcome, passing)
		}
		out = append(out, criterion)
	}
	return out
}

// acceptanceCriteria maps the inferred concrete acceptance conditions to the
// evidence that satisfies them. A satisfied criterion names the changed file
// that includes the value; a pending one names the exact artifact still
// missing, never asking the user to invent acceptance criteria.
func acceptanceCriteria(shape TaskShape, execution ExecutionState, evidence *EvidenceState) []ProofCriterion {
	var out []ProofCriterion
	for _, requirement := range shape.Acceptance {
		label := requirement.Describe()
		if label == "" {
			label = requirement.Value
		}
		criterion := ProofCriterion{
			Key:         "acceptance:" + string(requirement.Kind) + ":" + requirement.Value,
			Requirement: "the changed source includes the requested " + label,
			Status:      ProofPending,
			Next:        "include " + label + " in the changed source, then run a successful check",
		}
		if path, ok := observedAcceptanceValue(requirement, execution, evidence); ok {
			criterion.Status = ProofSatisfied
			criterion.Evidence = "changed " + path + " includes " + requirement.Value
			criterion.Next = ""
		} else if execution.Mutated {
			criterion.Next = "the observed change does not include " + label + "; add it to the changed source"
		}
		out = append(out, criterion)
	}
	return out
}

// observedAcceptanceValue finds recorded evidence that a changed source file
// contains the required value. It is a bounded projection from the evidence
// ledger; completion re-reads the changed files and remains the authority.
func observedAcceptanceValue(requirement contract.AcceptanceRequirement, execution ExecutionState, evidence *EvidenceState) (string, bool) {
	value := strings.TrimSpace(requirement.Value)
	if evidence == nil || value == "" {
		return "", false
	}
	mutated := make(map[string]bool, len(execution.MutatedPaths))
	for _, path := range execution.MutatedPaths {
		if cleaned := cleanPath(path); cleaned != "" {
			mutated[cleaned] = true
		}
	}
	for _, item := range evidence.Items {
		if item.Status != StatusKnown {
			continue
		}
		if !strings.Contains(item.Value, value) && !strings.Contains(item.Summary, value) {
			continue
		}
		if strings.HasPrefix(item.ID, "mutation:") {
			path := cleanPath(item.Source.Path)
			if path == "" {
				path = cleanPath(strings.TrimPrefix(item.ID, "mutation:"))
				path = cleanPath(strings.TrimPrefix(path, "journal:"))
			}
			if path == "" {
				return "the repository", true
			}
			return path, true
		}
		if strings.HasPrefix(item.ID, "file:") && execution.LastMutation >= 0 && item.Seq >= execution.LastMutation {
			path := cleanPath(item.Source.Path)
			if path == "" {
				path = cleanPath(strings.TrimPrefix(item.ID, "file:"))
			}
			if path != "" && mutated[path] {
				return path, true
			}
		}
	}
	return "", false
}

// executionAcceptance lists the execution condition of an execution objective.
func executionAcceptance(shape TaskShape, execution ExecutionState) []ProofCriterion {
	criterion := ProofCriterion{
		Key:         "execution_observed",
		Requirement: "the requested process reaches a successful terminal state",
		Status:      ProofPending,
		Next:        "run the requested process and observe its terminal state",
	}
	if shape.ExecutionMode == contract.ExecutionRuntime {
		criterion.Requirement = "the project runtime is observed ready and answers a check while alive"
		criterion.Next = "launch the project's entry point with verify, declare readiness, and run a passing check while it stays alive"
		if execution.RuntimeObserved {
			criterion.Status = ProofSatisfied
			criterion.Evidence = "a live runtime reached readiness and answered a check"
			criterion.Next = ""
		}
	} else if execution.Executed {
		criterion.Status = ProofSatisfied
		criterion.Evidence = "a process reached a successful terminal state"
		criterion.Next = ""
	}
	return []ProofCriterion{criterion}
}

// verificationCriterion maps one verification requirement to its current
// evidence and exact remaining proof.
func verificationCriterion(shape TaskShape, requirement contract.VerificationRequirement, execution ExecutionState, evidence *EvidenceState, anchor int, after string) ProofCriterion {
	observation := requirement.Observation
	check := requirement.EffectiveCheck()
	scope := ""
	if requirement.Kind == contract.VerifyScope {
		scope = requirement.Scope
	}
	key := "verification"
	tier := requirement.EffectiveTier()
	if tier != "" && tier != contract.TierInvariant {
		key = "verification:" + string(tier)
		if tier == contract.TierAdversarial && requirement.EffectiveAdversarial() != contract.AdversarialAny {
			key += ":" + string(requirement.EffectiveAdversarial())
		}
	} else {
		switch {
		case observation != "":
			key = "verification:" + string(observation)
		case check != contract.CheckAny:
			key = "verification:" + string(check)
		case scope != "":
			key = "verification:scope:" + scope
		}
	}
	criterion := ProofCriterion{
		Key:         key,
		Requirement: verificationRequirementLabel(requirement, after),
		Status:      ProofPending,
	}
	if observation == contract.ObservePerformance {
		criterion.Status = ProofUnmeasurable
		criterion.Evidence = "no capability measures timing or performance; report it as a limitation, not a passing check"
		criterion.Next = "state the timing or performance property as unmeasured; do not present motion or geometry as timing"
		return criterion
	}
	if record, ok := matchingVerification(execution, requirement, anchor); ok {
		criterion.Status = ProofSatisfied
		criterion.Evidence = describeVerificationRecord(record)
		return criterion
	}
	if evidenceText, ok := syntheticAdversarialRequirement(requirement, shape, execution); ok {
		criterion.Status = ProofSatisfied
		criterion.Evidence = evidenceText
		return criterion
	}
	next := nextVerificationEvidence(evidence, execution, key)
	if shape.Kind == contract.ObjectiveMutation && !execution.Mutated {
		next = "after the requested change, " + next
	}
	if execution.VerifiedAfterMutation || execution.VerifiedAfterExecution {
		criterion.Evidence = "a successful check followed the change but did not observe the requested " +
			verificationRequirementShort(requirement)
	}
	criterion.Next = next
	return criterion
}

// matchingVerification returns the first successful check after anchor that
// satisfies requirement. It mirrors the completion matcher's kind, scope,
// observation-class, and interaction-target rules so the briefing cannot call
// a criterion satisfied that completion would refuse.
func matchingVerification(execution ExecutionState, requirement contract.VerificationRequirement, anchor int) (VerificationRecord, bool) {
	if anchor < 0 {
		return VerificationRecord{}, false
	}
	for _, record := range execution.Verifications {
		if record.Position < anchor {
			continue
		}
		if !agent.CheckCovers(record.Check, requirement.EffectiveCheck()) {
			continue
		}
		if observation := requirement.Observation; observation != "" {
			if observation == contract.ObservePerformance {
				continue
			}
			if observation == contract.ObserveInteraction && !record.Target.ProvesInteraction() {
				continue
			}
			if !record.Class.SatisfiesObservation(observation) {
				continue
			}
		}
		if requirement.Kind == contract.VerifyScope && !scopeCovers(requirement.Scope, record.Scopes) {
			continue
		}
		if !record.SatisfiesTier(requirement.EffectiveTier(), requirement.EffectiveAdversarial()) {
			continue
		}
		return record, true
	}
	return VerificationRecord{}, false
}

// scopeCovers reports whether a check's recorded scopes cover required.
func scopeCovers(required string, scopes []string) bool {
	if required == "" || required == "*" {
		return true
	}
	required = strings.Trim(required, "/")
	for _, scope := range scopes {
		scope = strings.Trim(strings.TrimSpace(scope), "/")
		if scope == "*" || scope == required {
			return true
		}
		if scope != "" && strings.HasPrefix(required, scope+"/") {
			return true
		}
	}
	return false
}

// verificationRequirementLabel describes one requirement in evidence terms.
func verificationRequirementLabel(requirement contract.VerificationRequirement, after string) string {
	switch requirement.EffectiveTier() {
	case contract.TierTemporal:
		return "a bounded temporal observation settles " + after
	case contract.TierAdversarial:
		switch requirement.EffectiveAdversarial() {
		case contract.AdversarialSecrets:
			return "adversarial evidence that no secret leaked follows " + after
		case contract.AdversarialScope:
			return "adversarial evidence that no change escaped the requested scope follows " + after
		case contract.AdversarialTransaction:
			return "adversarial evidence that no mutation occurred outside a transaction follows " + after
		case contract.AdversarialNegative:
			return "a passed adversarial negative assertion follows " + after
		default:
			return "adversarial evidence follows " + after
		}
	}
	if observation := requirement.Observation; observation != "" {
		return "a passing " + string(observation) + " observation follows " + after
	}
	label := "a successful verification check follows " + after
	if check := requirement.EffectiveCheck(); check != contract.CheckAny {
		label = "a successful " + string(check) + " check follows " + after
	}
	if requirement.Kind == contract.VerifyScope && requirement.Scope != "" {
		label += " and covers " + requirement.Scope
	}
	return label
}

// verificationRequirementShort renders the property a passing check missed.
func verificationRequirementShort(requirement contract.VerificationRequirement) string {
	switch requirement.EffectiveTier() {
	case contract.TierTemporal:
		return "bounded temporal observation"
	case contract.TierAdversarial:
		switch requirement.EffectiveAdversarial() {
		case contract.AdversarialSecrets:
			return "adversarial check that no secret leaked"
		case contract.AdversarialScope:
			return "adversarial check that no change escaped the requested scope"
		case contract.AdversarialTransaction:
			return "adversarial check that no mutation occurred outside a transaction"
		case contract.AdversarialNegative:
			return "passed adversarial negative assertion"
		default:
			return "adversarial check"
		}
	}
	if observation := requirement.Observation; observation != "" {
		return string(observation) + " observation"
	}
	if check := requirement.EffectiveCheck(); check != contract.CheckAny {
		return string(check) + " check"
	}
	if requirement.Kind == contract.VerifyScope && requirement.Scope != "" {
		return "check covering " + requirement.Scope
	}
	return "verification"
}

// describeVerificationRecord names the observation that satisfied a criterion.
func describeVerificationRecord(record VerificationRecord) string {
	class := string(record.Class.EffectiveClass())
	description := class + " verification"
	if check := record.Check; check != "" && check != contract.CheckAny {
		description = string(check) + " " + description
	}
	if !record.Target.Empty() {
		description += " on " + record.Target.Label()
		if record.Target.Modality != "" {
			description += " (" + record.Target.Modality + ")"
		}
	}
	return description + " PASS"
}

// targetLabels extracts compact target labels from identity keys.
func targetLabels(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		parts := strings.Split(key, "\x00")
		label := strings.TrimSpace(key)
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			label = strings.TrimSpace(parts[2])
		}
		if label == "" {
			continue
		}
		out = appendUnique(out, label)
	}
	sort.Strings(out)
	return out
}

// pendingBrowserInteraction names the last dispatched browser interaction
// that has not been followed by a passing assertion, or "".
//
// A dispatched act only proves input was sent. Remembering it lets the next
// runtime state name the exact assertion still owed instead of repeating the
// generic browser workflow after the model has already acted.
func pendingBrowserInteraction(evidence *EvidenceState) string {
	if evidence == nil {
		return ""
	}
	items := append([]EvidenceItem(nil), evidence.Items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Seq < items[j].Seq })
	pending := ""
	for _, item := range items {
		if !strings.HasPrefix(item.ID, "browser:") {
			continue
		}
		switch {
		case strings.HasPrefix(item.ID, "browser:act:"):
			rest := strings.TrimPrefix(item.ID, "browser:act:")
			action, selector, ok := strings.Cut(rest, ":")
			if !ok {
				action, selector = "act", rest
			}
			pending = strings.TrimSpace(action + " " + selector)
		case strings.HasPrefix(item.ID, "browser:assert:"):
			// Failed assertions are recorded as tool errors, not browser
			// evidence items. A stored assertion is a passing one and consumes
			// the dispatched transition, matching the live tool's state.
			pending = ""
		case strings.HasPrefix(item.ID, "browser:open"), strings.HasPrefix(item.ID, "browser:close"):
			pending = ""
		}
	}
	return pending
}

// nextVerificationEvidence renders the next proof for a missing verification
// requirement, naming the pending browser assertion when one exists.
//
// It also reads the observed browser state: a page already opened after the
// last change has the URL right there, so the model is told to act on the
// control and assert rather than repeating open or restarting a server.
func nextVerificationEvidence(evidence *EvidenceState, execution ExecutionState, key string) string {
	if pending := pendingBrowserInteraction(evidence); pending != "" {
		return "call browser_live assert on the state changed by " + pending +
			" now; a dispatched act is not verification, and no other observation substitutes for the assert"
	}
	if key == "verification:"+string(contract.ObserveInteraction) {
		if url := openBrowserURLAfter(evidence, execution.LastMutation); url != "" {
			return "the page is already open at " + url +
				"; do not call browser_live open again or start another server. " +
				"Call browser_live act on a control (click, or press then release for a hold control), " +
				"observe the resulting state, then browser_live assert the expected transition. " +
				"If browser_live cannot complete the interaction, declare a deterministic verify script check " +
				"with kind=script, assertion=interaction, and a command that exits non-zero unless the state transition holds"
		}
	}
	return nextEvidenceFor(execution, key)
}

// openBrowserURLAfter names the document a live browser session has open when
// its open/observe evidence is newer than the last observed change. A page
// opened before the change may serve the old code, so it does not count.
func openBrowserURLAfter(evidence *EvidenceState, afterSeq int) string {
	if evidence == nil {
		return ""
	}
	items := append([]EvidenceItem(nil), evidence.Items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Seq < items[j].Seq })
	url := ""
	seq := -1
	for _, item := range items {
		if item.Status != StatusKnown || !strings.HasPrefix(item.ID, "browser:") {
			continue
		}
		rest := strings.TrimPrefix(item.ID, "browser:")
		switch {
		case strings.HasPrefix(rest, "close"):
			url, seq = "", -1
		case strings.HasPrefix(rest, "open:"):
			url, seq = strings.TrimPrefix(rest, "open:"), item.Seq
		case strings.HasPrefix(rest, "observe:"):
			url, seq = strings.TrimPrefix(rest, "observe:"), item.Seq
		}
	}
	if seq <= afterSeq {
		return ""
	}
	return url
}
