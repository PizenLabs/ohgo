package workspace

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

// PlanOperation is the user's intended operation on the recorded plan, kept
// separate from workspace authority. A plan edit or reference request is read
// work; only execution asks for repository mutation.
type PlanOperation string

// Plan operations.
const (
	PlanOperationNone      PlanOperation = ""
	PlanOperationExecute   PlanOperation = "execute_plan"
	PlanOperationEdit      PlanOperation = "edit_plan"
	PlanOperationReference PlanOperation = "reference_plan"
	PlanOperationDiscuss   PlanOperation = "discuss_plan"
)

// RequestContext is the bounded conversation/task context the router may
// consult. It never grants authority; it only lets a request be classified
// against the work the user is already carrying out.
type RequestContext struct {
	// Text is the current user request.
	Text string
	// PreviousUser is the immediately preceding user request, when known.
	PreviousUser string
	// TaskObjective is the open task's objective, when known.
	TaskObjective string
	// TaskContract is the open task's persisted completion contract.
	TaskContract *IntentContract
	// PlanReady reports an open draft/approved/stale plan.
	PlanReady bool
	// PlanGoal, PlanFiles, and PlanVerification describe the recorded plan,
	// when known.
	PlanGoal         string
	PlanFiles        []string
	PlanVerification []string
}

// RequestContract derives the completion contract for a request using the
// bounded conversation and plan context. It is the single seam shared by the
// TUI, REPL, and headless hosts.
func RequestContract(ctx RequestContext, previousUser string) IntentContract {
	text := ctx.Text
	if ctx.PlanReady && ctx.PlanGoal != "" {
		operation := ClassifyPlanOperation(text)
		if operation == PlanOperationExecute || IsPlanExecutionFollowUp(text) {
			return PlanExecutionContractFor(BuildIntentContract(ctx.PlanGoal), PlanExecutionSpec{
				Goal:         ctx.PlanGoal,
				Files:        ctx.PlanFiles,
				Verification: ctx.PlanVerification,
			})
		}
	}
	if ctx.TaskContract != nil && ctx.TaskContract.Kind == ObjectiveMutation &&
		isContextReferenceFollowUp(text, ctx.TaskObjective) {
		return cloneIntentContract(*ctx.TaskContract)
	}
	if previous := strings.TrimSpace(previousUser); previous != "" {
		return BuildIntentContractWithContext(text, previous)
	}
	return BuildIntentContract(text)
}

// AnalyzeRequestWithContext derives the workspace requirement for a request
// using the bounded context the host owns. The context-aware path is the one
// all interactive and headless hosts share.
func AnalyzeRequestWithContext(ctx RequestContext) Requirement {
	request := stripPoliteness(normalizeRequest(ctx.Text))
	operation := classifyPlanOperation(request, ctx.PlanReady)
	if requirement, ok := requirementForPlanOperation(operation); ok {
		return requirement
	}
	requirement := analyzeRequestBase(ctx.Text)

	// A short follow-up to an actionable task keeps that task's working
	// identity ("this project" after "split this into files"). The previous
	// request or task contract supplies the missing object; the current text
	// must still be a bare reference, never a new question or objective.
	if requirement.Capability == CapabilityRead && !requirement.Inspection {
		if prior := priorActionableContract(ctx); prior != nil {
			if isContextReferenceFollowUp(ctx.Text, "") {
				return requirementFromContract(prior, "the request refers to the open actionable task")
			}
		}
	}
	if ctx.PlanReady && ctx.TaskContract != nil &&
		ctx.TaskContract.Kind == ObjectiveMutation &&
		isVerificationFollowUp(ctx.Text) {
		requirement.KeepInBuild = requirement.Capability == CapabilityInvestigate
	}
	return requirement
}

// AnalyzeRequestWithPlan is the compatibility form used by callers that only
// know whether an open plan exists.
func AnalyzeRequestWithPlan(text string, planReady bool) Requirement {
	return AnalyzeRequestWithContext(RequestContext{Text: text, PlanReady: planReady})
}

// AnalyzeRequest is the context-free form. It still recognizes explicit plan
// operations so a plan reference or edit is not misread as a mutation.
func AnalyzeRequest(text string) Requirement {
	return AnalyzeRequestWithContext(RequestContext{Text: text})
}

func requirementForPlanOperation(operation PlanOperation) (Requirement, bool) {
	switch operation {
	case PlanOperationExecute:
		return Requirement{
			Capability:    CapabilityMutate,
			Intent:        IntentExecute,
			Strength:      StrengthStrong,
			PlanOperation: operation,
			Reason:        "the request carries out the recorded plan",
		}, true
	case PlanOperationReference:
		return Requirement{
			Capability:    CapabilityRead,
			Intent:        IntentRead,
			Strength:      StrengthStrong,
			PlanOperation: operation,
			Reason:        "the request refers to the plan rather than executing it",
		}, true
	case PlanOperationEdit:
		return Requirement{
			Capability:    CapabilityRead,
			Intent:        IntentRead,
			Strength:      StrengthStrong,
			PlanOperation: operation,
			Reason:        "the request edits the plan metadata rather than changing the repository",
		}, true
	case PlanOperationDiscuss:
		return Requirement{
			Capability:    CapabilityRead,
			Intent:        IntentRead,
			Strength:      StrengthStrong,
			PlanOperation: operation,
			Reason:        "the request discusses or reviews the plan rather than executing it",
		}, true
	}
	return Requirement{}, false
}

func priorActionableContract(ctx RequestContext) *IntentContract {
	if ctx.TaskContract != nil && (ctx.TaskContract.Kind == ObjectiveMutation || ctx.TaskContract.Kind == ObjectiveExecution) {
		return ctx.TaskContract
	}
	for _, text := range []string{ctx.PreviousUser, ctx.TaskObjective} {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		prior := BuildIntentContract(text)
		if prior.Kind == ObjectiveMutation || prior.Kind == ObjectiveExecution {
			return &prior
		}
	}
	return nil
}

func requirementFromContract(in *IntentContract, reason string) Requirement {
	if in == nil {
		return Requirement{}
	}
	if in.Kind == ObjectiveExecution && in.ExecutionMode == ExecutionRuntime {
		return Requirement{Capability: CapabilityExecute, Intent: IntentExecute, Strength: StrengthStrong, Reason: reason}
	}
	if in.Kind == ObjectiveExecution {
		return Requirement{Capability: CapabilityExecute, Intent: IntentExecute, Strength: StrengthStrong, Reason: reason}
	}
	return Requirement{Capability: CapabilityMutate, Intent: IntentExecute, Strength: StrengthStrong, Reason: reason}
}

// ClassifyPlanOperation classifies one prompt's plan intent without consulting
// an open plan. It recognizes the explicit plan vocabulary and rejects
// reference-only/prohibited execution before any execution phrase can match.
func ClassifyPlanOperation(text string) PlanOperation {
	return classifyPlanOperation(stripPoliteness(normalizeRequest(text)), false)
}

// IsPlanExecutionFollowUp reports a deictic execution prompt that only means
// "carry out the plan" when a plan is actually open ("ok, let's do it").
func IsPlanExecutionFollowUp(text string) bool {
	request := stripPoliteness(normalizeRequest(text))
	return isDeicticPlanExecution(request)
}

func classifyPlanOperation(request string, planReady bool) PlanOperation {
	if request == "" {
		return PlanOperationNone
	}
	mentionsPlan := containsPhrase(request, []string{"plan", "plans"})
	if (mentionsPlan || planReady) && planReferenceOrProhibited(request) {
		return PlanOperationReference
	}
	if mentionsPlan && planAuthoringRequest(request) {
		return PlanOperationNone
	}
	if mentionsPlan && planDiscussRequest(request) {
		return PlanOperationDiscuss
	}
	if mentionsPlan && planEditRequest(request) {
		return PlanOperationEdit
	}
	if mentionsPlan && planExecutionRequestCore(request) {
		return PlanOperationExecute
	}
	if planReady && isDeicticPlanExecution(request) {
		return PlanOperationExecute
	}
	return PlanOperationNone
}

func flatProhibitionText(request string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(request, "'", " ")), " ")
}

func planReferenceOrProhibited(request string) bool {
	flat := flatProhibitionText(request)
	for _, phrase := range []string{
		"reference only", "for reference", "as reference", "as a reference",
		"only as reference", "only as a reference", "read only", "just reference",
		"don t build", "do not build", "not build yet", "don t implement",
		"do not implement", "not implement yet", "don t execute", "do not execute",
		"not execute yet", "don t start", "do not start", "not start yet",
		"don t make changes", "do not make changes", "no changes yet",
		"without building", "without implementing", "not yet",
	} {
		if strings.Contains(" "+flat+" ", " "+phrase+" ") {
			return true
		}
	}
	return false
}

func planAuthoringRequest(request string) bool {
	return containsPhrase(request, []string{
		"build a plan", "make a plan", "make the plan", "write a plan", "write the plan",
		"create a plan", "create the plan", "draft a plan", "draft the plan",
		"record a plan", "record the plan", "plan for", "plan how",
	})
}

func planDiscussRequest(request string) bool {
	head := clauseHead(request)
	if headMatches(readHeads, head) || headMatches(interrogativeHeads, head) {
		return true
	}
	switch head {
	case "verify", "check", "test", "validate", "confirm":
		return true
	}
	return containsPhrase(request, []string{
		"explain the plan", "discuss the plan", "review the plan", "describe the plan",
		"summarize the plan", "summarise the plan", "analyze the plan", "analyse the plan",
		"what does the plan", "why does the plan",
	})
}

func planEditRequest(request string) bool {
	if containsPhrase(request, []string{
		"execute the plan", "implement the plan", "apply the plan", "follow the plan",
		"use the plan", "run the plan", "carry out the plan", "do the plan",
	}) {
		return false
	}
	return containsPhrase(request, []string{
		"change step", "change the plan", "update the plan", "edit the plan",
		"modify the plan", "revise the plan", "adjust the plan", "rewrite the plan",
		"add a step", "add step", "remove a step", "remove step", "delete a step",
		"delete step", "replace step", "rename step", "reorder the plan",
		"split the plan", "update step", "edit step", "modify step", "revise step",
	})
}

func planExecutionRequestCore(request string) bool {
	for _, entry := range requestClauses(request) {
		if entry.asked || negatedClause(entry.text) {
			continue
		}
		if containsPhrase(entry.text, planExecutionPhrases) {
			return true
		}
		if containsPhrase(entry.text, []string{"plan"}) &&
			!headMatches(readHeads, clauseHead(entry.text)) &&
			containsPhrase(entry.text, planExecutionActions) {
			return true
		}
	}
	return false
}

func isDeicticPlanExecution(request string) bool {
	normalized := trimTrailingDirectives(strings.TrimSpace(request))
	switch normalized {
	case "do it", "do this", "do that", "go ahead", "proceed", "proceed now",
		"let's do it", "let us do it", "let's do this", "let us do this",
		"let's do that", "let us do that", "let's go", "let us go",
		"let's proceed", "let us proceed", "let's go ahead", "let us go ahead",
		"let's continue", "let us continue", "build it", "implement it",
		"implement this", "execute it", "apply it", "carry it out", "carry this out",
		"make it", "make it happen", "start", "let's start", "let us start",
		"let's begin", "let us begin":
		return true
	}
	return false
}

func isVerificationFollowUp(text string) bool {
	normalized := stripPoliteness(normalizeRequest(text))
	if normalized == "" {
		return false
	}
	words := strings.Fields(normalized)
	if len(words) == 0 {
		return false
	}
	switch words[0] {
	case "verify", "check", "test", "confirm", "validate", "prove":
		return true
	}
	return containsPhrase(normalized, []string{"verify it", "verify the fix", "verify the change", "check it", "test it"})
}

// isContextReferenceFollowUp reports a prompt that names only the referent of
// an earlier request ("this project", "it") rather than its own action.
func isContextReferenceFollowUp(text, taskObjective string) bool {
	current := BuildIntentContract(text)
	if current.Kind != ObjectiveInformational || current.DirectCommand {
		return false
	}
	if current.Grounding != nil && (current.Grounding.Action != contract.GroundingUnknown || len(current.Grounding.Actions) > 0) {
		return false
	}
	normalized := stripPoliteness(normalizeRequest(text))
	if normalized == "" || strings.Contains(normalized, ",") {
		return false
	}
	fields := strings.Fields(normalized)
	if len(fields) == 0 || len(fields) > 4 {
		return false
	}
	if len(fields) == 1 {
		switch fields[0] {
		case "this", "that", "it":
			return true
		}
	}
	referent, subject := false, false
	for _, field := range fields {
		switch field {
		case "this", "that", "these", "those", "it", "its", "the", "our":
			referent = true
		case "project", "projects", "repository", "repositories", "repo", "repos",
			"codebase", "workspace", "app", "application", "site", "program",
			"product", "code", "file", "files":
			subject = true
		}
	}
	_ = taskObjective
	return referent && subject
}
