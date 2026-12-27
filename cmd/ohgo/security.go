package main

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/ledger"
	"github.com/PizenLabs/ohgo/internal/control/autonomy"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// workspaceAuthority adapts the workspace model to security.Authority.
//
// It delegates to workspace.Permits, so there is exactly one permission table
// in the runtime: the security kernel asks the authority, it does not restate
// its rules.
type workspaceAuthority struct {
	ws workspace.Workspace
}

// Name implements security.Authority.
func (a workspaceAuthority) Name() string { return a.ws.String() }

// Permits implements security.Authority.
func (a workspaceAuthority) Permits(cap security.Capability) bool {
	op, ok := operationForCapability(cap)
	if !ok {
		return false
	}
	return a.ws.Permits(op)
}

// operationForCapability maps a security capability to the workspace operation
// it exercises.
//
// Network is classified as a read because that is the authority it consumes
// today (a fetch observes a remote resource); when a workspace gains a distinct
// egress policy this is the one place to change.
func operationForCapability(cap security.Capability) (workspace.Operation, bool) {
	switch cap {
	case security.CapabilityRead:
		return workspace.OpRead, true
	case security.CapabilityWrite:
		return workspace.OpWrite, true
	case security.CapabilityExec:
		return workspace.OpExec, true
	case security.CapabilityNetwork:
		return workspace.OpRead, true
	case security.CapabilityExternalSearch, security.CapabilityExternalMCPRead,
		security.CapabilityExternalBrowserRead:
		// Reading external knowledge observes a remote resource. It is not a
		// repository read, but it consumes the same read authority today.
		return workspace.OpRead, true
	case security.CapabilityExternalMCPExecute, security.CapabilityExternalBrowserExecute:
		// Execution outside the workspace is execution, not a repository
		// write. FUZZ and BUILD may run it after approval; ASK may not.
		return workspace.OpExec, true
	case security.CapabilityExternalMCPMutate, security.CapabilityExternalBrowserMutate:
		// External mutation requires the strongest authority. It is a distinct
		// capability (and a distinct approval), never a silent extension of a
		// read.
		return workspace.OpWrite, true
	}
	return "", false
}

// securityGate is the runtime's agent.Authorizer: the one boundary every tool
// call crosses before execution.
//
// It derives a request from trusted runtime classification, evaluates the
// policy, and — only for an APPROVE — obtains a trusted human approval and
// records a narrow grant. The model never supplies a capability, a risk, or an
// authorization flag; those are computed here.
type securityGate struct {
	root   string
	policy security.Policy
	grants *security.GrantStore

	mu sync.Mutex
	// authority resolves the execution authority at call time, so an explicit
	// workspace switch moves the gate without rebuilding the loop.
	authority func() workspace.Workspace
	// fallback is the authority used when no live gate resolves one. It is
	// what a bare harness (no authorityGate) updates on a switch.
	fallback workspace.Workspace
	// ask is the trusted human interaction behind APPROVE. Nil means "no way
	// to approve", which fails closed.
	ask func(ai.ToolCall, agent.Approval) (bool, string)
	// autoApprove records a user decision to skip approval prompts (--yes). It
	// never bypasses DENY: policy is still evaluated first.
	autoApprove bool
	settings    *config.Settings
	// taskID reports the current task identity, when the task layer knows one.
	taskID func() string
	// intent reports the active task contract. It bounds adaptive automation
	// to the objective's mutation scope; it never grants authority and never
	// changes a manual decision.
	intent func() contract.IntentContract
	// sessionID binds grants to the session.
	sessionID string
	// autonomyPolicy is the human's autonomy policy. It modifies execution
	// policy only: the security kernel still decides whether the action is
	// permitted at all.
	autonomyPolicy *autonomyPolicy
	// ledger records the decision and, at the turn boundary, its outcome. It is
	// optional: a nil store leaves behaviour exactly as it was.
	ledger *ledger.Store
	// ledgerWrites and ledgerFailures are telemetry about the audit trail
	// itself. Append errors are deliberately non-fatal, so without a counter a
	// broken ledger would be indistinguishable from "nothing ran yet".
	ledgerWrites    int
	ledgerFailures  int
	ledgerLastError string
	// humanDecisions observes the human's own approval pattern. It is a
	// session-local prediction loop, not a policy: it can only add one
	// non-blocking reflection after a surprising decision, never a prompt or
	// a grant.
	humanDecisions map[string]humanDecisionPattern
	humanRules     map[string]bool
	humanPrompt    *HumanLearningPrompt
	// approvalFailures records a mutation preview error by call id. Evaluate
	// normally denies an invalid plan before approval, so this is the race
	// path: the file changed between evaluation and the human's decision. The
	// loop reads it to explain the refusal instead of reporting only the risk
	// classification.
	approvalFailures map[string]string
	// previewRoot resolves the current effective workspace root for file
	// mutation previews. When an optional transaction shadow is active, the
	// preview must read and validate the same staged bytes the edit tool will
	// write; nil keeps the host root.
	previewRoot func() string
}

// SetPreviewRoot installs the provider that maps file-mutation previews to the
// current effective workspace (a transaction shadow when one is active).
func (g *securityGate) SetPreviewRoot(provider func() string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.previewRoot = provider
	g.mu.Unlock()
}

func (g *securityGate) mutationPreviewRoot() string {
	if g == nil {
		return ""
	}
	g.mu.Lock()
	provider := g.previewRoot
	root := g.root
	g.mu.Unlock()
	if provider != nil {
		if active := strings.TrimSpace(provider()); active != "" {
			return active
		}
	}
	return root
}

// humanDecisionPattern is the observed approve/deny history for one action
// shape.
type humanDecisionPattern struct {
	approvals int
	denials   int
}

// HumanLearningChoice is one answer to a post-task learning question.
type HumanLearningChoice struct {
	ID    string
	Label string
}

// HumanLearningPrompt is the bounded Gym intervention: one question about a
// surprising human decision, with one-tap answers. It is a reflection surface,
// never an execution gate.
type HumanLearningPrompt struct {
	ID       string
	Question string
	Detail   string
	Choices  []HumanLearningChoice
}

// SetAsk installs the trusted human approval interaction after construction.
//
// The UI owns this callback and is built after the loop, so the gate exposes a
// setter rather than taking it at construction. It must be set before any call
// can reach an APPROVE decision.
func (g *securityGate) SetAsk(ask func(ai.ToolCall, agent.Approval) (bool, string)) {
	g.mu.Lock()
	g.ask = ask
	g.mu.Unlock()
}

// SetSession binds grants to a session identity.
func (g *securityGate) SetSession(id string) {
	g.mu.Lock()
	g.sessionID = id
	g.mu.Unlock()
}

// SetFallback moves the authority used when no live gate resolves one.
func (g *securityGate) SetFallback(ws workspace.Workspace) {
	g.mu.Lock()
	g.fallback = ws
	g.mu.Unlock()
}

// SetTaskSource installs the task-identity source used to bind grants.
func (g *securityGate) SetTaskSource(source func() string) {
	g.mu.Lock()
	g.taskID = source
	g.mu.Unlock()
}

// SetIntentSource installs the active task contract used to bound adaptive
// writes to the objective's mutation scope.
//
// Intent is an eligibility input, never an authorizer: the security kernel has
// already decided the call is permitted, and a manual action is unchanged.
func (g *securityGate) SetIntentSource(source func() contract.IntentContract) {
	g.mu.Lock()
	g.intent = source
	g.mu.Unlock()
}

// SetLedger installs the durable action ledger. A nil store disables recording.
//
// Ledger failures are deliberately swallowed: an audit trail must never become
// a new way for execution to fail.
func (g *securityGate) SetLedger(store *ledger.Store) {
	g.mu.Lock()
	g.ledger = store
	g.mu.Unlock()
}

// LedgerStore returns the installed ledger, or nil.
//
// It exists for the human inspection surface. Callers may read it; only the
// gate appends.
func (g *securityGate) LedgerStore() *ledger.Store {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ledger
}

// Evaluate implements agent.Authorizer.
func (g *securityGate) Evaluate(call ai.ToolCall, tool agent.Tool) (decision security.Decision) {
	taskID, sessionID := g.identity()
	req := securityRequest(g.root, tool, call.Arguments, call.ID, taskID, sessionID)
	// Eligibility runs after the security decision and before the ledger, so
	// both the caller and the record see the outcome that actually applies.
	// It can only upgrade APPROVE to AUTO; DENY never reaches execution.
	defer func() {
		// A mutation whose preview cannot be built is a bad edit, not a human
		// approval question. Without this check the preview error was returned
		// from Approve as a bare `approval rejected (risk_medium)`, which hid
		// the actual anchor error and made models retry the same invalid call.
		// A policy denial or guard stays authoritative: only an admitted
		// mutation is previewed.
		if decision.Outcome != security.OutcomeDeny && decision.Outcome != security.OutcomeGuarded {
			if reason, invalid := g.invalidMutationPlan(call); invalid {
				decision.Outcome = security.OutcomeDeny
				decision.Rule = security.RuleInvalidMutation
				decision.Reason = reason
			}
		}
		class, verdict := g.assess(req)
		decision = applyVerdict(decision, verdict)
		g.recordDecision(req, decision, class)
	}()
	// A shell command is the one capability whose filesystem targets are
	// carried in text. The bash tool refuses an outside read before it runs;
	// this is the same decision at the authorization boundary, so a host that
	// dispatches a call without the tool's own guard still cannot grant a read
	// of a sibling, parent, or home path the workspace does not own.
	if tool.Name() == "bash" {
		if command, _ := call.Arguments["command"].(string); strings.TrimSpace(command) != "" {
			if target, outside := tools.OutsideWorkspaceRead(command, g.root); outside {
				return security.Decision{
					Outcome:    security.OutcomeDeny,
					Capability: req.Capability,
					Scope:      req.Scope,
					Risk:       req.Risk,
					Mutates:    req.Mutates,
					Authority:  securityAuthorityName(g.authorityInForce()),
					Reason:     outsideWorkspaceReason(target),
					Rule:       security.RuleOutsideWorkspace,
				}
			}
		}
	}

	// Settings are trusted policy: a user who denied a tool is never asked
	// again, and an allowed one skips the prompt. Authority is still enforced
	// first, so a settings entry can never widen the workspace boundary.
	if g.settings != nil {
		if policy, ok := g.settings.ApprovalFor(call.Name); ok {
			base := g.policy.Evaluate(req, g.authorityInForce(), nil)
			if base.Terminal() {
				return base
			}
			switch policy {
			case "deny":
				base.Outcome = security.OutcomeDeny
				base.Rule = "settings_deny"
				base.Reason = "denied by configuration"
			case "allow":
				base.Outcome = security.OutcomeAuto
				base.Rule = "settings_allow"
				base.Reason = "allowed by configuration"
			}
			return base
		}
	}

	grant, ok := g.grants.Consume(req, time.Now())
	if !ok {
		return g.policy.Evaluate(req, g.authorityInForce(), nil)
	}
	return g.policy.Evaluate(req, g.authorityInForce(), &grant)
}

// assess derives the action class and eligibility verdict once, so the record
// and the decision cannot disagree about what the action was.
func (g *securityGate) assess(req security.Request) (autonomy.Class, autonomy.Verdict) {
	command := executionCommand(req)
	network := tools.CommandNetwork(command)
	sensitive := tools.CommandSensitive(command)
	opaque := command != "" && !tools.CommandLocal(command)
	input := autonomy.Input{
		Mode:      g.autonomyMode(),
		Request:   req,
		Network:   network,
		Sensitive: sensitive,
		Opaque:    opaque,
	}
	verdict := autonomy.Evaluate(input)
	if verdict.Auto {
		if allowed, reason := g.intentAllowsAutoWrite(req); !allowed {
			verdict.Auto = false
			verdict.Reason = reason
		}
	}
	return verdict.Class, verdict
}

// intentAllowsAutoWrite checks the active task's mutation scope for one
// adaptive write.
//
// Workspace authority answers "may this path change at all". The task contract
// answers the narrower question "did this objective ask for this artifact". A
// write that the objective did not name stays a human decision; it is never
// denied for that reason, because the human may still widen the work.
func (g *securityGate) intentAllowsAutoWrite(req security.Request) (bool, string) {
	directWrite := req.Capability == security.CapabilityWrite && req.Risk == security.RiskMedium
	mutatingExec := req.Capability == security.CapabilityExec && req.Mutates
	if !directWrite && !mutatingExec {
		return true, ""
	}
	g.mu.Lock()
	source := g.intent
	g.mu.Unlock()
	if source == nil {
		return true, ""
	}
	intent := source()
	if intent.Kind != contract.ObjectiveMutation {
		return false, "the objective does not authorize an unprompted repository change"
	}
	scope := intent.MutationScope
	if scope.Kind == contract.MutationScopeUnspecified || scope.Workspace() {
		return true, ""
	}
	if !scope.ExplicitPaths() {
		return false, "the objective names no writable path; approval required"
	}
	// A mutating command's own text can name any path; it has no single target
	// the gate can compare to the objective. Prompt rather than guess, without
	// denying the human's ability to run it.
	if mutatingExec {
		return false, "a mutating command has no objective-scoped target; approval required"
	}
	if req.Scope.Class != security.ScopeInside || req.Scope.Path == "" {
		return false, "the write target is not a repository path the objective names"
	}
	rel, err := filepath.Rel(g.root, req.Scope.Path)
	if err != nil {
		return false, "the write target cannot be related to the task scope"
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	for _, file := range scope.Files {
		if rel == filepath.ToSlash(filepath.Clean(file)) {
			return true, ""
		}
	}
	for _, dir := range scope.Directories {
		dir = filepath.ToSlash(filepath.Clean(dir))
		if dir == "." || rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true, ""
		}
	}
	return false, "the write target is outside the task's mutation scope; approval required"
}

// applyVerdict upgrades an already-permitted action to automatic execution.
//
// It never touches a refusal: eligibility answers "may this run unprompted",
// not "may this run". Keeping the upgrade one-directional is what makes the
// authority gate and the safety gate independent.
func applyVerdict(d security.Decision, v autonomy.Verdict) security.Decision {
	if d.Outcome != security.OutcomeApprove || !v.Auto {
		return d
	}
	d.Outcome = security.OutcomeAuto
	d.Rule = "adaptive_eligible"
	d.Reason = fmt.Sprintf("adaptive autonomy: %s (%s)", v.Reason, v.Class)
	return d
}

// recordDecision appends the authorization decision to the ledger.
//
// It records the decision the caller is about to act on, not a prediction.
func (g *securityGate) recordDecision(req security.Request, d security.Decision, class autonomy.Class) {
	g.mu.Lock()
	store := g.ledger
	g.mu.Unlock()
	if store == nil {
		return
	}
	command := executionCommand(req)
	if command != "" {
		// A model-supplied command can contain a literal credential. The
		// ledger is durable evidence, so it receives the boundary's redacted
		// view, never the raw command text.
		command = security.DefaultSecretPolicy().ScanSecrets(command, security.SecretContext{
			Tool: req.ToolName,
		}).Text
	}
	g.appendLedger(store, ledger.Record{
		Stage:         ledger.StageDecision,
		ActionID:      req.OperationID,
		TaskID:        req.TaskID,
		SessionID:     req.SessionID,
		Workspace:     workspaceOf(g.authorityInForce()).Label(),
		Autonomy:      string(g.autonomyMode()),
		Tool:          req.ToolName,
		ActionClass:   string(class),
		Capability:    string(req.Capability),
		Risk:          string(req.Risk),
		Scope:         string(req.Scope.Class),
		Command:       command,
		Network:       tools.CommandNetwork(command),
		Mutates:       req.Mutates,
		PolicyOutcome: string(d.Outcome),
		PolicyRule:    d.Rule,
		PolicyVersion: autonomy.PolicyVersion,
		Reason:        d.Reason,
	})
}

// RecordTurn appends one result record per executed tool call.
//
// It is called from the turn hook, after execution, so the ledger links the
// authorization decision to what the runtime actually observed. It records
// only structured fields: never tool output, transcript, or model prose.
func (g *securityGate) RecordTurn(turn agent.Turn) {
	g.mu.Lock()
	store := g.ledger
	g.mu.Unlock()
	if store == nil {
		return
	}
	taskID, sessionID := g.identity()
	for _, out := range turn.Results {
		rec := ledger.Record{
			Stage:     ledger.StageResult,
			ActionID:  out.CallID,
			TaskID:    taskID,
			SessionID: sessionID,
			Workspace: workspaceOf(g.authorityInForce()).Label(),
			Tool:      out.ToolName,
			Files:     out.Result.AffectedPaths,
			Verified:  out.Result.Verifies,
			Failed:    out.Result.IsError,
			Executes:  out.Result.Executes,
			Finished:  out.Result.Finished,
		}
		if out.Authorization != nil {
			rec.Capability = string(out.Authorization.Capability)
			rec.Risk = string(out.Authorization.Risk)
			rec.Scope = string(out.Authorization.Scope.Class)
			rec.Mutates = out.Authorization.Mutates
			rec.PolicyOutcome = string(out.Authorization.Outcome)
			rec.PolicyRule = out.Authorization.Rule
		}
		recordSecretEvidence(&rec, out.Result)
		g.appendLedger(store, rec)
	}
}

// recordSecretEvidence attaches truthful secret-boundary metadata to a
// ledger record. It copies classification, path, and source only; a finding
// never carries the secret value, so nothing value-bearing can reach the
// durable ledger.
func recordSecretEvidence(rec *ledger.Record, result agent.Result) {
	if rec == nil {
		return
	}
	if len(result.SecretFindings) == 0 {
		switch result.SecretStatus {
		case security.SecretScanFailure:
			rec.SecretStatus = string(result.SecretStatus)
			rec.SecretVisibility = string(result.SecretVisibility)
			rec.SecretScanFailed = true
		case security.SecretScanBlocked:
			rec.SecretStatus = string(result.SecretStatus)
			rec.SecretVisibility = string(result.SecretVisibility)
			rec.SecretBlocked = true
			rec.SecretDetected = true
		}
		return
	}
	rec.SecretStatus = string(result.SecretStatus)
	rec.SecretVisibility = string(result.SecretVisibility)
	rec.SecretDetected = true
	rec.SecretRedacted = result.SecretStatus == security.SecretScanRedacted
	rec.SecretBlocked = result.SecretStatus == security.SecretScanBlocked
	rec.SecretScanFailed = result.SecretStatus == security.SecretScanFailure
	seenKind := map[string]bool{}
	seenPath := map[string]bool{}
	seenSource := map[string]bool{}
	for _, finding := range result.SecretFindings {
		if kind := string(finding.Kind); kind != "" && !seenKind[kind] {
			seenKind[kind] = true
			rec.SecretKinds = append(rec.SecretKinds, kind)
		}
		if finding.Path != "" && !seenPath[finding.Path] {
			seenPath[finding.Path] = true
			rec.SecretPaths = append(rec.SecretPaths, finding.Path)
		}
		if source := string(finding.Source); source != "" && !seenSource[source] {
			seenSource[source] = true
			rec.SecretSources = append(rec.SecretSources, source)
		}
	}
	sort.Strings(rec.SecretKinds)
	sort.Strings(rec.SecretPaths)
	sort.Strings(rec.SecretSources)
}

// secretPolicyFromSettings translates settings into the Control Plane policy.
func secretPolicyFromSettings(settings config.Settings) security.SecretPolicy {
	return security.ValidateSecretPolicy(settings.SecretBoundaryEnabled(), settings.SecretBoundaryVisibility())
}

// appendLedger writes one record and counts the attempt.
//
// The append is fail-soft by contract: a broken audit trail must never change
// an authorization or fail an execution. The counters are the diagnostic seam
// that keeps that failure visible instead of silent.
func (g *securityGate) appendLedger(store *ledger.Store, rec ledger.Record) {
	err := store.Append(rec)
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil {
		g.ledgerFailures++
		g.ledgerLastError = err.Error()
		return
	}
	g.ledgerWrites++
}

// LedgerHealth reports the path, successful writes, failures, and last failure
// reason for the installed ledger. A nil store reports an empty path.
func (g *securityGate) LedgerHealth() (path string, writes, failures int, lastError string) {
	if g == nil {
		return "", 0, 0, ""
	}
	g.mu.Lock()
	store := g.ledger
	writes, failures, lastError = g.ledgerWrites, g.ledgerFailures, g.ledgerLastError
	g.mu.Unlock()
	if store != nil {
		path = store.Path()
	}
	return path, writes, failures, lastError
}

// autonomyMode resolves the policy, defaulting to Manual for an unset or
// invalid source. A typo must never mean "more autonomy".
func (g *securityGate) autonomyMode() autonomy.Mode {
	if g == nil {
		return autonomy.Manual
	}
	g.mu.Lock()
	policy := g.autonomyPolicy
	g.mu.Unlock()
	mode := policy.Mode()
	if !mode.Valid() {
		return autonomy.Manual
	}
	return mode
}

// AutonomyMode reports the policy in force. It is the read side of the human
// toggle; it never changes eligibility by itself.
func (g *securityGate) AutonomyMode() autonomy.Mode { return g.autonomyMode() }

// SetAutonomyMode changes the policy for the next decision. An invalid mode is
// refused, so a typo can never widen autonomy.
func (g *securityGate) SetAutonomyMode(mode autonomy.Mode) {
	if g == nil || !mode.Valid() {
		return
	}
	g.mu.Lock()
	policy := g.autonomyPolicy
	g.mu.Unlock()
	policy.Set(mode)
}

// executionCommand returns the shell command a request carries, when the
// capability is process execution. A non-exec request has no command text.
func executionCommand(req security.Request) string {
	if req.Capability != security.CapabilityExec {
		return ""
	}
	return strings.TrimSpace(req.Summary)
}

// invalidMutationPlan reports a write/edit/delete whose own preview cannot be
// built. The preview is the runtime's own validation, not model prose: an edit
// with a missing or ambiguous anchor cannot become a valid mutation by being
// approved, so it is denied with the concrete anchor error before any prompt.
func (g *securityGate) invalidMutationPlan(call ai.ToolCall) (string, bool) {
	_, applicable, err := tools.MutationPreviewForTool(call.Name, g.root, g.mutationPreviewRoot(), call.Arguments)
	if !applicable || err == nil {
		return "", false
	}
	return fmt.Sprintf(
		"the %s could not be applied: %v. Re-read the target and retry with an exact, unique anchor; do not repeat the same call.",
		call.Name, err), true
}

// recordApprovalFailure remembers a preview error observed at the approval
// boundary. It is read once by ApprovalFailure, so the map cannot grow with
// successful calls.
func (g *securityGate) recordApprovalFailure(callID, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.approvalFailures == nil {
		g.approvalFailures = make(map[string]string)
	}
	g.approvalFailures[callID] = reason
}

// ApprovalFailure returns and clears the preview error for a call whose
// approval could not be granted. The loop uses it to replace a misleading
// risk-only refusal with the actual reason. A call with no recorded failure
// returns "".
func (g *securityGate) ApprovalFailure(call ai.ToolCall) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	reason := g.approvalFailures[call.ID]
	delete(g.approvalFailures, call.ID)
	return reason
}

// Approve implements agent.Authorizer.
func (g *securityGate) Approve(call ai.ToolCall, decision security.Decision) (security.Grant, bool) {
	g.mu.Lock()
	auto := g.autoApprove
	ask := g.ask
	g.mu.Unlock()

	// Generate the mutation preview from the trusted execution layer before
	// any human interaction. A mutation that cannot be previewed fails closed
	// rather than being approved on metadata alone.
	preview, applicable, err := tools.MutationPreviewForTool(call.Name, g.root, g.mutationPreviewRoot(), call.Arguments)
	if applicable && err != nil {
		g.recordApprovalFailure(call.ID, fmt.Sprintf("the %s could not be previewed: %v", call.Name, err))
		return security.Grant{}, false
	}
	if !applicable {
		// Non-file mutations (for example a shell command) have no textual
		// diff to show; record the command as the preview so the prompt is
		// never empty for a mutating operation.
		if decision.Mutates {
			summary := ""
			if cmd, ok := call.Arguments["command"].(string); ok {
				summary = cmd
			}
			if summary == "" {
				summary = call.Name
			}
			preview = agent.MutationPreview{
				Path:         call.Name,
				Operation:    agent.MutationModify,
				MutationType: agent.MutationModify,
				Type:         agent.MutationModify,
				Op:           agent.MutationModify,
				Diff:         summary,
				Delta:        summary,
				Content:      summary,
				Text:         summary,
				Unsupported:  true,
			}
		}
	}

	if !auto {
		if ask == nil {
			return security.Grant{}, false
		}
		key := humanDecisionKey(call, decision)
		predicted := g.predictHumanApproval(key)
		approved, _ := ask(call, approvalFor(decision, preview))
		g.observeHumanDecision(key, predicted, approved)
		if !approved {
			return security.Grant{}, false
		}
	}
	grant := g.grantFor(decision, call.ID)
	g.grants.Add(grant)
	return grant, true
}

// humanDecisionKey names one approval pattern. It deliberately includes the
// tool because a human may trust a check but not a general shell.
func humanDecisionKey(call ai.ToolCall, decision security.Decision) string {
	return call.Name + "|" + string(decision.Capability) + "|" + string(decision.Risk)
}

// predictHumanApproval reports whether the session's observed decisions make
// approval the expected outcome. It requires a clean run of at least five
// decisions, so one early approval cannot become a prediction.
func (g *securityGate) predictHumanApproval(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.humanRules[key] {
		return false
	}
	pattern, ok := g.humanDecisions[key]
	if !ok {
		return false
	}
	return pattern.approvals+pattern.denials >= 5 && pattern.denials == 0
}

// observeHumanDecision records the outcome and, only when a well-supported
// prediction was wrong, leaves one bounded reflection for the post-task
// surface. A surprising denial also moves the pattern off "always approved",
// so the intervention withdraws immediately instead of repeating.
func (g *securityGate) observeHumanDecision(key string, predicted, approved bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.humanDecisions == nil {
		g.humanDecisions = make(map[string]humanDecisionPattern)
	}
	pattern := g.humanDecisions[key]
	if approved {
		pattern.approvals++
	} else {
		pattern.denials++
	}
	g.humanDecisions[key] = pattern
	if predicted && !approved && g.humanPrompt == nil {
		parts := strings.Split(key, "|")
		subject := key
		if len(parts) == 3 {
			subject = fmt.Sprintf("%s %s actions at %s risk", parts[0], parts[1], strings.ToLower(parts[2]))
		}
		g.humanPrompt = &HumanLearningPrompt{
			ID:       key,
			Question: "Was this refusal a one-off or a rule?",
			Detail: fmt.Sprintf(
				"You approved %s %d times before this refusal. Your answer changes the prediction, not the authority.",
				subject, pattern.approvals),
			Choices: []HumanLearningChoice{
				{ID: "one-off", Label: "One-off"},
				{ID: "rule", Label: "Rule for this session"},
			},
		}
	}
}

// TakeHumanLearningPrompt returns and clears the one pending Gym question.
func (g *securityGate) TakeHumanLearningPrompt() *HumanLearningPrompt {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	prompt := g.humanPrompt
	g.humanPrompt = nil
	return prompt
}

// AnswerHumanLearning folds the human's reflection into the decision pattern.
//
// A rule suppresses future approval predictions for that shape. A one-off
// removes the surprising denial from the pattern, so later clean approvals can
// make the same prediction again. Neither answer changes authority or
// execution policy.
func (g *securityGate) AnswerHumanLearning(id, choice string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.TrimSpace(id) == "" {
		return
	}
	pattern := g.humanDecisions[id]
	switch choice {
	case "rule":
		if g.humanRules == nil {
			g.humanRules = make(map[string]bool)
		}
		g.humanRules[id] = true
	case "one-off":
		if pattern.denials > 0 {
			pattern.denials--
		}
		g.humanDecisions[id] = pattern
	}
}

// authorityInForce resolves the authority for this decision.
func (g *securityGate) authorityInForce() security.Authority {
	g.mu.Lock()
	fn := g.authority
	fallback := g.fallback
	g.mu.Unlock()
	if fn != nil {
		if ws := fn(); ws.Valid() {
			return workspaceAuthority{ws}
		}
	}
	if fallback.Valid() {
		return workspaceAuthority{fallback}
	}
	// An unresolved authority permits nothing.
	return workspaceAuthority{ws: ""}
}

// identity returns the task and session bindings for a request.
func (g *securityGate) identity() (taskID, sessionID string) {
	g.mu.Lock()
	source := g.taskID
	sessionID = g.sessionID
	g.mu.Unlock()
	if source != nil {
		taskID = strings.TrimSpace(source())
	}
	return taskID, sessionID
}

// CurrentTaskID reports the task the gate is currently bound to, or "".
//
// It is read-only and exists for the ledger and learning surfaces.
func (g *securityGate) CurrentTaskID() string {
	taskID, _ := g.identity()
	return taskID
}

// grantFor records the authority one approval established.
func (g *securityGate) grantFor(decision security.Decision, operationID string) security.Grant {
	taskID, sessionID := g.identity()
	return security.Grant{
		Capability:  decision.Capability,
		Scope:       decision.Scope,
		TaskID:      taskID,
		SessionID:   sessionID,
		OperationID: operationID,
		Provenance:  "human approval",
	}
}

// escapeAuthority is the authority for a human-initiated shell escape.
//
// A human typing "!command" is acting directly, so execution is permitted in
// every workspace; mutation is not, because a read-only workspace means the
// repository is not changed by anyone. It is a distinct authority on purpose:
// the agent's authority refuses exec in ASK, which a human escape must allow.
type escapeAuthority struct {
	ws workspace.Workspace
}

// Name implements security.Authority.
func (a escapeAuthority) Name() string {
	if !a.ws.Valid() {
		return ""
	}
	return a.ws.String() + "+escape"
}

// Permits implements security.Authority.
func (a escapeAuthority) Permits(cap security.Capability) bool {
	if !a.ws.Valid() {
		return false
	}
	switch cap {
	case security.CapabilityRead, security.CapabilityExec, security.CapabilityNetwork:
		return true
	case security.CapabilityWrite:
		return a.ws == workspace.Build
	}
	return false
}

// EvaluateCommand evaluates a human-initiated shell escape.
//
// The command is classified exactly as a bash tool call would be — exec with
// the command's mutation and destructive flags — so a denied escape and a
// denied tool call cannot disagree. The only difference is the authority: a
// human may execute in ASK.
func (g *securityGate) EvaluateCommand(command string) security.Decision {
	scope := security.NormalizeScope(g.root, ".")
	mutates := tools.CommandMutatesInRoot(command, g.root)
	req := security.Request{
		Capability: security.CapabilityExec,
		Scope:      scope,
		Risk:       security.ClassifyRisk(security.CapabilityExec, scope, mutates, tools.CommandDestructive(command)),
		Mutates:    mutates,
		ToolName:   "shell",
		Summary:    command,
	}
	// The human escape crosses the same filesystem authority as a tool call:
	// a human may run a command, but a session authorizes reads inside its
	// workspace, not a sibling project's files.
	if target, outside := tools.OutsideWorkspaceRead(command, g.root); outside {
		return security.Decision{
			Outcome:    security.OutcomeDeny,
			Capability: req.Capability,
			Scope:      req.Scope,
			Risk:       req.Risk,
			Mutates:    req.Mutates,
			Authority:  securityAuthorityName(g.authorityInForce()),
			Reason:     outsideWorkspaceReason(target),
			Rule:       security.RuleOutsideWorkspace,
		}
	}
	req.TaskID, req.SessionID = g.identity()
	ws := g.authorityInForce()
	return g.policy.Evaluate(req, escapeAuthority{ws: workspaceOf(ws)}, nil)
}

// securityAuthorityName names an authority for a decision record, tolerating
// the unresolved case.
func securityAuthorityName(authority security.Authority) string {
	if authority == nil {
		return ""
	}
	return authority.Name()
}

// outsideWorkspaceReason renders the recovery path for a command that named a
// host path. The bare rule violation left models retrying the same probe with a
// different directory; naming the supported host-launch alternative is what
// turns the refusal into a different action instead of another search.
func outsideWorkspaceReason(target string) string {
	return fmt.Sprintf(
		"denied by workspace authority: %q is outside the workspace. Nothing ran. "+
			"Use only paths inside the workspace; to open a workspace file in the host browser, "+
			"run `open <file>` (macOS) or `xdg-open <file>` (Linux) instead of enumerating host application directories.",
		target)
}

// workspaceOf recovers the workspace from an authority produced by this
// package, so the escape authority can reuse the same live value.
func workspaceOf(a security.Authority) workspace.Workspace {
	if w, ok := a.(workspaceAuthority); ok {
		return w.ws
	}
	return ""
}

// approvalFor projects a security decision into the UI's approval vocabulary.
//
// The UI is a projection of the decision, never the policy: it receives the
// capability, scope, risk, and reason the runtime computed, so a human approves
// what the runtime will actually do.
func approvalFor(decision security.Decision, preview agent.MutationPreview) agent.Approval {
	tier := agent.TierRead
	switch decision.Capability {
	case security.CapabilityWrite:
		tier = agent.TierWrite
	case security.CapabilityExec:
		tier = agent.TierExec
	case security.CapabilityExternalMCPExecute, security.CapabilityExternalBrowserExecute:
		tier = agent.TierExec
	case security.CapabilityExternalMCPMutate, security.CapabilityExternalBrowserMutate:
		tier = agent.TierWrite
	}
	if decision.Mutates {
		tier = agent.TierWrite
	}
	var b strings.Builder
	fmt.Fprintf(&b, "capability: %s\n", decision.Capability)
	fmt.Fprintf(&b, "scope: %s\n", scopeLabel(decision.Scope))
	fmt.Fprintf(&b, "risk: %s\n", decision.Risk)
	if decision.ExternalMutation {
		b.WriteString("mutation: external (not a repository change)\n")
	}
	fmt.Fprintf(&b, "reason: %s", decision.Reason)
	// Normalize alias fields on the preview.
	preview.MutationType = preview.Operation
	preview.Type = preview.Operation
	preview.Op = preview.Operation
	preview.Delta = preview.Diff
	preview.Content = preview.Diff
	preview.Text = preview.Diff
	return agent.Approval{
		Tier:            tier,
		Reason:          b.String(),
		Policy:          agent.PolicyPrompt,
		Preview:         preview.Diff,
		Diff:            preview.Diff,
		MutationPreview: preview,
		PreviewMutation: preview,
	}
}

// scopeLabel renders a scope for the approval prompt.
func scopeLabel(scope security.Scope) string {
	switch scope.Class {
	case security.ScopeInside:
		return "workspace"
	case security.ScopeOutside:
		return "outside workspace: " + scope.Path
	case security.ScopeExternal:
		return "external: " + scope.Path
	default:
		return "workspace"
	}
}

// securityRequest builds the trusted request for one tool call.
//
// Everything policy evaluates is derived here: the capability from the tool's
// declared interface, the mutation flag from the per-call operation, the
// normalized scope from the arguments, and the risk from all of them. The
// model's arguments influence the operation but never the classification.
func securityRequest(root string, tool agent.Tool, args map[string]any, operationID, taskID, sessionID string) security.Request {
	cap := capabilityForTier(tool.Approval().Tier)
	// Capability is the declared authority class; a per-call CapabilityReporter
	// refines the operation (and therefore mutation risk), not the process/
	// filesystem taxonomy. A shell that writes is still process execution.
	// An invocation-aware namer may pick a different security capability from
	// trusted configuration, for example MCP execute versus MCP mutate.
	if resolved, ok := agent.SecurityCapabilityFor(tool, args); ok {
		cap = resolved
	}
	op := workspace.OperationForTool(tool, args)
	mutates := op.Mutates()

	scope := scopeFor(cap, root, args)
	destructive := cap == security.CapabilityExec && tools.CommandDestructive(argString(args, "command"))
	risk := security.ClassifyRisk(cap, scope, mutates, destructive)

	return security.Request{
		Capability:  cap,
		Scope:       scope,
		Risk:        risk,
		Mutates:     mutates,
		ToolName:    tool.Name(),
		OperationID: operationID,
		Summary:     summarize(cap, args),
		TaskID:      taskID,
		SessionID:   sessionID,
	}
}

// capabilityForTier maps a declared approval tier to a capability. An unknown
// tier maps to an empty capability, which policy denies.
func capabilityForTier(tier agent.Tier) security.Capability {
	switch tier {
	case agent.TierRead:
		return security.CapabilityRead
	case agent.TierWrite:
		return security.CapabilityWrite
	case agent.TierExec:
		return security.CapabilityExec
	}
	return ""
}

// scopeFor derives the normalized scope of an operation from its arguments.
func scopeFor(cap security.Capability, root string, args map[string]any) security.Scope {
	switch cap {
	case security.CapabilityRead, security.CapabilityWrite:
		return security.NormalizeScope(root, argString(args, "path"))
	case security.CapabilityExec:
		// A command runs in the workspace, so its scope is the workspace; the
		// command itself is the operation's summary and risk input.
		return security.NormalizeScope(root, ".")
	case security.CapabilityNetwork:
		raw := argString(args, "url")
		host := ""
		if parsed, err := url.Parse(strings.TrimSpace(raw)); err == nil {
			host = parsed.Host
		}
		return security.ExternalScope(raw, host)
	case security.CapabilityExternalSearch:
		provider := strings.TrimSpace(argString(args, "provider"))
		if provider == "" {
			provider = "default"
		}
		return security.ExternalScope("search:"+provider, "search:"+provider)
	case security.CapabilityExternalMCPRead, security.CapabilityExternalMCPMutate,
		security.CapabilityExternalMCPExecute:
		server, _ := mcpTarget(args)
		if server == "" {
			server = "any"
		}
		return security.ExternalScope("mcp:"+server, "mcp:"+server)
	case security.CapabilityExternalBrowserRead, security.CapabilityExternalBrowserExecute,
		security.CapabilityExternalBrowserMutate:
		raw := strings.TrimSpace(argString(args, "url"))
		host := ""
		if parsed, err := url.Parse(raw); err == nil {
			host = parsed.Host
		}
		if host == "" {
			session := strings.TrimSpace(argString(args, "session"))
			if session == "" {
				session = "default"
			}
			host = "session:" + session
		}
		return security.ExternalScope(raw, host)
	}
	return security.Scope{Class: security.ScopeUnspecified}
}

// summarize describes the specific operation, for the audit record.
func summarize(cap security.Capability, args map[string]any) string {
	switch cap {
	case security.CapabilityExec:
		return argString(args, "command")
	case security.CapabilityRead, security.CapabilityWrite:
		return argString(args, "path")
	case security.CapabilityNetwork:
		return argString(args, "url")
	case security.CapabilityExternalSearch:
		query := argString(args, "query")
		provider := argString(args, "provider")
		if provider == "" {
			provider = "default"
		}
		return provider + ": " + query
	case security.CapabilityExternalMCPRead, security.CapabilityExternalMCPMutate,
		security.CapabilityExternalMCPExecute:
		server, tool := mcpTarget(args)
		operation := argString(args, "operation")
		resource := argString(args, "resource")
		prompt := argString(args, "prompt")
		parts := []string{"server=" + server}
		if operation != "" {
			parts = append(parts, "operation="+operation)
		}
		if tool != "" {
			parts = append(parts, "tool="+tool)
		}
		if resource != "" {
			parts = append(parts, "resource="+resource)
		}
		if prompt != "" {
			parts = append(parts, "prompt="+prompt)
		}
		return strings.Join(parts, " ")
	case security.CapabilityExternalBrowserRead, security.CapabilityExternalBrowserExecute,
		security.CapabilityExternalBrowserMutate:
		operation := argString(args, "operation")
		url := argString(args, "url")
		session := argString(args, "session")
		parts := []string{"operation=" + operation}
		if url != "" {
			parts = append(parts, "url="+url)
		}
		if session != "" {
			parts = append(parts, "session="+session)
		}
		if index, ok := args["index"].(float64); ok {
			parts = append(parts, fmt.Sprintf("index=%d", int(index)))
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// mcpTarget resolves a server and tool from either the stable identity or the
// separate arguments. It is display/scope metadata only, never authority.
func mcpTarget(args map[string]any) (string, string) {
	server := strings.TrimSpace(argString(args, "server"))
	tool := strings.TrimSpace(argString(args, "tool"))
	capability := strings.TrimSpace(argString(args, "capability"))
	if capability != "" {
		if capServer, capTool, ok := strings.Cut(capability, ":"); ok {
			if server == "" {
				server = strings.TrimSpace(capServer)
			}
			if tool == "" {
				tool = strings.TrimSpace(capTool)
			}
		}
	}
	return server, tool
}

// argString reads a string argument, tolerating any type.
func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	value, ok := args[key].(string)
	if !ok {
		return ""
	}
	return value
}

// newSecurityGate builds the gate for a session.
//
// It binds the live authority (via opts.gate), the settings overrides, and the
// session identity. ask may be nil for a caller that installs the UI callback
// later; a nil ask fails APPROVE closed until it is set.
func (o options) newSecurityGate(ask func(ai.ToolCall, agent.Approval) (bool, string)) *securityGate {
	return &securityGate{
		root:           o.root,
		grants:         security.NewGrantStore(),
		authority:      o.authority,
		fallback:       o.authority(),
		ask:            ask,
		autoApprove:    o.autoApprove,
		settings:       &o.settings,
		autonomyPolicy: newAutonomyPolicy(adaptiveMode(o.adaptive)),
	}
}
