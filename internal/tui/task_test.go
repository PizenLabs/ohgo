package tui

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/charmbracelet/x/ansi"
)

// The projection is the TUI's whole task surface: it must read as one compact
// block with a single status column, or the user cannot tell done from active.
func TestTaskProjectionRendersCompactTodoBlock(t *testing.T) {
	projection := &TaskProjection{
		ID:        "t1",
		Status:    "RUNNING",
		Objective: "ship phase 1",
		Items: []TaskItem{
			{State: taskStateDone, Label: "wrote the domain"},
			{State: taskStateActive, Label: "wiring the loop"},
			{State: taskStatePending, Label: "validate"},
		},
	}
	lines := taskLines(projection, DarkPalette(), Layout{ContentWidth: 80})
	joined := ansi.Strip(strings.Join(lines, "\n"))

	if !strings.Contains(joined, "ship phase 1") || !strings.Contains(joined, "running") {
		t.Fatalf("header is missing objective or status:\n%s", joined)
	}
	for _, want := range []string{"✔ wrote the domain", "◼ wiring the loop", "◻ validate"} {
		if !strings.Contains(joined, want) {
			t.Errorf("projection is missing %q:\n%s", want, joined)
		}
	}
	// One continuation column: the first todo hangs off ⎿, the rest align.
	if !strings.Contains(joined, "⎿ ✔") {
		t.Errorf("the first todo is not on the continuation column:\n%s", joined)
	}
}

// The footer belongs to the tail of the stream, not the task header. A
// completed projection must leave the header block unchanged, or a long answer
// pushes the closure line off the top of the screen.
func TestTaskHeaderNeverRendersFooter(t *testing.T) {
	projection := &TaskProjection{
		ID:        "t1",
		Status:    "COMPLETED",
		Objective: "Implemented concurrent thread execution",
		Items:     []TaskItem{{State: taskStateDone, Label: "wired the scheduler"}},
	}
	joined := ansi.Strip(strings.Join(taskLines(projection, DarkPalette(), Layout{ContentWidth: 80}), "\n"))
	if strings.Contains(joined, "✓ verified") || strings.Contains(joined, "⚠ needs review") {
		t.Fatalf("the task header still renders terminal status:\n%s", joined)
	}
	if !strings.Contains(joined, "completed") {
		t.Fatalf("the task header lost its lifecycle status:\n%s", joined)
	}
}

// The footer is emitted at the turn boundary, after the stream settles. A
// completed projection arriving mid-answer must not close the turn early.
func TestTurnFooterWaitsForSettledStream(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "what is golang and for example code", Seq: 1})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "explain Go",
	}})
	state.Apply(AssistantDelta{Text: "a long answer", Seq: 1})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "explain Go",
	}})
	if got := countFooterEntries(state); got != 0 {
		t.Fatalf("the footer emitted while the answer was still streaming: %d", got)
	}

	footer := &TurnFooter{Kind: FooterVerified, Detail: "1 tool call · read-only analysis · provenance clean"}
	state.Apply(AssistantReconcile{Text: "a long answer", Answer: agent.AnswerCommitted, Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: footer})
	if got := countFooterEntries(state); got != 1 {
		t.Fatalf("footer entries after settle = %d, want 1", got)
	}
	last := state.Entries[len(state.Entries)-1]
	if last.Kind != EntryFooter || footerText(last.Footer) != footerText(footer) {
		t.Fatalf("last entry = %+v, want the trailing footer", last)
	}
}

// The footer belongs to the turn, not to the task layer: a turn with no task
// projection still closes with exactly one footer.
func TestTurnFooterWithoutTaskProjection(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "hello", Seq: 1})
	state.Apply(AssistantDelta{Text: "hi", Seq: 1})
	state.Apply(AssistantReconcile{Text: "hi", Answer: agent.AnswerCommitted, Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: verifiedFooter(nil, "ask")})
	if got := countFooterEntries(state); got != 1 {
		t.Fatalf("footer entries = %d, want 1", got)
	}
}

// Duplicate turn boundaries must not stack footers.
func TestTurnFooterEmitsOncePerTurn(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "ship it", Seq: 1})
	state.Apply(AssistantDone{Seq: 1, Footer: verifiedFooter(nil, "build")})
	state.Apply(AssistantDone{Seq: 1, Footer: verifiedFooter(nil, "build")})
	if got := countFooterEntries(state); got != 1 {
		t.Fatalf("footer entries = %d, want exactly one", got)
	}
}

// Back-to-back turns each close with one footer, and each footer follows its
// own answer rather than the next turn's prompt.
func TestBackToBackTurnsEmitOneFooterEach(t *testing.T) {
	state := New()
	run := func(seq int, answer, detail string) {
		state.Apply(UserSubmitted{Text: "task", Seq: seq})
		state.Apply(AssistantDelta{Text: answer, Seq: seq})
		state.Apply(AssistantReconcile{Text: answer, Answer: agent.AnswerCommitted, Seq: seq})
		state.Apply(AssistantDone{Seq: seq, Footer: &TurnFooter{Kind: FooterVerified, Detail: detail}})
	}
	run(1, "first answer", "1 tool call · first verdict")
	run(2, "second answer", "2 tool calls · second verdict")

	if got := countFooterEntries(state); got != 2 {
		t.Fatalf("footer entries = %d, want one per turn", got)
	}
	joined := ansi.Strip(strings.Join(entryTexts(state), "\n"))
	firstFooter := strings.Index(joined, "first verdict")
	secondAnswer := strings.Index(joined, "second answer")
	secondFooter := strings.Index(joined, "second verdict")
	if firstFooter < 0 || secondFooter < 0 {
		t.Fatalf("a turn footer is missing:\n%s", joined)
	}
	if firstFooter > secondAnswer {
		t.Fatalf("the first footer is not at the end of its own output:\n%s", joined)
	}
	if secondFooter < secondAnswer {
		t.Fatalf("the second footer is not below its answer:\n%s", joined)
	}
}

// entryTexts projects the document to plain text for order assertions.
func entryTexts(state State) []string {
	out := make([]string, 0, len(state.Entries))
	for _, entry := range state.Entries {
		switch entry.Kind {
		case EntryUser:
			out = append(out, entry.UserText)
		case EntryAssistant:
			out = append(out, entry.AssistantText)
		case EntryFooter:
			out = append(out, footerText(entry.Footer))
		}
	}
	return out
}

// The footer is display metadata: the task block copy stays out of the
// clipboard payload.
func TestTaskBlockCopyExcludesFooterMetadata(t *testing.T) {
	entry := Entry{Kind: EntryTask, Task: &TaskProjection{
		ID:        "t1",
		Status:    "COMPLETED",
		Objective: "Implemented concurrent thread execution",
		Items:     []TaskItem{{State: taskStateDone, Label: "wired the scheduler"}},
	}}
	got := BlockCopyText(entry)
	if strings.Contains(got, "✓ verified") || strings.Contains(got, "⚠ needs review") {
		t.Fatalf("block copy leaked terminal status:\n%s", got)
	}
	if !strings.Contains(got, "Implemented concurrent thread execution") {
		t.Fatalf("block copy lost the task objective:\n%s", got)
	}
}

// On a long answer the footer must remain visible under the answer: the viewport
// follows the tail, so scrolling up reveals content above the footer, never below.
func TestLongAnswerKeepsFooterAtTheBottom(t *testing.T) {
	state := New()
	state.Apply(TerminalResized{Width: 80, Height: 30})
	state.Apply(UserSubmitted{Text: "what is golang and for example code", Seq: 1})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "explain Go",
	}})
	var answer strings.Builder
	for range 40 {
		answer.WriteString("paragraph " + strings.Repeat("x", 20) + "\n\n")
	}
	answer.WriteString("ANSWER_END\n")
	state.Apply(AssistantDelta{Text: answer.String(), Seq: 1})
	state.Apply(AssistantReconcile{Text: answer.String(), Answer: agent.AnswerCommitted, Seq: 1})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "COMPLETED", Objective: "explain Go",
	}})
	state.Apply(AssistantDone{Seq: 1, Footer: &TurnFooter{Kind: FooterVerified, Detail: "clean verdict"}})

	frame := ansi.Strip(Render(state))
	answerAt := strings.LastIndex(frame, "ANSWER_END")
	footerAt := strings.LastIndex(frame, "✓ verified · clean verdict")
	if footerAt < 0 {
		t.Fatalf("the footer is missing from the rendered frame:\n%s", frame)
	}
	if answerAt < 0 || footerAt < answerAt {
		t.Fatalf("the footer is not below the answer (answer=%d, footer=%d):\n%s", answerAt, footerAt, frame)
	}
	if got := colorName(DarkPalette().Footer.GetForeground()); got != DarkTokens().Footer {
		t.Errorf("footer foreground = %q, want the dim token DarkTokens().Footer", got)
	}
}

// countFooterEntries reports how many terminal footer rows the document holds.
func countFooterEntries(state State) int {
	n := 0
	for _, entry := range state.Entries {
		if entry.Kind == EntryFooter {
			n++
		}
	}
	return n
}

// A projection updates the one task block in place, so a long turn cannot stack
// a fresh panel on every todo change.
func TestTaskProjectedReplacesInPlace(t *testing.T) {
	state := New()
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "RUNNING", Objective: "first",
		Items: []TaskItem{{State: taskStatePending, Label: "a"}},
	}})
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "PAUSED", Objective: "first",
		Items: []TaskItem{{State: taskStateDone, Label: "a"}},
	}})

	tasks := 0
	var block *TaskProjection
	for i := range state.Entries {
		if state.Entries[i].Kind == EntryTask {
			tasks++
			block = state.Entries[i].Task
		}
	}
	if tasks != 1 {
		t.Fatalf("task entries = %d, want 1 (the projection replaces in place)", tasks)
	}
	if block == nil || block.Status != "PAUSED" || block.Items[0].State != taskStateDone {
		t.Fatalf("stale projection survived: %+v", block)
	}
}

// An interruption must pause the task and must never report completion: the
// runtime observed a cancellation, not a finished objective.
func TestRunTurnPausesTaskOnInterruption(t *testing.T) {
	begun := make(chan struct{})
	var (
		mu        sync.Mutex
		paused    bool
		completed bool
	)
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(ctx context.Context, _ ai.Request) (*ai.Stream, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			close(begun)
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		Pause: func(string) TaskProjection {
			mu.Lock()
			paused = true
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "PAUSED"}
		},
		Complete: func() TaskProjection {
			mu.Lock()
			completed = true
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "COMPLETED"}
		},
	})

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("do a long thing") }()

	select {
	case <-begun:
	case <-time.After(2 * time.Second):
		t.Fatal("the task was never begun")
	}
	p.cancelTurnNow()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runTurn did not return after cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if !paused {
		t.Error("interruption did not pause the task")
	}
	if completed {
		t.Error("interruption was reported as completion")
	}
}

// A run whose final turn stopped calling tools completes the task.
func TestRunTurnCompletesTaskOnFinalTurn(t *testing.T) {
	var (
		mu        sync.Mutex
		completed bool
	)
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "all done"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		Complete: func() TaskProjection {
			mu.Lock()
			completed = true
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "COMPLETED"}
		},
	})

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("finish it") }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runTurn hung")
	}

	mu.Lock()
	defer mu.Unlock()
	if !completed {
		t.Error("a run whose final turn stopped calling tools did not complete the task")
	}
}

// The turn boundary is the only place the terminal footer is attached, and it
// states observed telemetry rather than the answer's prose.
func TestRunTurnClosesWithVerifiedFooter(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "one goroutine owns the scheduler"}},
				Usage:   ai.Usage{Input: 10, Output: 5, Total: 15},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING", Objective: "explain the scheduler"}
		},
		Complete: func() TaskProjection {
			return TaskProjection{ID: "t1", Status: "COMPLETED", Objective: "explain the scheduler"}
		},
	})

	p.runTurn("explain the scheduler")

	// runTurn publishes events for the update goroutine; with no running
	// program the test folds them itself, exactly as Update would.
drain:
	for {
		select {
		case event := <-p.events:
			p.state.Apply(event)
		default:
			break drain
		}
	}

	var task *TaskProjection
	taskAt := -1
	for i := range p.state.Entries {
		if p.state.Entries[i].Kind == EntryTask {
			task = p.state.Entries[i].Task
			taskAt = i
		}
	}
	if task == nil {
		t.Fatal("the completed turn published no task block")
	}
	if task.Status != "COMPLETED" {
		t.Fatalf("task status = %q, want COMPLETED", task.Status)
	}

	footerAt := -1
	for i := range p.state.Entries {
		if p.state.Entries[i].Kind == EntryFooter {
			footerAt = i
		}
	}
	if footerAt < 0 {
		t.Fatalf("the completed turn appended no footer: %+v", p.state.Entries)
	}
	if footerAt < taskAt || footerAt != len(p.state.Entries)-1 {
		t.Fatalf("footer at %d is not the tail (task at %d, entries %d)", footerAt, taskAt, len(p.state.Entries))
	}
	footer := p.state.Entries[footerAt].Footer
	if footer == nil || footer.Kind != FooterVerified {
		t.Fatalf("footer = %+v, want the verified verdict", footer)
	}
	if got := footerText(footer); !strings.HasPrefix(got, "✓ verified · 0 tool calls") {
		t.Fatalf("footer = %q, want observed tool-call telemetry", got)
	}
	header := ansi.Strip(strings.Join(taskLines(task, DarkPalette(), Layout{ContentWidth: 100}), "\n"))
	if strings.Contains(header, "✓ verified") {
		t.Fatalf("the task header still rendered the footer:\n%s", header)
	}
}

// A review verdict is the terminal content of the turn, so it must appear after
// the answer and not only in the task block at the top of a long transcript.
func TestRunTurnAppendsReviewReasonAtTheEnd(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "Let me explore the repository structure and key files."}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING", Objective: "check this project"}
		},
		NeedsReview: func(reason string, _ []contract.GroundingIssue) TaskProjection {
			return TaskProjection{ID: "t1", Status: "NEEDS_REVIEW", Objective: "check this project", ReviewReason: reason}
		},
	})

	p.runTurn("check this project and analyze what this project is about?")
drain:
	for {
		select {
		case event := <-p.events:
			p.state.Apply(event)
		default:
			break drain
		}
	}

	var task *TaskProjection
	for i := range p.state.Entries {
		if p.state.Entries[i].Kind == EntryTask {
			task = p.state.Entries[i].Task
		}
	}
	if task == nil || task.Status != "NEEDS_REVIEW" {
		t.Fatalf("task = %+v, want NEEDS_REVIEW", task)
	}
	if !strings.Contains(task.ReviewReason, "EXECUTION_INTENT_WITHOUT_TOOL") {
		t.Fatalf("task review reason = %q, want the execution-protocol classification", task.ReviewReason)
	}
	last := p.state.Entries[len(p.state.Entries)-1]
	if last.Kind != EntryFooter || last.Footer == nil || last.Footer.Kind != FooterReview {
		t.Fatalf("last entry = %+v, want the review footer after the answer", last)
	}
	if !strings.HasPrefix(footerText(last.Footer), "⚠ Paused — ") {
		t.Fatalf("footer = %q, want the natural review handoff", footerText(last.Footer))
	}
	if !strings.Contains(last.Footer.Detail, "EXECUTION_INTENT_WITHOUT_TOOL") {
		t.Fatalf("footer detail = %q, want the technical review reason retained for /task", last.Footer.Detail)
	}
}

// A continuation of a review task is judged against the persisted contract, not
// the continuation prompt. A clean informational answer cannot complete a
// mutation objective that still has no observed change.
func TestResumedReviewUsesPersistedContract(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "explained"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	persisted := contract.IntentContract{
		Objective: "fix note.txt",
		Kind:      contract.ObjectiveMutation,
		Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "note.txt"}},
		Verification: []contract.VerificationRequirement{{
			Kind: contract.VerifyAny,
		}},
	}
	var (
		mu        sync.Mutex
		begunWith contract.IntentContract
		completed bool
		reviewed  string
		began     bool
	)
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{
				ID:          "t1",
				Status:      "NEEDS_REVIEW",
				Objective:   persisted.Objective,
				Contract:    persisted,
				HasContract: true,
				Snapshot:    &agent.TargetSnapshot{Root: t.TempDir()},
			}, true
		},
		Begin: func(intent contract.IntentContract, _ *agent.TargetSnapshot) TaskProjection {
			mu.Lock()
			began = true
			begunWith = intent
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		Complete: func() TaskProjection {
			mu.Lock()
			completed = true
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "COMPLETED"}
		},
		NeedsReview: func(reason string, _ []contract.GroundingIssue) TaskProjection {
			mu.Lock()
			reviewed = reason
			mu.Unlock()
			return TaskProjection{ID: "t1", Status: "NEEDS_REVIEW"}
		},
	})

	p.runTurn("continue")

	mu.Lock()
	defer mu.Unlock()
	if !began {
		t.Fatal("the continuation did not begin the task")
	}
	if begunWith.Objective != persisted.Objective || begunWith.Kind != persisted.Kind {
		t.Fatalf("continuation used %+v, want the persisted contract", begunWith)
	}
	if completed {
		t.Fatal("a mutation review task completed on an informational answer")
	}
	if reviewed == "" {
		t.Fatal("the unresolved task was not left in review")
	}
}

// A prompt with a different objective starts a new task; it is never blocked
// by the durable task and never silently attached to it. The old task is
// detached (preserved) and the new intent runs with its own contract.
func TestResumedReviewRefusesDifferentObjective(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	var (
		detached bool
		began    bool
	)
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{
				ID: "t1", Status: "NEEDS_REVIEW", Objective: "fix note.txt", HasContract: true,
				Contract: contract.IntentContract{
					Objective: "fix note.txt",
					Kind:      contract.ObjectiveMutation,
					Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "note.txt"}},
				},
			}, true
		},
		Detach: func() TaskProjection {
			detached = true
			return TaskProjection{ID: "t1", Status: "PAUSED", Objective: "fix note.txt"}
		},
		Begin: func(intent contract.IntentContract, _ *agent.TargetSnapshot) TaskProjection {
			began = true
			if intent.Objective != "what does this project do?" {
				t.Errorf("new task began with %q, want the new intent", intent.Objective)
			}
			return TaskProjection{ID: "t2", Status: "RUNNING", Objective: intent.Objective}
		},
		Pause: func(string) TaskProjection {
			return TaskProjection{ID: "t1", Status: "PAUSED"}
		},
		NeedsReview: func(string, []contract.GroundingIssue) TaskProjection {
			return TaskProjection{ID: "t2", Status: "NEEDS_REVIEW"}
		},
	})

	p.runTurn("what does this project do?")

	if !detached {
		t.Error("a new intent did not detach the durable task")
	}
	if !began {
		t.Error("a new intent did not begin a new task")
	}
}

// A paused colour/motion task must not claim a new quantified UI addition as
// an implementation refinement. The old contract is detached, the new one is a
// mutation, and the new task begins with its own tool surface.
func TestPausedTaskDoesNotAbsorbANewQuantifiedUIObjective(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	var (
		detached bool
		began    bool
	)
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{
				ID: "t1", Status: "NEEDS_REVIEW",
				Objective: "change the main color and add smooth motion", HasContract: true,
				Contract: contract.IntentContract{
					Objective: "change the main color and add smooth motion",
					Kind:      contract.ObjectiveMutation,
					Targets:   []contract.Target{{Kind: contract.TargetPath, Value: "styles.css"}},
				},
			}, true
		},
		Detach: func() TaskProjection {
			detached = true
			return TaskProjection{ID: "t1", Status: "PAUSED", Objective: "change the main color and add smooth motion"}
		},
		Begin: func(intent contract.IntentContract, _ *agent.TargetSnapshot) TaskProjection {
			began = true
			if intent.Kind != contract.ObjectiveMutation {
				t.Errorf("new task kind = %s, want mutation", intent.Kind)
			}
			if !strings.Contains(strings.ToLower(intent.Objective), "social icons") {
				t.Errorf("new task objective = %q, want the social icons request", intent.Objective)
			}
			if intent.Ambiguous {
				t.Errorf("new task contract is ambiguous: %+v", intent)
			}
			return TaskProjection{ID: "t2", Status: "RUNNING", Objective: intent.Objective}
		},
		Pause: func(string) TaskProjection { return TaskProjection{ID: "t1", Status: "PAUSED"} },
		NeedsReview: func(string, []contract.GroundingIssue) TaskProjection {
			return TaskProjection{ID: "t2", Status: "NEEDS_REVIEW"}
		},
	})

	p.runTurn("I want to add 3 social icons (Facebook, X, Telegram) to the contact section.")

	if !detached {
		t.Error("the paused task was not detached for the new objective")
	}
	if !began {
		t.Error("the new social icons objective did not begin a task")
	}
}

// A colour/motion task that ends paused must not absorb the next social-icons
// objective. The second turn opens its own mutation task and records both
// boundaries in order.
func TestSequentialTasksStartANewBoundaryForTheFollowUpObjective(t *testing.T) {
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	current := TaskResume{}
	var began []contract.IntentContract
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			if current.ID == "" {
				return TaskResume{}, false
			}
			return current, true
		},
		Detach: func() TaskProjection {
			detached := current
			current = TaskResume{}
			return TaskProjection{ID: detached.ID, Status: "PAUSED", Objective: detached.Objective}
		},
		Begin: func(intent contract.IntentContract, _ *agent.TargetSnapshot) TaskProjection {
			began = append(began, intent)
			id := "t1"
			if len(began) > 1 {
				id = "t2"
			}
			current = TaskResume{
				ID: id, Status: "RUNNING", Objective: intent.Objective,
				HasContract: true, Contract: intent,
			}
			return TaskProjection{ID: id, Status: "RUNNING", Objective: intent.Objective}
		},
		Pause: func(string) TaskProjection {
			current.Status = "PAUSED"
			return TaskProjection{ID: current.ID, Status: current.Status, Objective: current.Objective}
		},
		NeedsReview: func(string, []contract.GroundingIssue) TaskProjection {
			current.Status = "NEEDS_REVIEW"
			return TaskProjection{ID: current.ID, Status: current.Status, Objective: current.Objective}
		},
	})

	p.runTurn("change the main color to pink red and add some smooth motion effects")
	p.runTurn("I want to add 3 social icons (Facebook, X, Telegram) to the contact section.")

	if len(began) != 2 {
		t.Fatalf("task boundaries = %d, want a colour/motion task then a social-icons task: %+v", len(began), began)
	}
	if began[1].Kind != contract.ObjectiveMutation || began[1].Ambiguous {
		t.Fatalf("second boundary = %+v, want a bounded mutation", began[1])
	}
	if !strings.Contains(strings.ToLower(began[1].Objective), "social icons") {
		t.Fatalf("second objective = %q, want the social-icons request", began[1].Objective)
	}
}

// /task cancel is the explicit abandonment path: it never reports completion.
func TestTaskCommandCancelDoesNotComplete(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	var completed, cancelled bool
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{ID: "t1", Status: "NEEDS_REVIEW", Objective: "fix note.txt"}, true
		},
		Cancel: func(string) TaskProjection {
			cancelled = true
			return TaskProjection{ID: "t1", Status: "CANCELLED"}
		},
		Complete: func() TaskProjection {
			completed = true
			return TaskProjection{ID: "t1", Status: "COMPLETED"}
		},
	})
	p.taskCommand([]string{"cancel"})
	if !cancelled {
		t.Fatal("/task cancel did not close the task")
	}
	if completed {
		t.Fatal("/task cancel claimed completion")
	}
}

// /task history lists archived terminal work, and /task show can still find it
// after the live task has moved on. This is the UI half of the
// archive-before-overwrite contract: preserving the record is only useful if a
// human can reach it.
func TestReadinessH09TaskHistoryReachesArchivedWork(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Current: func() (TaskResume, bool) {
			return TaskResume{ID: "live1", Status: "RUNNING", Objective: "new work"}, true
		},
		ListResumable: func() []TaskResume {
			return []TaskResume{{ID: "open1234", Status: "PAUSED", Objective: "unfinished work"}}
		},
		ListArchived: func() []TaskResume {
			return []TaskResume{
				{ID: "open1234", Status: "PAUSED", Objective: "unfinished work"},
				{ID: "done1234", Status: "COMPLETED", Objective: "explain the parser", ObjectiveState: "PROVEN"},
			}
		},
	})

	p.taskCommand([]string{"history"})
	history := lastNotice(p)
	if !strings.Contains(history, "explain the parser") || !strings.Contains(history, "PROVEN") {
		t.Fatalf("history did not show the archived completed task: %q", history)
	}
	if strings.Contains(history, "unfinished work") {
		t.Fatalf("history listed resumable work as completed history: %q", history)
	}

	p.taskCommand([]string{"show", "done1234"})
	shown := lastNotice(p)
	if !strings.Contains(shown, "explain the parser") || !strings.Contains(shown, "done1234") {
		t.Fatalf("show could not reach the archived completed task: %q", shown)
	}
}

// A task projection is display-only: it must never flip execution state. This
// is the negative half of "TUI and task.md are projections, not authorities".
func TestTaskProjectionDoesNotChangeExecutionState(t *testing.T) {
	state := New()
	state.Apply(UserSubmitted{Text: "go", Seq: 1})
	if !state.Status.Busy {
		t.Fatal("the turn did not start busy")
	}
	state.Apply(TaskProjected{Projection: TaskProjection{
		ID: "t1", Status: "PAUSED", Objective: "x",
		Items: []TaskItem{{State: taskStatePending, Label: "pending"}},
	}})
	if !state.Status.Busy {
		t.Error("a paused task projection stopped the running turn")
	}
	if state.Cancelled {
		t.Error("a task projection cancelled the turn")
	}
}

// Context reconstruction must reach the model: the task orientation is
// injected as the turn's runtime state — not kept as a UI decoration, and not
// in the cached system prefix.
func TestRunTurnInjectsTaskContext(t *testing.T) {
	var (
		mu       sync.Mutex
		system   []ai.SystemPromptBlock
		messages []ai.Message
	)
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			mu.Lock()
			system = req.System
			messages = req.Messages
			mu.Unlock()
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "ok"}},
			}), nil
		},
		Tools: []agent.Tool{&idleTool{}},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	p := NewProgram(loop, "test", 0)
	p.SetTaskHooks(TaskHooks{
		Begin: func(contract.IntentContract, *agent.TargetSnapshot) TaskProjection {
			return TaskProjection{ID: "t1", Status: "RUNNING"}
		},
		Context: func() []string { return []string{"Objective: ship phase 1", "Next action: run tests"} },
	})

	done := make(chan struct{})
	go func() { defer close(done); p.runTurn("continue") }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("runTurn hung")
	}

	mu.Lock()
	defer mu.Unlock()
	var joined strings.Builder
	for _, block := range system {
		joined.WriteString(block.Text)
		joined.WriteString("\n")
	}
	if prefix := joined.String(); strings.Contains(prefix, "Task continuity") {
		t.Errorf("task orientation entered the cached system prefix:\n%s", prefix)
	}
	tail, ok := messages[len(messages)-1].(ai.RuntimeStateMessage)
	if !ok {
		t.Fatalf("the request has no runtime state tail: %#v", messages)
	}
	for _, want := range []string{"Task continuity", "Objective: ship phase 1", "Next action: run tests"} {
		if !strings.Contains(tail.Text, want) {
			t.Errorf("runtime state is missing %q:\n%s", want, tail.Text)
		}
	}
}

// A NEEDS_REVIEW task must say why. The status alone left the user with a full
// answer and no way to tell which evidence boundary stopped completion.
func TestTaskReviewRendersItsReason(t *testing.T) {
	reason := "answer provenance: the answer presents documentation-only term postgresql as an observed repository fact; attribute it to the documentation or verify it in the implementation"
	projection := &TaskProjection{
		ID:           "t1",
		Status:       "NEEDS_REVIEW",
		Objective:    "check this project",
		ReviewReason: reason,
	}
	joined := ansi.Strip(strings.Join(taskLines(projection, DarkPalette(), Layout{ContentWidth: 80}), "\n"))

	if !strings.Contains(joined, "needs_review") {
		t.Fatalf("the review status disappeared:\n%s", joined)
	}
	if !strings.Contains(joined, "answer provenance:") ||
		!strings.Contains(joined, "documentation-only term postgresql") {
		t.Fatalf("the review reason is not rendered:\n%s", joined)
	}
	if strings.Contains(joined, "no todos") {
		t.Fatalf("the review reason was crowded out by the todo placeholder:\n%s", joined)
	}
	// The reason wraps instead of being cut at the header width.
	flat := strings.Join(strings.Fields(joined), " ")
	if !strings.Contains(flat, strings.Join(strings.Fields(reason), " ")) {
		t.Fatalf("the full review reason was truncated:\n%s", joined)
	}
}

// A new session clears the live task header while leaving the task durable for
// /task resume. A stale header would contradict /task status in the same UI.
func TestTaskClearedRemovesLiveProjection(t *testing.T) {
	var state State
	state.Apply(TaskProjected{Projection: TaskProjection{ID: "task-1", Status: "NEEDS_REVIEW", Objective: "old objective"}})
	if state.task == nil || state.task.ID != "task-1" {
		t.Fatalf("task = %+v, want the projected task", state.task)
	}
	state.Apply(TaskCleared{})
	if state.task != nil {
		t.Fatalf("task = %+v, want no live task after clear", state.task)
	}
	if latestTaskProjection(&state) != nil {
		t.Fatal("the sticky projection survived the clear")
	}
}

// A failed detach leaves the task attached. Clearing the header would make the
// new session claim no task while the controller still owns one.
func TestNewSessionKeepsTaskWhenDetachFails(t *testing.T) {
	p := NewProgram(nil, "test", 0)
	p.state.Apply(TaskProjected{Projection: TaskProjection{ID: "task-1", Status: "RUNNING", Objective: "open work"}})
	p.task.Detach = func() TaskProjection {
		return TaskProjection{ID: "task-1", Err: "archive is unwritable"}
	}
	p.detachTaskForNewSession()
	if p.state.task == nil || p.state.task.ID != "task-1" {
		t.Fatalf("task = %+v, want the still-attached task", p.state.task)
	}
}

// A review card names the claims the answer audit rejected, one row per
// claim, using the same repair-line format the model's correction directive
// receives. A lifecycle review without claims keeps the flat reason only.
func TestTaskReviewCardRendersClaimRows(t *testing.T) {
	projection := &TaskProjection{
		ID:           "t1",
		Status:       "NEEDS_REVIEW",
		Objective:    "explain the parser",
		ReviewReason: "intent grounding: unsupported claim",
		ReviewIssues: []contract.GroundingIssue{{
			Code:        "unsupported_code_entity",
			Category:    "entity",
			Claim:       "`PaymentReconciler` harmonizes ledgers",
			Requirement: "an observed code entity",
			Action:      "inspect the coordinate or remove the identifier",
		}},
	}
	joined := ansi.Strip(strings.Join(taskLines(projection, DarkPalette(), Layout{ContentWidth: 100}), "\n"))
	for _, want := range []string{
		"needs_review",
		"intent grounding: unsupported claim",
		"[entity]",
		"PaymentReconciler",
		"required: an observed code entity",
		"action: inspect the coordinate",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("review card is missing %q:\n%s", want, joined)
		}
	}

	lifecycle := &TaskProjection{
		ID:           "t2",
		Status:       "NEEDS_REVIEW",
		Objective:    "explain the parser",
		ReviewReason: "the context could not be reduced to fit the model window",
	}
	lifecycleLines := ansi.Strip(strings.Join(taskLines(lifecycle, DarkPalette(), Layout{ContentWidth: 100}), "\n"))
	if strings.Contains(lifecycleLines, "[") {
		t.Fatalf("a lifecycle review rendered a claim row:\n%s", lifecycleLines)
	}
}

// The task card reports task-scoped tokens separately from the session
// footer, so a multi-task session cannot make one task look like it spent the
// whole session's usage.
func TestTaskLinesRenderTaskScopedTokens(t *testing.T) {
	projection := &TaskProjection{
		ID:        "t-tokens",
		Status:    "RUNNING",
		Objective: "investigate dangerous bugs",
		TokensIn:  12000,
		TokensOut: 3400,
	}
	joined := ansi.Strip(strings.Join(taskLines(projection, DarkPalette(), Layout{ContentWidth: 100}), "\n"))
	if !strings.Contains(joined, "task tokens: ↑12k · ↓3.4k") {
		t.Fatalf("task block = %q, want task-scoped token telemetry", joined)
	}
}
