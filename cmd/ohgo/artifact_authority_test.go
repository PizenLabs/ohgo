package main

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
)

// TestArtifactToolFollowsTheLiveWorkspace is the regression for a TUI session
// that starts under BUILD, automatically hands an investigation to FUZZ, and
// keeps the same loop. The artifact tool must read the live gate, not the
// workspace captured when the loop was built; otherwise FUZZ's finding is
// refused as a BUILD artifact and completion is vetoed by an unrecovered tool
// failure.
func TestArtifactToolFollowsTheLiveWorkspace(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	root := t.TempDir()
	sess, err := store.Create(root, model.Ref())
	if err != nil {
		t.Fatal(err)
	}

	gate := newAuthorityGate(workspace.Build)
	opts := options{
		root:        root,
		workspace:   workspace.Build,
		gate:        gate,
		model:       model,
		settings:    config.Default(),
		autoApprove: true,
	}
	loop, err := buildLoop(opts, ai.NewRegistry(), io.Discard, store, &sess, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}

	var artifact agent.Tool
	for _, tool := range loop.Tools() {
		if tool.Name() == "artifact" {
			artifact = tool
			break
		}
	}
	if artifact == nil {
		t.Fatal("the session tool set has no artifact tool")
	}

	// This is what harness.SwitchWorkspace does before the next turn: the
	// loop and its tools are not rebuilt.
	gate.Set(workspace.Fuzz)

	result := artifact.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"kind": "finding", "target": "backend/checkout", "status": "reproduced",
		"reproduction": "submit the checkout form", "evidence": "no order request is sent",
	})
	if result.IsError {
		t.Fatalf("FUZZ's finding was refused after the switch: %s", result.Text)
	}
	artifacts, err := store.Artifacts(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 {
		t.Fatalf("stored %d artifacts, want 1", len(artifacts))
	}
	if artifacts[0].Origin != workspace.Fuzz {
		t.Errorf("artifact origin = %s, want the live workspace FUZZ", artifacts[0].Origin)
	}

	// The production loop also wires the verification-evidence gate: a
	// verification artifact without an observed check is a claim the runtime
	// cannot back, even in the right workspace.
	gate.Set(workspace.Build)
	unbacked := artifact.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"kind": "verification", "target": "backend/checkout",
	})
	if !unbacked.IsError || !unbacked.Refused {
		t.Fatalf("an unbacked verification was recorded through the production loop: %+v", unbacked)
	}
	if !strings.Contains(unbacked.Text, "no successful check") {
		t.Errorf("refusal = %q, want the missing-check evidence reason", unbacked.Text)
	}
}

// The onboarding wizard builds its loop before a session exists. The artifact
// tool must still be registered and resolve the session at call time; without
// it ASK cannot record the structured plan the BUILD handoff consumes.
func TestArtifactToolAvailableWhenSessionIsBoundLater(t *testing.T) {
	model := catalog.MustResolve("anthropic/claude-sonnet-4-5")
	store, err := session.Open(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	root := t.TempDir()
	ref := &atomic.Int64{}
	opts := options{
		root:        root,
		workspace:   workspace.Ask,
		gate:        newAuthorityGate(workspace.Ask),
		model:       model,
		settings:    config.Default(),
		autoApprove: true,
		sessionID:   ref,
	}
	loop, err := buildLoop(opts, ai.NewRegistry(), io.Discard, store, nil, nil)
	if err != nil {
		t.Fatalf("buildLoop: %v", err)
	}
	var artifact agent.Tool
	for _, tool := range loop.Tools() {
		if tool.Name() == "artifact" {
			artifact = tool
			break
		}
	}
	if artifact == nil {
		t.Fatal("wizard-built tool set has no artifact tool before session creation")
	}
	sess, err := store.Create(root, model.Ref())
	if err != nil {
		t.Fatal(err)
	}
	ref.Store(sess.ID)
	result := artifact.Execute(agent.Context{Ctx: context.Background()}, map[string]any{
		"kind": "plan", "target": "racing game",
		"plan": map[string]any{
			"goal":  "build a racing game",
			"files": []any{map[string]any{"path": "index.html"}},
		},
	})
	if result.IsError {
		t.Fatalf("deferred-session plan artifact refused: %s", result.Text)
	}
	artifacts, err := store.Artifacts(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || artifacts[0].Kind != workspace.KindPlan {
		t.Fatalf("stored artifacts = %+v, want one plan for the bound session", artifacts)
	}
}
