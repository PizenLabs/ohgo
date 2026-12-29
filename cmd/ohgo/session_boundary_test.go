package main

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// A session switch moves the security gate's grant and ledger identity with
// the loop and provider session, so a new session cannot write the previous
// session's id or consume its pending grants.
func TestBindSessionMovesRuntimeIdentities(t *testing.T) {
	root := t.TempDir()
	opts := options{root: root, settings: config.Default(), autoApprove: true}
	gate := opts.newSecurityGate(nil)
	var mu sync.Mutex
	var seenSessionID string
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			mu.Lock()
			seenSessionID = req.SessionID
			mu.Unlock()
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content:    []ai.ContentBlock{ai.TextContent{Text: "ack"}},
				StopReason: ai.StopEndTurn,
			}), nil
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	h := &harness{loop: loop, security: gate, root: root}
	first := &session.Session{ID: 41}
	h.bindSession(first)
	if gate.sessionID != "41" {
		t.Fatalf("security session = %q, want %q", gate.sessionID, "41")
	}
	second := &session.Session{ID: 42}
	h.bindSession(second)
	if gate.sessionID != "42" {
		t.Fatalf("security session after switch = %q, want %q", gate.sessionID, "42")
	}
	if _, err := loop.Run(context.Background(), []agent.Message{agent.UserMessage{Text: "hi"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	got := seenSessionID
	mu.Unlock()
	if got != "ses_ohgo_42" {
		t.Fatalf("provider request session = %q, want ses_ohgo_42", got)
	}
}

// wireUserTexts extracts the text of user messages from an Anthropic request.
func wireUserTexts(t *testing.T, body string) []string {
	t.Helper()
	var payload struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	var out []string
	for _, message := range payload.Messages {
		if message.Role != "user" {
			continue
		}
		var text string
		if err := json.Unmarshal(message.Content, &text); err == nil {
			out = append(out, text)
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(message.Content, &blocks); err != nil {
			t.Fatalf("decode user content: %v", err)
		}
		var sb strings.Builder
		for _, block := range blocks {
			if block.Type == "text" {
				sb.WriteString(block.Text)
			}
		}
		out = append(out, sb.String())
	}
	return out
}

// runScriptedRepl drives the production REPL path over a recording provider.
func runScriptedRepl(t *testing.T, root, input string) ([]string, *harness) {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv("OHGO_HISTORY_FILE", "")
	server := newRecordingServer(t, ackStreamWire)
	registry := ai.NewRegistry()
	registry.SetBaseURL("anthropic", server.URL)

	opts := options{
		root:        root,
		model:       catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings:    config.Default(),
		autoApprove: true,
	}
	opts.setAuthority(workspace.Ask)
	opts.security = opts.newSecurityGate(nil)
	loop, err := buildLoop(opts, registry, io.Discard, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sess, err := store.CreateWith(session.CreateOptions{
		Cwd: root, Model: opts.model.Ref(), Workspace: "ASK",
	})
	if err != nil {
		t.Fatalf("session create: %v", err)
	}
	h := newHarness(registry, loop, store, &sess, &agent.UsageLog{}, &opts.settings, root, opts.model)
	h.workspace = "ASK"
	h.security = opts.security
	installPlainTurnHook(loop, io.Discard, store, func() *session.Session { return h.sess }, opts.security)

	var out strings.Builder
	if err := repl(h, &out, strings.NewReader(input), nil); err != nil {
		t.Fatalf("repl: %v", err)
	}
	server.mu.Lock()
	bodies := append([]string(nil), server.bodies...)
	server.mu.Unlock()
	return bodies, h
}

// The reported failure: in one process, "hi" → /new → the project prompt must
// send that prompt in the new session, and the first request must match a
// fresh process with no prior turn. Before the fix the loop's prefix baseline
// replaced the new session's first user message with "hi".
func TestReplNewSessionAfterGreetingMatchesColdRequest(t *testing.T) {
	const greeting = "hi"
	const prompt = "check this project and analyze what this project is about?"

	root := t.TempDir()
	warmBodies, warmHarness := runScriptedRepl(t, root, greeting+"\n/new\n"+prompt+"\n/quit\n")
	if len(warmBodies) < 2 {
		t.Fatalf("warm provider requests = %d, want greeting + new-session prompt", len(warmBodies))
	}
	warmAfterNew := wireUserTexts(t, warmBodies[1])
	if len(warmAfterNew) != 1 || !strings.Contains(warmAfterNew[0], prompt) {
		t.Fatalf("first request after /new user text = %q, want only the new prompt %q\nbody: %s",
			warmAfterNew, prompt, warmBodies[1])
	}
	for _, text := range warmAfterNew {
		if strings.TrimSpace(text) == greeting {
			t.Fatalf("the greeting leaked into the new session request: %q", warmAfterNew)
		}
	}
	if warmHarness.sess == nil || warmHarness.sess.Title == "" {
		t.Fatalf("the new session was not titled from the prompt: %+v", warmHarness.sess)
	}
	// The /new turn must be persisted to the new session, not the session that
	// existed when the loop was built.
	stored, err := warmHarness.store.Messages(warmHarness.sess.ID, 0)
	if err != nil {
		t.Fatalf("load new session messages: %v", err)
	}
	if len(stored) == 0 {
		t.Fatal("the new session stored no transcript")
	}

	coldBodies, _ := runScriptedRepl(t, t.TempDir(), prompt+"\n/quit\n")
	if len(coldBodies) < 1 {
		t.Fatal("cold provider was not called")
	}
	coldFirst := wireUserTexts(t, coldBodies[0])
	if len(coldFirst) != 1 || !strings.Contains(coldFirst[0], prompt) {
		t.Fatalf("cold-start first request user text = %q, want %q", coldFirst, prompt)
	}
	if len(warmAfterNew) != len(coldFirst) {
		t.Fatalf("warm user messages = %d, cold = %d, want identical shape",
			len(warmAfterNew), len(coldFirst))
	}
}
