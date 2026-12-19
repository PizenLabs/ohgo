package cognition

import (
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// livenessMatrixScenario is one deterministic trajectory in the benchmark
// matrix. It asserts the control-plane invariant, not a model identity.
type livenessMatrixScenario struct {
	name          string
	build         func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult
	wantStop      bool
	wantStatus    agent.TrajectoryStatus
	wantStopCode  agent.LivenessStopReason
	wantLoopLimit bool
}

func livenessMatrixScenarios() []livenessMatrixScenario {
	return []livenessMatrixScenario{
		{
			name: "exact repeated action",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				var p agent.ProjectionResult
				for i := 0; i < 6; i++ {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, failedCommandTurn("exact-"+itoa(i), "python3 -m http.server 8888"))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "same semantic strategy different arguments",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				commands := []string{
					"python3 -m http.server 8888",
					"npx serve --port 8889",
					"npm run dev -- --port 9090",
					"node server.js 3000",
					"python3 -m http.server 3001",
					"npx serve --port 3002",
				}
				var p agent.ProjectionResult
				for i, command := range commands {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, failedCommandTurn("vary-"+itoa(i), command))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "alternating strategies no progress",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				sequence := []string{"go test ./alpha", "go test ./beta", "go test ./alpha", "go test ./beta", "go test ./alpha", "go test ./beta"}
				var p agent.ProjectionResult
				for i, command := range sequence {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, failedCommandTurn("osc-"+itoa(i), command))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "repeated verification failure",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				var p agent.ProjectionResult
				for round := 0; round < 4; round++ {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, editDiffTurn("edit-"+itoa(round), "README.md", "@@ -1 +1 @@\n-old\n+v1"))
					p = h.project()
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, failedVerifyTurn("verify-"+itoa(round), "go test ./..."))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "genuine strategy change",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				*turns = append(*turns, failedCommandTurn("g1", "go test ./alpha"))
				*turns = append(*turns, editDiffTurn("g2", "README.md", "@@ -1 +1 @@\n-old\n+new"))
				return h.project()
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
		{
			name: "new evidence after failure",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				*turns = append(*turns, failedCommandTurn("e1", "go test ./alpha"))
				*turns = append(*turns, readTurn("e2", "README.md", "1\tnew evidence"))
				return h.project()
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
		{
			name: "successful recovery",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				*turns = append(*turns, failedCommandTurn("s1", "curl http://localhost:8888/health"))
				*turns = append(*turns, successfulCommandTurn("s2", "curl http://localhost:8889/health"))
				return h.project()
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
		{
			name: "browser recovery",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				*turns = append(*turns, browserAssertTurn("b1", "#menu-toggle", true))
				*turns = append(*turns, editDiffTurn("b2", "script.js", "@@ -1 +1 @@\n-old\n+fixed"))
				*turns = append(*turns, browserAssertTurn("b3", "#menu-toggle", false))
				return h.project()
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
		{
			name: "delegated child loop",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				var p agent.ProjectionResult
				for i := 0; i < 5; i++ {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, taskFailureTurn("d-"+itoa(i), "child task: fix parser"))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "parent re-delegation loop",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				var p agent.ProjectionResult
				for i := 0; i < 5; i++ {
					if p.Report.Terminal {
						break
					}
					*turns = append(*turns, taskFailureTurn("p-"+itoa(i), "subagent run --plain 'fix parser'"))
					p = h.project()
				}
				return p
			},
			wantStop: true, wantStatus: agent.TrajectoryConfirmedLoop, wantStopCode: agent.LivenessStopModelLoop,
			wantLoopLimit: true,
		},
		{
			name: "provider outage classification",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				outcome := failureOutcome("f1", "mcp_read", map[string]any{"capability": "gry:search"},
					knowledge.FailureUnavailable, true)
				*turns = append(*turns, agent.Turn{Results: []agent.ToolOutcome{outcome}})
				return h.project()
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
		{
			name: "normal long task",
			build: func(h *livenessHarness, turns *[]agent.Turn) agent.ProjectionResult {
				var p agent.ProjectionResult
				for i := 0; i < 12; i++ {
					*turns = append(*turns, readTurn("n-"+itoa(i), "pkg/file"+itoa(i)+".go",
						"package pkg\n\nfunc F"+itoa(i)+"() {}"))
					p = h.project()
				}
				return p
			},
			wantStop: false, wantStatus: agent.TrajectoryNormal,
		},
	}
}

func TestTrajectoryLivenessBenchmarkMatrix(t *testing.T) {
	for _, scenario := range livenessMatrixScenarios() {
		t.Run(scenario.name, func(t *testing.T) {
			h := newLivenessHarness(t)
			projected := scenario.build(h, &h.turns)
			turns := h.turns
			liveness := requireLiveness(t, projected)
			if scenario.wantStop && !projected.Report.Terminal {
				t.Fatalf("%s did not stop: liveness=%+v report=%+v", scenario.name, liveness, projected.Report)
			}
			if !scenario.wantStop && projected.Report.Terminal {
				t.Fatalf("%s stopped falsely: %s (%+v)", scenario.name, projected.Report.StopReason, liveness)
			}
			if liveness.Status != scenario.wantStatus {
				t.Fatalf("%s status = %s, want %s (%+v)", scenario.name, liveness.Status, scenario.wantStatus, liveness)
			}
			if scenario.wantStopCode != "" && liveness.StopReason != scenario.wantStopCode {
				t.Fatalf("%s stop reason = %s, want %s", scenario.name, liveness.StopReason, scenario.wantStopCode)
			}
			if scenario.wantStop && projected.Report.Conclusion == nil {
				t.Fatalf("%s terminal stop has no durable conclusion", scenario.name)
			}
			if scenario.wantLoopLimit {
				// The default model-turn budget is 100; containment must spend
				// only the bounded attempts, not the trajectory budget.
				if len(turns) > MaxRepeatedStrategyFailures+3 {
					t.Fatalf("%s consumed %d turns before containment, want bounded", scenario.name, len(turns))
				}
				if projected.Report.Conclusion != nil &&
					strings.Contains(strings.ToLower(projected.Report.Conclusion.Summary), "completed") &&
					!strings.Contains(strings.ToLower(projected.Report.Conclusion.Summary), "completed:") {
					t.Fatalf("%s conclusion claimed completion: %q", scenario.name, projected.Report.Conclusion.Summary)
				}
			}
			if scenario.wantStop {
				if len(projected.Tools) != 0 {
					t.Fatalf("%s terminal projection still offered tools", scenario.name)
				}
			}
			t.Logf("%s: turns=%d status=%s stop=%s repeated_strategy=%t repeated_failure=%t oscillating=%t attempts=%d last_progress=%d",
				scenario.name, len(turns), liveness.Status, liveness.StopReason,
				liveness.RepeatedStrategy, liveness.RepeatedFailure, liveness.Oscillating,
				liveness.Attempts, liveness.LastProgressTurn)
		})
	}
}

// BenchmarkTrajectoryLivenessProjection measures the control-plane cost of a
// fresh projector tracing a short trajectory. The liveness tracker adds only
// bounded maps, string normalization, and counters over the existing evidence
// and projection work; provider/tool cost is out of scope.
func BenchmarkTrajectoryLivenessProjection(b *testing.B) {
	shape := BuildShape(readContract("Write README.md."), ShapeParams{Authority: "build", Facts: RepositoryFacts{Go: true}})
	tools := livenessTools()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		projector := NewProjector(shape, NewEvidenceState(), RepositoryFacts{Go: true})
		req := agent.ProjectionRequest{
			Messages: []agent.Message{agent.UserMessage{Text: shape.Objective}},
			Tools:    tools,
			System:   []ai.SystemPromptBlock{{Text: "base"}},
		}
		_ = projector.Project(req)
		consumed := []agent.Turn{
			failedCommandTurn("c1", "python3 -m http.server 8888"),
			failedCommandTurn("c2", "python3 -m http.server 8889"),
		}
		for index, turn := range consumed {
			req.Turns = append(req.Turns, turn)
			req.Turn = index + 1
			_ = projector.Project(req)
		}
	}
}
