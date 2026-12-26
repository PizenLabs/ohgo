package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

func largeReadTurn(callID, path string, size int) agent.Turn {
	body := strings.Repeat("x", size)
	return readTurn(callID, path, body)
}

// The durable verdict is terminal state, not expendable evidence. Later
// source reads must not trim the conclusion away and make the answer frontier
// regress to "investigation_conclusion missing".
func TestTrimPreservesRecordedConclusion(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "SAFE", "no production-reachable defect was found", "static review only"),
	})
	for i := 0; i < 14; i++ {
		state.ObserveTurns(shape, []agent.Turn{
			largeReadTurn("read-"+itoa(i), "src/large"+itoa(i)+".go", MaxEvidenceValueBytes),
		})
	}
	if got := state.RecordedVerdict(); got != contract.VerdictSafe {
		t.Fatalf("recorded verdict = %q, want SAFE after trimming", got)
	}
	if !state.Satisfied("investigation_conclusion", ExecutionState{}) {
		t.Fatal("the recorded conclusion was trimmed out of the evidence frontier")
	}
	if got := state.Bytes(); got > MaxEvidenceBytes {
		t.Fatalf("bytes = %d, over cap %d", got, MaxEvidenceBytes)
	}
}

// A successful command satisfies execution_result; later reads must not evict
// its diagnostic item and make the requirement flip back to missing.
func TestTrimKeepsExecutedRequirementFrontier(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveTurns(shape, []agent.Turn{{Results: []agent.ToolOutcome{{
		CallID: "bash-1", ToolName: "bash", Args: map[string]any{"command": "go test ./..."},
		Result: agent.Result{
			Text: "ok example.com/app", Executes: true, Finished: true,
			Details: map[string]any{"command": "go test ./...", "exitCode": 0},
		},
	}}}})
	if !state.Satisfied("execution_result", ExecutionFromEvidence(state)) {
		t.Fatal("precondition: the executed command did not satisfy execution_result")
	}
	for i := 0; i < 14; i++ {
		state.ObserveTurns(shape, []agent.Turn{
			largeReadTurn("read-"+itoa(i), "src/large"+itoa(i)+".go", MaxEvidenceValueBytes),
		})
	}
	if !state.Satisfied("execution_result", ExecutionFromEvidence(state)) {
		t.Fatal("trimming evicted the only executed observation and regressed execution_result")
	}
	if got := state.Bytes(); got > MaxEvidenceBytes {
		t.Fatalf("bytes = %d, over cap %d", got, MaxEvidenceBytes)
	}
}

// Re-reading an identical file after its item was trimmed is restoring known
// content, not new evidence. Treating it as novel reset every investigation
// budget and let a run loop over the same files after compaction.
func TestRepeatedEvictedReadIsNotNovel(t *testing.T) {
	state := NewEvidenceState()
	readOutcome := func(callID, path string, size int) agent.ToolOutcome {
		return agent.ToolOutcome{
			CallID: callID, ToolName: "read", Args: map[string]any{"path": path},
			Result: agent.Result{Text: strings.Repeat("x", size), Details: map[string]any{
				"path": path, "totalLines": 1, "offset": 1, "limit": 2000,
			}},
		}
	}
	if !state.ObserveOutcome(readOutcome("read-a-1", "src/a.go", 1024)) {
		t.Fatal("precondition: first read was not recorded")
	}
	for i := 0; i < 12; i++ {
		state.ObserveOutcome(readOutcome("read-"+itoa(i), "src/large"+itoa(i)+".go", MaxEvidenceValueBytes))
	}
	if _, ok := state.Find("file:src/a.go"); ok {
		t.Fatal("precondition: src/a.go was not trimmed")
	}
	if state.ObserveOutcome(readOutcome("read-a-2", "src/a.go", 1024)) {
		t.Fatal("re-reading the same evicted content was reported as new evidence")
	}
	if _, ok := state.Find("file:src/a.go"); !ok {
		t.Fatal("the restored observation was not retained")
	}
}

// A reused observation replay is a derived state, not fresh evidence to put
// back into the request verbatim: the projection replaces the repeated payload
// with its summary while the original observation stays in the ledger.
func TestReusedObservationProjectsSummaryInsteadOfReplay(t *testing.T) {
	state := NewEvidenceState()
	state.ensureRequirements(TaskShape{})
	payload := "package main\n" + strings.Repeat("x", 4000)
	reused := agent.Turn{Results: []agent.ToolOutcome{{
		CallID: "read-2", ToolName: "read", Args: map[string]any{"path": "main.go"},
		Result: agent.Result{
			Text:   "This observation is unchanged since your earlier call in this run. Its payload is replayed below; do not call the tool again for it.\n\n" + payload,
			Reused: true, Useless: true, Observation: true,
			Details: map[string]any{"reused": true, "path": "main.go"},
		},
	}}}
	state.ObserveTurns(TaskShape{}, []agent.Turn{reused})
	messages := []agent.Message{agent.ToolResultMessage{
		ToolCallID: "read-2", ToolName: "read",
		Content: ai.TextBlocks(reused.Results[0].Result.Text),
	}}
	out, report := projectMessages(messages, state, DefaultProjectorOptions())
	if report.ElidedToolResults != 1 {
		t.Fatalf("elided tool results = %d, want the reused replay summarized", report.ElidedToolResults)
	}
	text := out[0].(agent.ToolResultMessage).Text()
	if strings.Contains(text, payload) {
		t.Fatal("the reused replay payload was projected verbatim")
	}
	if !strings.Contains(text, "summarized from runtime evidence") || !strings.Contains(text, "main.go") {
		t.Fatalf("projected reuse = %q, want the derived observation summary", text)
	}
}

// A static defect verdict is a limited outcome, not a permanently missing
// execution observation. The conclusion tool qualifies it as an unverified
// candidate; completion carries that limitation.
func TestStaticDefectConclusionSatisfiesExecutionRequirement(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	if state.Satisfied("execution_result", ExecutionState{}) {
		t.Fatal("precondition: execution_result satisfied without an execution")
	}
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "BUG", "the caller passes an unvalidated key to the lookup", "static source review"),
	})
	if !state.Satisfied("execution_result", ExecutionFromEvidence(state)) {
		t.Fatal("a complete static defect verdict did not satisfy the execution frontier")
	}
}

// A terminal UNRESOLVED verdict names the gaps as its outcome. Remaining
// acquisition requirements become limitations, not reasons to keep exploring
// or to refuse the report.
func TestUnresolvedConclusionMakesRemainingGapsLimitations(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveTurns(shape, []agent.Turn{
		conclusionTurn("conclude-1", "UNRESOLVED", "static review could not establish a reproducible defect", "no live server probe"),
	})
	suff := EvaluateSufficiency(shape, state, ExecutionState{}, false)
	if suff.State != Sufficient || suff.Stage != StageAnswer {
		t.Fatalf("sufficiency = %s/%s missing=%v, want SUFFICIENT/answer", suff.State, suff.Stage, suff.Missing)
	}
}

// Compaction must preserve an immutable verdict block at the top of the
// reconstruction, independent of the bounded evidence list.
func TestCompactionProjectionCarriesRecordedConclusion(t *testing.T) {
	shape := conclusionShape("Investigate potential dangerous bugs and conclude SAFE, BUG, or UNRESOLVED.")
	state := NewEvidenceState()
	state.ensureRequirements(shape)
	state.ObserveTurns(shape, []agent.Turn{
		readTurn("read-1", "database/client.go", "package database\nfunc Get() {}"),
		conclusionTurn("conclude-1", "SAFE", "no production-reachable defect was found", "static review only"),
	})
	for i := 0; i < 10; i++ {
		state.ObserveTurns(shape, []agent.Turn{
			largeReadTurn("read-after-"+itoa(i), "src/large"+itoa(i)+".go", MaxEvidenceValueBytes),
		})
	}
	projection := CompactionProjection(shape, state, "IN_PROGRESS", "", nil)
	if err := projection.Validate(); err != nil {
		t.Fatalf("projection invalid: %v", err)
	}
	text := projection.Render()
	if !strings.Contains(text, "verdict: SAFE") {
		t.Fatalf("compaction lost the verdict:\n%s", text)
	}
	if !strings.Contains(text, "Recorded investigation conclusion") {
		t.Fatalf("compaction did not isolate the conclusion block:\n%s", text)
	}
}
