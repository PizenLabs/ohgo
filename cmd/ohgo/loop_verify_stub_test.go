package main

import (
	"sync"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// loopVerifyStub is the browser measurement seam for the scripted regression
// runs. The real capability launches Chromium and has its own CDP tests; these
// tests pin the completion contract, so the stub returns the one observation
// the gap request requires without making the suite depend on a browser. A
// measured cycle alone would no longer satisfy "no gap".
type loopVerifyStub struct {
	tools.Base
	mu         sync.Mutex
	calls      int
	firstFails bool
	target     agent.TargetIdentity
	candidate  string
	reference  string
}

func newLoopVerifyStub() *loopVerifyStub {
	tool := &loopVerifyStub{target: agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"}}
	tool.Base = tools.NewBase("verify", "measure the animation cycle", nil, agent.Approval{Tier: agent.TierExec, Reason: "measures the animation cycle"})
	return tool
}

// newLoopVerifyDiagnosisStub models a defect repair: the first check fails on
// the target before the edit, and later checks pass on that same target.
func newLoopVerifyDiagnosisStub() *loopVerifyStub {
	tool := newLoopVerifyStub()
	tool.firstFails = true
	return tool
}

// newLoopVerifyBoundDiagnosisStub is the diagnosis stub with a reference-bound
// candidate id, for tests that attach an image.
func newLoopVerifyBoundDiagnosisStub(candidate, reference string) *loopVerifyStub {
	tool := newLoopVerifyDiagnosisStub()
	tool.candidate = candidate
	tool.reference = reference
	return tool
}

// newLoopVerifyTargetStub returns the same fail-then-pass shape for a chosen
// target. It lets a regression run model a wrong-target repair without a
// browser or a real model.
func newLoopVerifyTargetStub(target agent.TargetIdentity) *loopVerifyStub {
	tool := newLoopVerifyStub()
	tool.firstFails = true
	tool.target = target
	return tool
}

func (t *loopVerifyStub) Execute(agent.Context, map[string]any) agent.Result {
	t.mu.Lock()
	t.calls++
	first := t.calls == 1
	t.mu.Unlock()
	target := t.target
	if target.Empty() {
		target = agent.TargetIdentity{Kind: "browser", Primary: ".projects__track"}
	}
	if t.firstFails && first {
		return agent.Result{
			Text:         "verification: FAIL; .projects__viewport leaves a 657px gap at 0% of the cycle",
			IsError:      true,
			Executes:     true,
			Finished:     true,
			FailureClass: agent.ToolFailureVerification,
			Diagnosis: &agent.VerificationEvidence{
				Command:     "verify",
				Check:       contract.CheckAny,
				Class:       agent.VerificationCoverage,
				Target:      target,
				CandidateID: t.candidate,
				Reference:   t.reference,
			},
			Details: map[string]any{"status": "FAIL", "class": "COVERAGE"},
		}
	}
	return agent.Result{
		Text:     "verification: PASS; motion cycle measured; viewport covered through the cycle",
		Executes: true,
		Finished: true,
		Verifies: true,
		Verification: &agent.VerificationEvidence{
			Command:     "verify",
			Check:       contract.CheckAny,
			Class:       agent.VerificationCoverage,
			Target:      target,
			CandidateID: t.candidate,
			Reference:   t.reference,
		},
		Details: map[string]any{"status": "PASS", "class": "COVERAGE"},
	}
}

// finalAnswer is the published assistant prose that ends a scripted run.
func finalAnswer(text string) ai.AssistantMessage {
	return ai.AssistantMessage{
		Content:    []ai.ContentBlock{ai.TextContent{Text: text}},
		StopReason: ai.StopEndTurn,
	}
}
