package task

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// The minimal runtime checkpoint is persisted in progress.json, restored on
// restart, and surfaced in the resume directive so a resumed run knows which
// leases are held and which proof gaps remain open without replaying raw logs.
func TestRuntimeCheckpointPersistsAndSurfacesOnResume(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("build the fishing game"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	snapshot := RuntimeCheckpoint{
		ModifiedFiles:        []string{"game.js", "style.css"},
		VerificationCommands: []string{"node --check game.js"},
		ActiveLeases:         []RuntimeLease{{ID: "lease-1", Kind: "port", Purpose: "background job", Port: 51234, JobID: "job-1"}},
		OpenGaps: []agent.ProofGap{{
			Class:  agent.GapEnvironmentBlocked,
			Tool:   "verify",
			Detail: "port_occupied",
		}},
	}
	if err := controller.RecordRuntimeCheckpoint(snapshot); err != nil {
		t.Fatalf("RecordRuntimeCheckpoint: %v", err)
	}
	progress, found, err := store.LoadProgress()
	if err != nil || !found {
		t.Fatalf("LoadProgress = %v, found=%v", err, found)
	}
	if progress.Version != ProgressVersion {
		t.Fatalf("checkpoint version = %d, want %d", progress.Version, ProgressVersion)
	}
	if progress.Runtime == nil || len(progress.Runtime.ActiveLeases) != 1 ||
		progress.Runtime.ActiveLeases[0].Port != 51234 {
		t.Fatalf("persisted runtime = %+v, want the active lease", progress.Runtime)
	}
	if len(progress.Runtime.OpenGaps) != 1 || progress.Runtime.OpenGaps[0].Class != agent.GapEnvironmentBlocked {
		t.Fatalf("persisted gaps = %+v, want the classified environment gap", progress.Runtime.OpenGaps)
	}

	if _, err := controller.Pause("interrupted"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	reopened := NewController(store, nil)
	restored, found, err := reopened.Restore()
	if err != nil || !found {
		t.Fatalf("Restore = %v, found=%v", err, found)
	}
	if restored.Runtime == nil || len(restored.Runtime.ModifiedFiles) != 2 {
		t.Fatalf("restored runtime = %+v, want the persisted files", restored.Runtime)
	}
	context := strings.Join(reopened.Context(), "\n")
	for _, want := range []string{"Runtime leases still held", "port 51234", "Open proof gaps: 1 environment bottleneck", "Verification commands already run: node --check game.js"} {
		if !strings.Contains(context, want) {
			t.Fatalf("resumed context missing %q:\n%s", want, context)
		}
	}
}

// FinalEvidence is bounded at the checkpoint boundary and is replaced, not
// accumulated, across repeated review/resume cycles. A hand-built conclusion
// with hundreds of oversized records persists only the normalized limits.
func TestFinalEvidenceIsBoundedAcrossResumeCycles(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root)
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("bounded final evidence"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	oversized := func(prefix string) *agent.FinalEvidence {
		evidence := &agent.FinalEvidence{}
		for range 60 {
			evidence.OracleFits = append(evidence.OracleFits, agent.OracleFit{
				Path:     prefix + "-path-" + strings.Repeat("p", 300) + ".js",
				Line:     prefix + "-line-" + strings.Repeat("l", 300),
				Actual:   prefix + "-actual-" + strings.Repeat("a", 300),
				Expected: prefix + "-expected-" + strings.Repeat("e", 300),
				Basis:    "literal_pair",
			})
			evidence.Diffs = append(evidence.Diffs, agent.DiffSummary{Path: prefix + "-file-" + strings.Repeat("f", 300) + ".js"})
		}
		return evidence
	}
	conclusion := func(prefix string) agent.RunConclusion {
		return agent.RunConclusion{
			Status: agent.ConclusionUnresolved, Reason: agent.ConclusionVerificationNotEstablished,
			Summary: "bounded evidence", FinalEvidence: oversized(prefix),
		}
	}
	for cycle := range 2 {
		if cycle > 0 {
			if _, err := controller.Begin(testIntent("bounded final evidence"), nil); err != nil {
				t.Fatalf("resume cycle %d: %v", cycle, err)
			}
		}
		if _, err := controller.ReviewUnresolved("verification window closed", conclusion("cycle"+string(rune('0'+cycle)))); err != nil {
			t.Fatalf("ReviewUnresolved cycle %d: %v", cycle, err)
		}
		progress, found, err := store.LoadProgress()
		if err != nil || !found {
			t.Fatalf("LoadProgress cycle %d: found=%v err=%v", cycle, found, err)
		}
		if progress.Conclusion == nil || progress.Conclusion.FinalEvidence == nil {
			t.Fatalf("cycle %d lost final evidence", cycle)
		}
		evidence := progress.Conclusion.FinalEvidence
		if len(evidence.OracleFits) > 4 || len(evidence.Diffs) > 16 {
			t.Fatalf("cycle %d final evidence not bounded: fits=%d diffs=%d",
				cycle, len(evidence.OracleFits), len(evidence.Diffs))
		}
		for _, fit := range evidence.OracleFits {
			if len(fit.Path) > 200 || len(fit.Line) > 200 || len(fit.Actual) > 200 || len(fit.Expected) > 200 {
				t.Fatalf("cycle %d oracle fit field exceeded bound: %+v", cycle, fit)
			}
		}
		raw, err := json.Marshal(evidence)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > 16*1024 {
			t.Fatalf("cycle %d serialized final evidence = %d bytes, want bounded", cycle, len(raw))
		}
	}
}

// A later snapshot replaces the active leases (a stopped job releases its
// port) while the additive lists keep earlier files and verification commands.
func TestRuntimeCheckpointMergesFilesAndReplacesLeases(t *testing.T) {
	store := NewStore(t.TempDir())
	controller := NewController(store, nil)
	if _, err := controller.Begin(testIntent("merge runtime checkpoint"), nil); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := controller.RecordRuntimeCheckpoint(RuntimeCheckpoint{
		ModifiedFiles:        []string{"a.js"},
		VerificationCommands: []string{"node --check a.js"},
		ActiveLeases:         []RuntimeLease{{ID: "lease-1", Kind: "port", Port: 5555, JobID: "job-1"}},
	}); err != nil {
		t.Fatalf("first RecordRuntimeCheckpoint: %v", err)
	}
	if err := controller.RecordRuntimeCheckpoint(RuntimeCheckpoint{
		OpenGaps: []agent.ProofGap{{Class: agent.GapMissingProof, Detail: "assertion not run"}},
	}); err != nil {
		t.Fatalf("second RecordRuntimeCheckpoint: %v", err)
	}
	current, ok := controller.Current()
	if !ok || current.Runtime == nil {
		t.Fatal("runtime checkpoint was not persisted")
	}
	if len(current.Runtime.ModifiedFiles) != 1 || current.Runtime.ModifiedFiles[0] != "a.js" {
		t.Fatalf("ModifiedFiles = %+v, want the earlier file preserved", current.Runtime.ModifiedFiles)
	}
	if len(current.Runtime.VerificationCommands) != 1 {
		t.Fatalf("VerificationCommands = %+v, want the earlier command preserved", current.Runtime.VerificationCommands)
	}
	if len(current.Runtime.ActiveLeases) != 0 {
		t.Fatalf("ActiveLeases = %+v, want the released lease cleared", current.Runtime.ActiveLeases)
	}
	if len(current.Runtime.OpenGaps) != 1 || current.Runtime.OpenGaps[0].Class != agent.GapMissingProof {
		t.Fatalf("OpenGaps = %+v, want the new gap", current.Runtime.OpenGaps)
	}
	if err := controller.RecordRuntimeCheckpoint(RuntimeCheckpoint{}); err != nil {
		t.Fatalf("empty RecordRuntimeCheckpoint: %v", err)
	}
	current, _ = controller.Current()
	if current.Runtime == nil || len(current.Runtime.OpenGaps) != 1 {
		// An empty observation keeps existing gaps (they remain open) while
		// clearing leases; it must not erase the checkpoint.
		t.Fatalf("runtime after empty update = %+v, want gaps preserved", current.Runtime)
	}
}
