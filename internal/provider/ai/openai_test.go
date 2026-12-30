package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// A real provider stream can split an unknown dots-family envelope across SSE
// content deltas. The normalization boundary must consume it before any
// renderer sees the bytes.
func TestNormalizeOpenAIStreamUnknownProtocolFragmented(t *testing.T) {
	parts := []string{
		"before <dot",
		`s_protocol_call><invoke name="ls"><parameter name="path">x`,
		"</parameter></invoke></dots_protocol_call> after",
	}
	var body strings.Builder
	for _, part := range parts {
		encoded, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		body.WriteString(`data: {"choices":[{"index":0,"delta":{"content":`)
		body.Write(encoded)
		body.WriteString("}}]}\n\n")
	}
	body.WriteString(`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n")
	body.WriteString("data: [DONE]\n\n")

	server, _ := sseServer(t, body.String(), 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	normalized := NormalizeStream(context.Background(), stream, NormalizeOptions{})
	var text strings.Builder
	for event := range normalized.Events {
		if delta, ok := event.(EventTextDelta); ok {
			text.WriteString(delta.Delta)
		}
	}
	msg, err := normalized.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	assertNoDotsFamily(t, text.String())
	assertNoDotsFamily(t, msg.Text())
	if !msg.ProtocolResidue {
		t.Fatal("the fragmented unknown envelope was not marked as residue")
	}
	if !strings.Contains(text.String(), "could not be normalized") {
		t.Fatalf("live text = %q, want a truthful diagnostic", text.String())
	}
	if len(msg.ToolCalls()) != 0 {
		t.Fatalf("fabricated calls = %+v", msg.ToolCalls())
	}
}

func TestOpenAIStreamAccumulatesTextAndUsage(t *testing.T) {
	body := `data: {"id":"c1","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{"content":", world"}}]}

data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: {"id":"c1","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":5,"total_tokens":16,"prompt_tokens_details":{"cached_tokens":8}}}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.Text() != "Hello, world" {
		t.Errorf("text = %q, want %q", msg.Text(), "Hello, world")
	}
	if msg.StopReason != StopEndTurn {
		t.Errorf("stop reason = %q, want %q", msg.StopReason, StopEndTurn)
	}
	// total_tokens is authoritative when present: providers compute it over
	// buckets that Input+Output alone would under-count.
	if msg.Usage.Total != 16 || msg.Usage.Input != 11 || msg.Usage.Output != 5 {
		t.Errorf("usage = %+v, want total 16 input 11 output 5", msg.Usage)
	}
	if msg.Usage.CacheRead != 8 {
		t.Errorf("cache read = %d, want 8", msg.Usage.CacheRead)
	}
}

// TestOpenAIStreamCapturesReasoningContent proves OpenAI-compatible thinking
// deltas stay on the reasoning channel instead of leaking into the answer.
// Both field names in use across providers are accepted.
func TestOpenAIStreamCapturesReasoningContent(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		t.Run(field, func(t *testing.T) {
			body := fmt.Sprintf(`data: {"choices":[{"index":0,"delta":{"role":"assistant","%[1]s":"plan "}}]}

data: {"choices":[{"index":0,"delta":{"%[1]s":"the work"}}]}

data: {"choices":[{"index":0,"delta":{"content":"answer"}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`, field)
			server, _ := sseServer(t, body, 0)
			provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

			stream, err := provider.Stream(context.Background(), Request{
				Model:     testOpenAIModel(),
				Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
				MaxTokens: 1024,
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			// Consume the normalized stream: this is the production path where
			// protocol repair must not drop the separate reasoning channel.
			normalized := NormalizeStream(context.Background(), stream, NormalizeOptions{})

			var thinking, text strings.Builder
			msg, err := DrainStreamHooks(context.Background(), normalized, DrainHooks{
				OnText:     func(delta string) { text.WriteString(delta) },
				OnThinking: func(delta string) { thinking.WriteString(delta) },
			})
			if err != nil {
				t.Fatalf("DrainStreamHooks: %v", err)
			}
			if thinking.String() != "plan the work" {
				t.Errorf("reasoning channel = %q, want %q", thinking.String(), "plan the work")
			}
			if text.String() != "answer" {
				t.Errorf("text channel = %q, want %q", text.String(), "answer")
			}
			if msg.Text() != "answer" || msg.ThinkingText() != "plan the work" {
				t.Errorf("assembled message = text %q thinking %q", msg.Text(), msg.ThinkingText())
			}
			if len(msg.Content) < 2 {
				t.Fatalf("content blocks = %#v, want reasoning before text", msg.Content)
			}
			if _, ok := msg.Content[0].(ThinkingContent); !ok {
				t.Errorf("block 0 = %#v, want the reasoning block", msg.Content[0])
			}
		})
	}
}

func TestOpenAIStreamIgnoresNonStringReasoningExtension(t *testing.T) {
	body := `data: {"choices":[{"index":0,"delta":{"reasoning":{"type":"summary"},"content":"answer"}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("an unknown reasoning shape failed the stream: %v", err)
	}
	if msg.Text() != "answer" || msg.ThinkingText() != "" {
		t.Errorf("message = text %q thinking %q, want the answer only", msg.Text(), msg.ThinkingText())
	}
}

func TestOpenAIStreamReassemblesToolCallArguments(t *testing.T) {
	// OpenAI has no content_block_stop, so arguments must be decoded once
	// the stream drains rather than at a terminator event.
	body := `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":""}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\""}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":":\"/tmp/a.go\"}"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "read a"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(calls))
	}
	if calls[0].ID != "call_1" || calls[0].Name != "read" {
		t.Errorf("call = %+v, want id call_1 name read", calls[0])
	}
	if got := calls[0].Arguments["path"]; got != "/tmp/a.go" {
		t.Errorf("argument path = %v, want /tmp/a.go", got)
	}
	if msg.StopReason != StopToolUse {
		t.Errorf("stop reason = %q, want %q", msg.StopReason, StopToolUse)
	}
}

func TestOpenAIIncompleteToolArgumentsAreClassifiedNotExecutable(t *testing.T) {
	// A large write can hit the output ceiling mid-JSON. The transport
	// succeeded, so this is not a generic stream failure and not an execution
	// failure: it is a tool call that must never be dispatched, classified so
	// the runtime can ask for a smaller or split action.
	body := `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"index.html\",\"content\":\"<!doctype html>"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "write a page"}}}},
		MaxTokens: 64,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	msg, err := stream.Result()
	if err == nil {
		t.Fatalf("Result succeeded with an incomplete call: %+v", msg.ToolCalls())
	}
	var argumentErr *ToolCallArgumentError
	if !errors.As(err, &argumentErr) {
		t.Fatalf("error = %T %v, want *ToolCallArgumentError", err, err)
	}
	if !argumentErr.Incomplete {
		t.Error("truncated JSON was not classified as incomplete")
	}
	if !argumentErr.OutputLimit {
		t.Error("a length-terminated response was not classified as the output limit")
	}
	if argumentErr.Tool != "write" {
		t.Errorf("tool = %q, want write", argumentErr.Tool)
	}
	if argumentErr.FinishReason != "length" {
		t.Errorf("finish reason = %q, want the raw provider reason %q", argumentErr.FinishReason, "length")
	}
	if argumentErr.ArgumentBytes == 0 {
		t.Error("argument byte count was not recorded")
	}
	if !strings.Contains(err.Error(), "finish_reason=length") {
		t.Errorf("error = %q, want raw finish_reason diagnostics", err)
	}
}

// Argument byte accounting is raw JSON bytes, so escape sequences and
// multi-byte UTF-8 count as they appear on the wire rather than as runes.
func TestToolArgumentErrorCountsRawJSONBytes(t *testing.T) {
	raw := `{"path":"game.js","content":"caf\u00e9 é\n"}`
	_, err := decodeJSONArgs(raw[:len(raw)-2])
	var argumentErr *ToolCallArgumentError
	if !errors.As(err, &argumentErr) {
		t.Fatalf("error = %v, want *ToolCallArgumentError", err)
	}
	if argumentErr.ArgumentBytes != len(raw)-2 {
		t.Fatalf("argument bytes = %d, want raw JSON byte length %d", argumentErr.ArgumentBytes, len(raw)-2)
	}
}

// A stream that ends without a finish_reason is distinguishable from a true
// provider output-limit stop; the diagnostic must say so instead of implying
// the model hit max_tokens.
func TestOpenAIIncompleteToolArgumentsWithoutFinishReasonAreDiagnosable(t *testing.T) {
	body := `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"write","arguments":"{\"path\":\"game.js\",\"content\":\"unfinished"}}]}}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testOpenAIModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "write a page"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, err = stream.Result()
	var argumentErr *ToolCallArgumentError
	if !errors.As(err, &argumentErr) {
		t.Fatalf("error = %T %v, want *ToolCallArgumentError", err, err)
	}
	if argumentErr.OutputLimit {
		t.Error("a stream without finish_reason was treated as a provider output-limit stop")
	}
	if argumentErr.FinishReason != "" {
		t.Errorf("finish reason = %q, want unset", argumentErr.FinishReason)
	}
	if !strings.Contains(err.Error(), "finish_reason=unset") {
		t.Errorf("error = %q, want finish_reason=unset diagnostic", err)
	}
}

func TestToolArgumentDecoderSeparatesTruncatedFromMalformed(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		incomplete bool
	}{
		{"truncated", `{"path":"a.go","content":"unfinished`, true},
		{"malformed", `{"path":}`, false},
		{"trailing data", `{"path":"a.go"}{"path":"b.go"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeJSONArgs(tc.raw)
			var argumentErr *ToolCallArgumentError
			if !errors.As(err, &argumentErr) {
				t.Fatalf("error = %v, want *ToolCallArgumentError", err)
			}
			if argumentErr.Incomplete != tc.incomplete {
				t.Errorf("incomplete = %v, want %v", argumentErr.Incomplete, tc.incomplete)
			}
		})
	}
	if args, err := decodeJSONArgs("  "); err != nil || args == nil {
		t.Fatalf("empty arguments = %v, %v; want an empty map", args, err)
	}
}

func TestOpenAIStreamKeepsInterleavedToolCallsInDistinctBlocks(t *testing.T) {
	// Two tool calls with text between them exercise the content-index
	// tracking: a positional write would clobber the first call.
	//
	// Chunks are marshalled from structs so the fixture cannot be malformed by
	// hand-edited JSON.
	type fn struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	}
	type tc struct {
		Index    int    `json:"index"`
		ID       string `json:"id,omitempty"`
		Function fn     `json:"function"`
	}
	type delta struct {
		Content   string `json:"content,omitempty"`
		ToolCalls []tc   `json:"tool_calls,omitempty"`
	}
	type choice struct {
		Index        int     `json:"index"`
		Delta        delta   `json:"delta"`
		FinishReason *string `json:"finish_reason,omitempty"`
	}
	type chunk struct {
		Choices []choice `json:"choices"`
	}

	var body strings.Builder
	for _, c := range []chunk{
		{Choices: []choice{{Delta: delta{ToolCalls: []tc{{Index: 0, ID: "c0", Function: fn{Name: "read", Arguments: `{"path":"a"}`}}}}}}},
		{Choices: []choice{{Delta: delta{Content: "middle"}}}},
		{Choices: []choice{{Delta: delta{ToolCalls: []tc{{Index: 1, ID: "c1", Function: fn{Name: "read", Arguments: `{"path":"b"}`}}}}}}},
		{Choices: []choice{{FinishReason: strptr("tool_calls")}}},
	} {
		encoded, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("marshal chunk: %v", err)
		}
		body.WriteString("data: " + string(encoded) + "\n\n")
	}
	body.WriteString("data: [DONE]\n\n")

	server, _ := sseServer(t, body.String(), 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "read a and b"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.Text() != "middle" {
		t.Errorf("text = %q, want %q", msg.Text(), "middle")
	}
	calls := msg.ToolCalls()
	if len(calls) != 2 {
		t.Fatalf("tool calls = %d, want 2", len(calls))
	}
	if calls[0].Arguments["path"] != "a" {
		t.Errorf("first call path = %v, want a", calls[0].Arguments["path"])
	}
	if calls[1].Arguments["path"] != "b" {
		t.Errorf("second call path = %v, want b", calls[1].Arguments["path"])
	}
	if calls[0].ID != "c0" || calls[1].ID != "c1" {
		t.Errorf("call ids = %q,%q want c0,c1", calls[0].ID, calls[1].ID)
	}
}

// TestOpenAIStreamPreservesTextAfterNativeToolCall pins content ordering.
//
// The accumulator used to extend the last text block it could find, so text
// emitted after a native tool call was moved ahead of the call. The canonical
// message must keep the provider's logical sequence.
func TestOpenAIStreamPreservesTextAfterNativeToolCall(t *testing.T) {
	body := `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"before"}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.go\"}"}}]}}]}

data: {"choices":[{"index":0,"delta":{"content":" after"}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}

	if len(msg.Content) != 3 {
		t.Fatalf("blocks = %d, want text, call, text", len(msg.Content))
	}
	if text, ok := msg.Content[0].(TextContent); !ok || text.Text != "before" {
		t.Errorf("block 0 = %#v, want text before", msg.Content[0])
	}
	if call, ok := msg.Content[1].(ToolCall); !ok || call.ID != "c0" {
		t.Errorf("block 1 = %#v, want the native call", msg.Content[1])
	}
	if text, ok := msg.Content[2].(TextContent); !ok || text.Text != " after" {
		t.Errorf("block 2 = %#v, want text after the call", msg.Content[2])
	}
}

func strptr(s string) *string { return &s }

func TestOpenAIStreamSurfacesHTTPError(t *testing.T) {
	server, _ := sseServer(t, "", http.StatusUnauthorized)
	provider := &OpenAIProvider{APIKey: "bad", BaseURL: server.URL}

	_, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	var httpErr *httpError
	if !errors.As(err, &httpErr) {
		t.Fatalf("error = %T, want *httpError", err)
	}
	if httpErr.Status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", httpErr.Status)
	}
}

func TestOpenAIStreamSurfacesChunkError(t *testing.T) {
	body := `data: {"error":{"type":"rate_limit_error","message":"slow down"}}

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if _, err := stream.Result(); err == nil {
		t.Fatal("expected the chunk error to surface as a failure")
	}
}

func TestOpenAIStreamEmitsToolCallStartBeforeDeltas(t *testing.T) {
	// A consumer that tracks in-flight calls by id relies on the start event;
	// emitting only deltas would leave it with no call to attach them to.
	body := `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c0","function":{"name":"read","arguments":"{\"path\""}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":":\"a\"}"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}

	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "read a"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var starts, dels, ends int
	for event := range stream.Events {
		switch e := event.(type) {
		case EventToolCallStart:
			starts++
			if e.ID != "c0" || e.Name != "read" {
				t.Errorf("start = %+v, want id c0 name read", e)
			}
		case EventToolCallDelta:
			dels++
		case EventToolCallEnd:
			ends++
		}
	}
	if starts != 1 {
		t.Errorf("tool call starts = %d, want 1", starts)
	}
	if dels != 2 {
		t.Errorf("tool call deltas = %d, want 2", dels)
	}
	if ends != 1 {
		t.Errorf("tool call ends = %d, want 1", ends)
	}
}

// Gemini's OpenAI-compatible endpoint attaches a signed thought token to each
// function call and rejects the next request if the token is not replayed
// verbatim. The canonical call must retain that opaque metadata and the replay
// encoder must emit it on the assistant tool_calls entry.
func TestOpenAIPreservesAndReplaysToolCallExtraContent(t *testing.T) {
	signature := `{"google":{"thought_signature":"sig-abc123"}}`
	body := `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","extra_content":` + signature + `,"function":{"name":"ls","arguments":"{}"}}]}}]}

data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]

`
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "inspect"}}}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want one", calls)
	}
	got, ok := calls[0].ProviderMetadata["extra_content"]
	if !ok || string(got) != signature {
		t.Fatalf("extra_content = %s, want %s", got, signature)
	}

	converted, err := toOpenAIMessages([]Message{msg, ToolResultMessage{
		ToolCallID: "call_1", ToolName: "ls", Content: []ContentBlock{TextContent{Text: "[]"}},
	}}, nil)
	if err != nil {
		t.Fatalf("toOpenAIMessages: %v", err)
	}
	encoded, err := json.Marshal(converted[0].ToolCalls)
	if err != nil {
		t.Fatalf("marshal tool calls: %v", err)
	}
	if !strings.Contains(string(encoded), `"extra_content":`+signature) {
		t.Fatalf("replayed tool calls = %s, want extra_content preserved", encoded)
	}
}

func TestOpenAIConvertsToolResultsToToolRole(t *testing.T) {
	messages := []Message{
		UserMessage{Content: []ContentBlock{TextContent{Text: "read a"}}},
		AssistantMessage{Content: []ContentBlock{ToolCall{ID: "c0", Name: "read", Arguments: map[string]any{"path": "a"}}}},
		ToolResultMessage{ToolCallID: "c0", ToolName: "read", Content: []ContentBlock{TextContent{Text: "file a"}}, IsError: true},
	}
	converted, err := toOpenAIMessages(messages, nil)
	if err != nil {
		t.Fatalf("toOpenAIMessages: %v", err)
	}
	if len(converted) != 3 {
		t.Fatalf("messages = %d, want 3", len(converted))
	}
	tool := converted[2]
	if tool.Role != "tool" || tool.ToolCallID != "c0" {
		t.Errorf("tool message = %+v, want role tool id c0", tool)
	}
	content, ok := tool.Content.(string)
	if !ok || !strings.Contains(content, "file a") {
		t.Errorf("tool content = %#v, want the result text as a string", tool.Content)
	}
	assistant := converted[1]
	if len(assistant.ToolCalls) != 1 || assistant.ToolCalls[0].Function.Name != "read" {
		t.Errorf("assistant tool calls = %+v, want one named read", assistant.ToolCalls)
	}
}

// The gateway fronting opencode-go rejects a content-parts array on an
// assistant turn (HTTP 422 messages[i].content) while accepting a string.
// Chat Completions allows either, and assistant content is text-only, so the
// transport must send the flattened string; a turn that also carries tool
// calls keeps both fields.
func TestOpenAIAssistantTextSerializesAsString(t *testing.T) {
	cases := []struct {
		name      string
		blocks    []ContentBlock
		wantText  string
		wantCalls int
	}{
		{"text", []ContentBlock{TextContent{Text: "the answer"}}, "the answer", 0},
		{"text and tool call", []ContentBlock{
			TextContent{Text: "checking"},
			ToolCall{ID: "c0", Name: "read", Arguments: map[string]any{"path": "a"}},
		}, "checking", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			server, captured := sseServer(t, body, 0)
			provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
			stream, err := provider.Stream(context.Background(), Request{
				Model: testOpenAIModel(),
				Messages: []Message{
					UserMessage{Content: []ContentBlock{TextContent{Text: "read a"}}},
					AssistantMessage{Content: tc.blocks},
				},
				MaxTokens: 1024,
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if _, err := stream.Result(); err != nil {
				t.Fatalf("Result: %v", err)
			}

			var wire struct {
				Messages []struct {
					Role      string            `json:"role"`
					Content   json.RawMessage   `json:"content"`
					ToolCalls []json.RawMessage `json:"tool_calls"`
				} `json:"messages"`
			}
			if err := json.Unmarshal([]byte(*captured), &wire); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			assistant := wire.Messages[1]
			want, err := json.Marshal(tc.wantText)
			if err != nil {
				t.Fatalf("marshal expected content: %v", err)
			}
			if string(assistant.Content) != string(want) {
				t.Fatalf("assistant content = %s, want the string %s", assistant.Content, want)
			}
			if len(assistant.ToolCalls) != tc.wantCalls {
				t.Fatalf("assistant tool calls = %d, want %d", len(assistant.ToolCalls), tc.wantCalls)
			}
		})
	}
}

// An unknown effort is omitted, not replaced with a provider default the
// caller never selected. The old fallback to "medium" was an invented level on
// a model whose ladder the catalog had not published.
func TestOpenAIReasoningOmitsAnUnspecifiedEffort(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	server, captured := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 1024,
		Reasoning: true,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if _, err := stream.Result(); err != nil {
		t.Fatalf("Result: %v", err)
	}
	if strings.Contains(*captured, "reasoning_effort") {
		t.Fatalf("request invented a reasoning effort:\n%s", *captured)
	}
}

// A published native level travels unchanged.
func TestOpenAIReasoningSendsTheNativeEffort(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	server, captured := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:           testOpenAIModel(),
		Messages:        []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens:       1024,
		Reasoning:       true,
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if _, err := stream.Result(); err != nil {
		t.Fatalf("Result: %v", err)
	}
	if !strings.Contains(*captured, `"reasoning_effort":"high"`) {
		t.Fatalf("request did not carry the native effort:\n%s", *captured)
	}
}

// TestOpenAIGoToolResultsUseStandardContent pins the OpenCode Go Chat
// Completions contract after the Responses split: tool output travels in the
// standard content string (the relay delivers no non-standard output field),
// the call id is preserved, and the optional name is omitted because the
// gateway's validator rejects it.
func TestOpenAIGoToolResultsUseStandardContent(t *testing.T) {
	messages := []Message{
		UserMessage{Content: []ContentBlock{TextContent{Text: "run both"}}},
		AssistantMessage{Content: []ContentBlock{
			ToolCall{ID: "call_a", Name: "ls", Arguments: map[string]any{"path": "."}},
			ToolCall{ID: "call_b", Name: "structure", Arguments: map[string]any{"path": "."}},
		}},
		ToolResultMessage{ToolCallID: "call_a", ToolName: "ls", Content: []ContentBlock{TextContent{Text: "a.go"}}},
		ToolResultMessage{ToolCallID: "call_b", ToolName: "structure"},
	}
	converted, err := toOpenAIMessagesFor("opencode-go", messages, nil)
	if err != nil {
		t.Fatalf("toOpenAIMessagesFor: %v", err)
	}
	if len(converted) != 4 {
		t.Fatalf("messages = %d, want 4", len(converted))
	}
	raw, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		id      string
		content string
	}{
		{"call_a", "a.go"},
		{"call_b", ""},
	} {
		msg := wire[i+2]
		if msg["tool_call_id"] != want.id {
			t.Errorf("tool[%d] call id = %#v, want %q", i, msg["tool_call_id"], want.id)
		}
		content, ok := msg["content"].(string)
		if !ok || content != want.content {
			t.Errorf("tool[%d] content = %#v, want %q", i, msg["content"], want.content)
		}
		if _, present := msg["output"]; present {
			t.Errorf("tool[%d] sent the non-spec output field; the relay drops it", i)
		}
		if _, named := msg["name"]; named {
			t.Errorf("tool[%d] sent name; the Go validator rejects it", i)
		}
	}
}

// A standard OpenAI-compatible provider keeps the optional tool name.
func TestOpenAIToolResultsCarryNameOutsideOpenCode(t *testing.T) {
	messages := []Message{
		UserMessage{Content: []ContentBlock{TextContent{Text: "run"}}},
		AssistantMessage{Content: []ContentBlock{
			ToolCall{ID: "call_a", Name: "ls", Arguments: map[string]any{"path": "."}},
		}},
		ToolResultMessage{ToolCallID: "call_a", ToolName: "ls", Content: []ContentBlock{TextContent{Text: "a.go"}}},
	}
	converted, err := toOpenAIMessagesFor("openai", messages, nil)
	if err != nil {
		t.Fatalf("toOpenAIMessagesFor: %v", err)
	}
	raw, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	tool := wire[2]
	if tool["name"] != "ls" {
		t.Errorf("tool name = %#v, want ls", tool["name"])
	}
	if tool["content"] != "a.go" {
		t.Errorf("tool content = %#v, want a.go", tool["content"])
	}
}

// TestOpenAIStreamPublishesGatewayThoughtChannels proves newly discovered
// models do not need Thinking predeclared: thought, structured reasoning
// details, and inline <think> blocks all reach the thinking hook.
func TestOpenAIStreamPublishesGatewayThoughtChannels(t *testing.T) {
	cases := []struct {
		name      string
		chunks    []string
		wantThink string
		wantText  string
	}{
		{
			name:      "thought field",
			chunks:    []string{`{"thought":"deliberate "}`, `{"thought":"answer"}`},
			wantThink: "deliberate answer",
		},
		{
			name:      "reasoning details text",
			chunks:    []string{`{"reasoning_details":[{"type":"reasoning.text","text":"summary"}]}`},
			wantThink: "summary",
		},
		{
			name:      "inline think split across deltas",
			chunks:    []string{`{"content":"<think"}`, `{"content":">inline</think"}`, `{"content":">answer"}`},
			wantThink: "inline",
			wantText:  "answer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body strings.Builder
			for _, delta := range tc.chunks {
				fmt.Fprintf(&body, "data: {\"choices\":[{\"index\":0,\"delta\":%s}]}\n\n", delta)
			}
			body.WriteString("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			server, _ := sseServer(t, body.String(), 0)
			provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
			stream, err := provider.Stream(context.Background(), Request{
				Model:     testOpenAIModel(),
				Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
				MaxTokens: 1024,
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			var thinking, text strings.Builder
			msg, err := DrainStreamHooks(context.Background(), NormalizeStream(context.Background(), stream, NormalizeOptions{}), DrainHooks{
				OnText:     func(delta string) { text.WriteString(delta) },
				OnThinking: func(delta string) { thinking.WriteString(delta) },
			})
			if err != nil {
				t.Fatalf("DrainStreamHooks: %v", err)
			}
			if thinking.String() != tc.wantThink {
				t.Errorf("thinking = %q, want %q", thinking.String(), tc.wantThink)
			}
			if text.String() != tc.wantText {
				t.Errorf("text = %q, want %q", text.String(), tc.wantText)
			}
			if msg.ThinkingText() != tc.wantThink || msg.Text() != tc.wantText {
				t.Errorf("message = thinking %q text %q", msg.ThinkingText(), msg.Text())
			}
		})
	}
}

// TestOpenAIToolChoiceWireShape pins the outbound tool_choice contract. The
// OpenCode Go gateway rejects a named Chat Completions choice from its
// Responses translation, while accepting "required"; the request therefore
// narrows the offered tools to the pinned capability and requires a call.
func TestOpenAIToolChoiceWireShape(t *testing.T) {
	specs := []ToolSpec{
		{Name: "ls", Description: "list", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "bash", Description: "run", Parameters: json.RawMessage(`{"type":"object"}`)},
	}
	cases := []struct {
		name       string
		provider   string
		choice     ToolChoice
		tools      []ToolSpec
		wantChoice any
		wantTools  []string
	}{
		{name: "go zero choice omits field", provider: "opencode-go", tools: specs, wantTools: []string{"ls", "bash"}},
		{name: "go auto omits field", provider: "opencode-go", choice: ToolChoiceAuto, tools: specs, wantTools: []string{"ls", "bash"}},
		{name: "go none is accepted", provider: "opencode-go", choice: ToolChoiceNone, tools: specs, wantChoice: "none", wantTools: []string{"ls", "bash"}},
		{name: "go any becomes required", provider: "opencode-go", choice: ToolChoiceAny, tools: specs, wantChoice: "required", wantTools: []string{"ls", "bash"}},
		{name: "go named tool narrows and requires", provider: "opencode-go", choice: ToolChoice{Type: "tool", ToolName: "bash"}, tools: specs, wantChoice: "required", wantTools: []string{"bash"}},
		{name: "go unoffered tool is not forced", provider: "opencode-go", choice: ToolChoice{Type: "tool", ToolName: "read"}, tools: specs, wantTools: []string{"ls", "bash"}},
		{name: "go malformed named choice is omitted", provider: "opencode-go", choice: ToolChoice{Type: "tool"}, tools: specs, wantTools: []string{"ls", "bash"}},
		{name: "go empty tools omit both", provider: "opencode-go", choice: ToolChoiceNone, wantTools: nil},
		{name: "standard named choice keeps nested shape", provider: "openai", choice: ToolChoice{Type: "tool", ToolName: "ls"}, tools: specs, wantChoice: map[string]any{"type": "function", "function": map[string]any{"name": "ls"}}, wantTools: []string{"ls", "bash"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, captured := sseServer(t, "data: [DONE]\n\n", 0)
			model := testOpenAIModel()
			model.Provider = tc.provider
			provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
			stream, err := provider.Stream(context.Background(), Request{
				Model:      model,
				Messages:   []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
				Tools:      tc.tools,
				ToolChoice: tc.choice,
				MaxTokens:  64,
			})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			if _, err := stream.Result(); err != nil {
				t.Fatalf("Result: %v", err)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(*captured), &body); err != nil {
				t.Fatalf("decode request: %v\n%s", err, *captured)
			}
			gotChoice, present := body["tool_choice"]
			if tc.wantChoice == nil {
				if present {
					t.Fatalf("tool_choice = %#v, want omitted", gotChoice)
				}
			} else if !reflect.DeepEqual(gotChoice, tc.wantChoice) {
				t.Fatalf("tool_choice = %#v, want %#v", gotChoice, tc.wantChoice)
			}
			rawTools, _ := body["tools"].([]any)
			var names []string
			for _, raw := range rawTools {
				tool, _ := raw.(map[string]any)
				function, _ := tool["function"].(map[string]any)
				name, _ := function["name"].(string)
				names = append(names, name)
			}
			if !reflect.DeepEqual(names, tc.wantTools) {
				t.Fatalf("tools = %v, want %v", names, tc.wantTools)
			}
		})
	}
}

// TestOpenAIGoToolChoiceAfterParallelResults reproduces the failing shape:
// several tool results are already in the conversation when the control plane
// pins one tool for the next turn. The outbound request must keep the parallel
// outputs valid and must not send a named tool_choice the gateway rejects.
func TestOpenAIGoToolChoiceAfterParallelResults(t *testing.T) {
	server, captured := sseServer(t, "data: [DONE]\n\n", 0)
	model := testOpenAIModel()
	model.Provider = "opencode-go"
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model: model,
		Messages: []Message{
			UserMessage{Content: []ContentBlock{TextContent{Text: "inspect"}}},
			AssistantMessage{Content: []ContentBlock{
				ToolCall{ID: "c1", Name: "ls", Arguments: map[string]any{}},
				ToolCall{ID: "c2", Name: "bash", Arguments: map[string]any{"command": "true"}},
			}},
			ToolResultMessage{ToolCallID: "c1", ToolName: "ls", Content: []ContentBlock{TextContent{Text: "index.html"}}},
			ToolResultMessage{ToolCallID: "c2", ToolName: "bash", Content: []ContentBlock{TextContent{Text: ""}}},
		},
		Tools: []ToolSpec{
			{Name: "ls", Description: "list", Parameters: json.RawMessage(`{"type":"object"}`)},
			{Name: "bash", Description: "run", Parameters: json.RawMessage(`{"type":"object"}`)},
		},
		ToolChoice: ToolChoice{Type: "tool", ToolName: "ls"},
		MaxTokens:  64,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if _, err := stream.Result(); err != nil {
		t.Fatalf("Result: %v", err)
	}
	var body struct {
		ToolChoice any `json:"tool_choice"`
		Tools      []struct {
			Function struct{ Name string } `json:"function"`
		} `json:"tools"`
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			Content    string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(*captured), &body); err != nil {
		t.Fatalf("decode request: %v\n%s", err, *captured)
	}
	if body.ToolChoice != "required" {
		t.Fatalf("tool_choice = %#v, want required", body.ToolChoice)
	}
	if len(body.Tools) != 1 || body.Tools[0].Function.Name != "ls" {
		t.Fatalf("tools = %+v, want only ls", body.Tools)
	}
	var results []string
	for _, message := range body.Messages {
		if message.Role != "tool" {
			continue
		}
		results = append(results, message.ToolCallID+":"+message.Content)
	}
	want := []string{"c1:index.html", "c2:"}
	if !reflect.DeepEqual(results, want) {
		t.Fatalf("tool results = %v, want %v", results, want)
	}
}
