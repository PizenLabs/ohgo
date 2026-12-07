package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func testResponsesModel() Model {
	return Model{
		ID:              "subq-savant-1.4-free",
		Provider:        "opencode-go",
		API:             APIOpenAIResponses,
		BaseURL:         "https://opencode.ai/inference/go/openai/v1",
		ContextWindow:   4_194_304,
		MaxOutputTokens: 4_194_304,
		Priced:          true,
		Reasoning:       true,
		InputModalities: []string{"text"},
	}
}

func responsesEvent(t *testing.T, data string) string {
	t.Helper()
	return "data: " + data + "\n\n"
}

// TestResponsesStreamAssemblesTextAndUsage pins the text path: deltas reach the
// live consumer, the completed object supplies usage, and the final message is
// assembled from the authoritative output rather than from concatenated
// deltas alone.
func TestResponsesStreamAssemblesTextAndUsage(t *testing.T) {
	body := responsesEvent(t, `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[]}}`) +
		responsesEvent(t, `{"type":"response.content_part.added","output_index":0,"item_id":"msg_1","content_index":0,"part":{"type":"output_text","text":""}}`) +
		responsesEvent(t, `{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"Hel"}`) +
		responsesEvent(t, `{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"lo"}`) +
		responsesEvent(t, `{"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"Hello"}`) +
		responsesEvent(t, `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello"}]}}`) +
		responsesEvent(t, `{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"Hello"}]}],"usage":{"input_tokens":120,"output_tokens":7,"total_tokens":127,"input_tokens_details":{"cached_tokens":40},"output_tokens_details":{"reasoning_tokens":3}}}}`)

	server, captured := sseServer(t, body, 0)
	provider := &OpenAIResponsesProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testResponsesModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "say hello"}}}},
		System:    []SystemPromptBlock{{Text: "You are a harness."}},
		MaxTokens: 256,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var text strings.Builder
	for event := range stream.Events {
		if delta, ok := event.(EventTextDelta); ok {
			text.WriteString(delta.Delta)
		}
	}
	if text.String() != "Hello" {
		t.Errorf("streamed text = %q, want Hello", text.String())
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.Text() != "Hello" {
		t.Errorf("text = %q, want Hello", msg.Text())
	}
	if msg.StopReason != StopEndTurn {
		t.Errorf("stop = %q, want end_turn", msg.StopReason)
	}
	if msg.Usage.Input != 120 || msg.Usage.Output != 7 || msg.Usage.Total != 127 {
		t.Errorf("usage = %+v, want 120/7/127", msg.Usage)
	}
	if msg.Usage.CacheRead != 40 || msg.Usage.Reasoning != 3 {
		t.Errorf("usage details = %+v, want cache 40 reasoning 3", msg.Usage)
	}

	var request map[string]any
	if err := json.Unmarshal([]byte(*captured), &request); err != nil {
		t.Fatalf("request JSON: %v", err)
	}
	if request["instructions"] != "You are a harness." {
		t.Errorf("instructions = %#v", request["instructions"])
	}
	if request["max_output_tokens"] != float64(256) {
		t.Errorf("max_output_tokens = %#v, want 256", request["max_output_tokens"])
	}
	if request["store"] != false || request["stream"] != true {
		t.Errorf("store/stream = %#v/%#v, want false/true", request["store"], request["stream"])
	}
	input, ok := request["input"].([]any)
	if !ok || len(input) != 1 {
		t.Fatalf("input = %#v, want one user item", request["input"])
	}
}

// TestResponsesStreamAssemblesToolCallsAndThinking pins the split of one model
// turn into reasoning, a function call, and its streamed argument fragments.
// The completed object is authoritative for the call id and arguments.
func TestResponsesStreamAssemblesToolCallsAndThinking(t *testing.T) {
	body := responsesEvent(t, `{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[]}}`) +
		responsesEvent(t, `{"type":"response.reasoning_summary_text.delta","item_id":"rs_1","output_index":0,"delta":"need the file"}`) +
		responsesEvent(t, `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"need the file"}],"encrypted_content":"sig"}}`) +
		responsesEvent(t, `{"type":"response.output_item.added","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read","arguments":""}}`) +
		responsesEvent(t, `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"{\"path\":"}`) +
		responsesEvent(t, `{"type":"response.function_call_arguments.delta","item_id":"fc_1","output_index":1,"delta":"\"secret.txt\"}"}`) +
		responsesEvent(t, `{"type":"response.function_call_arguments.done","item_id":"fc_1","output_index":1,"arguments":"{\"path\":\"secret.txt\"}"}`) +
		responsesEvent(t, `{"type":"response.output_item.done","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read","arguments":"{\"path\":\"secret.txt\"}"}}`) +
		responsesEvent(t, `{"type":"response.completed","response":{"status":"completed","output":[{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"need the file"}],"encrypted_content":"sig"},{"id":"fc_1","type":"function_call","call_id":"call_1","name":"read","arguments":"{\"path\":\"secret.txt\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`)

	server, captured := sseServer(t, body, 0)
	provider := &OpenAIResponsesProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testResponsesModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "read it"}}}},
		Tools:    []ToolSpec{{Name: "read", Description: "read a file", Parameters: json.RawMessage(`{"type":"object"}`)}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var started, deltas, ended int
	var think strings.Builder
	for event := range stream.Events {
		switch e := event.(type) {
		case EventToolCallStart:
			started++
			if e.ID != "call_1" || e.Name != "read" {
				t.Errorf("start = %+v, want call_1/read", e)
			}
		case EventToolCallDelta:
			deltas++
		case EventToolCallEnd:
			ended++
			if e.Arguments["path"] != "secret.txt" {
				t.Errorf("end args = %#v", e.Arguments)
			}
		case EventThinkingDelta:
			think.WriteString(e.Delta)
		}
	}
	if started != 1 || deltas != 2 || ended != 1 {
		t.Errorf("tool events = start:%d delta:%d end:%d, want 1/2/1", started, deltas, ended)
	}
	if think.String() != "need the file" {
		t.Errorf("thinking = %q", think.String())
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.StopReason != StopToolUse {
		t.Errorf("stop = %q, want tool_use", msg.StopReason)
	}
	if msg.ThinkingText() != "need the file" {
		t.Errorf("thinking = %q", msg.ThinkingText())
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Name != "read" {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Arguments["path"] != "secret.txt" {
		t.Errorf("call args = %#v", calls[0].Arguments)
	}

	var request map[string]any
	if err := json.Unmarshal([]byte(*captured), &request); err != nil {
		t.Fatalf("request JSON: %v", err)
	}
	tools, ok := request["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %#v", request["tools"])
	}
	if _, pinned := request["tool_choice"]; pinned {
		t.Errorf("tool_choice = %#v, want omitted for an unconstrained choice", request["tool_choice"])
	}
}

// TestResponsesInputKeepsToolOutput pins the defect this transport exists for:
// a tool result is a function_call_output item whose text is the standard
// output value, never an empty content field. A pinned tool is advertised
// alone with a required choice.
func TestResponsesInputKeepsToolOutput(t *testing.T) {
	messages := []Message{
		UserMessage{Content: []ContentBlock{TextContent{Text: "read it"}}},
		AssistantMessage{Content: []ContentBlock{
			TextContent{Text: "Reading now."},
			ToolCall{ID: "call_1", Name: "read", Arguments: map[string]any{"path": "secret.txt"}},
		}},
		ToolResultMessage{ToolCallID: "call_1", ToolName: "read", Content: []ContentBlock{TextContent{Text: "The secret code is ORANGE-42."}}},
		RuntimeStateMessage{Text: "state"},
	}
	_, input, err := toResponsesInput(messages, []SystemPromptBlock{{Text: "system"}})
	if err != nil {
		t.Fatalf("toResponsesInput: %v", err)
	}
	if len(input) != 5 {
		t.Fatalf("items = %d, want 5", len(input))
	}
	if input[1].Role != "assistant" || len(input[1].Content) != 1 || input[1].Content[0].Text != "Reading now." {
		t.Errorf("assistant message = %+v", input[1])
	}
	if input[2].Type != "function_call" || input[2].CallID != "call_1" || input[2].Arguments != `{"path":"secret.txt"}` {
		t.Errorf("function call = %+v", input[2])
	}
	if input[3].Type != "function_call_output" || input[3].CallID != "call_1" {
		t.Errorf("function output = %+v", input[3])
	}
	if input[3].Output == nil || *input[3].Output != "The secret code is ORANGE-42." {
		t.Errorf("function output text = %#v, want the tool result", input[3].Output)
	}
	if input[4].Role != "user" || input[4].Content[0].Text != "state" {
		t.Errorf("runtime state = %+v", input[4])
	}

	tools := toResponsesTools([]ToolSpec{{Name: "read"}, {Name: "write"}})
	choice, narrowed := toResponsesToolChoice(ToolChoice{Type: "tool", ToolName: "read"}, tools)
	if choice != "required" {
		t.Errorf("choice = %#v, want required", choice)
	}
	if len(narrowed) != 1 || narrowed[0].Name != "read" {
		t.Errorf("narrowed tools = %+v, want only read", narrowed)
	}
}

// TestResponsesStreamReportsProviderError proves an error event becomes the
// stream's terminating error instead of an empty successful turn.
func TestResponsesStreamReportsProviderError(t *testing.T) {
	body := responsesEvent(t, `{"type":"error","code":"invalid_request","message":"tool output missing"}`)
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIResponsesProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testResponsesModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	for range stream.Events {
	}
	if _, err := stream.Result(); err == nil || !strings.Contains(err.Error(), "tool output missing") {
		t.Fatalf("Result error = %v, want the provider message", err)
	}
}

// TestResponsesIncompleteMapsOutputLimit proves an incomplete response is a
// completion-cap stop, not a successful end of turn.
func TestResponsesIncompleteMapsOutputLimit(t *testing.T) {
	body := responsesEvent(t, `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":10,"output_tokens":20,"total_tokens":30}}}`)
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIResponsesProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testResponsesModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.StopReason != StopMaxTokens {
		t.Errorf("stop = %q, want max_tokens", msg.StopReason)
	}
	if msg.Usage.Total != 30 {
		t.Errorf("usage = %+v", msg.Usage)
	}
}

// TestResponsesMissingDeltasStillProduceEvents proves a gateway that reports
// content only in output_item.done does not leave the live transcript empty.
func TestResponsesMissingDeltasStillProduceEvents(t *testing.T) {
	body := responsesEvent(t, `{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant"}}`) +
		responsesEvent(t, `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"whole answer"}]}}`) +
		responsesEvent(t, `{"type":"response.completed","response":{"status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"whole answer"}]}],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}`)
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIResponsesProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testResponsesModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var text strings.Builder
	for event := range stream.Events {
		if delta, ok := event.(EventTextDelta); ok {
			text.WriteString(delta.Delta)
		}
	}
	if text.String() != "whole answer" {
		t.Errorf("streamed text = %q, want the whole answer once", text.String())
	}
	msg, err := stream.Result()
	if err != nil {
		t.Fatalf("Result: %v", err)
	}
	if msg.Text() != "whole answer" {
		t.Errorf("text = %q", msg.Text())
	}
}
