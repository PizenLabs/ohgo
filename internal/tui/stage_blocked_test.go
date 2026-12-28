package tui

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// A stage-blocked turn finalizes immediately: it publishes the runtime summary
// and pending transaction badge, and does not tell the user to run a check no
// tool can execute.
func TestStageBlockedFinalizesSummaryWithoutRunCheckPrompt(t *testing.T) {
	conclusion := agent.RunConclusion{
		Status: agent.ConclusionUnresolved,
		Reason: agent.ConclusionVerificationNotEstablished,
		Summary: "environment blocker: cargo check failed 2 consecutive times on missing pre-existing path(s) " +
			"outside the current change: crates/gry-core/assets/nomic/code_tokens.txt. " +
			"Restore the missing path(s), then re-run the check; do not repeat the unchanged full workspace check.",
	}
	report := agent.ProjectionReport{
		Stage:      "blocked",
		Terminal:   true,
		StopReason: conclusion.Summary,
		Conclusion: &conclusion,
	}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Tools: []agent.Tool{&idleTool{}},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ThinkingContent{Thinking: "no tool is available"}},
			}), nil
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Tools: []agent.Tool{}, Report: report}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, "test", 0)
	program.SetTaskHooks(TaskHooks{
		LastProjection: func() (agent.ProjectionReport, bool) {
			return report, true
		},
	})
	program.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Current: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: "tx-20261228-05", ChangedFiles: 3, TypeChanges: 1}, true
		},
		Pending: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: "tx-20261228-05", ChangedFiles: 3, TypeChanges: 1}, true
		},
	})

	program.runTurn("update new version to v1.0.8")
	drainProgram(program)

	var footer *TurnFooter
	conclusionPublished := false
	for _, entry := range program.state.Entries {
		if entry.Kind == EntryFooter && entry.Footer != nil {
			footer = entry.Footer
		}
		if entry.Kind == EntryAssistant && entry.Runtime {
			conclusionPublished = true
		}
	}
	if footer == nil {
		t.Fatal("stage-blocked turn produced no terminal footer")
	}
	if footer.Kind != FooterReview {
		t.Fatalf("footer kind = %s, want review summary", footer.Kind)
	}
	if strings.Contains(footer.Next, "Run the required check") {
		t.Fatalf("stage-blocked footer still prompted a check no tool can run: %q", footer.Next)
	}
	if !strings.Contains(footer.Next, "No further tool can run") {
		t.Fatalf("stage-blocked footer next = %q, want explicit no-tool finalized guidance", footer.Next)
	}
	if !strings.Contains(footer.PendingTx, "tx pending (3 files, 1 typechanges)") {
		t.Fatalf("stage-blocked footer lost the pending tx badge: %q", footer.PendingTx)
	}
	if !conclusionPublished {
		t.Fatal("stage-blocked turn did not publish its runtime conclusion")
	}
	frame := ansi.Strip(Render(program.state))
	if !strings.Contains(frame, "UNRESOLVED · verification_not_established") {
		t.Fatalf("stage-blocked frame missing runtime conclusion:\n%s", frame)
	}
	if strings.Contains(footer.Next, "Run the required check") {
		t.Fatalf("rendered stage-blocked footer still contains misleading check prompt: %q", footer.Next)
	}
}

// A metadata-only tx blocked by a pre-existing Rust asset failure finalizes as
// a clean BLOCKED_ENV report naming the staged tx and commit/abort commands,
// without repeating unresolved boilerplate or the redundant run label.
func TestStageBlockedBlockedEnvReportFormatsTxAndBlocker(t *testing.T) {
	const txID = "tx-20261228-08"
	summary := "BLOCKED_ENV: staged in tx, ready for commit pending env fix (" + txID + ").\n" +
		"Staged: Cargo.toml, Cargo.lock, CHANGELOG.md (metadata-only; 0 typechanges, 0 out-of-scope edits).\n" +
		"Passed: scripts/release.sh check v1.0.8.\n" +
		"Environment blocker: cargo check failed on missing pre-existing path(s) outside the current change: crates/gry-core/assets/nomic/code_tokens.txt.\n" +
		"Next: restore crates/gry-core/assets/nomic/code_tokens.txt, then commit with `tx commit " + txID + "` (or discard with `tx abort " + txID + "`) and re-run cargo check."
	conclusion := agent.RunConclusion{
		Status:  agent.ConclusionBlockedEnvironment,
		Reason:  agent.ConclusionEnvironmentBlocked,
		Summary: summary,
	}
	report := agent.ProjectionReport{
		Stage:      "blocked",
		Terminal:   true,
		StopReason: "environment blocker",
		Conclusion: &conclusion,
	}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Tools: []agent.Tool{&idleTool{}},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ThinkingContent{Thinking: "blocked by missing asset"}},
			}), nil
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Tools: []agent.Tool{}, Report: report}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, "test", 0)
	program.SetTaskHooks(TaskHooks{
		LastProjection: func() (agent.ProjectionReport, bool) { return report, true },
	})
	program.SetAgentTxRunStartHandler(func(workspace.IntentContract, string) string {
		return "agent-tx: shadow (multi-file change)"
	})
	program.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Current: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: txID, ChangedFiles: 3, TypeChanges: 0}, true
		},
		Pending: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: txID, ChangedFiles: 3, TypeChanges: 0}, true
		},
	})

	program.runTurn("update new version to v1.0.8")
	drainProgram(program)

	var footer *TurnFooter
	for _, entry := range program.state.Entries {
		if entry.Kind == EntryFooter && entry.Footer != nil {
			footer = entry.Footer
		}
	}
	if footer == nil {
		t.Fatal("stage-blocked BLOCKED_ENV turn produced no terminal footer")
	}
	if !strings.Contains(footer.Headline, "Blocked") {
		t.Fatalf("footer headline = %q, want clean Blocked headline", footer.Headline)
	}
	if strings.Contains(footer.Next, "Run the required check") {
		t.Fatalf("footer still prompts a check: %q", footer.Next)
	}
	for _, want := range []string{"tx commit " + txID, "tx abort " + txID, "No further tool can run"} {
		if !strings.Contains(footer.Next, want) {
			t.Fatalf("footer next = %q, want %q", footer.Next, want)
		}
	}
	if !strings.Contains(footer.PendingTx, "tx pending (3 files, 0 typechanges)") {
		t.Fatalf("footer pending tx = %q, want canonical badge", footer.PendingTx)
	}
	if strings.Contains(footer.AgentTx, "agent-tx: shadow") {
		t.Fatalf("footer retained redundant run label: %q", footer.AgentTx)
	}

	frame := ansi.Strip(Render(program.state))
	for _, want := range []string{
		"BLOCKED_ENV",
		"staged in tx, ready for commit pending env fix",
		"Cargo.toml",
		"scripts/release.sh check v1.0.8",
		"crates/gry-core/assets/nomic/code_tokens.txt",
		txID,
		"tx commit " + txID,
		"tx abort " + txID,
		"tx pending (3 files, 0 typechanges)",
	} {
		if !strings.Contains(frame, want) {
			t.Fatalf("stage-blocked report missing %q:\n%s", want, frame)
		}
	}
	for _, unwanted := range []string{
		"UNRESOLVED", "verification_not_established", "agent-tx: shadow",
		"Run the required check",
	} {
		if strings.Contains(frame, unwanted) {
			t.Fatalf("stage-blocked report repeated %q:\n%s", unwanted, frame)
		}
	}
}

// The host's pending tx id still augments a projection summary that predates
// the badge snapshot.
func TestStageBlockedWithPendingTxAddsResolutionCommands(t *testing.T) {
	const txID = "tx-20261228-09"
	conclusion := agent.RunConclusion{
		Status:  agent.ConclusionBlockedEnvironment,
		Reason:  agent.ConclusionEnvironmentBlocked,
		Summary: "BLOCKED_ENV: staged in tx, ready for commit pending env fix. Environment blocker: missing pre-existing asset.",
	}
	report := agent.ProjectionReport{Stage: "blocked", Terminal: true, StopReason: "environment blocker", Conclusion: &conclusion}
	loop, err := agent.New(agent.Config{
		Model: ai.Model{ID: "m", Provider: "p"},
		Tools: []agent.Tool{&idleTool{}},
		Stream: func(context.Context, ai.Request) (*ai.Stream, error) {
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.ThinkingContent{Thinking: "blocked"}},
			}), nil
		},
		Project: func(agent.ProjectionRequest) agent.ProjectionResult {
			return agent.ProjectionResult{Tools: []agent.Tool{}, Report: report}
		},
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	program := NewProgram(loop, "test", 0)
	program.SetTaskHooks(TaskHooks{LastProjection: func() (agent.ProjectionReport, bool) { return report, true }})
	program.SetAgentTxGuardHooks(AgentTxGuardHooks{
		Current: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: txID, ChangedFiles: 2}, true
		},
		Pending: func() (AgentTxGuardInfo, bool) {
			return AgentTxGuardInfo{TxID: txID, ChangedFiles: 2}, true
		},
	})
	program.runTurn("update metadata")
	drainProgram(program)
	frame := ansi.Strip(Render(program.state))
	for _, want := range []string{"tx commit " + txID, "tx abort " + txID} {
		if !strings.Contains(frame, want) {
			t.Fatalf("stage-blocked report missing host-derived %q:\n%s", want, frame)
		}
	}
}
