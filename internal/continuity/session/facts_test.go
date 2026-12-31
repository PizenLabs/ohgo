package session

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func TestSessionFactLogMaterializesStateAndReconcileRepairsCache(t *testing.T) {
	store := openStore(t)
	sess, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m1", Workspace: "ask", Project: "proj-1"})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	if sess.FactSeq != 1 || sess.FactHash == "" {
		t.Fatalf("created session fact head = (%d, %q), want a session.created fact", sess.FactSeq, sess.FactHash)
	}
	facts, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 1 || facts[0].Kind != FactSessionCreated || facts[0].Prev != "" {
		t.Fatalf("initial facts = %+v, want one session.created origin", facts)
	}

	stored, err := FromAgentMessage(agent.UserMessage{Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(sess.ID, stored); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := store.SetTitle(sess.ID, "Fact Ledger"); err != nil {
		t.Fatalf("SetTitle: %v", err)
	}
	if err := store.SetAuthority(sess.ID, "build", "p/m2"); err != nil {
		t.Fatalf("SetAuthority: %v", err)
	}
	if err := store.AddUsage(sess.ID, Usage{Turns: 2, Input: 100, Output: 40}); err != nil {
		t.Fatalf("AddUsage: %v", err)
	}
	if _, err := store.BindTask(sess.ID, "task-1"); err != nil {
		t.Fatalf("BindTask: %v", err)
	}
	facts, err = store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts after writes: %v", err)
	}
	if len(facts) != 6 {
		t.Fatalf("facts = %d, want creation, message, title, authority, usage, task bind", len(facts))
	}
	// The chain must be contiguous and hash-linked.
	prev := ""
	for i, fact := range facts {
		if fact.Seq != int64(i+1) || fact.Prev != prev || fact.Hash == "" {
			t.Fatalf("fact %d chain = seq %d prev %q, want seq %d prev %q", i, fact.Seq, fact.Prev, i+1, prev)
		}
		prev = fact.Hash
	}

	if reconciled, report, err := store.Reconcile(sess.ID); err != nil {
		t.Fatalf("Reconcile clean: %v", err)
	} else if report.Repaired || report.Baseline || report.Facts != len(facts) || reconciled.FactHash != facts[len(facts)-1].Hash {
		t.Fatalf("clean reconcile = %+v / %+v, want no repair at the fact head", reconciled, report)
	}

	// Simulate a stale/diverged materialized row left by an older resume:
	// every state column disagrees with the fact chain, including the prefix.
	if _, err := store.db.Exec(
		`UPDATE sessions SET title = 'stale', model = 'stale/m', workspace = 'build',
		 usage_turns = 99, task_id = 'ghost', fact_seq = 1, fact_hash = 'bogus', updated_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), sess.ID,
	); err != nil {
		t.Fatalf("corrupt materialized view: %v", err)
	}
	reconciled, report, err := store.Reconcile(sess.ID)
	if err != nil {
		t.Fatalf("Reconcile repaired: %v", err)
	}
	if !report.Repaired || report.Reason == "" {
		t.Fatalf("report = %+v, want a repaired view", report)
	}
	if reconciled.FactSeq != int64(len(facts)) || reconciled.FactHash != facts[len(facts)-1].Hash {
		t.Errorf("reconciled head = (%d,%s), want log head (%d,%s)", reconciled.FactSeq, reconciled.FactHash, len(facts), facts[len(facts)-1].Hash)
	}
	if reconciled.Title != "Fact Ledger" || reconciled.Workspace != "build" || reconciled.Model != "p/m2" {
		t.Errorf("reconciled metadata = title %q workspace %q model %q, want fact-log values", reconciled.Title, reconciled.Workspace, reconciled.Model)
	}
	if reconciled.Usage.Turns != 2 || reconciled.Usage.Input != 100 || reconciled.Usage.Output != 40 {
		t.Errorf("reconciled usage = %+v, want logged usage", reconciled.Usage)
	}
	if reconciled.TaskID != "task-1" || reconciled.TaskEpoch != 1 {
		t.Errorf("reconciled binding = (%q,%d), want task-1 epoch 1", reconciled.TaskID, reconciled.TaskEpoch)
	}
	// Repair must never rewrite history: the fact log is unchanged.
	after, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts after reconcile: %v", err)
	}
	if len(after) != len(facts) || after[len(after)-1].Hash != facts[len(facts)-1].Hash {
		t.Fatalf("reconcile changed the fact log: before %d/%s after %d/%s", len(facts), facts[len(facts)-1].Hash, len(after), after[len(after)-1].Hash)
	}
	got, err := store.Get(sess.ID)
	if err != nil {
		t.Fatalf("Get after reconcile: %v", err)
	}
	if got.Title != "Fact Ledger" || got.TaskID != "task-1" || got.FactHash != reconciled.FactHash {
		t.Fatalf("materialized row was not repaired: %+v", got)
	}
}

func TestReconcileRejectsCorruptFactChain(t *testing.T) {
	store := openStore(t)
	sess, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	if err := store.SetTitle(sess.ID, "before tamper"); err != nil {
		t.Fatalf("SetTitle: %v", err)
	}
	if _, err := store.db.Exec(`UPDATE session_facts SET payload = ? WHERE session_id = ? AND seq = 2`,
		`{"title":"tampered"}`, sess.ID); err != nil {
		t.Fatalf("tamper fact payload: %v", err)
	}
	if _, _, err := store.Reconcile(sess.ID); !errors.Is(err, ErrFactLogCorrupt) {
		t.Fatalf("Reconcile(tampered) error = %v, want ErrFactLogCorrupt", err)
	}
}

func TestLegacySessionBaselinesIntoFactLog(t *testing.T) {
	store := openStore(t)
	created := "2020-01-01T00:00:00Z"
	updated := "2020-01-02T00:00:00Z"
	result, err := store.db.Exec(
		`INSERT INTO sessions (created_at, updated_at, cwd, model, workspace, project, title, usage_turns, input_tokens) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		created, updated, "/old", "legacy/m", "fuzz", "proj-old", "Legacy Session", 3, 77,
	)
	if err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	id, _ := result.LastInsertId()

	reconciled, report, err := store.Reconcile(id)
	if err != nil {
		t.Fatalf("Reconcile legacy: %v", err)
	}
	if !report.Baseline || report.Facts != 1 || report.Repaired {
		t.Fatalf("legacy report = %+v, want a one-fact baseline", report)
	}
	if reconciled.FactSeq != 1 || reconciled.FactHash == "" {
		t.Fatalf("legacy head = (%d,%q), want a snapshot fact", reconciled.FactSeq, reconciled.FactHash)
	}
	if reconciled.Title != "Legacy Session" || reconciled.Workspace != "fuzz" || reconciled.Project != "proj-old" ||
		reconciled.Usage.Turns != 3 || reconciled.Usage.Input != 77 {
		t.Fatalf("legacy state was not preserved: %+v", reconciled)
	}
	facts, err := store.Facts(id)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 1 || facts[0].Kind != FactSessionSnapshot {
		t.Fatalf("legacy facts = %+v, want one session.snapshot", facts)
	}
	// A second reconcile must be a clean no-op.
	if _, second, err := store.Reconcile(id); err != nil || second.Repaired || second.Baseline {
		t.Fatalf("second reconcile = %+v, err %v; want clean", second, err)
	}
}

func TestStalePrefixAndTaskBindingConflictsAreRejected(t *testing.T) {
	store := openStore(t)
	first, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	stale := first.FactHash
	if _, err := store.AppendFact(first.ID, FactToolCall, ToolCallFactPayload{Tool: "read"}); err != nil {
		t.Fatalf("AppendFact: %v", err)
	}
	current, err := store.Get(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.FactHash == stale {
		t.Fatal("test setup: appending a fact did not advance the prefix")
	}
	factsBefore, _ := store.Facts(first.ID)

	// A writer holding the old prefix must not append: conflict, no state.
	if _, err := store.BindTaskAt(first.ID, "task-a", stale); !errors.Is(err, ErrStalePrefix) {
		t.Fatalf("stale BindTaskAt error = %v, want ErrStalePrefix", err)
	}
	got, _ := store.Get(first.ID)
	if got.TaskID != "" {
		t.Fatalf("stale bind changed the task binding to %q", got.TaskID)
	}
	if factsAfter, _ := store.Facts(first.ID); len(factsAfter) != len(factsBefore) {
		t.Fatalf("stale bind appended a fact: before %d after %d", len(factsBefore), len(factsAfter))
	}

	if _, err := store.BindTaskAt(first.ID, "task-a", current.FactHash); err != nil {
		t.Fatalf("BindTaskAt at current prefix: %v", err)
	}
	got, _ = store.Get(first.ID)
	if got.TaskID != "task-a" || got.TaskEpoch != 1 {
		t.Fatalf("binding = (%q,%d), want task-a epoch 1", got.TaskID, got.TaskEpoch)
	}
	if _, err := store.BindTask(first.ID, "task-b"); !errors.Is(err, ErrTaskBindingConflict) {
		t.Fatalf("binding a second task error = %v, want ErrTaskBindingConflict", err)
	}
	got, _ = store.Get(first.ID)
	if got.TaskID != "task-a" {
		t.Fatalf("conflicting bind overwrote the binding: %q", got.TaskID)
	}
	if _, err := store.DetachTaskAt(first.ID, stale); !errors.Is(err, ErrStalePrefix) {
		t.Fatalf("stale DetachTaskAt error = %v, want ErrStalePrefix", err)
	}
	head, _ := store.Get(first.ID)
	if _, err := store.DetachTaskAt(first.ID, head.FactHash); err != nil {
		t.Fatalf("DetachTaskAt: %v", err)
	}
	got, _ = store.Get(first.ID)
	if got.TaskID != "" || got.TaskEpoch != 2 {
		t.Fatalf("detached binding = (%q,%d), want empty epoch 2", got.TaskID, got.TaskEpoch)
	}

	// /new starts a separate session stream: binding a task there never
	// touches the first session's prefix or state.
	second, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith second: %v", err)
	}
	firstFacts, _ := store.Facts(first.ID)
	if _, err := store.BindTask(second.ID, "task-a"); err != nil {
		t.Fatalf("BindTask on new session: %v", err)
	}
	if secondHead, _ := store.Get(second.ID); secondHead.TaskID != "task-a" || secondHead.FactSeq != 2 {
		t.Fatalf("second session = %+v, want its own task binding", secondHead)
	}
	firstAfter, _ := store.Facts(first.ID)
	if len(firstAfter) != len(firstFacts) || firstAfter[len(firstAfter)-1].Hash != firstFacts[len(firstFacts)-1].Hash {
		t.Fatal("binding a task in the new session mutated the prior session's fact log")
	}
}

func TestAppendTurnFactsRecordsToolProbeAndDiffMetadata(t *testing.T) {
	store := openStore(t)
	sess, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	turn := agent.Turn{Results: []agent.ToolOutcome{
		{CallID: "c1", ToolName: "read", Result: agent.Result{Text: "secret file body", Observation: true}},
		{CallID: "c2", ToolName: "verify", Result: agent.Result{Text: "PASS", Verifies: true, Executes: true, Finished: true}},
		{CallID: "c3", ToolName: "edit", Result: agent.Result{
			Text: "wrote the file", Mutates: true, AffectedPaths: []string{"b.go", "a.go"},
			TransactionID: "tx-1", TransactionOutcome: agent.TransactionApplied,
		}},
		{CallID: "c4", ToolName: "verify", Result: agent.Result{
			Text: "FAIL", IsError: true, FailureClass: agent.ToolFailureVerification,
		}},
	}}
	if err := store.AppendTurnFacts(sess.ID, turn); err != nil {
		t.Fatalf("AppendTurnFacts: %v", err)
	}
	facts, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	counts := map[FactKind]int{}
	for _, fact := range facts {
		counts[fact.Kind]++
		if strings.Contains(string(fact.Payload), "secret file body") || strings.Contains(string(fact.Payload), "wrote the file") {
			t.Errorf("fact %s leaked a tool result payload: %s", fact.Kind, fact.Payload)
		}
	}
	if counts[FactToolCall] != 4 || counts[FactProbe] != 2 || counts[FactDiff] != 1 {
		t.Fatalf("fact counts = %+v, want 4 tool.call, 2 probe.result, 1 diff.observed", counts)
	}
	var diff DiffFactPayload
	for _, fact := range facts {
		if fact.Kind == FactDiff {
			if err := json.Unmarshal(fact.Payload, &diff); err != nil {
				t.Fatalf("decode diff fact: %v", err)
			}
		}
	}
	if len(diff.Paths) != 2 || diff.Paths[0] != "a.go" || diff.Paths[1] != "b.go" || !diff.Mutates || diff.Outcome != string(agent.TransactionApplied) {
		t.Fatalf("diff fact = %+v, want sorted paths and applied transaction metadata", diff)
	}
	// The event facts are part of the chain: reconcile stays consistent.
	if _, report, err := store.Reconcile(sess.ID); err != nil || report.Repaired {
		t.Fatalf("Reconcile after turn facts = %+v, err %v; want clean", report, err)
	}
}

func TestMessageAppendAddsPrefixFact(t *testing.T) {
	store := openStore(t)
	sess, err := store.CreateWith(CreateOptions{Cwd: "/work", Model: "p/m"})
	if err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	stored, _ := FromAgentMessage(agent.UserMessage{Text: "hi"})
	if err := store.Append(sess.ID, stored); err != nil {
		t.Fatalf("Append: %v", err)
	}
	facts, err := store.Facts(sess.ID)
	if err != nil {
		t.Fatalf("Facts: %v", err)
	}
	if len(facts) != 2 || facts[1].Kind != FactMessageAppended {
		t.Fatalf("facts = %+v, want creation then message.appended", facts)
	}
	var payload messageFactPayload
	if err := json.Unmarshal(facts[1].Payload, &payload); err != nil {
		t.Fatalf("decode message fact: %v", err)
	}
	if payload.Seq != 0 || payload.Role != "user" || payload.Digest == "" {
		t.Fatalf("message fact payload = %+v, want seq 0, role user, and a digest", payload)
	}
	if strings.Contains(string(facts[1].Payload), "\"hi\"") {
		t.Fatalf("message fact duplicated the transcript text: %s", facts[1].Payload)
	}
}
