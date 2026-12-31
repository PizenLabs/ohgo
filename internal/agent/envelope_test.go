package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// envelopeTestTool is a mutation capability with an explicit schema. It
// records the arguments and idempotency key the harness passed so tests can
// assert both the envelope boundary and the context contract.
type envelopeTestTool struct {
	name    string
	tier    Tier
	classes []ActionClass
	schema  string

	mu    sync.Mutex
	calls []map[string]any
	keys  []string
}

func newEnvelopeWriteTool() *envelopeTestTool {
	return &envelopeTestTool{
		name:    "write",
		tier:    TierWrite,
		classes: []ActionClass{ActionMutate},
		schema:  `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path"],"additionalProperties":false}`,
	}
}

func (t *envelopeTestTool) Name() string        { return t.name }
func (t *envelopeTestTool) Description() string { return "write a file" }
func (t *envelopeTestTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(t.schema))
}
func (t *envelopeTestTool) Approval() Approval            { return Approval{Tier: t.tier} }
func (t *envelopeTestTool) Exclusive(map[string]any) bool { return false }
func (t *envelopeTestTool) ActionClasses() []ActionClass  { return t.classes }
func (t *envelopeTestTool) Execute(ctx Context, args map[string]any) Result {
	t.mu.Lock()
	copied := make(map[string]any, len(args))
	for key, value := range args {
		copied[key] = value
	}
	t.calls = append(t.calls, copied)
	t.keys = append(t.keys, ctx.IdempotencyKey)
	t.mu.Unlock()
	return Result{Text: "wrote the file", Mutates: true}
}

func (t *envelopeTestTool) invoked() []map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]map[string]any, len(t.calls))
	copy(out, t.calls)
	return out
}

func (t *envelopeTestTool) idempotencyKeys() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.keys...)
}

// The envelope is derived from the model's declared completion ceiling, never
// from its identity: two models with the same capacity get the same bounds,
// and a smaller ceiling gets a smaller per-call payload budget.
func TestEnvelopeForModelDerivesFromCapability(t *testing.T) {
	unknown := EnvelopeForModel(ai.Model{ID: "one", Provider: "a"})
	if unknown.MaxArgumentBytes != DefaultArgumentEnvelopeBytes {
		t.Fatalf("unknown model bytes = %d, want the default %d", unknown.MaxArgumentBytes, DefaultArgumentEnvelopeBytes)
	}
	small := EnvelopeForModel(ai.Model{ID: "hy4-flash", Provider: "p", MaxOutputTokens: 4096})
	if small.MaxArgumentBytes != MinArgumentEnvelopeBytes {
		t.Fatalf("small model bytes = %d, want the %d floor", small.MaxArgumentBytes, MinArgumentEnvelopeBytes)
	}
	mid := EnvelopeForModel(ai.Model{ID: "m", Provider: "p", MaxOutputTokens: 8192})
	if mid.MaxArgumentBytes != 32*1024 {
		t.Fatalf("mid model bytes = %d, want 32 KiB (8192 tokens x 4)", mid.MaxArgumentBytes)
	}
	large := EnvelopeForModel(ai.Model{ID: "big", Provider: "p", MaxOutputTokens: 64000})
	if large.MaxArgumentBytes != MaxArgumentEnvelopeBytes {
		t.Fatalf("large model bytes = %d, want the %d ceiling", large.MaxArgumentBytes, MaxArgumentEnvelopeBytes)
	}
	// Same capability, different identity: the schedule must not distinguish
	// model ids.
	a := EnvelopeForModel(ai.Model{ID: "model-a", Provider: "x", MaxOutputTokens: 4096})
	b := EnvelopeForModel(ai.Model{ID: "model-b", Provider: "y", MaxOutputTokens: 4096})
	if a != b {
		t.Fatalf("identical capacity produced different envelopes: %+v vs %+v", a, b)
	}
	if small.MaxArgumentDepth <= 0 || small.MaxArgumentNodes <= 0 {
		t.Fatalf("structure bounds were not populated: %+v", small)
	}
}

// An oversized complete call is rejected with a measurable plan whose fragment
// size actually keeps one physical fragment call under the envelope.
func TestEnvelopeValidateRejectsOversizedCallWithUsablePlan(t *testing.T) {
	env := ExecutionEnvelope{MaxArgumentBytes: 1024, MaxArgumentDepth: 4, MaxArgumentNodes: 200}
	content := strings.Repeat("x", 3000)
	args := map[string]any{"path": "index.html", "content": content}

	envErr := env.Validate("write", "task:a", args)
	if envErr == nil {
		t.Fatal("oversized call passed the envelope")
	}
	if envErr.Limit != EnvelopeArgumentBytes || envErr.Max != 1024 || envErr.Actual <= 1024 {
		t.Fatalf("envelope error = %+v, want a byte-limit violation", envErr)
	}
	plan := envErr.Plan
	if plan == nil {
		t.Fatalf("oversized call produced no fragment plan: %v", envErr)
	}
	wantKey := FragmentTransactionKey("task:a", "write", map[string]any{"path": "index.html"}, "content")
	if plan.Field != "content" || plan.FieldBytes != len(content) || plan.TransactionKey != wantKey {
		t.Fatalf("plan = %+v, want content/%d bytes with key %s", plan, len(content), wantKey)
	}
	if plan.FragmentBytes < minFragmentBudget || plan.Fragments < 2 {
		t.Fatalf("plan = %+v, want a usable split", plan)
	}
	if got, want := plan.Fragments, (len(content)+plan.FragmentBytes-1)/plan.FragmentBytes; got != want {
		t.Fatalf("plan fragments = %d, want %d", got, want)
	}
	// A physical fragment call with metadata and the largest allowed slice must
	// fit the envelope the harness enforces on the stream.
	chunk := content[:plan.FragmentBytes]
	fragmentArgs := map[string]any{
		"path": "index.html", "content": chunk,
		EnvelopeFragmentArg: map[string]any{"field": "content", "index": float64(2), "key": plan.TransactionKey},
	}
	encoded, err := json.Marshal(fragmentArgs)
	if err != nil {
		t.Fatalf("marshal fragment: %v", err)
	}
	if len(encoded) > env.MaxArgumentBytes {
		t.Fatalf("planned fragment call is %d bytes, above the %d-byte envelope", len(encoded), env.MaxArgumentBytes)
	}
	// The error text is actionable on its own: it names the field and key.
	for _, want := range []string{`field "content"`, wantKey, "above the 1024-byte"} {
		if !strings.Contains(envErr.Error(), want) {
			t.Fatalf("error text missing %q: %s", want, envErr.Error())
		}
	}
}

// Structural bounds reject pathological nesting and node counts before any
// tool or transcript observes them, while an ordinary call passes.
func TestEnvelopeValidateStructureLimits(t *testing.T) {
	env := ExecutionEnvelope{MaxArgumentBytes: 1024 * 1024, MaxArgumentDepth: 3, MaxArgumentNodes: 20}
	if err := env.Validate("read", "task:a", map[string]any{"path": "README.md"}); err != nil {
		t.Fatalf("ordinary call rejected: %v", err)
	}
	deep := map[string]any{"a": map[string]any{"b": map[string]any{"c": map[string]any{"d": "deep"}}}}
	if err := env.Validate("read", "task:a", deep); err == nil || err.Limit != EnvelopeArgumentDepth {
		t.Fatalf("deep call error = %+v, want depth violation", err)
	}
	many := map[string]any{}
	for i := range 25 {
		many[string(rune('a'+i))] = "value"
	}
	if err := env.Validate("read", "task:a", many); err == nil || err.Limit != EnvelopeArgumentNodes {
		t.Fatalf("node-heavy call error = %+v, want node violation", err)
	}
	// Zero bounds disable the corresponding checks.
	open := ExecutionEnvelope{}
	if err := open.Validate("read", "task:a", deep); err != nil {
		t.Fatalf("zero envelope rejected a call: %v", err)
	}
}

// The idempotency and fragment-transaction keys are deterministic for the same
// scoped call and distinct across scopes, tools, and targets.
func TestIdempotencyAndFragmentKeysAreDeterministicAndScoped(t *testing.T) {
	args := map[string]any{"path": "a.txt", "content": "one"}
	first := IdempotencyKey("task:a", "write", args)
	if second := IdempotencyKey("task:a", "write", map[string]any{"path": "a.txt", "content": "one"}); second != first {
		t.Fatalf("idempotency key not deterministic: %s vs %s", first, second)
	}
	if IdempotencyKey("task:b", "write", args) == first {
		t.Fatal("idempotency key ignored the task scope")
	}
	if IdempotencyKey("task:a", "edit", args) == first {
		t.Fatal("idempotency key ignored the tool")
	}
	if IdempotencyKey("task:a", "write", map[string]any{"path": "b.txt", "content": "one"}) == first {
		t.Fatal("idempotency key ignored the target arguments")
	}

	base := map[string]any{"path": "a.txt"}
	frag := FragmentTransactionKey("task:a", "write", base, "content")
	if frag != FragmentTransactionKey("task:a", "write", map[string]any{"path": "a.txt"}, "content") {
		t.Fatal("fragment transaction key not deterministic")
	}
	if frag == FragmentTransactionKey("task:b", "write", base, "content") {
		t.Fatal("fragment transaction key ignored the scope")
	}
	if frag == FragmentTransactionKey("task:a", "write", base, "other") {
		t.Fatal("fragment transaction key ignored the field")
	}
}

func envelopeCall(id, name string, args map[string]any) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.ToolCall{ID: id, Name: name, Arguments: args}},
		StopReason: ai.StopToolUse,
	}
}

func envelopeAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}

// The whole model-agnostic path: a small-output model is told its oversized
// write is over the envelope with a deterministic plan; the model sends
// fragments through the reserved metadata field; the harness stages them,
// returns handoffs, and executes the single legal call once with the full
// assembled content. Nothing is applied by a fragment ack.
func TestExecutionEnvelopeFragmentsAssembleOneLogicalWrite(t *testing.T) {
	model := ai.Model{ID: "small-output", Provider: "p", MaxOutputTokens: 4096}
	env := EnvelopeForModel(model)
	tool := newEnvelopeWriteTool()
	content := strings.Repeat("0123456789", 2200) // 22,000 bytes
	original := map[string]any{"path": "index.html", "content": content}
	planErr := env.Validate("write", "session:s1", original)
	if planErr == nil || planErr.Plan == nil {
		t.Fatalf("test setup: oversized write had no plan: %v", planErr)
	}
	plan := planErr.Plan
	if plan.Fragments < 2 {
		t.Fatalf("test setup: plan has %d fragment(s), want at least 2", plan.Fragments)
	}

	messages := []ai.AssistantMessage{envelopeCall("c-whole", "write", original)}
	for index, offset := 0, 0; offset < len(content); index++ {
		end := offset + plan.FragmentBytes
		if end > len(content) {
			end = len(content)
		}
		meta := map[string]any{"field": "content", "index": index + 1}
		if index > 0 {
			// The first fragment omits the key: the harness derives it and
			// returns it in the acknowledgement.
			meta["key"] = plan.TransactionKey
		}
		if end == len(content) {
			meta["final"] = true
		}
		fragmentArgs := map[string]any{"path": "index.html", "content": content[offset:end], EnvelopeFragmentArg: meta}
		encoded, err := json.Marshal(fragmentArgs)
		if err != nil {
			t.Fatalf("marshal fragment %d: %v", index+1, err)
		}
		if len(encoded) > env.MaxArgumentBytes {
			t.Fatalf("fragment %d is %d bytes, above the %d-byte envelope", index+1, len(encoded), env.MaxArgumentBytes)
		}
		messages = append(messages, envelopeCall("c-frag-"+itoa(index+1), "write", fragmentArgs))
		offset = end
	}
	messages = append(messages, envelopeAnswer("done"))

	streamFn, requests := scriptedStream(messages...)
	loop, err := New(Config{
		Model:                       model,
		Stream:                      streamFn,
		Tools:                       []Tool{tool},
		MaxTurns:                    16,
		SessionID:                   "s1",
		ToolEnvelopeFragmentRequest: "fragment directive limit {{limit}} field {{field}} size {{fragment_size}} count {{fragments}} key {{key}}",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write the page"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	invoked := tool.invoked()
	if len(invoked) != 1 {
		t.Fatalf("tool invocations = %d, want exactly one logical call", len(invoked))
	}
	if got, _ := invoked[0]["content"].(string); got != content {
		t.Fatalf("assembled content = %d bytes, want the original %d", len(got), len(content))
	}
	if _, leaked := invoked[0][EnvelopeFragmentArg]; leaked {
		t.Fatalf("reserved metadata leaked into tool arguments: %v", invoked[0][EnvelopeFragmentArg])
	}

	var firstResult, finalResult Result
	fragmentAcks := 0
	for _, turn := range turns {
		for _, outcome := range turn.Results {
			if outcome.ToolName != "write" {
				continue
			}
			if outcome.Result.EnvelopeFragment != nil {
				fragmentAcks++
				if outcome.Result.Mutates {
					t.Fatalf("a fragment ack claimed a mutation: %+v", outcome.Result)
				}
				if outcome.Result.EnvelopeFragment.Key != plan.TransactionKey {
					t.Fatalf("ack key = %q, want %q", outcome.Result.EnvelopeFragment.Key, plan.TransactionKey)
				}
				continue
			}
			if outcome.CallID == "c-whole" {
				firstResult = outcome.Result
				continue
			}
			if outcome.Result.Mutates {
				finalResult = outcome.Result
				if outcome.IdempotencyKey == "" {
					t.Fatal("assembled mutation carried no harness idempotency key")
				}
				if got := tool.idempotencyKeys()[0]; got != outcome.IdempotencyKey {
					t.Fatalf("tool context idempotency key = %q, want %q", got, outcome.IdempotencyKey)
				}
			}
		}
	}
	if !firstResult.IsError || firstResult.FailureClass != ToolFailureInvalidArgument {
		t.Fatalf("oversized call result = %+v, want a contract rejection", firstResult)
	}
	for _, want := range []string{"fragment directive limit 16384", "field content", "key " + plan.TransactionKey} {
		if !strings.Contains(firstResult.Text, want) {
			t.Fatalf("oversized call text missing %q:\n%s", want, firstResult.Text)
		}
	}
	if fragmentAcks != plan.Fragments-1 {
		t.Fatalf("fragment acks = %d, want %d intermediate acknowledgements", fragmentAcks, plan.Fragments-1)
	}
	if !finalResult.Mutates {
		t.Fatal("the final assembled call did not report its mutation")
	}
	if len(requests()) != len(messages) {
		t.Fatalf("provider requests = %d, want %d", len(requests()), len(messages))
	}
}

// A repeated side-effecting call with the same harness idempotency key replays
// the recorded result instead of executing twice, and the replay is not a
// mutation or a new observation.
func TestExecutionEnvelopeReplaysCompletedCall(t *testing.T) {
	tool := newEnvelopeWriteTool()
	call := envelopeCall("c1", "write", map[string]any{"path": "a.txt", "content": "one"})
	again := envelopeCall("c2", "write", map[string]any{"path": "a.txt", "content": "one"})
	streamFn, _ := scriptedStream(call, again, envelopeAnswer("done"))
	loop, err := New(Config{
		Model:     ai.Model{ID: "m", Provider: "p"},
		Stream:    streamFn,
		Tools:     []Tool{tool},
		MaxTurns:  8,
		SessionID: "s1",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write a.txt"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := len(tool.invoked()); got != 1 {
		t.Fatalf("tool invocations = %d, want the effect executed once", got)
	}
	if len(turns) < 2 || len(turns[0].Results) != 1 || len(turns[1].Results) != 1 {
		t.Fatalf("turns = %+v, want two tool turns", turns)
	}
	first := turns[0].Results[0]
	replay := turns[1].Results[0]
	if first.IdempotencyKey == "" || first.IdempotencyKey != replay.IdempotencyKey {
		t.Fatalf("idempotency keys = %q / %q, want equal non-empty keys", first.IdempotencyKey, replay.IdempotencyKey)
	}
	if !first.Result.Mutates {
		t.Fatal("the first call did not report its mutation")
	}
	if replay.Result.Mutates {
		t.Fatal("the replay claimed a new mutation")
	}
	if !strings.Contains(replay.Result.Text, "Idempotent replay") {
		t.Fatalf("replay text = %q", replay.Result.Text)
	}
	details, ok := replay.Result.Details.(map[string]any)
	if !ok || details["replayed"] != true {
		t.Fatalf("replay details = %v, want replayed=true", replay.Result.Details)
	}
	if got, _ := details["idempotency_key"].(string); got == "" {
		t.Fatalf("replay details lost the idempotency key field: %v", details)
	}
}

// Fragment protocol faults are contract rejections: the model is told the
// exact expected state and nothing executes. A repeated identical fragment is
// an idempotent ack rather than a duplicate append.
func TestFragmentStagingRejectsMalformedSequences(t *testing.T) {
	loop := &Loop{}
	scope := "session:s1"
	base := map[string]any{"path": "a.txt"}
	key := FragmentTransactionKey(scope, "write", base, "content")
	fragment := func(index int, data string, metaOverrides map[string]any) (map[string]any, *Result) {
		meta := map[string]any{"key": key, "field": "content", "index": index}
		for name, value := range metaOverrides {
			meta[name] = value
		}
		args := map[string]any{"path": "a.txt", "content": data, EnvelopeFragmentArg: meta}
		assembled, _, ack := loop.stageEnvelopeFragment(ai.ToolCall{ID: "c", Name: "write", Arguments: args}, args, scope)
		return assembled, ack
	}

	if _, ack := fragment(1, "hello ", nil); ack == nil || ack.EnvelopeFragment == nil {
		t.Fatalf("fragment 1 was not staged: %+v", ack)
	}
	if _, ack := fragment(1, "hello ", nil); ack == nil || ack.EnvelopeFragment == nil || !ack.EnvelopeFragment.Duplicate {
		t.Fatalf("identical duplicate fragment was not an idempotent ack: %+v", ack)
	}
	if _, ack := fragment(1, "different", nil); ack == nil || !ack.IsError || ack.FailureClass != ToolFailureInvalidArgument {
		t.Fatalf("conflicting duplicate fragment = %+v, want a contract rejection", ack)
	}
	if _, ack := fragment(3, "world", nil); ack == nil || !ack.IsError || !strings.Contains(ack.Text, "expected fragment 2") {
		t.Fatalf("out-of-order fragment = %+v, want an order rejection", ack)
	}
	// Altered base arguments break fragment grouping.
	otherBase := map[string]any{"path": "b.txt", "content": "world", EnvelopeFragmentArg: map[string]any{"key": key, "field": "content", "index": 2}}
	if _, _, ack := loop.stageEnvelopeFragment(ai.ToolCall{ID: "c", Name: "write", Arguments: otherBase}, otherBase, scope); ack == nil || !ack.IsError {
		t.Fatalf("altered base arguments = %+v, want a rejection", ack)
	}
	// A key from another scope cannot address this transaction.
	wrongKey := FragmentTransactionKey("task:other", "write", base, "content")
	if _, ack := fragment(2, "world", map[string]any{"key": wrongKey}); ack == nil || !ack.IsError {
		t.Fatalf("foreign transaction key = %+v, want a rejection", ack)
	}
	// The real final fragment assembles and clears the pending transaction.
	assembled, ack := fragment(2, "world", map[string]any{"final": true})
	if ack != nil {
		t.Fatalf("final fragment returned an ack: %+v", ack)
	}
	if assembled["content"] != "hello world" || assembled["path"] != "a.txt" {
		t.Fatalf("assembled = %v, want the concatenated content and base arguments", assembled)
	}
	if _, leaked := assembled[EnvelopeFragmentArg]; leaked {
		t.Fatal("assembled args kept the reserved metadata")
	}
	if len(loop.envelopes) != 0 {
		t.Fatalf("pending transaction survived assembly: %v", loop.envelopes)
	}
}

// The stream limit is the tighter of the post-failure recovery guard and the
// model-derived envelope, and an envelope-capped abort uses the fragmentation
// directive instead of the historical "smaller skeleton" prompt.
func TestEffectiveArgumentLimitAndEnvelopeDirective(t *testing.T) {
	small := ai.Model{ID: "m", Provider: "p", MaxOutputTokens: 4096} // 16 KiB envelope
	loop, err := New(Config{
		Model:                       small,
		Stream:                      func(context.Context, ai.Request) (*ai.Stream, error) { return nil, nil },
		ToolEnvelopeFragmentRequest: "envelope limit {{limit}} field {{field}}",
		ToolArgumentLimitRequest:    "guard limit {{limit}}",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got, want := loop.effectiveArgumentLimit("task-a", small), MinArgumentEnvelopeBytes; got != want {
		t.Fatalf("unarmed limit = %d, want envelope %d", got, want)
	}
	loop.armToolArgumentGuard(&ai.ToolCallArgumentError{Tool: "write", Limit: 8 * 1024}, "task-a")
	if got, want := loop.effectiveArgumentLimit("task-a", small), 8*1024; got != want {
		t.Fatalf("armed limit = %d, want the tighter guard %d", got, want)
	}
	large := ai.Model{ID: "m", Provider: "p", MaxOutputTokens: 64000} // 128 KiB envelope
	if got, want := loop.effectiveArgumentLimit("task-b", large), MaxArgumentEnvelopeBytes; got != want {
		t.Fatalf("large-model limit = %d, want the %d envelope", got, want)
	}

	envelopeHit := &ai.ToolCallArgumentError{Tool: "write", LimitExceeded: true, Limit: MinArgumentEnvelopeBytes}
	if got := loop.toolArgumentRecoveryDirective(envelopeHit, MinArgumentEnvelopeBytes, EnvelopeForModel(small)); !strings.Contains(got, "envelope limit 16384") {
		t.Fatalf("envelope-cap directive = %q, want the fragmentation directive", got)
	}
	guardHit := &ai.ToolCallArgumentError{Tool: "write", LimitExceeded: true, Limit: 8 * 1024}
	if got := loop.toolArgumentRecoveryDirective(guardHit, 8*1024, EnvelopeForModel(small)); !strings.Contains(got, "guard limit 8192") {
		t.Fatalf("guard-cap directive = %q, want the configured guard directive", got)
	}
}

// The fragment directive placeholders are substituted from the plan, and the
// empty configuration leaves the measured envelope error as the only feedback.
func TestEnvelopeRefusalCarriesPlanAndDirective(t *testing.T) {
	env := ExecutionEnvelope{MaxArgumentBytes: 1024, MaxArgumentDepth: 4, MaxArgumentNodes: 200}
	args := map[string]any{"path": "index.html", "content": strings.Repeat("y", 4000)}
	envErr := env.Validate("write", "task:a", args)
	if envErr == nil || envErr.Plan == nil {
		t.Fatalf("setup: %v", envErr)
	}
	loop, err := New(Config{
		Model:                       ai.Model{ID: "m", Provider: "p"},
		Stream:                      func(context.Context, ai.Request) (*ai.Stream, error) { return nil, nil },
		ToolEnvelopeFragmentRequest: "fragment {{field}} in {{fragments}} parts of {{fragment_size}} under {{limit}}, key {{key}}",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	outcome := loop.envelopeRefusal(ai.ToolCall{ID: "c1", Name: "write", Arguments: args}, args, envErr)
	if outcome.Result.FailureClass != ToolFailureInvalidArgument {
		t.Fatalf("failure class = %q", outcome.Result.FailureClass)
	}
	for _, want := range []string{"fragment content in", envErr.Plan.TransactionKey, "under 1024"} {
		if !strings.Contains(outcome.Result.Text, want) {
			t.Fatalf("refusal text missing %q:\n%s", want, outcome.Result.Text)
		}
	}
	details, ok := outcome.Result.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %T, want the envelope plan map", outcome.Result.Details)
	}
	envelope, ok := details["envelope"].(map[string]any)
	if !ok || envelope["limit"] != string(EnvelopeArgumentBytes) {
		t.Fatalf("envelope details = %v", details["envelope"])
	}
	if _, ok := envelope["plan"]; !ok {
		t.Fatalf("envelope details lost the plan: %v", envelope)
	}

	// No configured directive still yields a measured error, with no prose.
	plain, err := New(Config{Model: ai.Model{ID: "m", Provider: "p"}, Stream: func(context.Context, ai.Request) (*ai.Stream, error) { return nil, nil }})
	if err != nil {
		t.Fatalf("New plain: %v", err)
	}
	plainOutcome := plain.envelopeRefusal(ai.ToolCall{ID: "c1", Name: "write", Arguments: args}, args, envErr)
	if !strings.Contains(plainOutcome.Result.Text, "execution envelope") || strings.Contains(plainOutcome.Result.Text, "{{") {
		t.Fatalf("plain refusal text = %q", plainOutcome.Result.Text)
	}
}

// The envelope is enforced while the provider is still streaming: a call that
// grows past the model's byte budget is cancelled at that budget, the
// fragmentation directive is carried on the recovery request, and the
// oversized payload never reaches the tool.
func TestStreamedCallAboveEnvelopeIsCancelledWithFragmentDirective(t *testing.T) {
	model := ai.Model{ID: "small", Provider: "openai", API: ai.APIOpenAIChatCompletions, MaxOutputTokens: 4096}
	env := EnvelopeForModel(model)
	if env.MaxArgumentBytes != MinArgumentEnvelopeBytes {
		t.Fatalf("test setup: envelope = %d, want %d", env.MaxArgumentBytes, MinArgumentEnvelopeBytes)
	}
	content := strings.Repeat("z", env.MaxArgumentBytes+4096)
	argsRaw, err := json.Marshal(map[string]any{"path": "big.txt", "content": content})
	if err != nil {
		t.Fatalf("marshal arguments: %v", err)
	}
	const chunkSize = 4096
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		writeEvent := func(payload any) {
			raw, err := json.Marshal(payload)
			if err != nil {
				t.Errorf("marshal SSE payload: %v", err)
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		end := min(chunkSize, len(argsRaw))
		writeEvent(map[string]any{"choices": []any{map[string]any{
			"index": 0,
			"delta": map[string]any{"tool_calls": []any{map[string]any{
				"index": 0, "id": "call-large", "type": "function",
				"function": map[string]any{"name": "write", "arguments": string(argsRaw[:end])},
			}}},
		}}})
		for off := end; off < len(argsRaw); off += chunkSize {
			next := min(off+chunkSize, len(argsRaw))
			writeEvent(map[string]any{"choices": []any{map[string]any{
				"index": 0,
				"delta": map[string]any{"tool_calls": []any{map[string]any{
					"index":    0,
					"function": map[string]any{"arguments": string(argsRaw[off:next])},
				}}},
			}}})
		}
		writeEvent(map[string]any{"choices": []any{map[string]any{
			"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls",
		}}})
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := ai.NewOpenAIProvider("sk-test")
	provider.BaseURL = server.URL
	provider.Client = &http.Client{Timeout: 5 * time.Second}
	tool := newEnvelopeWriteTool()
	var (
		mu       sync.Mutex
		requests []ai.Request
	)
	streamFn := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		mu.Lock()
		position := len(requests)
		requests = append(requests, req)
		mu.Unlock()
		if position == 0 {
			return provider.Stream(ctx, req)
		}
		return ai.NewCompletedStream(envelopeAnswer("stopped before writing")), nil
	}
	loop, err := New(Config{
		Model:                       model,
		Stream:                      streamFn,
		Tools:                       []Tool{tool},
		MaxTurns:                    5,
		SessionID:                   "s1",
		ToolEnvelopeFragmentRequest: "fragment envelope directive limit {{limit}}",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "write the big file"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(tool.invoked()) != 0 {
		t.Fatalf("oversized streamed call reached the tool %d time(s)", len(tool.invoked()))
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("provider requests = %d, want the aborted call and one fragment recovery", len(requests))
	}
	if !requestContainsRuntimeText(requests[1], "fragment envelope directive limit 16384") {
		t.Fatalf("recovery request did not carry the fragmentation directive: %+v", requests[1].Messages)
	}
}
