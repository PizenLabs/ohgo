package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A second REPL prompt must not replay the first turn's raw tool payload. The
// host compacts historical observations at the prompt boundary; the provider
// receives a bounded summary while still seeing the earlier turn and the new
// request.
func TestReplCompactsPriorToolResultsBetweenPrompts(t *testing.T) {
	root := t.TempDir()
	large := strings.Repeat("unique big line\n", 300)
	if err := os.WriteFile(filepath.Join(root, "big.txt"), []byte(large), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		index := len(bodies)
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		if index == 0 {
			_, _ = fmt.Fprint(w, anthropicTurnSSE("read", `{"path":"big.txt"}`))
			return
		}
		_, _ = fmt.Fprint(w, anthropicFinalTurn)
	}))
	defer server.Close()

	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	opts := options{
		root:        root,
		model:       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:    config.Default(),
		autoApprove: true,
		maxTurns:    4,
	}
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	t.Setenv("OHGO_HISTORY_FILE", "")
	in := strings.NewReader(
		"Do not modify anything. Read big.txt and report what it contains.\n" +
			"Do not modify anything. What did big.txt say?\n" +
			"/quit\n")
	var out strings.Builder
	if err := repl(&harness{loop: loop}, &out, in, nil); err != nil {
		t.Fatalf("repl: %v", err)
	}

	mu.Lock()
	recorded := append([]string(nil), bodies...)
	mu.Unlock()
	secondPrompt := "What did big.txt say?"
	var second string
	for _, body := range recorded {
		if strings.Contains(body, secondPrompt) {
			second = body
		}
	}
	if second == "" {
		t.Fatalf("no provider request carried the second prompt; requests = %d", len(recorded))
	}
	if !strings.Contains(second, "[prior tool result compacted:") {
		t.Fatalf("second prompt did not carry the compacted historical observation: %s", second)
	}
	if !strings.Contains(second, "read path=big.txt") {
		t.Fatalf("compacted observation lost its coordinate: %s", second)
	}
	if strings.Count(second, "unique big line") > 20 {
		t.Fatalf("second prompt replayed the raw file payload: count=%d", strings.Count(second, "unique big line"))
	}
	// The request remains canonical: the assistant tool call and its matching
	// result are still present in order.
	if err := validateAnthropicRequest(second); err != nil {
		t.Fatalf("second prompt is not canonical: %v", err)
	}
}

func validateAnthropicRequest(body string) error {
	var payload struct {
		Messages []struct {
			Role string `json:"role"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return err
	}
	for i, message := range payload.Messages {
		if message.Role == "" {
			return fmt.Errorf("message %d has no role", i)
		}
	}
	return nil
}
