package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/control/autonomy"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
	"github.com/spf13/cobra"
)

func gateWithAutonomy(t *testing.T, mode autonomy.Mode) (*securityGate, string, *ledger.Store) {
	t.Helper()
	root := t.TempDir()
	opts := options{root: root, settings: config.Default(), adaptive: mode == autonomy.Adaptive}
	opts.setAuthority(workspace.Build)
	g := opts.newSecurityGate(nil)
	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	g.SetLedger(store)
	return g, root, store
}

func TestAdaptiveAutomatesAnEligibleLocalCheck(t *testing.T) {
	// The friction this removes: an ordinary `go test` inside a BUILD session
	// no longer needs a human prompt once adaptive autonomy is selected.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	d := g.Evaluate(secBashCall("go test ./internal/task"), tools.NewBashTool(root))
	if d.Outcome != security.OutcomeAuto {
		t.Fatalf("outcome = %s (%s), want AUTO", d.Outcome, d.Reason)
	}
	if d.Rule != "adaptive_eligible" {
		t.Fatalf("rule = %s, want adaptive_eligible", d.Rule)
	}
}

func TestAdaptiveStillPromptsForDestructiveNetworkAndSecrets(t *testing.T) {
	// Authority is unchanged and the envelope is bounded: these are the cases
	// where a prompt is the point, not friction.
	cases := []struct {
		name    string
		command string
	}{
		{"destructive", "rm -rf internal"},
		{"network", "curl https://example.com"},
		{"credentials", "printenv"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
			d := g.Evaluate(secBashCall(tc.command), tools.NewBashTool(root))
			if d.Outcome != security.OutcomeApprove {
				t.Fatalf("outcome = %s (%s), want APPROVE", d.Outcome, d.Reason)
			}
		})
	}
}

func TestManualModeKeepsEveryApproval(t *testing.T) {
	g, root, _ := gateWithAutonomy(t, autonomy.Manual)
	if d := g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root)); d.Outcome != security.OutcomeApprove {
		t.Fatalf("manual outcome = %s, want APPROVE", d.Outcome)
	}
	if d := g.Evaluate(secWriteCall("a.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeApprove {
		t.Fatalf("manual write outcome = %s, want APPROVE", d.Outcome)
	}
}

func TestAdaptiveNeverWidensAuthority(t *testing.T) {
	// Eligibility runs after the authority gate. A path outside the workspace
	// stays denied, not approved and not automated.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	d := g.Evaluate(secWriteCall("../escape.go"), tools.NewWriteTool(root))
	if d.Outcome != security.OutcomeDeny {
		t.Fatalf("outside write outcome = %s, want DENY", d.Outcome)
	}
}

func TestLedgerRecordsDecisionAndResultUnderTheSameAction(t *testing.T) {
	g, root, store := gateWithAutonomy(t, autonomy.Adaptive)
	call := secBashCall("go test ./...")
	decision := g.Evaluate(call, tools.NewBashTool(root))

	g.RecordTurn(agent.Turn{Results: []agent.ToolOutcome{{
		CallID:        call.ID,
		ToolName:      call.Name,
		Authorization: &decision,
		Result:        agent.Result{AffectedPaths: []string{"a.go"}, Verifies: true},
	}}})

	records, err := store.Read(0)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want a decision and a result", len(records))
	}
	dec, res := records[0], records[1]
	if dec.Stage != ledger.StageDecision || dec.ActionClass != string(autonomy.Verify) {
		t.Fatalf("decision record = %+v", dec)
	}
	if dec.PolicyOutcome != string(security.OutcomeAuto) || dec.PolicyVersion != autonomy.PolicyVersion {
		t.Fatalf("decision policy fields = %+v", dec)
	}
	if dec.Workspace != "BUILD" || dec.Autonomy != string(autonomy.Adaptive) {
		t.Fatalf("decision context = %+v", dec)
	}
	if res.Stage != ledger.StageResult || res.ActionID != call.ID || !res.Verified {
		t.Fatalf("result record = %+v", res)
	}
	if len(res.Files) != 1 || res.Files[0] != "a.go" {
		t.Fatalf("result files = %v", res.Files)
	}
}

func TestLedgerFailureNeverChangesExecution(t *testing.T) {
	// The audit trail is evidence, not a dependency. A store whose directory
	// cannot be created must not turn an AUTO decision into a failure.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	g.SetLedger(nil)
	d := g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root))
	if d.Outcome != security.OutcomeAuto {
		t.Fatalf("outcome = %s, want AUTO with no ledger", d.Outcome)
	}
	g.RecordTurn(agent.Turn{})
}

func TestAdaptiveFlagReachesTheSecurityGate(t *testing.T) {
	// The flag is the only way to select adaptive autonomy in this phase, so a
	// parsed-but-dropped flag would silently disable the whole feature.
	t.Setenv("HOME", t.TempDir())
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	cmd.Flags().Bool("adaptive", true, "")

	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	if !opts.adaptive {
		t.Fatal("--adaptive did not set the autonomy policy")
	}
	gate := opts.newSecurityGate(nil)
	d := gate.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(opts.root))
	if d.Outcome != security.OutcomeAuto {
		t.Fatalf("outcome = %s, want AUTO from the adaptive flag", d.Outcome)
	}
}

func TestAdaptiveDefaultsOff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	cmd.Flags().Bool("adaptive", false, "")

	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	if opts.adaptive {
		t.Fatal("adaptive autonomy defaulted on")
	}
}

func TestRuntimeToggleMovesTheGateBetweenManualAndAdaptive(t *testing.T) {
	// /autonomy must change the next decision without rebuilding the gate: a
	// rebuilt gate would silently drop one-shot grants.
	root := t.TempDir()
	opts := options{root: root, settings: config.Default()}
	opts.setAuthority(workspace.Build)
	gate := opts.newSecurityGate(nil)
	call := secBashCall("go test ./...")
	tool := tools.NewBashTool(root)

	if d := gate.Evaluate(call, tool); d.Outcome != security.OutcomeApprove {
		t.Fatalf("manual outcome = %s, want APPROVE", d.Outcome)
	}
	gate.SetAutonomyMode(autonomy.Adaptive)
	if got := gate.AutonomyMode(); got != autonomy.Adaptive {
		t.Fatalf("mode = %q, want adaptive", got)
	}
	if d := gate.Evaluate(call, tool); d.Outcome != security.OutcomeAuto {
		t.Fatalf("adaptive outcome = %s, want AUTO", d.Outcome)
	}
	gate.SetAutonomyMode(autonomy.Manual)
	if d := gate.Evaluate(call, tool); d.Outcome != security.OutcomeApprove {
		t.Fatalf("manual again outcome = %s, want APPROVE", d.Outcome)
	}
}

func TestObservationsJoinFailuresToTheirDecision(t *testing.T) {
	records := []ledger.Record{
		{Stage: ledger.StageDecision, ActionID: "a1", ActionClass: "verify", Tool: "bash", Risk: "MEDIUM", PolicyOutcome: "AUTO"},
		{Stage: ledger.StageResult, ActionID: "a1", Failed: true},
		{Stage: ledger.StageDecision, ActionID: "a2", ActionClass: "safe_write", Tool: "write", Risk: "MEDIUM", PolicyOutcome: "APPROVE"},
		{Stage: ledger.StageResult, ActionID: "a2", Failed: false},
	}
	observations := observationsFrom(records)
	if len(observations) != 2 {
		t.Fatalf("got %d observations, want one per decision", len(observations))
	}
	if !observations[0].Failed || observations[0].Class != autonomy.Verify {
		t.Fatalf("first observation = %+v, want the failed verify", observations[0])
	}
	if observations[1].Failed {
		t.Fatalf("second observation = %+v, want no failure", observations[1])
	}
}

func TestDecisionFrontierContinuesStructureOnlyInAdaptiveMode(t *testing.T) {
	// P2: a bounded, reversible layout decision is machine work in adaptive
	// mode and a human question in manual mode. The alternative dimension is
	// always human because the request itself opened the trade-off.
	const text = "Create a CLI that converts CSV to JSON."
	contract := workspace.ContractFor(workspace.Build)

	manual := &harness{root: t.TempDir(), workspace: "build"}
	opts := options{root: t.TempDir(), settings: config.Default()}
	opts.setAuthority(workspace.Build)
	manual.security = opts.newSecurityGate(nil)
	if _, ok := turnTransition(manual, contract, text); !ok {
		t.Fatal("manual mode did not surface the structure decision")
	}

	adaptive := &harness{root: t.TempDir(), workspace: "build"}
	opts = options{root: t.TempDir(), settings: config.Default(), adaptive: true}
	opts.setAuthority(workspace.Build)
	adaptive.security = opts.newSecurityGate(nil)
	if _, ok := turnTransition(adaptive, contract, text); ok {
		t.Fatal("adaptive mode asked about a bounded, reversible layout decision")
	}
}

func TestLearningCheckpointIsScopedToTheCurrentTask(t *testing.T) {
	// The reflection must describe the task that just finished, not another
	// task's history. A clean task stays silent even when another task had a
	// denial.
	root := t.TempDir()
	opts := options{root: root, settings: config.Default()}
	opts.setAuthority(workspace.Build)
	gate := opts.newSecurityGate(nil)
	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	gate.SetLedger(store)
	gate.SetTaskSource(func() string { return "task-1" })

	appendDecision := func(taskID, class string, outcome security.Outcome) {
		t.Helper()
		if err := store.Append(ledger.Record{
			Stage: ledger.StageDecision, ActionID: taskID + class + string(outcome),
			TaskID: taskID, Tool: "bash", ActionClass: class,
			Risk: "MEDIUM", PolicyOutcome: string(outcome),
		}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	appendDecision("task-1", "verify", security.OutcomeAuto)
	appendDecision("task-1", "safe_write", security.OutcomeAuto)
	appendDecision("task-2", "destructive", security.OutcomeDeny)

	if _, ok := learningCheckpoint(gate); ok {
		t.Fatal("another task's denial produced a checkpoint")
	}

	appendDecision("task-1", "destructive", security.OutcomeDeny)
	msg, ok := learningCheckpoint(gate)
	if !ok || !strings.Contains(msg, "non-blocking") {
		t.Fatalf("checkpoint = %q, %v", msg, ok)
	}
}

func TestActivityRowsJoinDecisionAndResult(t *testing.T) {
	// One execution is one human row: the outcome and verification from the
	// result stage belong to the decision that authorized it.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	call := secBashCall("go test ./...")
	decision := g.Evaluate(call, tools.NewBashTool(root))
	g.RecordTurn(agent.Turn{Results: []agent.ToolOutcome{{
		CallID:        call.ID,
		ToolName:      call.Name,
		Authorization: &decision,
		Result:        agent.Result{Verifies: true},
	}}})

	rows, err := ledgerRows(g, "", false, 20)
	if err != nil {
		t.Fatalf("ledgerRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want one row per action", len(rows))
	}
	row := rows[0]
	if row.Tool != "bash" || row.Outcome != string(security.OutcomeAuto) || row.Autonomy != string(autonomy.Adaptive) {
		t.Fatalf("row = %+v", row)
	}
	if !row.Verified || row.Failed {
		t.Fatalf("verification = verified:%v failed:%v", row.Verified, row.Failed)
	}
	if row.Detail != "go test ./..." {
		t.Fatalf("detail = %q", row.Detail)
	}
}

func TestLedgerWriteFailureIsDiagnosableAndFailSoft(t *testing.T) {
	// A failed append must not change the authorization outcome, and it must
	// not be indistinguishable from "nothing ran yet".
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	path := filepath.Join(root, ".ohgo", ledger.FileName)
	// Open creates the directory lazily, not the file, so the path is free to
	// become a directory: every append then fails with a real I/O error.
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("replace ledger with a directory: %v", err)
	}

	d := g.Evaluate(secBashCall("go test ./..."), tools.NewBashTool(root))
	if d.Outcome != security.OutcomeAuto {
		t.Fatalf("outcome = %s, want AUTO despite a broken ledger", d.Outcome)
	}
	_, writes, failures, last := g.LedgerHealth()
	if writes != 0 || failures == 0 || last == "" {
		t.Fatalf("health = writes:%d failures:%d last:%q", writes, failures, last)
	}
	note := ledgerHealthNote(g)
	if !strings.Contains(note, "write failure") || !strings.Contains(note, path) {
		t.Fatalf("health note = %q", note)
	}
}

func TestLearningCheckpointRequiresATaskBoundary(t *testing.T) {
	// Without a task identity the ledger spans the project. Reflecting on it
	// would attribute older work to the task that just ended, so the runtime
	// stays silent instead.
	root := t.TempDir()
	opts := options{root: root, settings: config.Default()}
	opts.setAuthority(workspace.Build)
	g := opts.newSecurityGate(nil)
	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	g.SetLedger(store)
	for _, r := range []ledger.Record{
		{Stage: ledger.StageDecision, ActionID: "a1", TaskID: "old-task", ActionClass: "destructive", Risk: "HIGH", PolicyOutcome: "DENY"},
		{Stage: ledger.StageDecision, ActionID: "a2", TaskID: "old-task", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO"},
	} {
		if err := store.Append(r); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if text, ok := learningCheckpoint(g); ok {
		t.Fatalf("reflection without a task boundary = %q", text)
	}
}

func TestREPLSettingsAndActivityUseTheSamePolicy(t *testing.T) {
	// The plain REPL has no modal, but it must not expose a second control
	// plane: /settings changes the same gate policy Shift+Tab changes, and
	// /activity reads the same durable store.
	g, _, _ := gateWithAutonomy(t, autonomy.Manual)
	g.SetTaskSource(func() string { return "t1" })
	var out strings.Builder
	h := &harness{security: g, workspace: "BUILD"}
	input := "/settings\n/settings autonomy adaptive\n/activity\n/quit\n"
	if err := repl(h, &out, strings.NewReader(input), nil); err != nil {
		t.Fatalf("repl: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "autonomy: manual") {
		t.Fatalf("settings did not report the initial policy:\n%s", text)
	}
	if g.AutonomyMode() != autonomy.Adaptive {
		t.Fatalf("settings did not move the gate policy: %s", g.AutonomyMode())
	}
	if !strings.Contains(text, "no actions recorded") || !strings.Contains(text, "current task") {
		t.Fatalf("activity did not read the shared task store:\n%s", text)
	}
}

func TestActivityShowsRefusedApprovalAsDenied(t *testing.T) {
	// Evaluate records the pre-execution APPROVE; the loop records the refusal
	// as DENY on the result stage. The human projection must show the outcome
	// that actually applied, not the request that preceded it.
	g, root, _ := gateWithAutonomy(t, autonomy.Manual)
	call := secBashCall("go test ./...")
	decision := g.Evaluate(call, tools.NewBashTool(root))
	if decision.Outcome != security.OutcomeApprove {
		t.Fatalf("decision = %s, want APPROVE", decision.Outcome)
	}
	refused := decision
	refused.Outcome = security.OutcomeDeny
	refused.Rule = "approval_rejected"
	refused.Reason = "the operation was not approved"
	g.RecordTurn(agent.Turn{Results: []agent.ToolOutcome{{
		CallID:        call.ID,
		ToolName:      call.Name,
		Authorization: &refused,
		Result:        agent.Result{IsError: true, FailureClass: agent.ToolFailureAuthorization},
	}}})

	rows, err := ledgerRows(g, "", false, 20)
	if err != nil {
		t.Fatalf("ledgerRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want one action", len(rows))
	}
	if rows[0].Outcome != string(security.OutcomeDeny) {
		t.Fatalf("activity outcome = %s, want DENY", rows[0].Outcome)
	}
	if !rows[0].Failed {
		t.Fatal("a refused action did not render as failed/denied")
	}
}

func TestActivityKeepsHumanApprovalVisible(t *testing.T) {
	// A confirmed approval is evaluated twice: once for the prompt, once for
	// the grant. Activity must show that a human approved the action, not the
	// grant confirmation that made it look automatic.
	g, root, _ := gateWithAutonomy(t, autonomy.Manual)
	g.SetAsk(func(ai.ToolCall, agent.Approval) (bool, string) { return true, "" })
	call := secBashCall("go test ./...")
	decision := g.Evaluate(call, tools.NewBashTool(root))
	if decision.Outcome != security.OutcomeApprove {
		t.Fatalf("first decision = %s, want APPROVE", decision.Outcome)
	}
	grant, ok := g.Approve(call, decision)
	if !ok {
		t.Fatal("approval was not granted")
	}
	g.grants.Add(grant)
	confirmed := g.Evaluate(call, tools.NewBashTool(root))
	if confirmed.Outcome != security.OutcomeAuto || confirmed.Rule != security.RuleGrant {
		t.Fatalf("confirmation = %s/%s, want AUTO/grant", confirmed.Outcome, confirmed.Rule)
	}
	g.RecordTurn(agent.Turn{Results: []agent.ToolOutcome{{
		CallID: call.ID, ToolName: call.Name, Authorization: &confirmed,
	}}})

	rows, err := ledgerRows(g, "", false, 20)
	if err != nil {
		t.Fatalf("ledgerRows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want one action", len(rows))
	}
	if rows[0].Outcome != string(security.OutcomeApprove) {
		t.Fatalf("activity outcome = %s, want APPROVE", rows[0].Outcome)
	}
	if rows[0].Autonomy != string(autonomy.Manual) {
		t.Fatalf("activity autonomy = %s, want manual", rows[0].Autonomy)
	}
}

func TestObservationsCountAnApprovedActionOnce(t *testing.T) {
	// The grant confirmation is a second decision record for the same action.
	// Treating it as another human observation would double the approval count
	// and the attributed failures used by candidate review and reflection.
	records := []ledger.Record{
		{Stage: ledger.StageDecision, ActionID: "a1", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "APPROVE"},
		{Stage: ledger.StageDecision, ActionID: "a1", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO", PolicyRule: "grant"},
		{Stage: ledger.StageResult, ActionID: "a1", Failed: true},
	}
	observations := observationsFrom(records)
	if len(observations) != 1 {
		t.Fatalf("observations = %d, want one per action", len(observations))
	}
	if observations[0].Outcome != security.OutcomeApprove || !observations[0].Failed {
		t.Fatalf("observation = %+v", observations[0])
	}
}

func TestLearningDoesNotLeakAnotherTasksEvidence(t *testing.T) {
	// Another task's denials are not this task's reflection. The ledger is
	// project-scoped; the checkpoint is task-scoped.
	root := t.TempDir()
	opts := options{root: root, settings: config.Default()}
	opts.setAuthority(workspace.Build)
	g := opts.newSecurityGate(nil)
	store, err := ledger.Open(filepath.Join(root, ".ohgo", ledger.FileName))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	g.SetLedger(store)
	g.SetTaskSource(func() string { return "current" })
	for _, r := range []ledger.Record{
		{Stage: ledger.StageDecision, ActionID: "old1", TaskID: "other", ActionClass: "destructive", Risk: "HIGH", PolicyOutcome: "DENY"},
		{Stage: ledger.StageDecision, ActionID: "old2", TaskID: "other", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO", Failed: true},
		{Stage: ledger.StageDecision, ActionID: "cur1", TaskID: "current", Tool: "read", ActionClass: "observe", Risk: "LOW", PolicyOutcome: "AUTO"},
		{Stage: ledger.StageDecision, ActionID: "cur2", TaskID: "current", Tool: "read", ActionClass: "observe", Risk: "LOW", PolicyOutcome: "AUTO"},
	} {
		if err := store.Append(r); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	if text, ok := learningCheckpoint(g); ok {
		t.Fatalf("another task's evidence produced a reflection: %q", text)
	}
}

func TestActivitySeparatesCurrentTaskFromProjectHistory(t *testing.T) {
	g, _, store := gateWithAutonomy(t, autonomy.Adaptive)
	for _, rec := range []ledger.Record{
		{Stage: ledger.StageDecision, ActionID: "old", TaskID: "task-old", Tool: "read", ActionClass: "observe", Risk: "LOW", PolicyOutcome: "AUTO"},
		{Stage: ledger.StageDecision, ActionID: "now", TaskID: "task-now", Tool: "bash", ActionClass: "verify", Risk: "MEDIUM", PolicyOutcome: "AUTO"},
	} {
		if err := store.Append(rec); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	current, err := ledgerRows(g, "task-now", false, 20)
	if err != nil {
		t.Fatalf("current task: %v", err)
	}
	if len(current) != 1 || current[0].Tool != "bash" {
		t.Fatalf("current task rows = %+v, want only the active task", current)
	}
	all, err := ledgerRows(g, "task-now", true, 20)
	if err != nil {
		t.Fatalf("all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("project rows = %d, want both tasks", len(all))
	}
}

func TestAdaptiveWritesAreBoundedByTheTaskContract(t *testing.T) {
	// Workspace authority allows both writes. Only the file the objective
	// named may run unprompted; the other stays a human decision. This is an
	// eligibility bound, never a denial: manual approvals are unchanged.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	intent := contract.IntentContract{
		Kind: contract.ObjectiveMutation,
		MutationScope: contract.MutationScope{
			Kind:  contract.MutationScopePaths,
			Files: []string{"internal/a.go"},
		},
	}
	g.SetIntentSource(func() contract.IntentContract { return intent })

	if d := g.Evaluate(secWriteCall("internal/a.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeAuto {
		t.Fatalf("in-scope write = %s, want AUTO", d.Outcome)
	}
	if d := g.Evaluate(secWriteCall("internal/b.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeApprove {
		t.Fatalf("out-of-scope write = %s, want APPROVE (not DENY)", d.Outcome)
	}

	intent.MutationScope = contract.MutationScope{Kind: contract.MutationScopeWorkspace}
	if d := g.Evaluate(secWriteCall("internal/b.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeAuto {
		t.Fatalf("workspace-scoped mutation = %s, want AUTO", d.Outcome)
	}

	intent.Kind = contract.ObjectiveInformational
	intent.MutationScope = contract.MutationScope{Kind: contract.MutationScopeWorkspace}
	if d := g.Evaluate(secWriteCall("internal/a.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeApprove {
		t.Fatalf("informational objective write = %s, want APPROVE", d.Outcome)
	}

	// Intent never widens authority: an outside path is still denied.
	intent.Kind = contract.ObjectiveMutation
	if d := g.Evaluate(secWriteCall("../escape.go"), tools.NewWriteTool(root)); d.Outcome != security.OutcomeDeny {
		t.Fatalf("outside write = %s, want DENY", d.Outcome)
	}
}

func TestSurprisingHumanRefusalProducesOneBoundedGymQuestion(t *testing.T) {
	// The human's own decisions are a learning signal. After a clean run of
	// approvals, a refusal is surprising enough to ask one post-task question.
	// A "rule" answer suppresses future predictions for that shape; a
	// "one-off" answer restores the clean pattern. Neither changes authority.
	g, root, _ := gateWithAutonomy(t, autonomy.Manual)
	approved := true
	g.SetAsk(func(ai.ToolCall, agent.Approval) (bool, string) { return approved, "" })
	call := ai.ToolCall{ID: "c1", Name: "bash", Arguments: map[string]any{"command": "go test ./..."}}
	tool := tools.NewBashTool(root)
	decision := g.Evaluate(call, tool)
	for i := 0; i < 5; i++ {
		if _, ok := g.Approve(call, decision); !ok {
			t.Fatalf("approval %d was not granted", i)
		}
	}
	if prompt := g.TakeHumanLearningPrompt(); prompt != nil {
		t.Fatalf("an unpredicted approval produced a question: %+v", prompt)
	}
	approved = false
	if _, ok := g.Approve(call, decision); ok {
		t.Fatal("a refusal was granted")
	}
	prompt := g.TakeHumanLearningPrompt()
	if prompt == nil || len(prompt.Choices) != 2 || !strings.Contains(prompt.Detail, "5 times") {
		t.Fatalf("surprising refusal prompt = %+v", prompt)
	}
	g.AnswerHumanLearning(prompt.ID, "rule")
	if again := g.TakeHumanLearningPrompt(); again != nil {
		t.Fatalf("question repeated: %+v", again)
	}
	if _, ok := g.Approve(call, decision); ok {
		t.Fatal("second refusal was granted")
	}
	if prompt := g.TakeHumanLearningPrompt(); prompt != nil {
		t.Fatalf("a rule was ignored: %+v", prompt)
	}

	// A one-off answer puts the prediction back after clean approvals.
	g2, root2, _ := gateWithAutonomy(t, autonomy.Manual)
	approved = true
	g2.SetAsk(func(ai.ToolCall, agent.Approval) (bool, string) { return approved, "" })
	read := secReadCall("README.md")
	readDecision := g2.Evaluate(read, tools.NewReadTool(root2))
	for i := 0; i < 5; i++ {
		if _, ok := g2.Approve(read, readDecision); !ok {
			t.Fatalf("read approval %d was not granted", i)
		}
	}
	approved = false
	if _, ok := g2.Approve(read, readDecision); ok {
		t.Fatal("read refusal was granted")
	}
	readPrompt := g2.TakeHumanLearningPrompt()
	if readPrompt == nil {
		t.Fatal("the read shape did not produce a question")
	}
	g2.AnswerHumanLearning(readPrompt.ID, "one-off")
	approved = true
	if _, ok := g2.Approve(read, readDecision); !ok {
		t.Fatal("post-one-off approval was not granted")
	}
	if g2.TakeHumanLearningPrompt() != nil {
		t.Fatal("an expected approval produced a question")
	}
}

func TestAdaptiveMutatingShellCommandsFollowTheTaskScope(t *testing.T) {
	// A shell command that mutates has no single target the gate can compare to
	// an explicit task scope, so it prompts. Under a workspace-wide mutation it
	// stays eligible. A non-mutating check is unaffected.
	g, root, _ := gateWithAutonomy(t, autonomy.Adaptive)
	intent := contract.IntentContract{
		Kind: contract.ObjectiveMutation,
		MutationScope: contract.MutationScope{
			Kind:  contract.MutationScopePaths,
			Files: []string{"internal/a.go"},
		},
	}
	g.SetIntentSource(func() contract.IntentContract { return intent })
	bash := tools.NewBashTool(root)
	if d := g.Evaluate(secBashCall("gofmt -w internal/a.go"), bash); d.Outcome != security.OutcomeApprove {
		t.Fatalf("scoped mutating command = %s, want APPROVE", d.Outcome)
	}
	if d := g.Evaluate(secBashCall("go test ./..."), bash); d.Outcome != security.OutcomeAuto {
		t.Fatalf("scoped check = %s, want AUTO", d.Outcome)
	}
	intent.MutationScope = contract.MutationScope{Kind: contract.MutationScopeWorkspace}
	if d := g.Evaluate(secBashCall("gofmt -w internal/a.go"), bash); d.Outcome != security.OutcomeAuto {
		t.Fatalf("workspace-scoped mutating command = %s, want AUTO", d.Outcome)
	}
}

// A delegated ohgo child runs in a fresh process and cannot see the parent's
// --yes/--adaptive flags. The parent must export its approval mode and the
// shell tool must pass it to the child environment.
func TestApprovalModePropagatesToDelegatedProcess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	cmd.Flags().Bool("yes", true, "")
	cmd.Flags().Bool("adaptive", true, "")
	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	toolSet := buildTools(opts, ai.NewRegistry())
	var bash *tools.BashTool
	for _, tool := range toolSet {
		if candidate, ok := tool.(*tools.BashTool); ok {
			bash = candidate
			break
		}
	}
	if bash == nil {
		t.Fatal("buildTools did not include bash")
	}
	env := strings.Join(bash.Env, "\n")
	if !strings.Contains(env, "OHGO_AUTO_APPROVE=1") || !strings.Contains(env, "OHGO_ADAPTIVE=1") {
		t.Fatalf("bash env = %v, want propagated approval and adaptive flags", bash.Env)
	}
	result := bash.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"command": "printf '%s|%s' \"$OHGO_AUTO_APPROVE\" \"$OHGO_ADAPTIVE\"",
	})
	if result.IsError || !strings.Contains(result.Text, "1|1") {
		t.Fatalf("child shell did not inherit approval mode: error=%v text=%q", result.IsError, result.Text)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	link := filepath.Join(opts.root, ".ohgo", "bin", "ohgo")
	if target, err := os.Readlink(link); err != nil || target != executable {
		t.Fatalf("ohgo shim = %q, %v; want %q", target, err, executable)
	}
	if !strings.Contains(env, "PATH="+filepath.Dir(link)+string(os.PathListSeparator)) {
		t.Fatalf("bash PATH does not resolve ohgo through the shim: %v", bash.Env)
	}
}

func TestChildProcessInheritsApprovalThroughEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OHGO_AUTO_APPROVE", "1")
	t.Setenv("OHGO_ADAPTIVE", "1")
	cmd := &cobra.Command{Use: "ohgo"}
	cmd.Flags().String("workspace", "build", "")
	cmd.Flags().String("dir", t.TempDir(), "")
	opts, _, err := resolveOptions(cmd)
	if err != nil {
		t.Fatalf("resolveOptions: %v", err)
	}
	if !opts.autoApprove {
		t.Fatal("OHGO_AUTO_APPROVE was not honored by resolveOptions")
	}
	if !opts.adaptive {
		t.Fatal("OHGO_ADAPTIVE was not honored by resolveOptions")
	}
}
