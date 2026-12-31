package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The execution envelope is the harness-owned per-call contract. It is derived
// from declared model capability fields (ai.Model), never from a model id,
// provider name, or a hardcoded per-model table, and it is active for every
// tool call regardless of which model produced it. A model that cannot emit a
// payload within its own cap is guided into fragments by the harness instead of
// being trusted to split its output on its own.
const (
	// DefaultArgumentEnvelopeBytes caps one tool call's raw argument JSON when
	// the model publishes no completion ceiling. It matches the historical
	// post-failure recovery floor so an unknown model behaves exactly as before.
	DefaultArgumentEnvelopeBytes = 64 * 1024
	// MinArgumentEnvelopeBytes clamps the derived cap for a small-output model.
	// Below this a single ordinary source write could not fit even as one
	// fragment with its base arguments.
	MinArgumentEnvelopeBytes = 16 * 1024
	// MaxArgumentEnvelopeBytes clamps the derived cap for a large-output model.
	// The envelope bounds a single physical call, not what the provider allows;
	// a huge payload is still fragmented into bounded, inspectable transactions.
	MaxArgumentEnvelopeBytes = 128 * 1024
	// ArgumentEnvelopeBytesPerOutputToken converts the model's completion
	// ceiling into an argument-byte budget. Source and JSON text run around
	// three to four bytes per token; four keeps the cap aligned with the
	// physical output ceiling rather than tighter than the model can emit.
	ArgumentEnvelopeBytesPerOutputToken = 4
	// DefaultArgumentDepth bounds JSON nesting in tool arguments. Every schema
	// in the tool set is shallow; pathological nesting is rejected before the
	// tool or the transcript sees it.
	DefaultArgumentDepth = 12
	// DefaultArgumentNodes bounds the total JSON values (objects, arrays,
	// scalars) in one call, catching structural blowup that stays under the
	// byte cap through many tiny leaves.
	DefaultArgumentNodes = 4096
	// fragmentMetadataOverhead reserves room in each fragment call for the
	// reserved __envelope object and JSON punctuation around it.
	fragmentMetadataOverhead = 256
	// minFragmentBudget is the smallest useful fragment slice. A plan below it
	// is withheld and the model is told to reduce the non-fragmented arguments.
	minFragmentBudget = 512
)

// ExecutionEnvelope is the model-independent contract the harness enforces on
// every tool call. Zero fields disable that check.
type ExecutionEnvelope struct {
	// MaxArgumentBytes caps the raw JSON encoding of one tool call's arguments.
	// It is derived from the model's completion ceiling, not from trust in the
	// model's output discipline.
	MaxArgumentBytes int
	// MaxArgumentDepth caps JSON nesting; zero uses DefaultArgumentDepth.
	MaxArgumentDepth int
	// MaxArgumentNodes caps total JSON values; zero uses DefaultArgumentNodes.
	MaxArgumentNodes int
}

// EnvelopeForModel derives the execution envelope from the model's declared
// capability fields. A model with a smaller completion ceiling gets a smaller
// per-call payload budget, which is an input to fragmentation and scheduling,
// not permission to skip checks.
func EnvelopeForModel(model ai.Model) ExecutionEnvelope {
	bytes := DefaultArgumentEnvelopeBytes
	if model.MaxOutputTokens > 0 {
		bytes = model.MaxOutputTokens * ArgumentEnvelopeBytesPerOutputToken
	}
	if bytes < MinArgumentEnvelopeBytes {
		bytes = MinArgumentEnvelopeBytes
	}
	if bytes > MaxArgumentEnvelopeBytes {
		bytes = MaxArgumentEnvelopeBytes
	}
	return ExecutionEnvelope{
		MaxArgumentBytes: bytes,
		MaxArgumentDepth: DefaultArgumentDepth,
		MaxArgumentNodes: DefaultArgumentNodes,
	}
}

// EnvelopeLimit names which bound a call crossed.
type EnvelopeLimit string

// Envelope limits.
const (
	// EnvelopeArgumentBytes is the per-call raw argument JSON cap.
	EnvelopeArgumentBytes EnvelopeLimit = "argument_bytes"
	// EnvelopeArgumentDepth is the JSON nesting cap.
	EnvelopeArgumentDepth EnvelopeLimit = "argument_depth"
	// EnvelopeArgumentNodes is the total JSON value cap.
	EnvelopeArgumentNodes EnvelopeLimit = "argument_nodes"
)

// FragmentPlan is the deterministic fragmentation plan the harness returns
// when a complete call exceeds the byte envelope on one top-level string field.
// It is derived from the call itself, so a model does not choose its own split
// sizes or transaction identity.
type FragmentPlan struct {
	// Field is the top-level argument that must be partitioned.
	Field string `json:"field"`
	// FieldBytes is the original JSON string length of that field.
	FieldBytes int `json:"field_bytes"`
	// FragmentBytes is the largest raw byte slice of the field one fragment
	// call may carry while the whole call's argument JSON stays under the
	// envelope.
	FragmentBytes int `json:"fragment_bytes"`
	// Fragments is the resulting minimum number of fragment calls.
	Fragments int `json:"fragments"`
	// TransactionKey is the deterministic key the harness uses to reassemble
	// the fragments into one logical call. The model echoes it in every
	// fragment's __envelope metadata.
	TransactionKey string `json:"transaction_key"`
}

// EnvelopeError is a complete tool call rejected by the execution envelope
// before anything executed. It is a contract error for the model to correct,
// carrying the measured limit and, when it applies, the fragmentation plan.
type EnvelopeError struct {
	// Tool is the capability the call addressed.
	Tool string
	// Limit names the bound that was crossed.
	Limit EnvelopeLimit
	// Actual is the measured value.
	Actual int
	// Max is the bound that applies.
	Max int
	// Plan is set when the byte limit can be satisfied by fragmenting one
	// top-level string field.
	Plan *FragmentPlan
}

// Error renders the measured violation and the concrete fragmentation plan.
func (e *EnvelopeError) Error() string {
	if e == nil {
		return "execution envelope: invalid call"
	}
	tool := e.Tool
	if tool == "" {
		tool = "tool"
	}
	switch e.Limit {
	case EnvelopeArgumentDepth:
		return fmt.Sprintf("execution envelope: tool %q argument nesting depth is %d, above the %d-level structure limit", tool, e.Actual, e.Max)
	case EnvelopeArgumentNodes:
		return fmt.Sprintf("execution envelope: tool %q arguments contain %d JSON values, above the %d-value structure limit", tool, e.Actual, e.Max)
	default:
		base := fmt.Sprintf("execution envelope: tool %q argument JSON is %d bytes, above the %d-byte per-call limit", tool, e.Actual, e.Max)
		if e.Plan == nil {
			return base + "; no single string field can be isolated under the limit, so reduce or split the arguments"
		}
		if e.Plan.Fragments < 2 {
			return base
		}
		return fmt.Sprintf("%s; field %q is %d bytes and needs %d fragments of at most %d bytes each (transaction key %s)",
			base, e.Plan.Field, e.Plan.FieldBytes, e.Plan.Fragments, e.Plan.FragmentBytes, e.Plan.TransactionKey)
	}
}

// Validate measures one parsed argument map against the envelope. scope is the
// task or session identity the call belongs to; it is folded into the
// fragmentation plan's transaction key so the same field written in two tasks
// cannot share one pending assembly. It returns nil when the call is inside
// every bound.
func (e ExecutionEnvelope) Validate(tool, scope string, args map[string]any) *EnvelopeError {
	nodes, depth := measureArguments(args)
	if max := e.MaxArgumentNodes; max > 0 && nodes > max {
		return &EnvelopeError{Tool: tool, Limit: EnvelopeArgumentNodes, Actual: nodes, Max: max}
	}
	if max := e.MaxArgumentDepth; max > 0 && depth > max {
		return &EnvelopeError{Tool: tool, Limit: EnvelopeArgumentDepth, Actual: depth, Max: max}
	}
	if max := e.MaxArgumentBytes; max > 0 {
		encoded, err := json.Marshal(args)
		if err == nil && len(encoded) > max {
			return &EnvelopeError{
				Tool:   tool,
				Limit:  EnvelopeArgumentBytes,
				Actual: len(encoded),
				Max:    max,
				Plan:   e.fragmentPlan(tool, scope, args, len(encoded), max),
			}
		}
	}
	return nil
}

// measureArguments returns the total JSON value count and the nesting depth of
// a decoded argument map. The top-level object is depth 1.
func measureArguments(value any) (nodes, depth int) {
	switch typed := value.(type) {
	case map[string]any:
		nodes, depth = 1, 1
		for _, child := range typed {
			childNodes, childDepth := measureArguments(child)
			nodes += childNodes
			if childDepth+1 > depth {
				depth = childDepth + 1
			}
		}
	case []any:
		nodes, depth = 1, 1
		for _, child := range typed {
			childNodes, childDepth := measureArguments(child)
			nodes += childNodes
			if childDepth+1 > depth {
				depth = childDepth + 1
			}
		}
	default:
		return 1, 1
	}
	return nodes, depth
}

// fragmentPlan derives the deterministic split for the largest top-level
// string field when one fragment call can fit the base arguments plus a slice
// of the field under the byte cap.
func (e ExecutionEnvelope) fragmentPlan(tool, scope string, args map[string]any, actual, limit int) *FragmentPlan {
	field, value := largestStringField(args)
	if field == "" || len(value) == 0 {
		return nil
	}
	base := withoutArgument(args, field)
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return nil
	}
	budget := limit - len(baseJSON) - fragmentMetadataOverhead
	if budget < minFragmentBudget {
		return nil
	}
	fragments := (len(value) + budget - 1) / budget
	if fragments < 2 {
		// The field alone fits; the excess comes from other arguments or the
		// measurement includes metadata. Splitting this field would not bring
		// one fragment call under the bound.
		if actual <= limit {
			return nil
		}
	}
	return &FragmentPlan{
		Field:          field,
		FieldBytes:     len(value),
		FragmentBytes:  budget,
		Fragments:      fragments,
		TransactionKey: FragmentTransactionKey(scope, tool, base, field),
	}
}

// largestStringField returns the top-level string argument with the most bytes.
// Fragmentation addresses one field per plan; a model can fragment the next
// largest field on a later call if the remainder is still over the envelope.
func largestStringField(args map[string]any) (string, string) {
	names := make([]string, 0, len(args))
	for name := range args {
		names = append(names, name)
	}
	sort.Strings(names)
	bestName, bestValue := "", ""
	for _, name := range names {
		if name == EnvelopeFragmentArg {
			continue
		}
		value, ok := args[name].(string)
		if ok && len(value) > len(bestValue) {
			bestName, bestValue = name, value
		}
	}
	return bestName, bestValue
}

// withoutArgument returns a shallow copy of args without the named field.
func withoutArgument(args map[string]any, field string) map[string]any {
	out := make(map[string]any, len(args))
	for name, value := range args {
		if name == field || name == EnvelopeFragmentArg {
			continue
		}
		out[name] = value
	}
	return out
}

// IdempotencyKey returns the deterministic idempotency key of one side-effecting
// call within a task/session scope. The harness assigns it; a model never has
// to invent or remember one, and two models that emit the same call produce the
// same key. The key is an identity, never an authorization: a repeated call
// still crosses every ordinary gate.
func IdempotencyKey(scope, tool string, args map[string]any) string {
	return scopedHash("idem-", scope, CallSignature(tool, args))
}

// FragmentTransactionKey returns the deterministic key that groups the
// fragments of one logical call whose field is being partitioned. It is
// derived from the scope, tool, base arguments, and field name, so the first
// fragment, every later fragment, and a retried fragment sequence all address
// the same transaction.
func FragmentTransactionKey(scope, tool string, base map[string]any, field string) string {
	return scopedHash("frag-", scope, tool+"\x00"+field+"\x00"+CallSignature(tool, base))
}

func scopedHash(prefix, scope, identity string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(scope) + "\x00" + identity))
	return prefix + hex.EncodeToString(sum[:12])
}

// sideEffectingTool reports whether a capability can change state outside pure
// inspection: mutation, process execution, delegation, an external surface, or
// a human-configured capability. Every such call carries a harness-issued
// idempotency key; the replay table only suppresses a repeat once a call has
// actually changed state.
func sideEffectingTool(tool Tool) bool {
	for _, class := range ToolActionClasses(tool) {
		switch class {
		case ActionMutate, ActionDelegate, ActionExecute, ActionExternal, ActionConfigured:
			return true
		}
	}
	return false
}

// resetEnvelopeState clears the pending-fragment and completed-call tables.
// It is called on a session boundary: a new conversation is a new unit of
// work, so neither staged fragments nor replay records from the old one may
// satisfy a call in it. Within one task/session the records persist across
// Run calls, which is what makes a continuation idempotent.
func (l *Loop) resetEnvelopeState() {
	if l == nil {
		return
	}
	l.envelopeMu.Lock()
	l.envelopes = nil
	l.envelopeMu.Unlock()
	l.completedMu.Lock()
	l.completed = nil
	l.completedScope = ""
	l.completedMu.Unlock()
}

// rememberCompletedCall records the latest completed side-effecting call by its
// harness idempotency key. Only the most recent completed mutation stays
// replayable: a later mutation or a verification attempt supersedes it, so a
// deliberate new call with the same arguments after another operation executes
// instead of being silently suppressed. A refused or failed outcome records
// nothing.
func (l *Loop) rememberCompletedCall(outcome ToolOutcome) {
	if l == nil || outcome.Refused() || outcome.Result.IsError {
		return
	}
	completed := outcome.IdempotencyKey != "" &&
		(outcome.Result.Mutates || len(outcome.Result.StagedChanges) > 0 ||
			outcome.Result.TransactionOutcome == TransactionApplied)
	verification := outcome.Result.Verifies || outcome.Result.Diagnosis != nil ||
		outcome.Result.Verification != nil || outcome.Result.FailureClass == ToolFailureVerification
	if !completed && !verification {
		return
	}
	scope := l.envelopeScope(l.currentTaskID())
	l.completedMu.Lock()
	defer l.completedMu.Unlock()
	if l.completedScope != scope {
		l.completed = map[string]ToolOutcome{}
		l.completedScope = scope
	}
	if verification && !completed {
		// A check observed the workspace state after the recorded mutation. An
		// identical call afterwards is a new action, not a duplicate of the
		// one the check already covered.
		l.completed = map[string]ToolOutcome{}
		return
	}
	// The replay needs only the recorded result and call id. Dropping the raw
	// arguments keeps an unsealed payload out of the in-memory record.
	stored := outcome
	stored.Args = nil
	l.completed = map[string]ToolOutcome{outcome.IdempotencyKey: stored}
}

// replayCompletedCall returns the recorded outcome of an already-completed
// side-effecting call with the same idempotency key, if one exists in the
// current task/session scope.
func (l *Loop) replayCompletedCall(key string) (ToolOutcome, bool) {
	if l == nil || key == "" {
		return ToolOutcome{}, false
	}
	scope := l.envelopeScope(l.currentTaskID())
	l.completedMu.Lock()
	defer l.completedMu.Unlock()
	if l.completedScope != scope {
		l.completed = nil
		l.completedScope = scope
		return ToolOutcome{}, false
	}
	prior, ok := l.completed[key]
	return prior, ok
}

// replayHistoryCall looks for a completed side-effecting call with the same
// idempotency key in the run's observed history, using the same supersession
// rule as the in-memory table: a later mutation or verification attempt
// replaces the replayable record. A host that resumes a run with earlier turns
// gets the same protection the live process gives.
func replayHistoryCall(history []Turn, key string) (ToolOutcome, bool) {
	if key == "" {
		return ToolOutcome{}, false
	}
	var last *ToolOutcome
	for _, turn := range history {
		for _, outcome := range turn.Results {
			if outcome.Refused() || outcome.Result.IsError {
				continue
			}
			if outcome.Result.Verifies || outcome.Result.Diagnosis != nil ||
				outcome.Result.Verification != nil || outcome.Result.FailureClass == ToolFailureVerification {
				last = nil
				continue
			}
			if outcome.IdempotencyKey == "" {
				continue
			}
			if outcome.Result.Mutates || len(outcome.Result.StagedChanges) > 0 ||
				outcome.Result.TransactionOutcome == TransactionApplied {
				captured := outcome
				last = &captured
			}
		}
	}
	if last != nil && last.IdempotencyKey == key {
		return *last, true
	}
	return ToolOutcome{}, false
}

// replayIdempotentOutcome renders the control result for a repeated
// side-effecting call. The workspace is not touched: the original call already
// did the work, so the replay is neither a new mutation nor a read-only
// observation.
func replayIdempotentOutcome(call ai.ToolCall, args map[string]any, key string, prior ToolOutcome) ToolOutcome {
	priorText := strings.TrimSpace(prior.Result.Text)
	if priorText == "" {
		priorText = "(the recorded result had no text)"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Idempotent replay: tool call %q already completed in this task with the same arguments (idempotency key %s). It was not executed again and the workspace is unchanged by this call. Recorded result:\n\n", call.Name, key)
	text.WriteString(priorText)
	return ToolOutcome{
		CallID:         call.ID,
		ToolName:       call.Name,
		Args:           args,
		IdempotencyKey: key,
		Result: Result{
			Text: text.String(),
			Details: map[string]any{
				"idempotency_key": key,
				"replayed":        true,
				"replay_of":       prior.CallID,
			},
		},
	}
}

// effectiveArgumentLimit is the byte cap the stream enforces for one request:
// the post-failure recovery guard and the model-derived execution envelope,
// whichever is tighter. The envelope is always active, so a payload that could
// not be emitted reliably in one model response is cut at the physical limit
// instead of spending the rest of the output ceiling.
func (l *Loop) effectiveArgumentLimit(taskID string, model ai.Model) int {
	if l == nil {
		return 0
	}
	limit := l.activeToolArgumentGuard(taskID)
	envelope := EnvelopeForModel(model).MaxArgumentBytes
	if envelope > 0 && (limit <= 0 || envelope < limit) {
		limit = envelope
	}
	return limit
}

// envelopeRefusal renders a complete call rejected by the envelope before
// anything executed. It is a contract error for the model to correct, so it
// carries the measured bound and the deterministic fragmentation plan.
func (l *Loop) envelopeRefusal(call ai.ToolCall, args map[string]any, envErr *EnvelopeError) ToolOutcome {
	text := envErr.Error() + ". Nothing ran and the workspace did not change."
	if envErr.Plan != nil {
		if directive := l.envelopeFragmentDirective(envErr.Max, envErr.Plan); directive != "" {
			text += "\n" + directive
		}
	}
	envelope := map[string]any{
		"limit":       string(envErr.Limit),
		"limit_bytes": envErr.Max,
		"actual":      envErr.Actual,
	}
	details := map[string]any{"envelope": envelope}
	if plan := envErr.Plan; plan != nil {
		envelope["plan"] = map[string]any{
			"field":           plan.Field,
			"field_bytes":     plan.FieldBytes,
			"fragment_bytes":  plan.FragmentBytes,
			"fragments":       plan.Fragments,
			"transaction_key": plan.TransactionKey,
		}
	}
	return ToolOutcome{
		CallID:   call.ID,
		ToolName: call.Name,
		Args:     args,
		Result: Result{
			Text:         text,
			IsError:      true,
			FailureClass: ToolFailureInvalidArgument,
			Details:      details,
		},
	}
}

// envelopeFragmentDirective renders the host-configured fragmentation
// instruction with the measured envelope bound and, when known, the plan.
// Empty config keeps the envelope error itself as the only feedback so an
// embedder without prompt text still gets the protocol from the plan fields.
func (l *Loop) envelopeFragmentDirective(limit int, plan *FragmentPlan) string {
	if l == nil {
		return ""
	}
	template := strings.TrimSpace(l.cfg.ToolEnvelopeFragmentRequest)
	if template == "" {
		return ""
	}
	out := template
	replace := func(name, value string) {
		out = strings.ReplaceAll(out, name, value)
	}
	replace("{{limit}}", strconv.Itoa(limit))
	if plan != nil {
		replace("{{field}}", plan.Field)
		replace("{{fragment_size}}", strconv.Itoa(plan.FragmentBytes))
		replace("{{fragments}}", strconv.Itoa(plan.Fragments))
		replace("{{key}}", plan.TransactionKey)
	} else {
		replace("{{field}}", "the large string argument")
		size := limit / 2
		if size < minFragmentBudget {
			size = modelMinFragmentBudget
		}
		replace("{{fragment_size}}", strconv.Itoa(size))
		replace("{{fragments}}", "as many as needed")
		replace("{{key}}", "reported by the runtime in the first acknowledgement")
	}
	return out
}

// modelMinFragmentBudget is the fallback fragment size named when the
// oversized call was never parsed, so the runtime only knows the envelope
// limit. Half the limit leaves room for base arguments and metadata.
const modelMinFragmentBudget = 1024

// attachResultDetail adds one audit key to a map-shaped result payload. It
// copies the map first: a progress report emitted earlier may still hold the
// original payload, and a later journal observation must not be able to mutate
// details that were already handed to a UI or sealed. A non-map payload is left
// untouched so a typed detail contract (an answer-plan result, for example) is
// never replaced by a generic map.
func attachResultDetail(result Result, key string, value any) Result {
	if result.Details == nil {
		result.Details = map[string]any{key: value}
		return result
	}
	if details, ok := result.Details.(map[string]any); ok {
		copied := make(map[string]any, len(details)+1)
		for name, existing := range details {
			copied[name] = existing
		}
		copied[key] = value
		result.Details = copied
	}
	return result
}
