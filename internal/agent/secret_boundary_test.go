package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/security"
)

const secretBoundaryCanary = "OHGO_TEST_SECRET_7f3d9c1e2b3a4c5d6e7f8091"

func TestSecretBoundaryRedactsToolResultAndDetailsBeforeContext(t *testing.T) {
	tool := newScriptedTool("read", "DATABASE_HOST=localhost\nDATABASE_PASSWORD="+secretBoundaryCanary+"\n")
	tool.result.Details = map[string]any{
		"path": ".env",
		"diff": "+DATABASE_PASSWORD=" + secretBoundaryCanary,
	}

	streamFn, requests := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "call-1", Name: "read", Arguments: map[string]any{"path": ".env"}}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect .env"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 2 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %d, first results = %d, want 2/1", len(turns), len(turns[0].Results))
	}
	result := turns[0].Results[0].Result
	if result.IsError {
		t.Fatalf("redacted read became an error: %+v", result)
	}
	if strings.Contains(result.Text, secretBoundaryCanary) {
		t.Fatalf("raw secret in model-visible tool text: %q", result.Text)
	}
	if !strings.Contains(result.Text, "$$SECRET") || !strings.Contains(result.Text, "DATABASE_HOST=localhost") {
		t.Fatalf("redacted text lost structure: %q", result.Text)
	}
	if len(result.SecretFindings) == 0 || result.SecretVisibility != security.VisibilityRedacted {
		t.Fatalf("boundary metadata = findings %d visibility %q", len(result.SecretFindings), result.SecretVisibility)
	}
	encodedFindings, _ := json.Marshal(result.SecretFindings)
	if strings.Contains(string(encodedFindings), secretBoundaryCanary) {
		t.Fatalf("raw secret in finding metadata: %s", encodedFindings)
	}
	encodedDetails, _ := json.Marshal(result.Details)
	if strings.Contains(string(encodedDetails), secretBoundaryCanary) {
		t.Fatalf("raw secret in sealed details: %s", encodedDetails)
	}
	// The next request carries the tool result to the model. It must carry
	// the redacted form, never the raw value.
	seen := requests()
	if len(seen) != 2 {
		t.Fatalf("requests = %d, want 2", len(seen))
	}
	body, _ := json.Marshal(seen[1])
	if strings.Contains(string(body), secretBoundaryCanary) {
		t.Fatalf("raw secret in provider request: %s", body)
	}
	if !strings.Contains(string(body), "$$SECRET") {
		t.Fatalf("provider request lost redaction marker: %s", body)
	}
}

func TestSecretBoundarySanitizesSystemAndRuntimeContext(t *testing.T) {
	streamFn, requests := scriptedStream(ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		SystemFn: func() []ai.SystemPromptBlock {
			return []ai.SystemPromptBlock{{Text: "Project notes:\nDATABASE_PASSWORD=" + secretBoundaryCanary}}
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loop.SetRuntimeContext([]string{"ACCESS_TOKEN=" + secretBoundaryCanary})
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	seen := requests()
	if len(seen) != 1 {
		t.Fatalf("requests = %d, want 1", len(seen))
	}
	requestJSON, _ := json.Marshal(seen[0])
	if strings.Contains(string(requestJSON), secretBoundaryCanary) {
		t.Fatalf("raw secret entered provider request through system/runtime context: %s", requestJSON)
	}
	if !strings.Contains(string(requestJSON), "$$SECRET") {
		t.Fatalf("system/runtime context lost redaction marker: %s", requestJSON)
	}
}

func TestSecretBoundaryProtectsSerializedProviderRequest(t *testing.T) {
	const toolCallSSE = `data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"read","arguments":"{\"path\":\".env\"}"}}]}}]}` + "\n\n" +
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n" +
		"data: [DONE]\n\n"
	const doneSSE = `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":"done"}}]}` + "\n\n" +
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
		"data: [DONE]\n\n"

	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		call := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if call == 1 {
			_, _ = io.WriteString(w, toolCallSSE)
			return
		}
		_, _ = io.WriteString(w, doneSSE)
	}))
	defer server.Close()

	provider := &ai.OpenAIProvider{Client: server.Client(), APIKey: "test-key", BaseURL: server.URL}
	tool := newScriptedTool("read", "DATABASE_HOST=localhost\nDATABASE_PASSWORD="+secretBoundaryCanary+"\n")
	loop, err := New(Config{
		Model: ai.Model{
			ID:              "gpt-5",
			Provider:        "openai",
			API:             ai.APIOpenAIChatCompletions,
			ContextWindow:   400_000,
			MaxOutputTokens: 128_000,
		},
		Stream: provider.Stream,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect .env"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("provider requests = %d, want 2", len(bodies))
	}
	second := bodies[1]
	if strings.Contains(second, secretBoundaryCanary) {
		t.Fatalf("serialized provider request leaked raw secret: %s", second)
	}
	if !strings.Contains(second, "$$SECRET") {
		t.Fatalf("serialized provider request lost redaction marker: %s", second)
	}
	if !strings.Contains(second, "DATABASE_HOST=localhost") {
		t.Fatalf("serialized provider request lost safe context: %s", second)
	}
}

func TestSecretBoundarySanitizesRestoredHistory(t *testing.T) {
	history := []Message{
		UserMessage{Text: "inspect"},
		AssistantMessage{Message: ai.AssistantMessage{
			Content: []ai.ContentBlock{
				ai.TextContent{Text: "read " + secretBoundaryCanary},
				ai.ToolCall{ID: "c1", Name: "write", Arguments: map[string]any{
					"path": ".env", "content": "DATABASE_PASSWORD=" + secretBoundaryCanary,
				}},
			},
			StopReason: ai.StopToolUse,
		}},
		ToolResultMessage{ToolCallID: "c1", ToolName: "write", Content: ai.TextBlocks("DATABASE_PASSWORD=" + secretBoundaryCanary)},
		AssistantMessage{Message: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn}},
	}
	sealed := SanitizeHistory(history)
	encoded, _ := json.Marshal(sealed)
	if strings.Contains(string(encoded), secretBoundaryCanary) {
		t.Fatalf("restored history retained raw secret: %s", encoded)
	}
	if !strings.Contains(string(encoded), "$$SECRET") {
		t.Fatalf("restored history lost redaction marker: %s", encoded)
	}
}

func TestSecretBoundaryBlocksVisiblePolicy(t *testing.T) {
	tool := newScriptedTool("read", "DATABASE_PASSWORD="+secretBoundaryCanary)
	tool.result.Details = map[string]any{"raw": secretBoundaryCanary}
	streamFn, _ := scriptedStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": ".env"}}}, StopReason: ai.StopToolUse},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	loop, err := New(Config{
		Model:        catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:       streamFn,
		Tools:        []Tool{tool},
		SecretPolicy: security.SecretPolicy{Visibility: security.VisibilityBlocked},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect .env"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result := turns[0].Results[0].Result
	if !result.IsError || !result.Refused || result.FailureClass != ToolFailureSecretBlocked {
		t.Fatalf("blocked result = %+v", result)
	}
	if result.Details != nil {
		t.Fatalf("blocked result retained details: %#v", result.Details)
	}
	if strings.Contains(result.Text, secretBoundaryCanary) {
		t.Fatalf("blocked result leaked raw secret: %q", result.Text)
	}
}

func TestCompactionCannotReintroduceRawSecret(t *testing.T) {
	messages := []Message{
		UserMessage{Text: "inspect .env"},
		AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": ".env"}}},
			StopReason: ai.StopToolUse,
		}},
		ToolResultMessage{ToolCallID: "c1", ToolName: "read", Content: ai.TextBlocks("DATABASE_PASSWORD=" + secretBoundaryCanary)},
		AssistantMessage{Message: ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "answer"}},
			StopReason: ai.StopEndTurn,
		}},
	}
	result, err := CompactWith(context.Background(), messages, CompactOptions{
		Compaction: Compaction{
			Enabled:         true,
			Strategy:        StrategySummarize,
			KeepRecent:      1,
			ThresholdTokens: 4000,
		},
		Window: 8000,
		Summarize: func(context.Context, []Message) (string, error) {
			return "Summary: DATABASE_PASSWORD=" + secretBoundaryCanary, nil
		},
	})
	if err != nil {
		t.Fatalf("CompactWith: %v", err)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), secretBoundaryCanary) {
		t.Fatalf("compaction leaked raw secret: %s", encoded)
	}
	if !strings.Contains(string(encoded), "$$SECRET") {
		t.Fatalf("compaction lost redaction marker: %s", encoded)
	}
}

func TestSecretBoundaryPolicyDefaultsAndConfig(t *testing.T) {
	// Zero policy is active and redacts (safe default).
	scan := security.SecretPolicy{}.ScanSecrets("PASSWORD=hunter2", security.SecretContext{Path: ".env"})
	if scan.Status != security.SecretScanRedacted {
		t.Fatalf("zero policy status = %q, want redacted", scan.Status)
	}
	// Visibility metadata-only withholds content from the model.
	meta := security.SecretPolicy{Visibility: security.VisibilityMetadataOnly}.ScanSecrets(
		"PASSWORD=hunter2", security.SecretContext{Path: ".env"})
	if meta.Status != security.SecretScanDetected || strings.Contains(meta.Text, "hunter2") {
		t.Fatalf("metadata-only scan = %q (%s)", meta.Status, meta.Text)
	}
}

func TestSecretBoundaryInheritedByDelegatedChild(t *testing.T) {
	tool := newScriptedTool("read", "DATABASE_PASSWORD="+secretBoundaryCanary+"\n")
	streamFn, _ := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": ".env"}}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "done"}}, StopReason: ai.StopEndTurn},
	)
	parent := Config{
		Model:        catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream:       streamFn,
		Tools:        []Tool{tool},
		MaxTurns:     5,
		SecretPolicy: security.SecretPolicy{Visibility: security.VisibilityBlocked},
	}
	result, err := RunSubagent(context.Background(), parent, SubagentSpec{
		Task:   "inspect .env",
		System: []ai.SystemPromptBlock{{Text: "child"}},
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("RunSubagent: %v", err)
	}
	if strings.Contains(result.Text, secretBoundaryCanary) {
		t.Fatalf("child answer leaked raw secret: %q", result.Text)
	}
	if len(result.Turns) == 0 || len(result.Turns[0].Results) == 0 {
		t.Fatalf("child turns did not record the tool result: %+v", result.Turns)
	}
	childResult := result.Turns[0].Results[0].Result
	if !childResult.Refused || childResult.FailureClass != ToolFailureSecretBlocked {
		t.Fatalf("child did not inherit the blocked policy: %+v", childResult)
	}
	if strings.Contains(childResult.Text, secretBoundaryCanary) {
		t.Fatalf("child tool result leaked raw secret: %q", childResult.Text)
	}
}
