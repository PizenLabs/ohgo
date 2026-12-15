package main

import (
	"context"
	"errors"
	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/startup"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewSummarizerSendsTheConversation(t *testing.T) {
	// The summarizer must give the model the actual history: a summary built
	// from anything else would lose the context compaction is meant to
	// preserve.
	var gotRequest ai.Request
	registry := ai.NewRegistry()
	registry.SetAPIKey("anthropic", "test")

	stub := func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		gotRequest = req
		return ai.NewCompletedStream(ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "a summary"}},
		}), nil
	}
	summarize := newSummarizer(stub, catalog.MustResolve("anthropic/claude-sonnet-4-5"))

	text, err := summarize(context.Background(), []agent.Message{
		agent.UserMessage{Text: "read a.go"},
		agent.AssistantMessage{Message: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "reading"}},
		}},
		agent.ToolResultMessage{
			ToolCallID: "c1", ToolName: "read",
			Content: []ai.ContentBlock{ai.TextContent{Text: "package a"}},
		},
		agent.Notification{Text: "UI chatter that must never reach the model"},
	})
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if text != "a summary" {
		t.Errorf("summary = %q, want the model's output", text)
	}

	if !strings.Contains(gotRequest.System[1].Text, "Summarise") {
		t.Errorf("system prompt = %q, want the summarisation instruction", gotRequest.System[1].Text)
	}
	sent := gotRequest.Messages[0].(ai.UserMessage).Text()
	for _, want := range []string{"read a.go", "reading", "package a"} {
		if !strings.Contains(sent, want) {
			t.Errorf("summarizer input missing %q: %s", want, sent)
		}
	}
	// A UI-only message must not be summarised: it was never sent to the model.
	if strings.Contains(sent, "UI chatter") {
		t.Errorf("a UI-only message reached the summarizer: %s", sent)
	}
}

func TestNewSummarizerPropagatesStreamFailure(t *testing.T) {
	summarize := newSummarizer(func(ctx context.Context, req ai.Request) (*ai.Stream, error) {
		return nil, errSummarizeStreamFailed
	}, catalog.MustResolve("anthropic/claude-sonnet-4-5"))
	if _, err := summarize(context.Background(), []agent.Message{agent.UserMessage{Text: "x"}}); err == nil {
		t.Fatal("expected a summarizer failure to surface")
	}
}

var errSummarizeStreamFailed = errors.New("stream unavailable")

func TestPersistTurnWritesTheTranscript(t *testing.T) {
	// A replayed session must show the model's answer, so the assistant turn
	// has to be persisted alongside the tool results.
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	sess, err := store.Create("/tmp", "anthropic/claude-sonnet-4-5")
	if err != nil {
		t.Fatal(err)
	}

	turn := agent.Turn{
		Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "here is the answer"}},
			Model:   catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		},
		Answer: agent.AnswerCommitted,
	}
	persistTurn(store, sess, turn)

	// A tool round is investigation, not an answer. Its call and result are
	// persisted; its preamble is not.
	toolTurn := agent.Turn{
		Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{
				ai.TextContent{Text: "let me inspect it"},
				ai.ToolCall{ID: "c1", Name: "read", Arguments: map[string]any{"path": "a"}},
			},
			StopReason: ai.StopToolUse,
			Model:      catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		},
		Answer: agent.AnswerNarration,
		Results: []agent.ToolOutcome{{
			CallID:   "c1",
			ToolName: "read",
			Result:   agent.Result{Text: "file contents"},
		}},
	}
	persistTurn(store, sess, toolTurn)

	// A terminal refusal is not conversation. The durable task carries the
	// review issues; the session must not replay the refused prose.
	persistTurn(store, sess, agent.Turn{
		Assistant: ai.AssistantMessage{
			Content: []ai.ContentBlock{ai.TextContent{Text: "the unsupported answer"}},
		},
		Answer:       agent.AnswerRejected,
		AnswerReview: "the answer asserts a claim the run did not observe",
	})

	messages, err := store.Messages(sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 3 {
		t.Fatalf("persisted %d messages, want the committed answer, the narration call, and the tool result", len(messages))
	}
	if messages[0].Role != "assistant" || messages[0].Text != "here is the answer" {
		t.Errorf("assistant turn = %+v, want the committed answer", messages[0])
	}
	if len(messages[1].Calls) != 1 || messages[1].Calls[0].ID != "c1" {
		t.Errorf("assistant calls = %+v, want the tool call", messages[1])
	}
	if strings.Contains(messages[1].Text, "let me inspect it") {
		t.Errorf("tool narration was persisted as conversation: %+v", messages[1])
	}
	if messages[2].Role != "toolResult" || messages[2].Text != "file contents" {
		t.Errorf("tool result = %+v, want the executed result", messages[2])
	}
	for _, message := range messages {
		if strings.Contains(message.Text, "the unsupported answer") {
			t.Fatalf("the refused candidate was persisted: %+v", message)
		}
	}
}

// Historical replay must reconstruct only committed answers. A superseded or
// terminal candidate is internal history, not a visible turn the user can
// scroll back to or the model can replay as its own answer.
func TestReplayDoesNotResurrectInternalAnswerCandidates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	sess, err := store.Create("/tmp", "anthropic/claude-sonnet-4-5")
	if err != nil {
		t.Fatal(err)
	}
	persistTurn(store, sess, agent.Turn{
		Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "superseded draft"}}},
		Answer:    agent.AnswerSuperseded,
	})
	persistTurn(store, sess, agent.Turn{
		Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "refused draft"}}},
		Answer:    agent.AnswerRejected, AnswerReview: "the evidence did not support it",
	})
	persistTurn(store, sess, agent.Turn{
		Assistant: ai.AssistantMessage{Content: []ai.ContentBlock{ai.TextContent{Text: "committed answer"}}},
		Answer:    agent.AnswerCommitted,
	})

	stored, err := store.Messages(sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("persisted %d messages, want only the committed answer", len(stored))
	}
	history, err := session.Replay(stored)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("replayed %d messages, want one", len(history))
	}
	assistant, ok := history[0].(agent.AssistantMessage)
	if !ok || assistant.Message.Text() != "committed answer" {
		t.Fatalf("replayed answer = %+v, want the committed turn", history[0])
	}
}

// A newly opened session receives its deterministic title from the submitted
// prompt before any provider work. The title is durable and readable through a
// fresh store handle, so the Session Manager never waits for a model.
func TestOpenSessionStoresTheDeterministicLocalTitle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	opts := options{
		root:     t.TempDir(),
		model:    catalog.MustResolve("anthropic/claude-sonnet-4-5"),
		settings: config.Default(),
	}
	store, sess, closeFn, err := openSession(opts, 0)
	if err != nil {
		t.Fatalf("openSession: %v", err)
	}
	defer closeFn()
	if store == nil || sess == nil {
		t.Fatal("openSession did not create a session")
	}

	const prompt = "Use ls to inspect the project root and backend/"
	got := applyLocalSessionTitle(store, sess, prompt)
	if got != "ls project root backend" {
		t.Fatalf("applied title = %q, want %q", got, "ls project root backend")
	}

	reopened, err := session.Open(store.Path())
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	stored, err := reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.Title != "ls project root backend" {
		t.Fatalf("stored title = %q, want the deterministic local label", stored.Title)
	}
}

func TestCompactionFromSettingsHonoursOverrides(t *testing.T) {
	disabled := false
	keep := 3
	pct := 70.0
	settings := configSettingsWithCompaction(&disabled, keep, pct)

	c := compactionFromSettings(settings)
	if c.Enabled {
		t.Error("an explicit disabled compaction was overridden")
	}
	if c.KeepRecent != 3 {
		t.Errorf("keepRecent = %d, want 3", c.KeepRecent)
	}
	if c.ThresholdPercent != 70 {
		t.Errorf("thresholdPercent = %v, want 70", c.ThresholdPercent)
	}
}

func TestCompactionFromSettingsHonoursMaxContextTokens(t *testing.T) {
	limit := 16384
	settings := configSettingsWithCompaction(nil, 0, 0)
	settings.Compaction.MaxContextTokens = &limit
	if got := compactionFromSettings(settings).MaxContextTokens; got != limit {
		t.Fatalf("maxContextTokens = %d, want %d", got, limit)
	}
	zero := 0
	settings.Compaction.MaxContextTokens = &zero
	if got := compactionFromSettings(settings).MaxContextTokens; got != 0 {
		t.Fatalf("explicit maxContextTokens=0 = %d, want the cap disabled", got)
	}
}

func TestCompactionFromSettingsDefaultsWhenUnset(t *testing.T) {
	c := compactionFromSettings(configSettingsWithCompaction(nil, 0, 0))
	if !c.Enabled {
		t.Error("compaction should default to enabled")
	}
	if c.KeepRecent <= 0 {
		t.Error("keepRecent should default to a positive value")
	}
}

// configSettingsWithCompaction builds settings with a compaction override.
func configSettingsWithCompaction(enabled *bool, keepRecent int, pct float64) config.Settings {
	return config.Settings{Compaction: &config.Compaction{
		Enabled:          enabled,
		KeepRecent:       keepRecentPtr(keepRecent),
		ThresholdPercent: pctPtr(pct),
	}}
}

func keepRecentPtr(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}

func pctPtr(f float64) *float64 {
	if f <= 0 {
		return nil
	}
	return &f
}

// TestMachineStateSurvivesProjectDeletion pins the storage-scope boundary:
// rm -rf .ohgo deletes project state, never machine state. Machine settings and
// the session database live under HOME and must survive, while the project —
// including its project-local worker identity — re-initializes on the next run.
func TestMachineStateSurvivesProjectDeletion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// A genuinely machine-global setting, to prove it survives project deletion.
	if err := config.Save(config.Settings{Model: "anthropic/claude-sonnet-4-5"}); err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	first, err := startup.Ensure(root, startup.Deps{
		Stdin:  strings.NewReader("n\nAlice\nproject-a\n"),
		Stdout: io.Discard,
	})
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	if first.Project.ID == "" {
		t.Fatal("no project identity was established")
	}
	if first.Project.WorkerName() != "Alice" || first.Project.Name != "project-a" {
		t.Fatalf("project metadata = %+v, want Alice / project-a", first.Project)
	}

	sessionPath, err := session.DefaultPath()
	if err != nil {
		t.Fatalf("session path: %v", err)
	}
	store, err := session.Open(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := store.CreateWith(session.CreateOptions{
		Cwd: root, Model: "anthropic/claude-sonnet-4-5", Project: first.Project.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := session.FromAgentMessage(agent.UserMessage{Text: "remember"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(sess.ID, stored); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.RemoveAll(filepath.Join(project.Root(root), project.DirName)); err != nil {
		t.Fatal(err)
	}

	second, err := startup.Ensure(root, startup.Deps{
		Stdin:  strings.NewReader("n\nBob\nproject-b\n"),
		Stdout: io.Discard,
	})
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if !second.CreatedProject {
		t.Error("project did not re-initialize after .ohgo deletion")
	}
	if second.Project.WorkerName() != "Bob" {
		t.Errorf("worker = %q, want the re-established Bob", second.Project.WorkerName())
	}
	if second.Project.ID == first.Project.ID {
		t.Error("project identity was resurrected; deletion must mint a fresh one")
	}

	machine, err := config.Load(root)
	if err != nil {
		t.Fatalf("machine settings lost after project deletion: %v", err)
	}
	if machine.Model != "anthropic/claude-sonnet-4-5" {
		t.Errorf("machine setting = %q, want it to survive .ohgo deletion", machine.Model)
	}
	if machine.GlobalName() != "" {
		t.Errorf("worker leaked into machine settings: %q", machine.GlobalName())
	}

	reopened, err := session.Open(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	got, err := reopened.Get(sess.ID)
	if err != nil {
		t.Fatalf("session lost after project deletion: %v", err)
	}
	if got.Project != first.Project.ID {
		t.Errorf("session project = %q, want the original %q", got.Project, first.Project.ID)
	}
	msgs, err := reopened.Messages(sess.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Text != "remember" {
		t.Errorf("session transcript lost after project deletion: %+v", msgs)
	}
}

// A one-shot automatic handoff must survive in the session snapshot. Otherwise
// a turn that ran under FUZZ is listed and resumed as BUILD, and the next turn
// starts from an authority the runtime did not use.
func TestRecordRunAuthorityPersistsAnAutomaticHandoff(t *testing.T) {
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	sess, err := store.CreateWith(session.CreateOptions{
		Cwd: t.TempDir(), Model: "anthropic/claude-sonnet-4-5", Workspace: "build",
	})
	if err != nil {
		t.Fatal(err)
	}
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	recordRunAuthority(store, &sess, workspace.Fuzz, model)

	if sess.Workspace != "fuzz" || sess.Model != model.Ref() {
		t.Fatalf("in-memory authority = %s/%s, want fuzz/%s", sess.Workspace, sess.Model, model.Ref())
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Workspace != "fuzz" || got.Model != model.Ref() {
		t.Fatalf("stored authority = %s/%s, want fuzz/%s", got.Workspace, got.Model, model.Ref())
	}
}

// TestSessionContextResolvesProjectIdentity pins the session/identity
// boundary: a session is stored globally and scoped by project id, and the
// project context it resolves is the current project's local identity — never
// another project's worker.
func TestSessionContextResolvesProjectIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initProject := func(root, worker, name string) startup.Result {
		t.Helper()
		if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := startup.Ensure(root, startup.Deps{
			Stdin:  strings.NewReader("n\n" + worker + "\n" + name + "\n"),
			Stdout: io.Discard,
		})
		if err != nil {
			t.Fatalf("Ensure(%s): %v", root, err)
		}
		return res
	}
	a, b := t.TempDir(), t.TempDir()
	fa := initProject(a, "Alice", "project-a")
	fb := initProject(b, "Bob", "project-b")

	path, err := session.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	store, err := session.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.CreateWith(session.CreateOptions{
		Cwd: a, Model: "anthropic/claude-sonnet-4-5", Project: fa.Project.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateWith(session.CreateOptions{
		Cwd: b, Model: "anthropic/claude-sonnet-4-5", Project: fb.Project.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Each project's session list sees only its own session.
	listA, err := store.ListByProject(fa.Project.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].Project != fa.Project.ID {
		t.Fatalf("project A sessions = %+v, want only A's", listA)
	}
	listB, err := store.ListByProject(fb.Project.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listB) != 1 || listB[0].Project != fb.Project.ID {
		t.Fatalf("project B sessions = %+v, want only B's", listB)
	}

	// The identity a session in A resolves is A's worker, not B's.
	loaded, found, err := project.Load(a)
	if err != nil || !found {
		t.Fatalf("Load(A) = %v, %v, %v", loaded, found, err)
	}
	if loaded.WorkerName() != "Alice" {
		t.Errorf("A resolves worker %q, want Alice", loaded.WorkerName())
	}
	if listA[0].Project == fb.Project.ID {
		t.Error("A's session resolved project B's identity")
	}
}
