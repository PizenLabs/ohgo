package task

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/cognition"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// RecordRework records that the user asked for further work on the task's
// reviewed result without naming a behavior that contradicts the check.
//
// A review boundary is not completion: the user's request reopens the work
// while preserving the task identity, contract, snapshot, and evidence. The
// previous change and its check remain history, but they no longer satisfy the
// current request. Recording the boundary in the evidence ledger (rather than
// resetting it) is what lets a resumed run know both what was already done and
// that a new change is now required.
//
// It is bookkeeping only: it grants no authority, and the next mutation still
// passes the security gate under the task's persisted contract.
func (c *Controller) RecordRework(claim string) (Task, error) {
	if err := c.ensureLoaded(); err != nil {
		return Task{}, err
	}
	claim = strings.TrimSpace(claim)
	if c.task.ID == "" || c.task.Status.IsTerminal() || claim == "" {
		return c.task.Clone(), nil
	}
	// Project the just-finished observations first, so the boundary names the
	// observation order the user is reacting to.
	c.projectTaskContext()
	before := c.snapshotState()
	now := c.now().UTC()
	role := c.currentRole()
	if !role.Valid() {
		role = workspace.Build
	}
	if c.evidence == nil {
		c.evidence = cognition.NewEvidenceState()
	}
	execution := c.task.Contract != nil && c.task.Contract.Kind == contract.ObjectiveExecution
	observation := reworkObservation(claim)
	if observation != "" && c.task.Contract != nil && c.task.Contract.Kind != contract.ObjectiveInformational {
		strengthened := cloneContract(*c.task.Contract)
		if updated, changed := workspace.StrengthenObservation(strengthened, observation); changed {
			c.task.Contract = &updated
			c.task.AppendEvent(TimelineEvent{
				At:      now,
				Kind:    TimelineCheckpoint,
				Role:    role,
				Status:  string(c.task.Status),
				Summary: "completion boundary strengthened: the correction requires a " + string(observation) + " observation",
			})
		}
	}
	c.evidence.RecordRework(claim, c.evidence.Seq, execution, observation)
	c.lastAction = "rework requested: " + boundText(claim, maxEvidenceSummaryBytes)
	c.task.UpdatedAt = now
	c.task.AppendEvent(TimelineEvent{
		At:      now,
		Kind:    TimelineCheckpoint,
		Role:    role,
		Status:  string(c.task.Status),
		Summary: c.lastAction,
	})
	return c.commitState(before)
}

// reworkObservation derives the strongest observation a correction asked for.
//
// The correction's own contract is the source when it names one. A layout
// report names a rendered-geometry outcome even when it is phrased as a
// statement ("the footer is still asymmetric") and therefore has no mutation
// verification of its own; the geometry vocabulary is the fallback. Appearance
// is a distinct property and is chosen only when the correction is about the
// rendered surface, not its layout.
func reworkObservation(claim string) contract.Observation {
	// A bare follow-up ("fix it") has no outcome wording of its own. Its
	// follow-up verification floor applies to a new task, not to tightening
	// the observation class of an existing reviewed task.
	if workspace.IsTaskFollowUp(claim) {
		return ""
	}
	correction := workspace.BuildIntentContract(claim)
	strongest := contract.Observation("")
	for _, requirement := range correction.Verification {
		observation := requirement.Observation
		if observation == "" {
			continue
		}
		if strongest == "" || observation.Rank() > strongest.Rank() {
			strongest = observation
		}
	}
	if strongest != "" {
		return strongest
	}
	switch {
	case contract.VisualAppearanceObjective(claim):
		return contract.ObserveVisual
	case contract.RenderedLayoutObjective(claim):
		return contract.ObserveBehavioral
	default:
		return ""
	}
}
