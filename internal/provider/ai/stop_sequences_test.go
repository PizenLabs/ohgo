package ai

import (
	"context"
	"encoding/json"
	"testing"
)

// Stop sequences are protocol-neutral but provider-specific on the wire. Each
// transport must forward them, or a bounded single-line completion pays for a
// budget it never needs and can truncate before its terminator.

func TestAnthropicForwardsStopSequences(t *testing.T) {
	server, captured := sseServer(t, anthropicTextStream, 0)
	provider := &AnthropicProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 150,
		Stop:      []string{"\n"},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	var sent anthropicRequest
	if err := json.Unmarshal([]byte(*captured), &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(sent.Stop) != 1 || sent.Stop[0] != "\n" {
		t.Fatalf("stop_sequences = %q, want newline", sent.Stop)
	}
}

func TestOpenAIForwardsStopSequences(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"DONE\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"
	server, captured := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     testOpenAIModel(),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 150,
		Stop:      []string{"\n"},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	var sent openAIRequest
	if err := json.Unmarshal([]byte(*captured), &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(sent.Stop) != 1 || sent.Stop[0] != "\n" {
		t.Fatalf("stop = %q, want newline", sent.Stop)
	}
}

func TestOllamaForwardsStopSequences(t *testing.T) {
	h := newOllamaHarness(t, 200, []string{`{"done":true,"done_reason":"stop"}`})
	provider := &OllamaProvider{BaseURL: h.server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     ollamaTestModel(h.server.URL),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 150,
		Stop:      []string{"\n"},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	var sent ollamaRequest
	if err := json.Unmarshal([]byte(h.gotBody), &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	stop, ok := sent.Options["stop"].([]any)
	if !ok || len(stop) != 1 || stop[0] != "\n" {
		t.Fatalf("options.stop = %#v, want newline", sent.Options["stop"])
	}
}

func TestBedrockForwardsStopSequences(t *testing.T) {
	server, _, body := bedrockTestServer(t,
		bedrockEventFrame(t, "messageStart", map[string]any{"role": "assistant"}),
		bedrockEventFrame(t, "messageStop", map[string]any{"stopReason": "end_turn"}),
	)
	provider := &BedrockProvider{APIKey: "bedrock-key", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:     bedrockTestModel(server.URL),
		Messages:  []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hi"}}}},
		MaxTokens: 150,
		Stop:      []string{"\n"},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	var sent bedrockRequest
	if err := json.Unmarshal(*body, &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if sent.Inference == nil || len(sent.Inference.StopSequences) != 1 || sent.Inference.StopSequences[0] != "\n" {
		t.Fatalf("inference stopSequences = %+v, want newline", sent.Inference)
	}
}

// A text-only user turn must travel as a plain string: some gateways think and
// then stop with no visible content when the same text arrives as a
// content-parts array. An image turn keeps the array it needs.
func TestOpenAIUserContentShape(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
		"data: [DONE]\n\n"

	server, captured := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testOpenAIModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hello"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	var sent openAIRequest
	if err := json.Unmarshal([]byte(*captured), &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if _, ok := sent.Messages[0].Content.(string); !ok {
		t.Fatalf("text-only user content = %#v, want a string", sent.Messages[0].Content)
	}

	server, captured = sseServer(t, body, 0)
	provider = &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err = provider.Stream(context.Background(), Request{
		Model: testOpenAIModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{
			TextContent{Text: "describe"},
			ImageContent{MediaType: "image/png", Data: []byte("png")},
		}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	_, _ = DrainStream(context.Background(), stream, nil)
	if err := json.Unmarshal([]byte(*captured), &sent); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if _, ok := sent.Messages[0].Content.([]any); !ok {
		t.Fatalf("image user content = %#v, want a content-parts array", sent.Messages[0].Content)
	}
}

// A reasoning channel followed by the final content chunk must keep both: the
// answer line is generated after the trace, and dropping it leaves a turn that
// spent tokens but produced no visible text.
func TestOpenAIKeepsTextAfterReasoning(t *testing.T) {
	body := "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"think first\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"CONTINUE: git status --short\\n</rfl:parameter>\"}}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"finish_reason\":\"stop\",\"delta\":{}}]}\n\n" +
		"data: [DONE]\n\n"
	server, _ := sseServer(t, body, 0)
	provider := &OpenAIProvider{APIKey: "sk-test", BaseURL: server.URL}
	stream, err := provider.Stream(context.Background(), Request{
		Model:    testOpenAIModel(),
		Messages: []Message{UserMessage{Content: []ContentBlock{TextContent{Text: "hello"}}}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	msg, err := DrainStream(context.Background(), stream, nil)
	if err != nil {
		t.Fatalf("DrainStream: %v", err)
	}
	if msg.Text() != "CONTINUE: git status --short\n</rfl:parameter>" {
		t.Fatalf("text = %q, want the final answer line", msg.Text())
	}
	if msg.ThinkingText() != "think first" {
		t.Fatalf("thinking = %q, want the separate trace", msg.ThinkingText())
	}
}
