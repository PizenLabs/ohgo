package agent

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// EnvelopeFragmentArg is the reserved top-level argument that carries fragment
// metadata for one physical call of a fragmented transaction. It is stripped
// before schema validation, BeforeToolCall, authorization, and execution, so
// no capability schema needs to know about it and a model cannot smuggle it
// into a tool.
const EnvelopeFragmentArg = "__envelope"

// MaxEnvelopeFragments bounds one fragmented transaction. It is a safety bound
// for the harness, not a target: a caller that would need more fragments than
// this has an operation that should be expressed as several logical calls.
const MaxEnvelopeFragments = 64

// MaxPendingEnvelopes bounds how many fragmented transactions can be open at
// once in one task/session. A model that starts many parallel fragment
// sequences must finish or abandon one before opening another, so staged
// bytes stay bounded.
const MaxPendingEnvelopes = 8

// EnvelopeFragment is the harness-owned progress record for one accepted
// fragment of a fragmented tool call. It is transaction progress, not
// repository evidence: the logical call has not executed yet, the field is
// staged, and the next expected fragment index plus transaction key form the
// handoff back to the model.
type EnvelopeFragment struct {
	// Key is the transaction key that groups every fragment of the call.
	Key string
	// Tool is the capability the logical call addresses.
	Tool string
	// Field is the top-level string argument being partitioned.
	Field string
	// Index is the fragment index accepted by this call (1-based).
	Index int
	// Next is the next expected fragment index.
	Next int
	// Total is the declared fragment count, or zero when the sequence ends by
	// a final flag instead.
	Total int
	// Accepted is the number of fragments staged so far.
	Accepted int
	// StagedBytes is the total field bytes staged so far.
	StagedBytes int
	// Duplicate reports that this call repeated a fragment already staged with
	// identical content; it changed no state.
	Duplicate bool
}

// envelopeDirective is the decoded __envelope metadata of one fragment call.
type envelopeDirective struct {
	field string
	index int
	total int
	final bool
	key   string
}

// pendingEnvelope is one in-progress fragmented transaction scoped to the
// current task/session. Fragments must be contiguous from index 1; the harness
// reassembles the field in index order and then executes the single logical
// call through the ordinary validation, grounding, and authorization path.
type pendingEnvelope struct {
	key         string
	tool        string
	field       string
	baseSig     string
	base        map[string]any
	total       int
	parts       []string
	stagedBytes int
}

// envelopeScope is the identity every envelope key is scoped to: the durable
// task when one is attached, else the session, else a process-local default.
func (l *Loop) envelopeScope(taskID string) string {
	if task := strings.TrimSpace(taskID); task != "" {
		return "task:" + task
	}
	if session := strings.TrimSpace(l.cfg.SessionID); session != "" {
		return "session:" + session
	}
	return "session:default"
}

// stageEnvelopeFragment consumes one __envelope fragment call.
//
// It returns the assembled arguments and the transaction key when the final
// fragment completed the call, a non-nil acknowledgement Result while more
// fragments are expected (or the fragment was invalid), or neither when the
// call carried no fragment metadata. Nothing in this path executes the tool.
func (l *Loop) stageEnvelopeFragment(call ai.ToolCall, args map[string]any, scope string) (map[string]any, string, *Result) {
	directive, err := decodeEnvelopeDirective(args)
	if err != nil {
		return nil, "", envelopeFragmentError(err)
	}
	piece, ok := args[directive.field].(string)
	if !ok {
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment field %q must be a string when sent with %s", directive.field, EnvelopeFragmentArg))
	}
	base := withoutArgument(args, directive.field)

	l.envelopeMu.Lock()
	defer l.envelopeMu.Unlock()
	if l.envelopes == nil {
		l.envelopes = map[string]*pendingEnvelope{}
	}

	// A first fragment without a key is legitimate: the model cannot compute
	// the harness identity, so the harness derives it from the base arguments
	// and returns it in the acknowledgement. A supplied key must match the
	// derived identity, so two tasks cannot address one transaction by echoing
	// a key from a plan issued elsewhere.
	derived := FragmentTransactionKey(scope, call.Name, base, directive.field)
	key := strings.TrimSpace(directive.key)
	if key == "" {
		if _, exists := l.envelopes[derived]; !exists {
			key = derived
		}
	}
	if key == "" {
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment call for %q is missing the transaction key returned by the first acknowledgement", directive.field))
	}
	if key != derived {
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment transaction key %q does not match the call identity %q; use the key from the runtime acknowledgement or fragmentation plan", key, derived))
	}
	if directive.total > MaxEnvelopeFragments || directive.index > MaxEnvelopeFragments {
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment index or total exceeds the %d-fragment transaction bound; split the operation into separate logical calls", MaxEnvelopeFragments))
	}

	pending := l.envelopes[key]
	baseSig := CallSignature(call.Name, base)
	if pending == nil {
		if directive.index != 1 {
			return nil, "", envelopeFragmentError(fmt.Errorf("no staged transaction %q exists; start at fragment index 1", key))
		}
		if len(l.envelopes) >= MaxPendingEnvelopes {
			return nil, "", envelopeFragmentError(fmt.Errorf("too many unfinished fragmented transactions (%d); finish or restart one before opening another", len(l.envelopes)))
		}
		pending = &pendingEnvelope{
			key:     key,
			tool:    call.Name,
			field:   directive.field,
			baseSig: baseSig,
			base:    base,
			total:   directive.total,
		}
		l.envelopes[key] = pending
	} else {
		if pending.tool != call.Name || pending.field != directive.field {
			return nil, "", envelopeFragmentError(fmt.Errorf("staged transaction %q belongs to %s field %q, not %s field %q", key, pending.tool, pending.field, call.Name, directive.field))
		}
		if pending.baseSig != baseSig {
			return nil, "", envelopeFragmentError(fmt.Errorf("fragment base arguments differ from fragment 1 of transaction %q; keep the other arguments unchanged", key))
		}
		if directive.total > 0 {
			if pending.total > 0 && pending.total != directive.total {
				return nil, "", envelopeFragmentError(fmt.Errorf("fragment total changed from %d to %d in transaction %q", pending.total, directive.total, key))
			}
			pending.total = directive.total
		}
	}

	next := len(pending.parts) + 1
	switch {
	case directive.index == next:
		// Accept in sequence.
	case directive.index < next:
		if pending.parts[directive.index-1] == piece {
			ack := l.envelopeFragmentAck(pending, directive.index, true)
			return nil, "", &ack
		}
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment %d of transaction %q was already staged with different content", directive.index, key))
	default:
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment %d of transaction %q arrived out of order; expected fragment %d", directive.index, key, next))
	}

	final := directive.final || (pending.total > 0 && directive.index == pending.total)
	if pending.total > 0 && directive.final && directive.index < pending.total {
		return nil, "", envelopeFragmentError(fmt.Errorf("fragment %d cannot be final when transaction %q declared %d fragments", directive.index, key, pending.total))
	}
	pending.parts = append(pending.parts, piece)
	pending.stagedBytes += len(piece)

	if !final {
		ack := l.envelopeFragmentAck(pending, directive.index, false)
		return nil, "", &ack
	}
	assembled := make(map[string]any, len(pending.base)+1)
	for name, value := range pending.base {
		assembled[name] = value
	}
	assembled[pending.field] = strings.Join(pending.parts, "")
	delete(l.envelopes, key)
	return assembled, key, nil
}

// envelopeFragmentAck builds the intermediate result for an accepted fragment.
// The result carries both the prose handoff and the structured progress record
// so the model, the planner, and the UI read the same transaction state.
func (l *Loop) envelopeFragmentAck(pending *pendingEnvelope, index int, duplicate bool) Result {
	next := len(pending.parts) + 1
	ack := &EnvelopeFragment{
		Key:         pending.key,
		Tool:        pending.tool,
		Field:       pending.field,
		Index:       index,
		Next:        next,
		Total:       pending.total,
		Accepted:    len(pending.parts),
		StagedBytes: pending.stagedBytes,
		Duplicate:   duplicate,
	}
	details := map[string]any{
		"envelope_fragment": map[string]any{
			"key":          ack.Key,
			"tool":         ack.Tool,
			"field":        ack.Field,
			"index":        ack.Index,
			"next":         ack.Next,
			"accepted":     ack.Accepted,
			"staged_bytes": ack.StagedBytes,
			"duplicate":    ack.Duplicate,
		},
	}
	if ack.Total > 0 {
		details["envelope_fragment"].(map[string]any)["total"] = ack.Total
	}

	var text strings.Builder
	if duplicate {
		fmt.Fprintf(&text, "Execution envelope fragment %d of %q was already staged in transaction %s with identical content; nothing changed. ", index, pending.field, pending.key)
	} else {
		fmt.Fprintf(&text, "Execution envelope fragment %d of %q staged for %s (transaction %s, %d byte(s) staged, nothing applied yet). ",
			index, pending.field, pending.tool, pending.key, pending.stagedBytes)
	}
	if ack.Total > 0 {
		fmt.Fprintf(&text, "Send the next fragment with index %d of %d", next, ack.Total)
	} else {
		fmt.Fprintf(&text, "Send the next fragment with index %d", next)
	}
	fmt.Fprintf(&text, ": the same %s, the other arguments unchanged, the next portion in %q, and a top-level %q object carrying the transaction key, field, and index", pending.tool, pending.field, EnvelopeFragmentArg)
	if ack.Total == 0 {
		text.WriteString("; set \"final\": true on the last fragment (or include \"total\": N on it)")
	}
	text.WriteString(".")

	return Result{
		Text:             text.String(),
		Details:          details,
		EnvelopeFragment: ack,
	}
}

func envelopeFragmentError(err error) *Result {
	if err == nil {
		return nil
	}
	return &Result{
		Text:         "Execution envelope fragment error: " + err.Error() + ". Nothing ran and the workspace did not change.",
		IsError:      true,
		FailureClass: ToolFailureInvalidArgument,
		Details: map[string]any{
			"envelope_fragment_error": err.Error(),
		},
	}
}

// decodeEnvelopeDirective parses and validates the reserved __envelope object.
func decodeEnvelopeDirective(args map[string]any) (envelopeDirective, error) {
	raw, ok := args[EnvelopeFragmentArg]
	if !ok {
		return envelopeDirective{}, fmt.Errorf("%s is not an object", EnvelopeFragmentArg)
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return envelopeDirective{}, fmt.Errorf("%s must be an object with field, index, and key", EnvelopeFragmentArg)
	}
	var directive envelopeDirective
	directive.field, _ = object["field"].(string)
	directive.field = strings.TrimSpace(directive.field)
	directive.key, _ = object["key"].(string)
	if directive.field == "" {
		return envelopeDirective{}, fmt.Errorf("%s.field is required and names the top-level string argument being partitioned", EnvelopeFragmentArg)
	}
	index, ok := envelopeInt(object["index"])
	if !ok || index < 1 {
		return envelopeDirective{}, fmt.Errorf("%s.index must be a positive integer starting at 1", EnvelopeFragmentArg)
	}
	directive.index = index
	if rawTotal, present := object["total"]; present && rawTotal != nil {
		total, ok := envelopeInt(rawTotal)
		if !ok || total < 1 {
			return envelopeDirective{}, fmt.Errorf("%s.total must be a positive integer when present", EnvelopeFragmentArg)
		}
		if index > total {
			return envelopeDirective{}, fmt.Errorf("%s.index %d exceeds %s.total %d", EnvelopeFragmentArg, index, EnvelopeFragmentArg, total)
		}
		directive.total = total
	}
	if rawFinal, present := object["final"]; present && rawFinal != nil {
		final, ok := rawFinal.(bool)
		if !ok {
			return envelopeDirective{}, fmt.Errorf("%s.final must be a boolean when present", EnvelopeFragmentArg)
		}
		directive.final = final
	}
	return directive, nil
}

// envelopeInt reads a positive JSON number that may arrive as float64 (decoded
// provider JSON) or as an integer in tests and harness-built calls.
func envelopeInt(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case json.Number:
		parsed, err := strconv.Atoi(typed.String())
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}
