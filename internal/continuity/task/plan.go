package task

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// PlanStatus is where an ASK-authored plan is in its lifecycle.
type PlanStatus string

// Plan states. A draft plan is advisory until a human approves BUILD; an
// approved or stale plan is injected into BUILD context as bounded advisory
// text, never as authority or completion evidence.
const (
	// PlanDraft is a plan recorded under ASK and not yet approved.
	PlanDraft PlanStatus = "draft"
	// PlanApproved was approved by a human authority move to BUILD.
	PlanApproved PlanStatus = "approved"
	// PlanSuperseded was replaced by a newer plan.
	PlanSuperseded PlanStatus = "superseded"
	// PlanDrifted diverged from its file map or dropped an invariant.
	PlanDrifted PlanStatus = "drifted"
	// PlanStale was authored against a base commit the repository has moved past.
	PlanStale PlanStatus = "stale"
)

// Valid reports whether the status is defined.
func (s PlanStatus) Valid() bool {
	switch s {
	case PlanDraft, PlanApproved, PlanSuperseded, PlanDrifted, PlanStale:
		return true
	default:
		return false
	}
}

// PlanDeviationKind classifies a recorded deviation from the approved plan.
type PlanDeviationKind string

// Deviation classes.
const (
	PlanDeviationFile      PlanDeviationKind = "file_outside_plan"
	PlanDeviationInvariant PlanDeviationKind = "invariant_dropped"
	PlanDeviationStale     PlanDeviationKind = "base_commit_diverged"
)

// Valid reports whether the deviation kind is defined.
func (k PlanDeviationKind) Valid() bool {
	switch k {
	case PlanDeviationFile, PlanDeviationInvariant, PlanDeviationStale:
		return true
	default:
		return false
	}
}

// PlanFile is one entry in a plan's file map.
type PlanFile struct {
	// Path is the repository-relative path or directory the plan expects to change.
	Path string `json:"path"`
	// Change is a bounded description of the intended change.
	Change string `json:"change,omitempty"`
}

// Plan is the bounded ASK-authored execution plan retained with the task.
//
// It is advisory metadata. It never grants authority, never satisfies
// completion, and never overrides the persisted IntentContract. Only a human
// authority move to BUILD approves it; BUILD receives it as bounded context.
type Plan struct {
	// ID is the stable artifact identity that produced the plan. Revisions of
	// the same plan keep this identity.
	ID string `json:"id,omitempty"`
	// Revision increments when an edited artifact replaces the same plan ID.
	Revision int `json:"revision,omitempty"`
	// SourceModel is the model that authored the plan, audit metadata only.
	SourceModel string `json:"sourceModel,omitempty"`
	// Status is the plan lifecycle position.
	Status PlanStatus `json:"status"`
	// BaseCommit is the repository commit observed when the plan was recorded.
	BaseCommit string `json:"baseCommit,omitempty"`
	// Goal is the plan's bounded goal statement.
	Goal string `json:"goal,omitempty"`
	// FileMap lists the paths the plan expects to change.
	FileMap []PlanFile `json:"fileMap,omitempty"`
	// Invariants are the conditions the change must preserve.
	Invariants []string `json:"invariants,omitempty"`
	// NonGoals are the limits the change must respect.
	NonGoals []string `json:"nonGoals,omitempty"`
	// VerificationContract lists the checks that should establish the result.
	VerificationContract []string `json:"verificationContract,omitempty"`
	// ExecutionObjective is the objective the human approved for BUILD. It
	// is recorded explicitly at approval so execution does not depend on
	// re-deriving intent from a deictic follow-up later.
	ExecutionObjective string `json:"executionObjective,omitempty"`
	// ExecutionApprovedAt is when the human approved plan execution.
	ExecutionApprovedAt time.Time `json:"executionApprovedAt,omitempty"`
	// Deviation records the latest observed deviation from this plan.
	Deviation string `json:"deviation,omitempty"`
	// DeviationKind classifies Deviation.
	DeviationKind PlanDeviationKind `json:"deviationKind,omitempty"`
	// DeviatedAt is when Deviation was recorded.
	DeviatedAt time.Time `json:"deviatedAt,omitempty"`
	// UpdatedAt is when the plan last changed.
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// Plan bounds keep a plan a briefing, never a second transcript.
const (
	MaxPlanFiles        = 32
	MaxPlanInvariants   = 16
	MaxPlanNonGoals     = 16
	MaxPlanVerification = 8
	maxPlanTextBytes    = 2048
	maxPlanItemBytes    = 512
	maxPlanPathBytes    = 512
	maxPlanModelBytes   = 256
	maxPlanCommitBytes  = 128
)

// ErrInvalidPlan means a plan is missing a required field or has an unknown status.
var ErrInvalidPlan = errors.New("task: invalid plan")

// Clone returns a deep copy.
func (p Plan) Clone() Plan {
	out := p
	out.FileMap = append([]PlanFile(nil), p.FileMap...)
	out.Invariants = append([]string(nil), p.Invariants...)
	out.NonGoals = append([]string(nil), p.NonGoals...)
	out.VerificationContract = append([]string(nil), p.VerificationContract...)
	return out
}

// Validate reports whether the plan is structurally valid.
func (p Plan) Validate() error {
	if !p.Status.Valid() {
		return fmt.Errorf("%w: unknown status %q", ErrInvalidPlan, p.Status)
	}
	if p.Revision < 0 {
		return fmt.Errorf("%w: negative revision %d", ErrInvalidPlan, p.Revision)
	}
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: empty id", ErrInvalidPlan)
	}
	if strings.TrimSpace(p.Goal) == "" {
		return fmt.Errorf("%w: empty goal", ErrInvalidPlan)
	}
	if p.DeviationKind != "" && !p.DeviationKind.Valid() {
		return fmt.Errorf("%w: unknown deviation kind %q", ErrInvalidPlan, p.DeviationKind)
	}
	for i, file := range p.FileMap {
		if strings.TrimSpace(file.Path) == "" {
			return fmt.Errorf("%w: file %d has an empty path", ErrInvalidPlan, i)
		}
	}
	return nil
}

// sanitizePlan bounds and repairs a plan loaded from disk. It returns the
// clean plan, the number of repairs, and a fatal problem when the plan cannot
// be trusted at all.
func sanitizePlan(p *Plan) (*Plan, int, string) {
	if p == nil {
		return nil, 0, ""
	}
	changes := 0
	out := p.Clone()
	out.ID = boundText(strings.TrimSpace(out.ID), 128)
	if out.Revision <= 0 {
		out.Revision = 1
		changes++
	}
	out.SourceModel = boundText(strings.TrimSpace(out.SourceModel), maxPlanModelBytes)
	out.BaseCommit = boundText(strings.TrimSpace(out.BaseCommit), maxPlanCommitBytes)
	out.Goal = boundText(strings.TrimSpace(out.Goal), maxPlanTextBytes)
	if !out.Status.Valid() {
		out.Status = PlanDraft
		changes++
	}
	if out.DeviationKind != "" && !out.DeviationKind.Valid() {
		out.DeviationKind = ""
		changes++
	}
	out.Deviation = boundText(strings.TrimSpace(out.Deviation), maxPlanTextBytes)
	out.ExecutionObjective = boundText(strings.TrimSpace(out.ExecutionObjective), maxPlanTextBytes)
	if len(out.FileMap) > MaxPlanFiles {
		out.FileMap = out.FileMap[:MaxPlanFiles]
		changes++
	}
	files := make([]PlanFile, 0, len(out.FileMap))
	for _, file := range out.FileMap {
		path := boundText(strings.TrimSpace(file.Path), maxPlanPathBytes)
		if path == "" {
			changes++
			continue
		}
		files = append(files, PlanFile{Path: path, Change: boundText(strings.TrimSpace(file.Change), maxPlanItemBytes)})
	}
	out.FileMap = files
	out.Invariants, changes = boundPlanList(out.Invariants, MaxPlanInvariants, changes)
	out.NonGoals, changes = boundPlanList(out.NonGoals, MaxPlanNonGoals, changes)
	out.VerificationContract, changes = boundPlanList(out.VerificationContract, MaxPlanVerification, changes)
	if strings.TrimSpace(out.ID) == "" {
		out.ID = "plan"
		changes++
	}
	return &out, changes, ""
}

func boundPlanList(values []string, limit int, changes int) ([]string, int) {
	if len(values) > limit {
		values = values[:limit]
		changes++
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = boundText(strings.TrimSpace(value), maxPlanItemBytes)
		if value == "" {
			changes++
			continue
		}
		out = append(out, value)
	}
	return out, changes
}

// renderPlan renders the bounded BUILD-phase advisory block. It never carries
// sample code or raw tool payloads.
func renderPlanHead(p Plan) string {
	head := "Plan: plan [" + string(p.Status) + "]"
	if p.ID != "" {
		head += " id=" + p.ID
	}
	if p.Revision > 0 {
		head += fmt.Sprintf(" revision=%d", p.Revision)
	}
	switch p.Status {
	case PlanApproved:
		head += " (execute this approved plan: apply the listed files and run its verification instead of re-planning)"
	case PlanStale:
		head += " (base commit changed; verify the file map against current state before applying)"
	case PlanDrifted:
		head += " (plan drifted; review the deviation before continuing)"
	}
	if p.Deviation != "" {
		head += " deviation: " + truncate(p.Deviation, 240)
	}
	return head
}

// evidenceMark fingerprints the current task evidence set so consecutive
// automatic handoffs can detect whether new evidence was produced between them.
func (c *Controller) evidenceMark() string {
	if c == nil || c.evidence == nil || c.evidence.Empty() {
		return "none"
	}
	// Only progress-bearing observations reset the no-evidence bounce budget:
	// repository changes, verification outcomes, executed observations, and
	// target-candidate movement. Repeated file reads or unchanged inventory
	// observations must not keep resetting a low-progress ping-pong.
	h := sha256.New()
	wrote := false
	for _, item := range c.evidence.Items {
		if !progressEvidenceItem(item) {
			continue
		}
		wrote = true
		_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%d\n",
			item.ID, item.Status, item.Digest, item.Summary,
			item.Source.Path, item.Source.Check, item.Seq)
	}
	for _, candidate := range c.evidence.Candidates {
		wrote = true
		_, _ = fmt.Fprintf(h, "candidate:%s|%s|%s\n", candidate.ID, candidate.Selector, candidate.Source)
	}
	if !wrote {
		return "none"
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:8])
}

// progressEvidenceItem reports whether an item is progress rather than a
// repeatable observation of already-known state.
func progressEvidenceItem(item cognition.EvidenceItem) bool {
	if item.Status != cognition.StatusKnown {
		return false
	}
	if strings.HasPrefix(item.ID, "mutation:") || strings.HasPrefix(item.ID, "verification:") {
		return true
	}
	if item.Executed || item.Runtime || item.Source.Check != "" {
		return true
	}
	if item.Source.Target != "" && item.Source.CandidateID != "" {
		return true
	}
	return false
}

// applyPlanArtifact converts an ASK plan artifact into durable task state. It
// runs inside the controller's single-writer boundary; the caller owns commit.
func (c *Controller) applyPlanArtifact(artifact workspace.Artifact, now time.Time) {
	goal := strings.TrimSpace(artifact.Target)
	plan := Plan{
		ID:        artifact.ID,
		Revision:  1,
		Status:    PlanDraft,
		Goal:      goal,
		UpdatedAt: now,
	}
	if c.modelSource != nil {
		plan.SourceModel = boundText(strings.TrimSpace(c.modelSource()), maxPlanModelBytes)
	}
	if c.baseCommitSource != nil {
		plan.BaseCommit = boundText(strings.TrimSpace(c.baseCommitSource()), maxPlanCommitBytes)
	}
	if artifact.Plan != nil {
		if value := strings.TrimSpace(artifact.Plan.Goal); value != "" {
			plan.Goal = boundText(value, maxPlanTextBytes)
		}
		for _, file := range artifact.Plan.Files {
			path := strings.TrimSpace(file.Path)
			if path == "" {
				continue
			}
			plan.FileMap = append(plan.FileMap, PlanFile{
				Path: boundText(path, maxPlanPathBytes), Change: boundText(strings.TrimSpace(file.Change), maxPlanItemBytes),
			})
			if len(plan.FileMap) >= MaxPlanFiles {
				break
			}
		}
		plan.Invariants, _ = boundPlanList(artifact.Plan.Invariants, MaxPlanInvariants, 0)
		plan.NonGoals, _ = boundPlanList(artifact.Plan.NonGoals, MaxPlanNonGoals, 0)
		plan.VerificationContract, _ = boundPlanList(artifact.Plan.VerificationContract, MaxPlanVerification, 0)
	}
	if plan.Goal == "" {
		plan.Goal = boundText(strings.TrimSpace(artifact.Expected), maxPlanTextBytes)
	}
	if plan.Goal == "" {
		plan.Goal = boundText(strings.TrimSpace(artifact.Status), maxPlanTextBytes)
	}
	if plan.Goal == "" {
		plan.Goal = "untitled plan"
	}
	existing := c.task.Plan
	plan.Revision = 1
	samePlan := existing != nil && existing.ID == plan.ID
	if samePlan {
		previousRevision := existing.Revision
		if previousRevision <= 0 {
			previousRevision = 1
		}
		plan.Revision = previousRevision + 1
	}
	if existing != nil && existing.Status == PlanApproved && len(existing.Invariants) > 0 {
		if missing := droppedPlanInvariants(existing.Invariants, plan.Invariants); len(missing) > 0 {
			plan.Status = PlanDrifted
			plan.DeviationKind = PlanDeviationInvariant
			plan.Deviation = "invariant dropped by the revised plan: " + strings.Join(missing, ", ")
			plan.DeviatedAt = now
		}
	}
	if samePlan {
		c.task.AppendEvent(TimelineEvent{
			At: now, Kind: TimelinePlanRevised, Role: c.currentRole(),
			Status: string(plan.Status), Summary: fmt.Sprintf("plan revised: %s revision %d", plan.ID, plan.Revision),
			Refs: []string{plan.ID},
		})
	} else if existing != nil {
		c.task.AppendEvent(TimelineEvent{
			At: now, Kind: TimelinePlanSuperseded, Role: c.currentRole(),
			Status: string(PlanSuperseded), Summary: "plan superseded: " + existing.ID,
			Refs: []string{existing.ID},
		})
	}
	// Editing or replacing an approved plan resets approval. The old
	// executable plan contract no longer describes the plan that will run.
	if existing != nil {
		c.resetPlanContractForRevision(&plan)
	}
	c.task.Plan = &plan
	c.task.UpdatedAt = now
	if plan.Status == PlanDrifted {
		c.task.AppendEvent(TimelineEvent{
			At: now, Kind: TimelinePlanDrifted, Role: c.currentRole(),
			Status: string(PlanDrifted), Summary: plan.Deviation,
			Refs: []string{plan.ID},
		})
	}
}

// resetPlanContractForRevision removes the executable completion boundary a
// prior plan approval created. The human BUILD ExecutionContract stays intact;
// only re-approval of the revised plan restores executable plan state.
func (c *Controller) resetPlanContractForRevision(plan *Plan) {
	if c.task.Contract == nil {
		return
	}
	revised := workspace.PlanRevisionContract(*c.task.Contract, plan.Goal)
	if sameIntentContract(*c.task.Contract, revised) {
		return
	}
	cloned := cloneContract(revised)
	c.task.Contract = &cloned
	if c.evidence != nil {
		c.evidence.ResetRequirements()
	}
	if c.resetSource != nil {
		c.resetSource()
	}
}

// ReopenPlanForEdit clears plan approval before a plan-edit turn and gives the
// task a draft-plan completion contract. The revision number changes when the
// revised plan artifact is recorded. The task identity and evidence survive.
func (c *Controller) ReopenPlanForEdit() (Task, error) {
	if err := c.ensureLoaded(); err != nil {
		return Task{}, err
	}
	if c.task.ID == "" || c.task.Status.IsTerminal() || c.task.Plan == nil {
		return c.task.Clone(), nil
	}
	before := c.snapshotState()
	now := c.now().UTC()
	plan := c.task.Plan
	plan.Status = PlanDraft
	plan.ExecutionObjective = ""
	plan.ExecutionApprovedAt = time.Time{}
	plan.Deviation = ""
	plan.DeviationKind = ""
	plan.DeviatedAt = time.Time{}
	plan.UpdatedAt = now
	c.resetPlanContractForRevision(plan)
	c.task.UpdatedAt = now
	c.task.AppendEvent(TimelineEvent{
		At: now, Kind: TimelineCheckpoint, Role: c.currentRole(),
		Status: string(PlanDraft), Summary: "plan reopened for editing: " + plan.ID,
		Refs: []string{plan.ID},
	})
	return c.commitState(before)
}

// enterPlanDriftReview moves the task to NEEDS_REVIEW when an approved plan
// drops an invariant. The task transition is part of the same checkpoint as
// the plan deviation; the caller owns the rollback point.
func (c *Controller) enterPlanDriftReview(now time.Time, plan *Plan) error {
	if plan == nil || c.task.Status.IsTerminal() || c.task.Status == StatusNeedsReview {
		return nil
	}
	if err := c.task.NeedsReview(now); err != nil {
		return err
	}
	prefix := "plan drifted: "
	switch plan.DeviationKind {
	case PlanDeviationInvariant:
		prefix = "plan invariant dropped: "
	case PlanDeviationFile:
		prefix = "plan file deviation: "
	}
	c.task.ReviewReason = prefix + plan.Deviation
	c.task.ReviewIssues = nil
	c.task.ReviewProof = nil
	c.task.Conclusion = nil
	c.task.SourceHashes = captureSourceHashes(c.task)
	c.noteRoleProgress(c.task.ReviewReason)
	c.lastAction = c.task.ReviewReason
	return nil
}

// approvePlanLocked marks a draft plan approved by a human authority move to
// BUILD. It preserves a stale or drifted plan state instead of hiding it.
//
// Approval is also the point where the task's completion contract becomes the
// executable plan contract. An informational contract authored while planning
// must not keep BUILD read-only after the human approves execution.
func (c *Controller) approvePlanLocked(now time.Time) {
	plan := c.task.Plan
	if plan == nil {
		return
	}
	if plan.Status == PlanDraft {
		plan.Status = PlanApproved
		plan.UpdatedAt = now
		c.task.AppendEvent(TimelineEvent{
			At: now, Kind: TimelinePlanApproved, Role: c.currentRole(),
			Status: string(PlanApproved), Summary: "plan approved for BUILD: " + plan.Goal,
			Refs: []string{plan.ID},
		})
	}
	if plan.Status == PlanApproved || plan.Status == PlanStale {
		if strings.TrimSpace(plan.ExecutionObjective) == "" {
			plan.ExecutionObjective = plan.Goal
		}
		if plan.ExecutionApprovedAt.IsZero() {
			plan.ExecutionApprovedAt = now
		}
	}
	if handoff := c.task.Handoff; handoff == nil || strings.TrimSpace(handoff.ApprovedObjective) == "" {
		c.ensurePlanExecutionContract()
	}
}

// ensurePlanExecutionContract upgrades an approved or stale plan's task
// contract to the executable mutation contract. It is idempotent and never
// widens a draft plan; only the human approval paths above may approve it.
func (c *Controller) ensurePlanExecutionContract() bool {
	plan := c.task.Plan
	if plan == nil || c.task.Contract == nil {
		return false
	}
	if handoff := c.task.Handoff; handoff != nil && strings.TrimSpace(handoff.ApprovedObjective) != "" {
		return false
	}
	if plan.Status != PlanApproved && plan.Status != PlanStale {
		return false
	}
	objective := strings.TrimSpace(plan.ExecutionObjective)
	if objective == "" {
		objective = plan.Goal
	}
	upgraded := workspace.PlanExecutionContractFor(*c.task.Contract, planExecutionSpec(plan, objective))
	if sameIntentContract(*c.task.Contract, upgraded) {
		return false
	}
	cloned := cloneContract(upgraded)
	c.task.Contract = &cloned
	if c.evidence != nil {
		c.evidence.ResetRequirements()
	}
	if c.resetSource != nil {
		c.resetSource()
	}
	return true
}

// planExecutionSpec adapts the durable plan tile into the workspace contract
// input. Execution objective remains the human-approved goal, while files and
// verification checks come from the plan itself rather than re-parsing prose.
func planExecutionSpec(plan *Plan, objective string) workspace.PlanExecutionSpec {
	spec := workspace.PlanExecutionSpec{Goal: objective}
	if plan == nil {
		return spec
	}
	for _, file := range plan.FileMap {
		if path := strings.TrimSpace(file.Path); path != "" {
			spec.Files = append(spec.Files, path)
		}
	}
	spec.Verification = append([]string(nil), plan.VerificationContract...)
	return spec
}

// ApprovePlan explicitly approves a draft plan for BUILD. The host calls this
// at the human authority boundary; an automatic move never approves a plan.
func (c *Controller) ApprovePlan() (Task, error) {
	if err := c.ensureLoaded(); err != nil {
		return Task{}, err
	}
	if c.task.ID == "" || c.task.Status.IsTerminal() {
		return c.task.Clone(), nil
	}
	if c.task.Plan == nil || c.task.Plan.Status != PlanDraft {
		return c.task.Clone(), nil
	}
	before := c.snapshotState()
	c.approvePlanLocked(c.now().UTC())
	c.task.UpdatedAt = c.now().UTC()
	return c.commitState(before)
}

// CheckPlanStale compares the plan's recorded base commit with the current
// repository HEAD. The first divergence marks the plan stale and reports
// newlyMarked=true so the host can request confirmation; a later call reports
// stale=true, newlyMarked=false so the confirmed attempt can proceed.
func (c *Controller) CheckPlanStale() (stale bool, newlyMarked bool, detail string, err error) {
	if err = c.ensureLoaded(); err != nil {
		return false, false, "", err
	}
	plan := c.task.Plan
	if plan == nil || c.baseCommitSource == nil || strings.TrimSpace(plan.BaseCommit) == "" {
		return false, false, "", nil
	}
	if plan.Status != PlanDraft && plan.Status != PlanApproved && plan.Status != PlanStale {
		return false, false, "", nil
	}
	current := strings.TrimSpace(c.baseCommitSource())
	if current == "" || current == plan.BaseCommit {
		return false, false, "", nil
	}
	detail = fmt.Sprintf("plan base commit %s diverged from current HEAD %s", shortCommit(plan.BaseCommit), shortCommit(current))
	if plan.Status == PlanStale || plan.DeviationKind == PlanDeviationStale {
		return true, false, detail, nil
	}
	before := c.snapshotState()
	now := c.now().UTC()
	plan.Status = PlanStale
	plan.DeviationKind = PlanDeviationStale
	plan.Deviation = detail
	plan.DeviatedAt = now
	plan.UpdatedAt = now
	c.task.UpdatedAt = now
	c.task.AppendEvent(TimelineEvent{
		At: now, Kind: TimelinePlanStale, Role: c.currentRole(),
		Status: string(PlanStale), Summary: detail,
		Refs: []string{plan.ID},
	})
	_, err = c.commitState(before)
	return true, true, detail, err
}

// RecordPlanDeviation records a trusted runtime observation that the BUILD
// phase diverged from the plan. An invariant drop marks the plan drifted and
// moves the task to NEEDS_REVIEW; a file-map or stale deviation stays a
// recorded advisory unless the caller already chose a review boundary.
func (c *Controller) RecordPlanDeviation(kind PlanDeviationKind, detail string) (Task, error) {
	if err := c.ensureLoaded(); err != nil {
		return Task{}, err
	}
	if c.task.ID == "" || c.task.Status.IsTerminal() {
		return c.task.Clone(), nil
	}
	if c.task.Plan == nil {
		return c.task.Clone(), ErrNoActiveTask
	}
	if !kind.Valid() {
		return c.task.Clone(), fmt.Errorf("%w: unknown deviation kind %q", ErrInvalidPlan, kind)
	}
	before := c.snapshotState()
	now := c.now().UTC()
	plan := c.task.Plan
	plan.DeviationKind = kind
	plan.Deviation = boundText(strings.TrimSpace(detail), maxPlanTextBytes)
	if plan.Deviation == "" {
		plan.Deviation = string(kind)
	}
	plan.DeviatedAt = now
	plan.UpdatedAt = now
	if kind == PlanDeviationInvariant || kind == PlanDeviationFile {
		plan.Status = PlanDrifted
	}
	c.task.UpdatedAt = now
	c.task.AppendEvent(TimelineEvent{
		At: now, Kind: TimelinePlanDrifted, Role: c.currentRole(),
		Status: string(plan.Status), Summary: plan.Deviation,
		Refs: []string{plan.ID},
	})
	if kind == PlanDeviationInvariant || kind == PlanDeviationFile {
		if err := c.enterPlanDriftReview(now, plan); err != nil {
			c.restoreState(before)
			return c.task.Clone(), err
		}
	}
	return c.commitState(before)
}

// detectPlanFileDeviation records changed paths that fall outside the approved
// plan's file map. It returns the deviation only when it is new, so a review
// boundary does not repeat the same line on every checkpoint.
func (c *Controller) detectPlanFileDeviation(now time.Time) string {
	plan := c.task.Plan
	if plan == nil || (plan.Status != PlanApproved && plan.Status != PlanStale) || len(plan.FileMap) == 0 || c.evidence == nil {
		return ""
	}
	// A stale base commit is the stronger, already-recorded deviation. Do not
	// replace it with a file-map advisory while the user still has to confirm
	// the stale plan.
	if plan.Status == PlanStale && plan.DeviationKind == PlanDeviationStale {
		return ""
	}
	var outside []string
	seen := map[string]bool{}
	for _, item := range c.evidence.Items {
		if !strings.HasPrefix(item.ID, "mutation:") {
			continue
		}
		path := strings.TrimPrefix(strings.TrimPrefix(item.Source.Path, "./"), "/")
		if path == "" || seen[path] {
			continue
		}
		if !planCoversPath(plan.FileMap, path) {
			seen[path] = true
			outside = append(outside, path)
		}
	}
	if len(outside) == 0 {
		return ""
	}
	detail := "modified files outside the plan file map: " + strings.Join(outside, ", ")
	if plan.DeviationKind == PlanDeviationFile && plan.Deviation == detail {
		return ""
	}
	plan.DeviationKind = PlanDeviationFile
	plan.Deviation = boundText(detail, maxPlanTextBytes)
	plan.DeviatedAt = now
	plan.UpdatedAt = now
	plan.Status = PlanDrifted
	c.task.AppendEvent(TimelineEvent{
		At: now, Kind: TimelinePlanDrifted, Role: c.currentRole(),
		Status: string(plan.Status), Summary: plan.Deviation,
		Refs: []string{plan.ID},
	})
	return detail
}

// planBlocksCompletion reports a plan inconsistency that prevents completion
// from being recorded until the review boundary is settled.
func (c *Controller) planBlocksCompletion() string {
	plan := c.task.Plan
	if plan == nil {
		return ""
	}
	if plan.Status == PlanDrifted || plan.DeviationKind == PlanDeviationInvariant || plan.DeviationKind == PlanDeviationFile {
		if plan.DeviationKind == PlanDeviationInvariant {
			return "the approved plan dropped an invariant: " + plan.Deviation
		}
		return "the approved plan drifted from its file map: " + plan.Deviation
	}
	return ""
}

func droppedPlanInvariants(previous, next []string) []string {
	known := make(map[string]bool, len(next))
	for _, value := range next {
		known[strings.TrimSpace(value)] = true
	}
	var missing []string
	for _, value := range previous {
		value = strings.TrimSpace(value)
		if value != "" && !known[value] {
			missing = append(missing, value)
		}
	}
	return missing
}

func planCoversPath(files []PlanFile, path string) bool {
	for _, file := range files {
		entry := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(file.Path), "./"), "/")
		if entry == "" {
			continue
		}
		if path == entry {
			return true
		}
		if strings.HasSuffix(entry, "/") && strings.HasPrefix(path, entry) {
			return true
		}
		if strings.HasPrefix(path, strings.TrimSuffix(entry, "/")+"/") {
			return true
		}
		// A directory-level journal observation (for example creating js/
		// before writing planned files inside it) is covered when the plan
		// names a descendant. The exact file mutations remain separate
		// evidence items, so an unplanned sibling file is still detected.
		if strings.HasSuffix(entry, "/"+path) || strings.HasPrefix(entry, path+"/") {
			return true
		}
	}
	return false
}

func shortCommit(commit string) string {
	commit = strings.TrimSpace(commit)
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// capturePlanForNextTask returns a clone of the current task's executable
// plan, if one can seed the next task. It is used when a terminal planning
// task is detached or replaced in place: the plan belongs to that task, so the
// new execution task must receive its own copy rather than pointing at the
// archived predecessor.
func (c *Controller) capturePlanForNextTask() *Plan {
	if c.task.Plan == nil {
		return nil
	}
	switch c.task.Plan.Status {
	case PlanDraft, PlanApproved, PlanStale:
	default:
		return nil
	}
	if strings.TrimSpace(c.task.Plan.Goal) == "" {
		return nil
	}
	cloned := c.task.Plan.Clone()
	return &cloned
}

// attachPlanExecution installs a plan on a newly created task only when the
// incoming mutation objective matches the plan. The human authority move to
// BUILD that already happened is the approval; a recorded plan is copied,
// marked approved, and its execution objective is pinned to the task.
func attachPlanExecution(created *Task, seed *Plan, intent contract.IntentContract, now time.Time) *Plan {
	if created == nil || seed == nil || intent.Kind != contract.ObjectiveMutation {
		return nil
	}
	objective := strings.TrimSpace(intent.Objective)
	planObjective := strings.TrimSpace(seed.ExecutionObjective)
	if planObjective == "" {
		planObjective = strings.TrimSpace(seed.Goal)
	}
	if objective == "" || (objective != planObjective && objective != strings.TrimSpace(seed.Goal)) {
		return nil
	}
	plan := seed.Clone()
	if plan.Status == PlanDraft || plan.Status == PlanStale {
		plan.Status = PlanApproved
	}
	if strings.TrimSpace(plan.ExecutionObjective) == "" {
		plan.ExecutionObjective = strings.TrimSpace(seed.Goal)
	}
	if plan.ExecutionApprovedAt.IsZero() {
		plan.ExecutionApprovedAt = now
	}
	plan.Deviation = ""
	plan.DeviationKind = ""
	plan.DeviatedAt = time.Time{}
	plan.UpdatedAt = now
	created.Objective = objective
	created.Plan = &plan
	// The inherited task contract is the plan's executable contract, not the
	// informational planning contract that authored it.
	base := contract.IntentContract{}
	if created.Contract != nil {
		base = *created.Contract
	}
	executable := workspace.PlanExecutionContractFor(base, planExecutionSpec(&plan, objective))
	created.Contract = &executable
	return &plan
}
