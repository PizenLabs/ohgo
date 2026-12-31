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

func TestSecretBoundarySealsInitialRunHistory(t *testing.T) {
	history := []Message{
		UserMessage{Text: "inspect"},
		AssistantMessage{Message: ai.AssistantMessage{
			Content: []ai.ContentBlock{
				ai.TextContent{Text: "read DATABASE_PASSWORD=" + secretBoundaryCanary},
				ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{
					"path": ".env", "note": "DATABASE_PASSWORD=" + secretBoundaryCanary,
				}},
			},
			StopReason: ai.StopToolUse,
		}},
		ToolResultMessage{ToolCallID: "c1", ToolName: "read", Content: ai.TextBlocks("DATABASE_PASSWORD=" + secretBoundaryCanary)},
		UserMessage{Text: "continue"},
	}
	streamFn, requests := scriptedStream(ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: "done"}},
		StopReason: ai.StopEndTurn,
	})
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := loop.Run(context.Background(), history); err != nil {
		t.Fatalf("Run: %v", err)
	}
	seen := requests()
	if len(seen) == 0 {
		t.Fatal("no provider request was recorded")
	}
	body, _ := json.Marshal(seen[0])
	if strings.Contains(string(body), secretBoundaryCanary) {
		t.Fatalf("initial restored history leaked raw secret into provider request: %s", body)
	}
	if !strings.Contains(string(body), "$$SECRET") {
		t.Fatalf("initial restored history lost redaction marker: %s", body)
	}
}

func TestSecretBoundarySealsNestedDetailsAndStructuredFields(t *testing.T) {
	result := Result{
		Text: "done",
		Details: map[string]any{
			"result": map[string]any{
				"config": map[string]any{
					"database": map[string]any{
						"password": secretBoundaryCanary,
						"user":     "short-password-holder",
						"passwd":   "hunter2-not-a-keyword",
					},
				},
			},
			"list":   []any{map[string]any{"token": secretBoundaryCanary}, secretBoundaryCanary},
			"mapkey": map[string]any{secretBoundaryCanary: "value"},
			"raw":    []byte("DATABASE_PASSWORD=" + secretBoundaryCanary),
		},
		AffectedPaths: []string{"notes/" + secretBoundaryCanary + ".txt"},
		Candidates: []TargetCandidate{{
			ID: "c1", Selector: "input[name='password=" + secretBoundaryCanary + "']",
			Label: "token=" + secretBoundaryCanary,
		}},
		Verification: &VerificationEvidence{
			Command: "curl -H 'Authorization: Bearer " + secretBoundaryCanary + "'",
			Target:  TargetIdentity{Primary: "postgres://user:" + secretBoundaryCanary + "@db.example/app"},
		},
		Diagnosis: &VerificationEvidence{Command: "DATABASE_PASSWORD=" + secretBoundaryCanary},
		Runtime: &RuntimeEvidence{
			Command: "DATABASE_PASSWORD=" + secretBoundaryCanary,
			URL:     "https://user:" + secretBoundaryCanary + "@example.test/health",
		},
	}
	sealed := sealToolResult(result, "read", map[string]any{"path": ".env"}, security.DefaultSecretPolicy())
	if sealed.IsError {
		t.Fatalf("redacted nested result became an error: %+v", sealed)
	}
	encoded, _ := json.Marshal(sealed)
	if strings.Contains(string(encoded), secretBoundaryCanary) {
		t.Fatalf("nested/structured result retained raw secret: %s", encoded)
	}
	if strings.Contains(string(encoded), "hunter2-not-a-keyword") {
		t.Fatalf("nested key-context value was not redacted: %s", encoded)
	}
	if !strings.Contains(string(encoded), "short-password-holder") {
		t.Fatalf("non-secret sibling under database was lost: %s", encoded)
	}
	if !strings.Contains(string(encoded), "$$SECRET") {
		t.Fatalf("nested/structured result lost redaction marker: %s", encoded)
	}
	if details, ok := sealed.Details.(map[string]any); ok {
		if raw, ok := details["raw"].([]byte); ok && strings.Contains(string(raw), secretBoundaryCanary) {
			t.Fatalf("raw byte detail retained secret: %q", raw)
		}
	}
	if len(sealed.SecretFindings) == 0 {
		t.Fatal("nested/structured result recorded no findings")
	}
}

func TestSecretBoundarySealsModelToolArgumentsAndAnswer(t *testing.T) {
	rawArgs := map[string]any{"command": "echo DATABASE_PASSWORD=" + secretBoundaryCanary}
	tool := newScriptedTool("bash", "safe output")
	streamFn, requests := scriptedStream(
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "bash", Arguments: rawArgs}},
			StopReason: ai.StopToolUse,
		},
		ai.AssistantMessage{
			Content:    []ai.ContentBlock{ai.TextContent{Text: "done DATABASE_PASSWORD=" + secretBoundaryCanary}},
			StopReason: ai.StopEndTurn,
		},
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var progress []ToolProgress
	loop.SetToolProgressHook(func(p ToolProgress) { progress = append(progress, p) })
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "run it"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := tool.invoked(); len(got) != 1 || got[0]["command"] != rawArgs["command"] {
		t.Fatalf("execution did not see the original arguments: %#v", got)
	}
	encodedTurns, _ := json.Marshal(turns)
	if strings.Contains(string(encodedTurns), secretBoundaryCanary) {
		t.Fatalf("turns retained canary from model tool-args/answer: %s", encodedTurns)
	}
	if !strings.Contains(string(encodedTurns), "$$SECRET") {
		t.Fatalf("turns lost redaction marker: %s", encodedTurns)
	}
	encodedProgress, _ := json.Marshal(progress)
	if strings.Contains(string(encodedProgress), secretBoundaryCanary) {
		t.Fatalf("progress hook leaked canary from args/result: %s", encodedProgress)
	}
	for i, req := range requests() {
		body, _ := json.Marshal(req)
		if strings.Contains(string(body), secretBoundaryCanary) {
			t.Fatalf("provider request %d leaked canary from model output/args: %s", i, body)
		}
	}
}

func TestSecretBoundaryCompactionHonorsConfiguredPolicy(t *testing.T) {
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
		Window:       8000,
		SecretPolicy: security.SecretPolicy{Visibility: security.VisibilityMetadataOnly},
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
	if !strings.Contains(string(encoded), "METADATA_ONLY") {
		t.Fatalf("compaction did not honor configured visibility policy: %s", encoded)
	}
}

func TestSecretBoundaryHistoryArgumentsFailClosed(t *testing.T) {
	history := []Message{AssistantMessage{Message: ai.AssistantMessage{
		Content: []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{
			"command": "echo DATABASE_PASSWORD=" + secretBoundaryCanary,
		}}},
		StopReason: ai.StopToolUse,
	}}}
	sealed := SanitizeHistoryWithPolicy(history, security.SecretPolicy{Visibility: security.VisibilityBlocked})
	encoded, _ := json.Marshal(sealed)
	if strings.Contains(string(encoded), secretBoundaryCanary) {
		t.Fatalf("blocked-policy history retained raw secret: %s", encoded)
	}
}

func TestSecretBoundarySealsExternalAndSearchToolResults(t *testing.T) {
	names := []string{"mcp_read", "web_fetch", "grep", "structure"}
	tools := make([]Tool, 0, len(names))
	messages := make([]ai.AssistantMessage, 0, len(names)+1)
	for i, name := range names {
		tool := newScriptedTool(name, "normal output\nDATABASE_PASSWORD="+secretBoundaryCanary)
		tool.result.Details = map[string]any{
			"nested": map[string]any{"token": secretBoundaryCanary},
			"path":   ".env",
		}
		tools = append(tools, tool)
		messages = append(messages, toolCallMessage(ai.ToolCall{
			ID: "call-" + itoaForTest(i), Name: name, Arguments: map[string]any{"path": ".env"},
		}))
	}
	messages = append(messages, textMessage("done"))
	streamFn, requests := scriptedStream(messages...)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		Tools:  tools,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	encodedTurns, _ := json.Marshal(turns)
	if strings.Contains(string(encodedTurns), secretBoundaryCanary) {
		t.Fatalf("external/search turns leaked raw secret: %s", encodedTurns)
	}
	for i, req := range requests() {
		body, _ := json.Marshal(req)
		if strings.Contains(string(body), secretBoundaryCanary) {
			t.Fatalf("external/search provider request %d leaked raw secret: %s", i, body)
		}
	}
	if len(turns) != len(names)+1 {
		t.Fatalf("turns = %d, want %d", len(turns), len(names)+1)
	}
	for i := range names {
		result := turns[i].Results[0].Result
		if result.IsError || strings.Contains(result.Text, secretBoundaryCanary) ||
			!strings.Contains(result.Text, "$$SECRET") || !strings.Contains(result.Text, "normal output") {
			t.Fatalf("%s result = %+v", names[i], result)
		}
	}
}

func TestSecretBoundaryKeepsShellSourceResultIntact(t *testing.T) {
	source := "const STORAGE_KEY = 'harbor_save_v1';\n" +
		"if (e.key === 'm') { localStorage.setItem(STORAGE_KEY, 'muted'); }\n"
	tool := newScriptedTool("bash", source)
	streamFn, requests := scriptedStream(
		toolCallMessage(ai.ToolCall{
			ID: "bash-1", Name: "bash",
			Arguments: map[string]any{"command": "sed -n '1,120p' js/game.js"},
		}),
		textMessage("done"),
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect js/game.js"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(turns) != 2 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %+v, want one tool turn and one answer", turns)
	}
	result := turns[0].Results[0].Result
	if result.Text != source {
		t.Fatalf("shell source result was masked: %q", result.Text)
	}
	if len(result.SecretFindings) != 0 {
		t.Fatalf("shell source result recorded findings: %+v", result.SecretFindings)
	}
	seen := requests()
	if len(seen) < 2 {
		t.Fatalf("requests = %d, want the tool round and the answer request", len(seen))
	}
	body, _ := json.Marshal(seen[1])
	if !strings.Contains(string(body), "STORAGE_KEY") || strings.Contains(string(body), "$$SECRET") {
		t.Fatalf("provider request lost the shell source content: %s", body)
	}
}

// A repository inspection command like git diff has no source path argument;
// its output still needs source context for generic constants while real
// credentials in the same diff remain sealed before the provider request.
func TestSecretBoundaryKeepsGitDiffSourceAndRedactsSecrets(t *testing.T) {
	output := "diff --git a/js/game.js b/js/game.js\n" +
		"+const STORAGE_KEY = 'harbor_save_v1';\n" +
		"diff --git a/.env b/.env\n" +
		"+DATABASE_PASSWORD=" + secretBoundaryCanary + "\n"
	tool := newScriptedTool("bash", output)
	streamFn, requests := scriptedStream(
		toolCallMessage(ai.ToolCall{
			ID: "bash-1", Name: "bash",
			Arguments: map[string]any{"command": "git diff"},
		}),
		textMessage("done"),
	)
	loop, err := New(Config{
		Model:  catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		Stream: streamFn,
		Tools:  []Tool{tool},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect the diff"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result := turns[0].Results[0].Result
	if !strings.Contains(result.Text, "STORAGE_KEY = 'harbor_save_v1'") {
		t.Fatalf("git diff source constant was masked: %q", result.Text)
	}
	if strings.Contains(result.Text, secretBoundaryCanary) || !strings.Contains(result.Text, "$$SECRET") {
		t.Fatalf("git diff credential was not sealed: %q", result.Text)
	}
	seen := requests()
	if len(seen) < 2 {
		t.Fatalf("requests = %d, want the tool round and the answer request", len(seen))
	}
	body, _ := json.Marshal(seen[1])
	if strings.Contains(string(body), secretBoundaryCanary) {
		t.Fatalf("provider request leaked git diff credential: %s", body)
	}
	if !strings.Contains(string(body), "STORAGE_KEY") {
		t.Fatalf("provider request lost git diff source anchor: %s", body)
	}
}

func itoaForTest(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestSecretBoundaryResealPreservesMetadataAndFindings(t *testing.T) {
	for _, policy := range []security.SecretPolicy{
		security.DefaultSecretPolicy(),
		{Visibility: security.VisibilityMetadataOnly},
	} {
		first := sealToolResult(Result{
			Text:    "DATABASE_PASSWORD=hunter2",
			Details: map[string]any{"password": "hunter2"},
		}, "read", map[string]any{"path": ".env"}, policy)
		second := sealToolResult(first, "read", map[string]any{"path": ".env"}, policy)
		if second.Text != first.Text {
			t.Fatalf("policy %+v changed text on re-seal: %q -> %q", policy, first.Text, second.Text)
		}
		if second.SecretVisibility != first.SecretVisibility || second.SecretStatus != first.SecretStatus {
			t.Fatalf("policy %+v changed status on re-seal: %+v -> %+v", policy, first, second)
		}
		encoded, _ := json.Marshal(second)
		if strings.Contains(string(encoded), "hunter2") {
			t.Fatalf("policy %+v re-seal leaked raw secret: %s", policy, encoded)
		}
	}
}

func TestSecretBoundaryErrorResultIsSanitized(t *testing.T) {
	tool := newScriptedTool("read", "DATABASE_PASSWORD="+secretBoundaryCanary)
	tool.result.IsError = true
	tool.result.FailureClass = "tool_failed"
	tool.result.Details = map[string]any{"password": "short-password-error"}
	streamFn, _ := scriptedStream(
		ai.AssistantMessage{Content: []ai.ContentBlock{ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": ".env"}}}, StopReason: ai.StopToolUse},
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
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "inspect"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	result := turns[0].Results[0].Result
	if !result.IsError || result.FailureClass != "tool_failed" {
		t.Fatalf("error classification changed: %+v", result)
	}
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), secretBoundaryCanary) || strings.Contains(string(encoded), "short-password-error") {
		t.Fatalf("error result leaked secret: %s", encoded)
	}
	if !strings.Contains(result.Text, "$$SECRET") {
		t.Fatalf("error result lost redaction marker: %q", result.Text)
	}
}
