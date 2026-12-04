package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/jsonschema"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// observingJournal is a journal whose transaction can report a workspace
// change, the capability the recovery controller provides in production.
type observingJournal struct {
	recordingJournal
	observations []WorkspaceObservation
	observeErr   error
}

func (j *observingJournal) BeginEdit(ctx context.Context, boundary EditBoundary) (EditTransaction, error) {
	_, err := j.recordingJournal.BeginEdit(ctx, boundary)
	if err != nil {
		return nil, err
	}
	return &observingTxn{journal: j}, nil
}

type observingTxn struct {
	journal *observingJournal
}

func (t *observingTxn) Commit(context.Context) error { t.journal.commits++; return nil }
func (t *observingTxn) Abort()                       { t.journal.aborts++ }
func (t *observingTxn) Mutation() (MutationProvenance, bool) {
	return MutationProvenance{}, false
}
func (t *observingTxn) Observe(context.Context) (WorkspaceObservation, error) {
	if t.journal.observeErr != nil {
		return WorkspaceObservation{}, t.journal.observeErr
	}
	if len(t.journal.observations) == 0 {
		return WorkspaceObservation{}, nil
	}
	observation := t.journal.observations[0]
	t.journal.observations = t.journal.observations[1:]
	return observation, nil
}

// shellWriteTool executes like bash and writes a file, but reports neither a
// mutation nor a path: this is the opaque interpreter shape.
type shellWriteTool struct {
	path string
}

func (t *shellWriteTool) Name() string        { return "bash" }
func (t *shellWriteTool) Description() string { return "run a command" }
func (t *shellWriteTool) Parameters() *jsonschema.Schema {
	return jsonschema.MustCompile([]byte(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`))
}
func (t *shellWriteTool) Approval() Approval             { return Approval{Tier: TierExec} }
func (t *shellWriteTool) Exclusive(map[string]any) bool  { return false }
func (t *shellWriteTool) ActionClasses() []ActionClass   { return []ActionClass{ActionExecute} }
func (t *shellWriteTool) Capability(map[string]any) Tier { return TierExec }
func (t *shellWriteTool) Execute(ctx Context, args map[string]any) Result {
	if err := os.WriteFile(t.path, []byte("changed\n"), 0o600); err != nil {
		return ErrorResult("write: %v", err)
	}
	return Result{Text: "ok", Executes: true, Finished: true}
}

// An opaque execution in a repository-change run is observed against the
// captured boundary: the edit becomes mutation evidence with its paths and a
// diff, instead of remaining invisible to the projection and the transcript.
func TestJournalObservesAnOpaqueExecutionAndAttributesItsChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "styles.css")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := &observingJournal{observations: []WorkspaceObservation{{
		Changes: []MutationChange{{Path: "styles.css", Status: "M"}},
		Diff:    "diff --git a/styles.css b/styles.css\n--- a/styles.css\n+++ b/styles.css\n@@ -1 +1 @@\n-old\n+changed\n",
	}}}
	loop, _ := newTestLoop(t, journal, []Tool{&shellWriteTool{path: path}},
		toolCallMessage(ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{"command": "python3 edit.py"}}),
		textMessage("done"),
	)
	loop.SetGrounding(&contract.IntentGrounding{MutationIntent: true})
	turns, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the color"}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if journal.begins != 1 {
		t.Fatalf("BeginEdit calls = %d, want 1 for an executing batch in a mutation run", journal.begins)
	}
	if len(turns) == 0 || len(turns[0].Results) != 1 {
		t.Fatalf("turns = %+v, want one bash result", turns)
	}
	result := turns[0].Results[0].Result
	if !result.Mutates {
		t.Fatal("the observed opaque write was not recorded as a mutation")
	}
	if len(result.AffectedPaths) != 1 || result.AffectedPaths[0] != "styles.css" {
		t.Fatalf("affected paths = %v, want [styles.css]", result.AffectedPaths)
	}
	details, _ := result.Details.(map[string]any)
	if diff, _ := details["diff"].(string); !strings.Contains(diff, "+changed") {
		t.Fatalf("tool details diff = %q, want the observed diff", details["diff"])
	}
	if path, _ := details["path"].(string); path != "styles.css" {
		t.Fatalf("tool details path = %q, want styles.css", path)
	}
}

// An executing batch in a run that is not asking for a repository change must
// not pay for a checkpoint or a workspace scan.
func TestJournalDoesNotCoverExecutionsInAnInformationalRun(t *testing.T) {
	journal := &observingJournal{}
	loop, _ := newTestLoop(t, journal, []Tool{&shellWriteTool{path: filepath.Join(t.TempDir(), "out.txt")}},
		toolCallMessage(ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{"command": "wc -l page.html"}}),
		textMessage("done"),
	)
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "how big is the page?"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if journal.begins != 0 {
		t.Fatalf("BeginEdit calls = %d, want 0 outside a repository-change run", journal.begins)
	}
}

// The transcript's final tool report is emitted inside execute, before the
// journal observation attaches the diff. The observed mutation must be
// republished against the same call id so the UI updates the block the user is
// already looking at instead of leaving the command without its diff.
func TestJournalRepublishesTheObservedDiffToTheTranscript(t *testing.T) {
	path := filepath.Join(t.TempDir(), "styles.css")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := &observingJournal{observations: []WorkspaceObservation{{
		Changes: []MutationChange{{Path: "styles.css", Status: "M"}},
		Diff:    "diff --git a/styles.css b/styles.css\n--- a/styles.css\n+++ b/styles.css\n@@ -1 +1 @@\n-old\n+changed\n",
	}}}
	loop, _ := newTestLoop(t, journal, []Tool{&shellWriteTool{path: path}},
		toolCallMessage(ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{"command": "python3 edit.py"}}),
		textMessage("done"),
	)
	loop.SetGrounding(&contract.IntentGrounding{MutationIntent: true})
	var events []ToolProgress
	loop.SetToolProgressHook(func(progress ToolProgress) {
		events = append(events, progress)
	})
	if _, err := loop.Run(context.Background(), []Message{UserMessage{Text: "change the color"}}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var observed bool
	for _, event := range events {
		if !event.Final || event.ToolName != "bash" || !event.Result.Mutates {
			continue
		}
		details, _ := event.Result.Details.(map[string]any)
		if diff, _ := details["diff"].(string); strings.Contains(diff, "+changed") {
			observed = true
		}
	}
	if !observed {
		t.Fatalf("no final progress report carried the observed diff: %+v", events)
	}
}
