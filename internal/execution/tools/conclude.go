package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// ConcludeTool records the terminal outcome of a bounded investigation after
// the required evidence has been established.
//
// It is a control observation, not proof: the evidence field states what the
// runtime observed, the uncertainty field preserves what remains open, and
// completion still belongs to the evidence evaluator. The tool exists so a
// bounded investigation has an explicit terminal action instead of leaving the
// model to decide whether "enough" means another repository survey.
//
// The verdict vocabulary is objective-dependent. A general project analysis
// records ANSWERED, PARTIAL, or UNRESOLVED; only a failure investigation may
// record SAFE or BUG. Context.ConclusionMode is the authority for that split,
// so the model cannot turn "what is this project?" into a safety verdict.
type ConcludeTool struct {
	Base
}

// NewConcludeTool returns the investigation conclusion recorder.
func NewConcludeTool() *ConcludeTool {
	tool := &ConcludeTool{}
	tool.Base = NewBase("conclude",
		"Record a bounded investigation outcome. Use status FINAL only after the "+
			"evidence the runtime asked for is established; use IN_PROGRESS for a "+
			"progress observation while evidence is still being gathered. A progress "+
			"observation never satisfies the conclusion and never starts the answer "+
			"boundary. A general answer uses ANSWERED, PARTIAL, or UNRESOLVED; SAFE "+
			"and BUG are reserved for a request that asks whether a failure is "+
			"production-reachable. A SAFE or BUG verdict with no observed execution "+
			"or reproduction is recorded as a candidate finding (static, unverified); "+
			"run a probe in FUZZ before claiming reachability. State the verdict, the "+
			"evidence that supports it, and any remaining uncertainty. This records "+
			"an observation; it does not prove the claim and it does not authorize a "+
			"change.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"verdict", "status", "evidence"},
			"properties": map[string]any{
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"FINAL", "IN_PROGRESS"},
					"description": "FINAL records a terminal verdict. IN_PROGRESS records a progress observation only and never satisfies the investigation conclusion or starts the answer boundary.",
				},
				"verdict": map[string]any{
					"type": "string",
					"enum": []string{
						string(contract.VerdictAnswered), string(contract.VerdictPartial),
						string(contract.VerdictUnresolved), string(contract.VerdictSafe), string(contract.VerdictBug),
					},
					"description": "ANSWERED: the request was answered by observed evidence. PARTIAL: a usable answer exists and names what remains unverified. SAFE: the production flow prevents the failure. BUG: a production-reachable path creates it. UNRESOLVED: available evidence cannot establish the answer or the defect verdict.",
				},
				"evidence": map[string]any{
					"type":        "string",
					"minLength":   1,
					"maxLength":   4000,
					"description": "The observed entrypoint, identifier flow, validation boundary, persistence ordering, and bypass-path findings that support the verdict. Name files and commands; do not restate the hypothesis as proof.",
				},
				"uncertainty": map[string]any{
					"type":        "string",
					"maxLength":   2000,
					"description": "Material evidence that remains unresolved. Name concrete code coordinates (symbol, selector, or Go path) when one exists; the runtime keeps the investigation open until that coordinate is observed or the bounded attempt limit classifies UNRESOLVED. Use an empty string only when the verdict is supported without a material gap.",
				},
			},
		},
		agent.Approval{Tier: agent.TierRead, Reason: "record an investigation conclusion"},
	)
	tool.SetActionClasses(agent.ActionPlan)
	return tool
}

// truncateForTool bounds a control-plane string so one tool result cannot
// dominate the next request. It is a display bound, not a policy.
func truncateForTool(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// Execute implements agent.Tool.
func (t *ConcludeTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	if err := checkCancelled(ctx.Ctx); err != nil {
		return agent.ErrorResult("%v", err)
	}
	verdictArg, err := strArg(args, "verdict", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing recorded.", err)
	}
	verdict := contract.ConclusionVerdict(strings.ToUpper(strings.TrimSpace(verdictArg)))
	mode := ctx.ConclusionMode
	if !verdict.Known() {
		return requestError(agent.ToolFailureInvalidArgument,
			"argument \"verdict\" must be %s; nothing recorded.", mode.VerdictList())
	}
	if !mode.Accepts(verdict) {
		// A general answer is not a safety verdict. The request's vocabulary is
		// installed by the control plane, not chosen by the model, so the
		// correction cannot be argued away in prose.
		validFor := "a defect investigation"
		if mode == contract.ConclusionDefect {
			validFor = "a general answer"
		}
		return requestError(agent.ToolFailureInvalidArgument,
			"argument \"verdict\" must be %s for this request; %s is only valid for %s; nothing recorded.",
			mode.VerdictList(), verdict, validFor)
	}
	evidence, err := strArg(args, "evidence", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing recorded.", err)
	}
	evidence = strings.TrimSpace(evidence)
	if evidence == "" {
		return requestError(agent.ToolFailureInvalidArgument,
			"argument \"evidence\" is required; nothing recorded.")
	}
	uncertainty, err := strArg(args, "uncertainty", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing recorded.", err)
	}
	uncertainty = strings.TrimSpace(uncertainty)
	statusArg, err := strArg(args, "status", "")
	if err != nil {
		return requestError(agent.ToolFailureInvalidArgument, "%v; nothing recorded.", err)
	}
	status := strings.ToUpper(strings.TrimSpace(statusArg))
	if status == "" {
		return requestError(agent.ToolFailureInvalidArgument,
			"argument \"status\" is required: use FINAL for a terminal verdict or IN_PROGRESS while evidence is still being gathered; nothing recorded.")
	}
	if status != "FINAL" && status != "IN_PROGRESS" {
		return requestError(agent.ToolFailureInvalidArgument,
			"argument \"status\" must be FINAL or IN_PROGRESS; nothing recorded.")
	}
	// A model sometimes puts its progress marker in uncertainty while still
	// selecting FINAL. The marker is an explicit statement that the verdict is
	// not terminal; honor it instead of closing the investigation.
	if status == "FINAL" && contract.IsProvisionalConclusion(evidence, uncertainty) {
		status = "IN_PROGRESS"
	}
	if ctx.ConclusionFinal && status != "FINAL" {
		return requestError(agent.ToolFailureInvalidArgument,
			"the investigation observation window is exhausted; status FINAL is required. "+
				"Nothing was recorded; call conclude again with status FINAL, the verdict, and the "+
				"evidence already observed. Use UNRESOLVED with the remaining material gap if the "+
				"verdict cannot be established.")
	}
	// A defect verdict from source reading alone is a candidate finding, not a
	// proven production-reachable defect. The runtime reports whether it
	// observed any execution or reproduction; without it, the recorded
	// observation carries the qualification and completion treats it as
	// limited instead of proven.
	staticOnly := status == "FINAL" &&
		(verdict == contract.VerdictSafe || verdict == contract.VerdictBug) &&
		!ctx.ExecutionObserved
	const staticQualification = "candidate finding (static, unverified)"
	// ANSWERED is a verdict about the evidence, not the user's answer. The
	// result must not be labelled "answer": a model that reads its own
	// conclusion as the deliverable then produces a one-line acknowledgement
	// instead of the synthesis the request asked for.
	text := fmt.Sprintf("conclusion: %s\nstatus: %s\n%s", verdict, status, evidence)
	if staticOnly {
		text = fmt.Sprintf("conclusion: %s\nstatus: %s\nqualification: %s — no execution or reproduction was observed\n%s",
			verdict, status, staticQualification, evidence)
	}
	if status == "IN_PROGRESS" {
		text = "progress: investigation remains open; this observation alone does not close the action surface or satisfy the conclusion"
	} else if gap := remainingEvidenceGap(ctx.EvidenceGap, status, verdict); gap != "" {
		// Recording a verdict is not proof, and the control plane may still
		// hold the answer boundary closed. Saying "produce the final answer"
		// here told a model the work was done, so it answered prose the
		// evidence evaluator then withheld. The gap is the actual next step.
		text += "\n\nThe terminal observation is recorded, but the answer boundary is still closed: " +
			truncateForTool(gap, 400) + "\nTake the next evidence action it names; do not restate this conclusion or produce the final answer yet."
	} else if status == "FINAL" && verdict == contract.VerdictUnresolved {
		text += "\n\nThe terminal observation is recorded. Answer synthesis is a separate step: " +
			"produce the final answer from the evidence and name the remaining material gaps as unresolved."
	} else {
		text += "\n\nThe terminal observation is recorded. Answer synthesis is a separate step: " +
			"produce the final answer from the evidence unless the runtime reports an unresolved investigation target."
	}
	if staticOnly && status == "FINAL" {
		text += " The verdict is a candidate finding from static source review only: state it as static and unverified, and do not claim the defect was reproduced or is production-reachable without a probe."
	}
	details := map[string]any{
		"verdict":     string(verdict),
		"status":      status,
		"mode":        string(mode),
		"evidence":    evidence,
		"uncertainty": uncertainty,
	}
	if staticOnly {
		details["static_only"] = true
		details["qualification"] = staticQualification
	}
	return agent.Result{
		Text:    text,
		Details: details,
	}
}

// remainingEvidenceGap removes the conclusion requirement that the current
// FINAL call is recording. The context gap was computed before this tool ran;
// echoing investigation_conclusion back as still missing told a model its
// valid verdict had not been recorded, so it repeated the call or stalled in
// the answer request. Other missing requirements and unresolved targets stay
// visible and still block the answer boundary.
func remainingEvidenceGap(gap, status string, verdict contract.ConclusionVerdict) string {
	gap = strings.TrimSpace(gap)
	if gap == "" || status != "FINAL" {
		return gap
	}
	head, missing, ok := strings.Cut(gap, "missing:")
	if !ok {
		return gap
	}
	kept := make([]string, 0, 4)
	for _, part := range strings.Split(missing, ";") {
		part = strings.TrimSpace(part)
		if part == "" || part == "investigation_conclusion" {
			continue
		}
		if verdict == contract.VerdictUnresolved && !strings.HasPrefix(part, "investigation_target:") {
			// A terminal UNRESOLVED verdict settles the investigation with its
			// remaining gaps as explicit limitations. The answer boundary is
			// open for a report that names them; only a named unresolved code
			// target still requires a targeted observation.
			continue
		}
		kept = append(kept, part)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.TrimSpace(head) + " missing: " + strings.Join(kept, "; ")
}
