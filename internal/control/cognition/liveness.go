package cognition

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
)

// Trajectory liveness bounds.
//
// These are semantic, model-independent bounds derived from observed tool
// outcomes. They are deliberately separate from turn/token/tool budgets:
// a trajectory can spend many turns productively, while a loop needs only a
// few attempts to become evident.
const (
	// MaxRepeatedStrategyFailures is how many failed attempts of the same
	// normalized strategy (or an oscillation cycle) are allowed without
	// meaningful progress before the control plane confirms a loop. Two prior
	// failures remain recoverable; the third is a confirmed pattern.
	MaxRepeatedStrategyFailures = 3
	// livenessSuspiciousNoProgress is the no-progress count that turns on
	// bounded runtime feedback before a stop is confirmed.
	livenessSuspiciousNoProgress = 3
	// livenessHistory bounds the strategy/failure window kept in memory.
	livenessHistory = 8
	// livenessMutationWindow bounds remembered mutation fingerprints used to
	// distinguish a new change from an identical repeated mutation.
	livenessMutationWindow = 64
)

var (
	// unstableHostPortPattern normalizes a port after a loopback or explicit
	// URL host so different attempt ports share one semantic strategy.
	unstableHostPortPattern = regexp.MustCompile(`(?i)(https?://[^\s/:]+|localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):[0-9]{1,5}`)
	// volatileEnvPattern normalizes values of environment variables that name
	// a runtime endpoint or ephemeral secret/port.
	volatileEnvPattern = regexp.MustCompile(`(?i)\b([a-z_][a-z0-9_]*(?:port|host|addr|url|token|nonce|temp|tmp)[a-z0-9_]*)=[^\s]+`)
)

// strategyIdentity is one normalized action strategy.
type strategyIdentity struct {
	key     string
	display string
}

// livenessAttempt is one observed failed attempt in the bounded window.
type livenessAttempt struct {
	strategy string
	class    string
}

// livenessFailureMemory remembers the failure class of one strategy so a
// repeated invocation refused before execution is still classified by the
// failure it repeated.
type livenessFailureMemory struct {
	class         string
	environmental bool
}

// livenessTracker derives trajectory liveness from completed turns.
//
// It observes the same structured outcomes the evidence ledger and failure
// state already consume. It stores only bounded normalized fingerprints and
// counters, never model prose, provider identity, or raw transcript.
type livenessTracker struct {
	initialized bool
	observed    bool

	lastProgressTurn int
	noProgress       int
	strategyStreak   int
	failureStreak    int

	lastStrategy        string
	lastStrategyDisplay string
	lastFailureClass    string
	lastTurnProgress    bool

	hasFailureSinceProgress bool
	recentFailures          []livenessAttempt
	recentTurnStrategies    []string

	repeatedStrategy    bool
	repeatedFailure     bool
	oscillatingFailures bool
	oscillatingTurns    bool

	mutationDigests   map[string]struct{}
	failureByStrategy map[string]livenessFailureMemory
}

// seed initializes the tracker from the projection baseline. Turns already
// present on the first projection are context re-establishment, not a new
// trajectory, matching the existing progress tracker.
func (t *livenessTracker) seed(turns int) {
	t.initialized = true
	t.lastProgressTurn = turns
	t.mutationDigests = map[string]struct{}{}
	t.failureByStrategy = map[string]livenessFailureMemory{}
}

// observe folds the newly completed turns into the liveness state.
func (t *livenessTracker) observe(shape TaskShape, completed []agent.Turn, startTurn, novel int, boundaryChanged bool, stage Stage, latestTurn int) {
	if t == nil || !t.initialized {
		return
	}
	for offset, turn := range completed {
		absolute := startTurn + offset + 1
		turnNovel := 0
		if startTurn+offset == latestTurn {
			turnNovel = novel
		}
		t.observeTurn(shape, turn, absolute, turnNovel, boundaryChanged && startTurn+offset == latestTurn, stage)
	}
}

func (t *livenessTracker) observeTurn(shape TaskShape, turn agent.Turn, turnNumber, novel int, boundaryChanged bool, stage Stage) {
	t.observed = true
	if isInvocationCorrectionTurn(turn) {
		// Request-level argument correction is not a failed strategy turn and
		// must not advance the liveness breaker.
		return
	}
	progress := false
	nonErrorOutcome := false
	for _, outcome := range turn.Results {
		if outcome.Refused() {
			continue
		}
		if !outcome.Result.IsError {
			nonErrorOutcome = true
		}
		if t.outcomeProgress(shape, outcome, stage) {
			progress = true
		}
	}
	if boundaryChanged {
		progress = true
	}
	if !progress && novel > 0 && nonErrorOutcome {
		// New repository evidence only counts as progress when a capability
		// actually observed something; a diagnostic on a failed action is
		// handled by the failure classifier, not by resetting suspicion.
		progress = true
	}

	// A turn can contain both real progress (an edit) and a failed check. The
	// progress resets the prior streak, then the failure is still recorded as
	// the first attempt of the new window.
	if progress {
		t.resetProgress(turnNumber)
	} else {
		t.noProgress++
	}

	turnKeys := make([]string, 0, len(turn.Results))
	for _, outcome := range turn.Results {
		if key := t.recordFailure(outcome); key != "" {
			turnKeys = append(turnKeys, key)
		} else if !outcome.Result.IsError && !outcome.Refused() && outcome.ToolName != agent.AnswerPlanToolName {
			if key := strategyOf(outcome).key; key != "" {
				turnKeys = append(turnKeys, key)
			}
		}
	}
	if progress {
		// Progress cleared the window above; keep only failures from this turn.
		t.appendTurnStrategy(turnKeys, true)
	} else {
		t.appendTurnStrategy(turnKeys, false)
	}
	t.recomputeSignals()
	t.lastTurnProgress = progress
}

func (t *livenessTracker) resetProgress(turnNumber int) {
	t.lastProgressTurn = turnNumber
	t.noProgress = 0
	t.strategyStreak = 0
	t.failureStreak = 0
	t.lastStrategy = ""
	t.lastStrategyDisplay = ""
	t.lastFailureClass = ""
	t.hasFailureSinceProgress = false
	t.recentFailures = nil
	t.recentTurnStrategies = nil
	t.repeatedStrategy = false
	t.repeatedFailure = false
	t.oscillatingFailures = false
	t.oscillatingTurns = false
}

// outcomeProgress reports whether one outcome changed the task boundary in a
// way that justifies continuing. A failed command or check never counts, even
// when its process exited with a status; an identical repeated mutation also
// does not count as new work.
func (t *livenessTracker) outcomeProgress(shape TaskShape, outcome agent.ToolOutcome, stage Stage) bool {
	if outcome.Refused() || outcome.Result.IsError {
		return false
	}
	if outcome.Result.Exhausted != nil {
		return false
	}
	if outcome.ToolName == agent.AnswerPlanToolName {
		return false
	}
	if outcome.Result.Verifies {
		return true
	}
	if outcome.Result.Mutates || (outcome.Authorization != nil && outcome.Authorization.Mutates) {
		return t.recordMutation(outcome)
	}
	if browserInteractionProgress(outcome) {
		return true
	}
	if outcome.Result.Executes && outcome.Result.Finished && stage != StageVerify {
		// A pure read-only inspection in a mutation objective is an
		// observation: novelty decides progress, never the process exit. Any
		// other finished execution stays conservative progress because the
		// runtime cannot prove an opaque process left the workspace unchanged.
		if shape.Kind == contract.ObjectiveMutation && outcome.Result.Observation {
			return false
		}
		return true
	}
	return false
}

// recordMutation records a mutation fingerprint and reports whether it is new.
// Repeating the exact same write/edit with the same content is a no-op, not
// fresh work, even when the tool still reports Mutates.
func (t *livenessTracker) recordMutation(outcome agent.ToolOutcome) bool {
	if t.mutationDigests == nil {
		t.mutationDigests = map[string]struct{}{}
	}
	details := detailsMap(outcome.Result.Details)
	path := cleanPath(detailString(details, "path"))
	paths := append([]string(nil), outcome.Result.AffectedPaths...)
	if path == "" && len(paths) > 0 {
		path = cleanPath(paths[0])
	}
	diff := detailString(details, "diff")
	if diff == "" {
		diff = outcome.Result.Text
	}
	identity := outcome.ToolName + "\x00" + path + "\x00" + strings.Join(paths, ",") + "\x00" + digest(diff)
	if _, seen := t.mutationDigests[identity]; seen {
		return false
	}
	if len(t.mutationDigests) >= livenessMutationWindow {
		// Bound memory deterministically; the window is far larger than the
		// liveness suspicion window.
		clear(t.mutationDigests)
	}
	t.mutationDigests[identity] = struct{}{}
	return true
}

// recordFailure classifies one outcome as a liveness failure attempt, updates
// the bounded failure window, and returns the normalized strategy key when the
// outcome was a failure. Control refusals, answer-plan protocol refusals, and
// provider/capability outages are not model-loop attempts; they use their own
// authority and failure paths.
func (t *livenessTracker) recordFailure(outcome agent.ToolOutcome) string {
	attempt, ok := t.failureAttempt(outcome)
	if !ok {
		return ""
	}
	t.hasFailureSinceProgress = true
	t.recentFailures = appendBoundedAttempt(t.recentFailures, attempt, livenessHistory)
	if t.lastStrategy == attempt.strategy {
		t.strategyStreak++
	} else {
		t.lastStrategy = attempt.strategy
		t.strategyStreak = 1
	}
	if t.lastStrategy == attempt.strategy && t.lastFailureClass == attempt.class {
		t.failureStreak++
	} else {
		t.failureStreak = 1
	}
	t.lastFailureClass = attempt.class
	if identity, ok := strategyDisplayForFailure(outcome); ok {
		t.lastStrategyDisplay = identity
	}
	return attempt.strategy
}

func (t *livenessTracker) failureAttempt(outcome agent.ToolOutcome) (livenessAttempt, bool) {
	if outcome.Result.Exhausted != nil {
		return livenessAttempt{}, false
	}
	if outcome.Refused() {
		if !outcome.Result.FailureRejected {
			return livenessAttempt{}, false
		}
		id := strategyOf(outcome)
		memory, ok := t.failureByStrategy[id.key]
		if !ok || memory.environmental || memory.class == "" {
			return livenessAttempt{}, false
		}
		if isControlFeedbackClass(memory.class) {
			return livenessAttempt{}, false
		}
		return livenessAttempt{strategy: id.key, class: memory.class}, true
	}
	if !outcome.Result.IsError {
		return livenessAttempt{}, false
	}
	class, _, external, _ := failureDetails(outcome)
	classText := string(class)
	if classText == "" {
		classText = "unclassified"
	}
	id := strategyOf(outcome)
	if t.failureByStrategy == nil {
		t.failureByStrategy = map[string]livenessFailureMemory{}
	}
	environmental := livenessEnvironmental(class, external, outcome)
	if len(t.failureByStrategy) >= livenessMutationWindow {
		clear(t.failureByStrategy)
	}
	t.failureByStrategy[id.key] = livenessFailureMemory{class: classText, environmental: environmental}
	if environmental || isControlFeedbackClass(classText) {
		return livenessAttempt{}, false
	}
	return livenessAttempt{strategy: id.key, class: classText}, true
}

func (t *livenessTracker) appendTurnStrategy(keys []string, progress bool) {
	if progress {
		t.recentTurnStrategies = nil
		return
	}
	if len(keys) == 0 {
		return
	}
	// One representative strategy per turn keeps oscillation detection bounded
	// to turn-level state transitions rather than tool-call count.
	t.recentTurnStrategies = appendBoundedString(t.recentTurnStrategies, keys[len(keys)-1], livenessHistory)
}

func (t *livenessTracker) recomputeSignals() {
	failureKeys := make([]string, len(t.recentFailures))
	for i, attempt := range t.recentFailures {
		failureKeys[i] = attempt.strategy
	}
	classes := make([]string, len(t.recentFailures))
	for i, attempt := range t.recentFailures {
		classes[i] = attempt.strategy + "\x00" + attempt.class
	}
	t.repeatedStrategy = t.strategyStreak >= 2 ||
		hasRepeatedKey(failureKeys) || hasRepeatedKey(t.recentTurnStrategies)
	t.repeatedFailure = t.failureStreak >= 2 ||
		hasRepeatedKey(classes)
	t.oscillatingFailures = isOscillatingKeys(failureKeys)
	t.oscillatingTurns = isOscillatingKeys(t.recentTurnStrategies)
}

// confirmedFailureLoop reports whether the failure-backed trajectory has
// crossed the confirmed-loop boundary.
func (t *livenessTracker) confirmedFailureLoop() bool {
	if !t.hasFailureSinceProgress {
		return false
	}
	if t.oscillatingFailures && len(t.recentFailures) >= 4 {
		return true
	}
	if t.strategyStreak >= MaxRepeatedStrategyFailures && t.failureStreak >= 2 {
		return true
	}
	return t.noProgress >= MaxConsecutiveNoProgress
}

func (t *livenessTracker) suspicious() bool {
	if t.repeatedStrategy || t.repeatedFailure || t.oscillatingFailures || t.oscillatingTurns {
		return true
	}
	candidate := make([]string, len(t.recentFailures))
	for i, attempt := range t.recentFailures {
		candidate[i] = attempt.strategy
	}
	if isOscillationCandidate(candidate) {
		return true
	}
	if t.noProgress >= livenessSuspiciousNoProgress && t.hasFailureSinceProgress {
		return true
	}
	return false
}

func (t *livenessTracker) status() agent.TrajectoryStatus {
	if t.confirmedFailureLoop() {
		return agent.TrajectoryConfirmedLoop
	}
	if t.suspicious() {
		return agent.TrajectorySuspicious
	}
	return agent.TrajectoryNormal
}

func (t *livenessTracker) snapshot(status agent.TrajectoryStatus) *agent.TrajectoryLiveness {
	meaningful := t.lastTurnProgress
	if !t.observed {
		meaningful = true
	}
	return &agent.TrajectoryLiveness{
		Status:             status,
		RepeatedStrategy:   t.repeatedStrategy,
		RepeatedFailure:    t.repeatedFailure,
		Oscillating:        t.oscillatingFailures || t.oscillatingTurns,
		MeaningfulProgress: meaningful,
		Attempts:           t.noProgress,
		LastProgressTurn:   t.lastProgressTurn,
		Strategy:           bound(t.lastStrategyDisplay, 120),
		FailureClass:       bound(t.lastFailureClass, 80),
	}
}

func (t *livenessTracker) repeatedLabel() string {
	switch {
	case t.oscillatingFailures || t.oscillatingTurns:
		return "oscillating strategy"
	case t.repeatedStrategy:
		return "repeated strategy"
	default:
		return "repeated failure"
	}
}

func (t *livenessTracker) stopReason() agent.LivenessStopReason {
	if t.repeatedStrategy || t.repeatedFailure || t.oscillatingFailures {
		return agent.LivenessStopModelLoop
	}
	return agent.LivenessStopNoProgress
}

// livenessEnvironmental reports whether a failure belongs to an external or
// infrastructure outage that has its own capability/provider classification.
// Such failures must never be relabelled as a model loop.
func livenessEnvironmental(class knowledge.FailureClass, external bool, outcome agent.ToolOutcome) bool {
	if external || strings.TrimSpace(contract.ProviderFailureReason(outcome.Result.Text)) != "" {
		return true
	}
	switch class {
	case knowledge.FailureTimeout,
		knowledge.FailureUnavailable,
		knowledge.FailureRateLimited,
		knowledge.FailureTransport,
		knowledge.FailureAuthentication,
		knowledge.FailureNotConfigured,
		knowledge.FailureProtocol,
		knowledge.FailureToolError,
		knowledge.FailureUnknownCapability,
		knowledge.FailureExecutionFailed,
		knowledge.FailureMalformedResponse,
		knowledge.FailureResponseLimit,
		knowledge.FailureEmptyResult,
		knowledge.FailurePartialResult,
		knowledge.FailureStaleEvidence,
		knowledge.FailureMutationDenied:
		return true
	}
	return false
}

func isControlFeedbackClass(class string) bool {
	if isVerificationFailureClass(knowledge.FailureClass(class)) {
		return false
	}
	switch class {
	case agent.ToolFailureAnswerPlan,
		agent.ToolFailureCorrectionBudget,
		agent.ToolFailureCapabilityUnavailable,
		agent.ToolFailureAuthorization,
		agent.ToolFailureGuarded,
		agent.ToolFailureOutsideWorkspace,
		agent.ToolFailureCancelled,
		string(knowledge.FailureAuthorityDenied),
		string(knowledge.FailureBudgetExhausted):
		return true
	}
	return false
}

func appendBoundedAttempt(items []livenessAttempt, item livenessAttempt, limit int) []livenessAttempt {
	items = append(items, item)
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	return items
}

func appendBoundedString(items []string, item string, limit int) []string {
	items = append(items, item)
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	return items
}

func hasRepeatedKey(keys []string) bool {
	counts := map[string]int{}
	for _, key := range keys {
		if key == "" {
			continue
		}
		counts[key]++
		if counts[key] >= 2 {
			return true
		}
	}
	return false
}

// isOscillationCandidate reports the first half of an A/B/A pattern.
func isOscillationCandidate(keys []string) bool {
	if len(keys) < 3 {
		return false
	}
	n := len(keys)
	return keys[n-1] != "" && keys[n-3] == keys[n-1] && keys[n-3] != keys[n-2]
}

// isOscillatingKeys reports a confirmed bounded oscillation: A/B/A/B or
// A/B/C/A/B/C over the recent window.
func isOscillatingKeys(keys []string) bool {
	n := len(keys)
	if n >= 4 && keys[n-4] == keys[n-2] && keys[n-3] == keys[n-1] && keys[n-4] != keys[n-3] &&
		keys[n-4] != "" && keys[n-3] != "" {
		return true
	}
	if n >= 6 &&
		keys[n-6] == keys[n-3] && keys[n-5] == keys[n-2] && keys[n-4] == keys[n-1] &&
		(keys[n-6] != keys[n-5] || keys[n-5] != keys[n-4]) &&
		keys[n-6] != "" && keys[n-5] != "" && keys[n-4] != "" {
		return true
	}
	return false
}

// strategyOf normalizes one tool outcome into a model-independent semantic
// strategy identity. It uses structured fields (tool, operation, path, target,
// normalized command shape) and never model/provider identity or prose.
func strategyOf(outcome agent.ToolOutcome) strategyIdentity {
	tool := strings.TrimSpace(outcome.ToolName)
	args := outcome.Args
	if args == nil {
		args = map[string]any{}
	}
	details := detailsMap(outcome.Result.Details)
	intent := strings.ToLower(strings.TrimSpace(firstNonEmpty(
		argString(args, "op"),
		argString(args, "operation"),
		argString(args, "action"),
		argString(args, "mode"),
		argString(args, "view"),
		argString(args, "kind"),
		detailString(details, "operation"),
	)))

	switch tool {
	case "bash", "check", "verify", "wait":
		command := firstNonEmpty(
			argString(args, "command"),
			detailString(details, "command"),
		)
		if command == "" && outcome.Result.Verification != nil {
			command = outcome.Result.Verification.Command
		}
		if command == "" && outcome.Result.Diagnosis != nil {
			command = outcome.Result.Diagnosis.Command
		}
		if command == "" {
			command = stableArgsText(args)
		}
		return commandStrategy(tool, intent, command)
	case "browser_live":
		operation := firstNonEmpty(intent, detailString(details, "operation"))
		selector := firstNonEmpty(argString(args, "selector"), detailString(details, "selector"))
		action := firstNonEmpty(argString(args, "action"), detailString(details, "action"))
		kind := firstNonEmpty(argString(args, "kind"), detailString(details, "kind"))
		url := normalizeVolatileText(firstNonEmpty(argString(args, "url"), detailString(details, "url")))
		key := strings.Join([]string{tool, operation, action, selector, kind, url}, "|")
		display := tool
		if operation != "" {
			display += " " + operation
		}
		if selector != "" {
			display += " " + selector
		} else if url != "" {
			display += " " + url
		} else if action != "" {
			display += " " + action
		}
		return strategyIdentity{key: digest(key), display: bound(display, 120)}
	case "task":
		prompt := strings.ToLower(strings.Join(strings.Fields(argString(args, "prompt")), " "))
		if prompt == "" {
			prompt = strings.ToLower(strings.Join(strings.Fields(argString(args, "task")), " "))
		}
		key := tool + "|prompt|" + prompt
		display := tool
		if prompt != "" {
			display += " " + bound(prompt, 90)
		}
		return strategyIdentity{key: digest(key), display: bound(display, 120)}
	case "read", "edit", "write", "delete", "ls", "glob", "grep", "symbols", "graph", "refs", "structure":
		return fileStrategy(tool, intent, args, details)
	}

	target := agent.CallTarget(tool, args)
	if target == tool {
		target = stableArgsText(args)
	} else {
		target = strings.Replace(target, "\x00", "=", 1)
	}
	target = normalizeVolatileText(target)
	key := tool + "|" + intent + "|" + target
	display := tool
	if intent != "" {
		display += ":" + intent
	}
	if target != "" {
		display += " " + bound(target, 90)
	}
	return strategyIdentity{key: digest(key), display: bound(display, 120)}
}

func fileStrategy(tool, intent string, args, details map[string]any) strategyIdentity {
	path := cleanPath(firstNonEmpty(
		argString(args, "path"),
		argString(args, "file"),
		argString(args, "file_path"),
		argString(args, "root"),
		detailString(details, "path"),
	))
	sub := ""
	switch tool {
	case "grep", "glob":
		sub = firstNonEmpty(argString(args, "pattern"), detailString(details, "pattern"))
	case "symbols":
		sub = firstNonEmpty(argString(args, "symbol"), argString(args, "package"), argString(args, "query"), argString(args, "name"))
	case "graph":
		sub = firstNonEmpty(argString(args, "package"), argString(args, "module"))
	case "refs":
		sub = firstNonEmpty(argString(args, "symbol"), argString(args, "name"), argString(args, "query"))
	case "structure":
		sub = firstNonEmpty(argString(args, "path"), argString(args, "view"), detailString(details, "view"))
	}
	key := strings.Join([]string{tool, intent, path, normalizeVolatileText(sub)}, "|")
	display := tool
	if intent != "" {
		display += " " + intent
	}
	if path != "" {
		display += " " + path
	}
	if sub != "" {
		display += " " + bound(sub, 60)
	}
	return strategyIdentity{key: digest(key), display: bound(display, 120)}
}

func strategyDisplayForFailure(outcome agent.ToolOutcome) (string, bool) {
	identity := strategyOf(outcome)
	if identity.display == "" {
		return "", false
	}
	return identity.display, true
}

func commandStrategy(tool, intent, command string) strategyIdentity {
	normalized := normalizeCommandStrategy(command)
	family := commandFamily(normalized)
	keyPart := normalized
	displayPart := bound(normalized, 90)
	if family != "" {
		target := commandTarget(normalized, family)
		keyPart = family
		displayPart = family
		if target != "" {
			keyPart += ":" + target
			displayPart += " " + target
		}
	}
	key := tool + "|" + intent + "|" + keyPart
	display := tool
	if intent != "" {
		display += ":" + intent
	}
	if displayPart != "" {
		display += " " + displayPart
	}
	return strategyIdentity{key: digest(key), display: bound(display, 120)}
}

// normalizeCommandStrategy folds superficial command variation (whitespace,
// loopback ports, explicit port flags, volatile endpoint environment values)
// into one deterministic shape. It preserves command structure and named
// targets so distinct legitimate strategies remain distinct.
func normalizeCommandStrategy(command string) string {
	text := normalizeVolatileText(command)
	tokens := strings.Fields(text)
	for i, token := range tokens {
		clean := strings.Trim(token, `"';,`)
		if replacement, ok := explicitPortFlag(token); ok {
			tokens[i] = replacement
			continue
		}
		if isStandalonePort(clean) {
			tokens[i] = strings.Replace(token, clean, "<port>", 1)
			continue
		}
		if i > 0 && isPortFlag(strings.ToLower(tokens[i-1])) && isPortNumber(clean) {
			tokens[i] = strings.Replace(token, clean, "<port>", 1)
		}
	}
	return strings.Join(tokens, " ")
}

func normalizeVolatileText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 2048 {
		text = text[:2048]
	}
	text = unstableHostPortPattern.ReplaceAllString(text, "${1}:<port>")
	text = volatileEnvPattern.ReplaceAllString(text, "${1}=<value>")
	return text
}

func explicitPortFlag(token string) (string, bool) {
	index := strings.IndexByte(token, '=')
	if index <= 0 {
		return "", false
	}
	flag := strings.ToLower(token[:index])
	if !isPortFlag(flag) {
		return "", false
	}
	value := strings.Trim(token[index+1:], `"';,`)
	if !isPortNumber(value) {
		return "", false
	}
	return token[:index] + "=<port>", true
}

func isPortFlag(flag string) bool {
	switch strings.TrimSpace(strings.ToLower(flag)) {
	case "--port", "-p", "--listen", "--listen-port", "-l", "--address", "--host":
		return true
	}
	return false
}

func isPortNumber(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 5 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(value)
	return err == nil && number >= 1 && number <= 65535
}

func isStandalonePort(value string) bool {
	if value == "" || len(value) < 4 || len(value) > 5 {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(value)
	return err == nil && number >= 1024 && number <= 65535
}

// commandFamily recognizes common generic command intents. It is a small,
// deterministic vocabulary of shell intent, independent of provider/model.
func commandFamily(normalized string) string {
	lower := " " + strings.ToLower(normalized) + " "
	has := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(lower, phrase) {
				return true
			}
		}
		return false
	}
	switch {
	case has(" go test", " go vet", " npm test", " npm run test", " pnpm test", " pnpm run test",
		" yarn test", " pytest", " vitest", " jest", " cargo test", " make test"):
		return "test"
	case has(" go build", " cargo build", " npm run build", " pnpm build", " yarn build",
		" make build", " npm install", " npm ci", " pnpm install", " yarn install",
		" pip install", " go mod download"):
		return "build"
	case has(" http.server", " serve ", " vite ", " uvicorn ", " gunicorn ", " flask run",
		" rails server", " php -s", " next dev", " npm run dev", " npm start", " pnpm dev",
		" yarn dev", " listen", " --port", " --listen", " start server", " server.js"):
		return "serve"
	case strings.Contains(lower, "<port>") &&
		has(" server", " dev ", " start ", " serve", " node ", " python", " listen"):
		return "serve"
	}
	return ""
}

func commandTarget(normalized, family string) string {
	switch family {
	case "test", "build", "serve":
	default:
		return ""
	}
	tokens := strings.Fields(strings.ToLower(normalized))
	var targets []string
	for i, token := range tokens {
		if i == 0 || strings.HasPrefix(token, "-") || token == "--" {
			continue
		}
		token = strings.Trim(token, `"';,`)
		if token == "" || token == "." || token == "./" || token == "..." || token == "./..." ||
			strings.Contains(token, "<port>") || token == "<port>" {
			continue
		}
		if family == "serve" && !strings.ContainsAny(token, `/\`) {
			// A server script filename or subcommand is program detail, not a
			// target; different server commands for the same project share one
			// serve strategy. Keep only explicit path targets.
			continue
		}
		if looksLikeCommandTarget(token) {
			targets = append(targets, token)
		}
	}
	if len(targets) == 0 {
		return ""
	}
	sort.Strings(targets)
	return bound(strings.Join(uniqueStrings(targets), ","), 80)
}

func looksLikeCommandTarget(token string) bool {
	if strings.ContainsAny(token, `/\`) {
		return true
	}
	for _, suffix := range []string{
		".go", ".js", ".jsx", ".ts", ".tsx", ".css", ".html", ".json",
		".mod", ".sum", ".py", ".rs", ".java", ".rb", ".php",
	} {
		if strings.HasSuffix(token, suffix) {
			return true
		}
	}
	return false
}

// stableArgsText renders structured arguments deterministically without map
// iteration order. It is used only when a tool has no command/path target.
func stableArgsText(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var parts []string
	for _, key := range keys {
		parts = append(parts, key+"="+stableValueText(args[key]))
	}
	return bound(strings.Join(parts, " "), 1024)
}

func stableValueText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case []string:
		return strings.Join(typed, ",")
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, stableValueText(item))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]any:
		return "{" + stableArgsText(typed) + "}"
	default:
		return fmt.Sprint(typed)
	}
}

// livenessGuidance prepends one concise warning while the trajectory is only
// SUSPICIOUS. The model keeps the offered surface; the feedback only asks for
// a strategy change or a truthful blocker report.
func appendLivenessGuidance(suff *Sufficiency, tracker *livenessTracker) {
	if suff == nil || tracker == nil || suff.State == Blocked || suff.Stage == StageBlocked {
		return
	}
	detail := fmt.Sprintf(
		"the trajectory repeated a %s for %d attempt(s) without meaningful progress",
		tracker.repeatedLabel(), tracker.noProgress)
	if tracker.lastStrategyDisplay != "" {
		detail += " (" + bound(tracker.lastStrategyDisplay, 100) + ")"
	}
	if tracker.lastFailureClass != "" {
		detail += " failing with " + bound(tracker.lastFailureClass, 60)
	}
	suff.Reasons = append(suff.Reasons, detail)
	suff.Next = append([]string{
		"change strategy or report the specific blocker; do not repeat the same failing approach",
	}, suff.Next...)
}

// livenessConclusion builds the durable semantic outcome for a confirmed loop.
func livenessConclusion(shape TaskShape, tracker *livenessTracker, suff *Sufficiency, execution ExecutionState, stop agent.LivenessStopReason) *agent.RunConclusion {
	completed := observedRunProgressSummary(shape, suff, execution)
	blocked := "The trajectory made no meaningful task progress."
	if stop == agent.LivenessStopModelLoop {
		blocked = fmt.Sprintf("The trajectory repeated a %s for %d attempt(s) without meaningful progress.",
			tracker.repeatedLabel(), maxInt(tracker.noProgress, tracker.strategyStreak))
	} else if tracker.noProgress > 0 {
		blocked = fmt.Sprintf("The trajectory made no meaningful progress across %d consecutive attempt(s).", tracker.noProgress)
	}
	if tracker.lastStrategyDisplay != "" {
		blocked += " Repeated strategy: " + bound(tracker.lastStrategyDisplay, 120) + "."
	}
	if tracker.lastFailureClass != "" {
		blocked += " Repeated failure: " + bound(tracker.lastFailureClass, 60) + "."
	}
	next := "Change strategy or report the specific blocker; do not repeat the failing approach."
	if len(suff.Missing) > 0 {
		next += " Missing evidence: " + bound(strings.Join(uniqueStrings(suff.Missing), ", "), 160) + "."
	}
	next += " The task remains resumable."
	summary := completed + " Blocked: " + blocked + " Next: " + next
	reason := agent.ConclusionProgressStalled
	if stop == agent.LivenessStopModelLoop {
		reason = agent.ConclusionModelLoop
	}
	return &agent.RunConclusion{
		Status:  agent.ConclusionUnresolved,
		Reason:  reason,
		Summary: bound(summary, 720),
	}
}

// resolveLiveness applies the graduated liveness verdict to the projection.
//
// It runs after the existing stage-specific windows so a verification wait,
// failed-action block, capability failure, or baseline limitation keeps its
// own truthful classification. Liveness only owns the stop when the trajectory
// itself is confirmed non-progressing through repeated failure strategies.
func (p *Projector) resolveLiveness(shape TaskShape, suff *Sufficiency, execution ExecutionState) *agent.TrajectoryLiveness {
	if p == nil || !p.liveness.initialized {
		return nil
	}
	tracker := &p.liveness
	status := tracker.status()
	snapshot := tracker.snapshot(status)

	if tracker.confirmedFailureLoop() && livenessCanOwnStop(*suff, execution) {
		stop := tracker.stopReason()
		suff.State = Blocked
		suff.Stage = StageBlocked
		suff.Kind = BlockProgressStalled
		detail := fmt.Sprintf(
			"the trajectory %s for %d attempt(s) without meaningful progress for %d consecutive turn(s)",
			tracker.repeatedLabel(), maxInt(tracker.noProgress, tracker.strategyStreak), tracker.noProgress)
		if tracker.lastStrategyDisplay != "" {
			detail += " (" + bound(tracker.lastStrategyDisplay, 100) + ")"
		}
		if tracker.lastFailureClass != "" {
			detail += " failing with " + bound(tracker.lastFailureClass, 60)
		}
		suff.Reasons = append(suff.Reasons, detail)
		suff.Next = []string{
			"change strategy or report the specific blocker; do not repeat the failing approach",
		}
		suff.Conclusion = livenessConclusion(shape, tracker, suff, execution, stop)
		snapshot.Status = agent.TrajectoryConfirmedLoop
		snapshot.StopReason = stop
		snapshot.Attempts = tracker.noProgress
		snapshot.MeaningfulProgress = false
		return snapshot
	}

	// The existing generic no-progress breaker may already have closed the
	// surface. Diagnose it with the same liveness vocabulary without changing a
	// baseline recovery or another stage-specific classification.
	if suff.Kind == BlockProgressStalled && p.progress.stalled >= MaxConsecutiveNoProgress &&
		!missingBaseline(suff.Missing) {
		snapshot.Status = agent.TrajectoryConfirmedLoop
		snapshot.MeaningfulProgress = false
		if tracker.repeatedStrategy || tracker.repeatedFailure || tracker.oscillatingFailures || tracker.oscillatingTurns {
			snapshot.StopReason = agent.LivenessStopModelLoop
			if suff.Conclusion == nil {
				suff.Conclusion = livenessConclusion(shape, tracker, suff, execution, agent.LivenessStopModelLoop)
			}
		} else {
			snapshot.StopReason = agent.LivenessStopNoProgress
		}
		return snapshot
	}

	if snapshot.Status == agent.TrajectorySuspicious {
		appendLivenessGuidance(suff, tracker)
	}
	if snapshot.Status == agent.TrajectoryConfirmedLoop && suff.Kind != BlockProgressStalled &&
		suff.Kind != BlockNone {
		// The trajectory has a repeated signal, but a more specific stage
		// boundary (capability, failed action, verification window) owns this
		// stop. Do not claim a liveness-owned confirmed-loop stop.
		snapshot.Status = agent.TrajectorySuspicious
	}
	return snapshot
}

func livenessCanOwnStop(suff Sufficiency, execution ExecutionState) bool {
	if suff.State == Sufficient && (suff.Stage == StageAnswer || suff.Stage == StageComplete) {
		return false
	}
	if onlyInvestigationConclusionMissing(suff.Missing) {
		// The conclusion window forces conclude while keeping it available;
		// liveness must not close the surface first and trap an open verdict.
		return false
	}
	if containsString(suff.Missing, "hypothesis") {
		// A defect repair blocked at the hypothesis gate owns its terminal
		// reason (diagnosis_not_established), not a generic liveness loop.
		return false
	}
	switch suff.Kind {
	case BlockNone:
		return true
	case BlockProgressStalled:
		if missingBaseline(suff.Missing) && !execution.Mutated {
			return false
		}
		return true
	default:
		// Capability failure, failed-action refusal, and verification-window
		// classification have their own truthful reasons and keep precedence.
		return false
	}
}
