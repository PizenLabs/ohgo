package tools

import (
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// ArtifactSink records a structured handoff artifact.
type ArtifactSink func(artifact workspace.Artifact) error

// ArtifactTool records a structured artifact for cross-workspace handoff.
//
// It is the mechanism behind "ASK → Plan, FUZZ → Finding, BUILD → Change /
// Verification" (§23, I12). It does not mutate the repository — it records
// metadata — so it is admitted in every workspace; authority is enforced
// through the artifact kind, which must match the workspace in force when the
// call runs. That is what stops FUZZ from authoring a Change, or ASK from
// asserting a Verification it never ran.
type ArtifactTool struct {
	Base
	// origin reports the workspace in force when the call runs. It is a
	// function, not a captured value: a session can move between BUILD and
	// FUZZ without rebuilding its tool set, and the artifact must be
	// attributed to the workspace that actually produced it.
	origin func() workspace.Workspace
	// verificationObserved reports whether the run observed a successful check
	// after the last definite change. A verification artifact is a reference to
	// that observation, so the tool refuses to record one the runtime cannot
	// back. Nil disables the gate for hosts with no run evidence (tests, an
	// embedding caller that only records metadata).
	verificationObserved func() bool
	// sink persists the artifact. A nil sink refuses the call rather than
	// silently dropping the record.
	sink ArtifactSink
	// observers receive the same recorded artifact after the primary sink.
	// They are additive so a host can project the artifact into task continuity
	// without replacing session persistence.
	observers []ArtifactSink
}

// NewArtifactTool returns an artifact tool for a live workspace source and
// sink.
//
// origin is read on every call, so a workspace switch applies to the tool the
// loop already holds. Passing a fixed workspace would freeze authority at
// construction and let a later switch produce an artifact the live workspace
// never authorized.
func NewArtifactTool(sink ArtifactSink, origin func() workspace.Workspace) *ArtifactTool {
	tool := &ArtifactTool{origin: origin, sink: sink}
	tool.Base = NewBase("artifact",
		"Record a structured artifact for handoff between workspaces: a plan "+
			"(ask), a finding (fuzz), or a change/verification (build). A plan "+
			"requires the structured plan object with goal and at least one files "+
			"entry or verification_contract check (invariants and non_goals are "+
			"also recorded). A finding requires a reproduction and evidence.",
		map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind": map[string]any{
					"type":        "string",
					"enum":        []string{"plan", "finding", "change", "verification"},
					"description": "The artifact kind, which must match the workspace.",
				},
				"id": map[string]any{
					"type":        "string",
					"description": "Optional for kind=plan: the existing plan id when revising that plan; omit to create a new plan identity.",
				},
				"plan": map[string]any{
					"type":        "object",
					"description": "Required for kind=plan: the structured plan object (goal and files or verification_contract; invariants and non_goals when relevant). Advisory only; it never grants authority.",
					"properties": map[string]any{
						"goal": map[string]any{
							"type":        "string",
							"description": "What the change should accomplish.",
						},
						"files": map[string]any{
							"type":        "array",
							"description": "Files or directories the plan expects to change.",
							"items": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"path": map[string]any{
										"type":        "string",
										"description": "Repository-relative path or directory.",
									},
									"change": map[string]any{
										"type":        "string",
										"description": "Bounded description of the intended change.",
									},
								},
								"required": []string{"path"},
							},
						},
						"invariants": map[string]any{
							"type":        "array",
							"description": "Conditions the change must preserve.",
							"items":       map[string]any{"type": "string"},
						},
						"non_goals": map[string]any{
							"type":        "array",
							"description": "Limits the change must respect.",
							"items":       map[string]any{"type": "string"},
						},
						"verification_contract": map[string]any{
							"type":        "array",
							"description": "Checks that should establish the result.",
							"items":       map[string]any{"type": "string"},
						},
					},
				},
				"target": map[string]any{
					"type":        "string",
					"description": "What the artifact is about, e.g. a file or a task.",
				},
				"status": map[string]any{
					"type":        "string",
					"description": "The artifact's own state, e.g. \"reproduced\".",
				},
				"expected": map[string]any{
					"type":        "string",
					"description": "What should have happened.",
				},
				"observed": map[string]any{
					"type":        "string",
					"description": "What actually happened.",
				},
				"reproduction": map[string]any{
					"type":        "string",
					"description": "How to trigger it, e.g. \"go test -race ./...\". Required for a finding.",
				},
				"evidence": map[string]any{
					"type":        "string",
					"description": "The captured output backing the claim. Required for a finding.",
				},
			},
			"required": []string{"kind", "target"},
		},
		agent.Approval{Tier: agent.TierRead},
	)
	tool.SetActionClasses(agent.ActionPlan)
	return tool
}

// SetVerificationSource installs the runtime predicate that reports whether a
// successful check has been observed since the last definite change.
//
// It is installed by the host after the loop exists, because the evidence is
// the loop's and the tool is built first. A nil source disables the gate: the
// tool still enforces the workspace-kind boundary, but it cannot vouch for a
// check it was never told about.
func (t *ArtifactTool) SetVerificationSource(source func() bool) {
	t.verificationObserved = source
}

// AddSink appends an observer for a successful artifact record. It is
// additive, so a host can keep the existing session sink and also project the
// artifact into task continuity. A nil observer is ignored. Observers run after
// the primary sink; an observer failure is reported to the model because a
// durable projection that silently dropped the record would make the next
// handoff lie.
func (t *ArtifactTool) AddSink(observer ArtifactSink) {
	if observer != nil {
		t.observers = append(t.observers, observer)
	}
}

// Execute implements agent.Tool.
func (t *ArtifactTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}
	kind, err := strArg(args, "kind", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	target, err := strArg(args, "target", "")
	if err != nil {
		return agent.ErrorResult("%v", err)
	}
	status, _ := strArg(args, "status", "")
	expected, _ := strArg(args, "expected", "")
	observed, _ := strArg(args, "observed", "")
	reproduction, _ := strArg(args, "reproduction", "")
	evidence, _ := strArg(args, "evidence", "")

	artifactKind := workspace.ArtifactKind(kind)
	if !artifactKind.Valid() {
		return agent.ErrorResult("unknown artifact kind %q", kind)
	}
	if t.origin == nil {
		return agent.ErrorResult("artifact workspace is unavailable")
	}
	origin := t.origin()
	if producer := producerOf(artifactKind); producer != origin {
		// A kind mismatch is an authority refusal, not a failed execution:
		// the call was well-formed and nothing was recorded. Marking it as a
		// refusal keeps a model that adapts (records the allowed kind or
		// answers) from being reported as an unrecovered tool failure.
		result := agent.ErrorResult("workspace %s cannot produce a %s artifact; allowed kind(s): %s",
			origin, kind, allowedArtifactKinds(origin))
		result.Refused = true
		return result
	}
	if artifactKind == workspace.KindVerification &&
		t.verificationObserved != nil && !t.verificationObserved() {
		// A verification artifact is a reference to a check the runtime saw,
		// not a claim the model can author. Recording one without a successful
		// observed check would leave a durable "verified" record that the
		// completion evidence contradicts. The refusal names the recovery so
		// the model can run the check and retry.
		result := agent.ErrorResult(
			"no successful check has been observed since the last change; run the check " +
				"itself as the last command (for example `go test ./...`, with no pipe or " +
				"trailing command such as `| tail`) and record this artifact only after it succeeds")
		result.Refused = true
		return result
	}

	artifactID := workspace.NewArtifactID(artifactKind)
	if artifactKind == workspace.KindPlan {
		if requested, _ := strArg(args, "id", ""); requested != "" {
			requested = strings.TrimSpace(requested)
			if len(requested) > 128 {
				return agent.ErrorResult("plan artifact id is too long; provide the existing plan id or omit it")
			}
			if requested != "" {
				artifactID = requested
			}
		}
	}
	artifact := workspace.Artifact{
		ID:           artifactID,
		Kind:         artifactKind,
		Origin:       origin,
		Target:       target,
		Status:       status,
		Expected:     expected,
		Observed:     observed,
		Reproduction: reproduction,
		Evidence:     evidence,
	}
	if plan := parseArtifactPlan(args["plan"]); plan != nil {
		artifact.Plan = plan
	}
	if artifactKind == workspace.KindPlan {
		if artifact.Plan == nil || strings.TrimSpace(artifact.Plan.Goal) == "" ||
			(len(artifact.Plan.Files) == 0 && len(artifact.Plan.VerificationContract) == 0) {
			return agent.ErrorResult("a plan artifact requires the structured plan object with a non-empty goal and at least one files entry or verification_contract check; supply plan.goal, plan.files, and plan.verification_contract")
		}
	}
	if err := artifact.Validate(); err != nil {
		return agent.ErrorResult("%v", err)
	}
	if t.sink == nil {
		return agent.ErrorResult("artifact recording is unavailable")
	}
	if err := t.sink(artifact); err != nil {
		return agent.ErrorResult("record artifact: %v", err)
	}
	for _, observer := range t.observers {
		if err := observer(artifact); err != nil {
			return agent.ErrorResult("project artifact into task continuity: %v", err)
		}
	}
	return agent.Result{Text: fmt.Sprintf("recorded %s %s (%s)", artifact.Kind, artifact.ID, target)}
}

// allowedArtifactKinds names the kinds the live workspace may author, so a
// refusal tells the model what to choose instead of only what failed.
func allowedArtifactKinds(origin workspace.Workspace) string {
	switch origin {
	case workspace.Ask:
		return string(workspace.KindPlan)
	case workspace.Fuzz:
		return string(workspace.KindFinding)
	case workspace.Build:
		return string(workspace.KindChange) + ", " + string(workspace.KindVerification)
	}
	return "none"
}

// producerOf names the workspace that produces an artifact kind.
func producerOf(kind workspace.ArtifactKind) workspace.Workspace {
	switch kind {
	case workspace.KindPlan:
		return workspace.Ask
	case workspace.KindFinding:
		return workspace.Fuzz
	case workspace.KindChange, workspace.KindVerification:
		return workspace.Build
	}
	return ""
}

// parseArtifactPlan reads the optional structured plan object. Malformed
// fields are ignored rather than guessed at: the artifact still validates on
// its kind and target, and the plan fields stay bounded by the task layer.
func parseArtifactPlan(raw any) *workspace.ArtifactPlan {
	object, ok := raw.(map[string]any)
	if !ok || len(object) == 0 {
		return nil
	}
	plan := &workspace.ArtifactPlan{Goal: artifactString(object["goal"])}
	if files, ok := object["files"].([]any); ok {
		for _, entry := range files {
			file, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			path := artifactString(file["path"])
			if path == "" {
				continue
			}
			plan.Files = append(plan.Files, workspace.ArtifactPlanFile{
				Path: path, Change: artifactString(file["change"]),
			})
		}
	}
	plan.Invariants = artifactStrings(object["invariants"])
	plan.NonGoals = artifactStrings(object["non_goals"])
	plan.VerificationContract = artifactStrings(object["verification_contract"])
	return plan
}

func artifactString(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func artifactStrings(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text := artifactString(item); text != "" {
			out = append(out, text)
		}
	}
	return out
}
