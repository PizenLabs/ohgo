package task

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// captureCarryover extracts the actionable finding from a terminal FUZZ
// investigation. Only a completed informational investigation whose recorded
// verdict is BUG can seed a BUILD follow-up; an ANSWERED or SAFE investigation
// has no defect to carry, and a failure or cancellation never becomes context.
func (c *Controller) captureCarryover() *Carryover {
	if c.task.ID == "" || c.task.Status != StatusCompleted || c.task.Contract == nil ||
		c.task.Contract.Kind != contract.ObjectiveInformational {
		return nil
	}
	if c.task.LastRole() != workspace.Fuzz && c.role != workspace.Fuzz {
		return nil
	}
	if c.evidence == nil {
		return nil
	}
	item, ok := c.evidence.RecordedConclusion()
	if !ok || c.evidence.RecordedVerdict() != contract.VerdictBug {
		return nil
	}
	findings := boundText(strings.TrimSpace(item.Value), maxCarryoverBytes)
	if findings == "" {
		return nil
	}
	return &Carryover{
		FromTaskID: c.task.ID,
		Role:       workspace.Fuzz,
		Verdict:    contract.VerdictBug,
		Findings:   findings,
		At:         c.task.UpdatedAt,
	}
}

// renderCarryover formats the carried finding for the BUILD briefing. The
// source task and verdict stay visible so the model treats it as a predecessor
// finding, never as proof the follow-up already completed it.
func renderCarryover(c Carryover) string {
	var b strings.Builder
	if c.FromTaskID != "" {
		b.WriteString("from task " + c.FromTaskID)
	}
	if c.Verdict != "" {
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		b.WriteString("verdict " + string(c.Verdict))
	}
	if findings := strings.TrimSpace(c.Findings); findings != "" {
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		b.WriteString(findings)
	}
	return b.String()
}

// attachCarryover gives an immediate BUILD follow-up the predecessor's finding.
// A deictic mutation follow-up ("ok, fix it") has no target of its own; the
// carried finding is the target context, while the new task keeps its own
// identity, evidence ledger, completion contract, and authority.
func attachCarryover(created *Task, carry *Carryover, intent contract.IntentContract) bool {
	if created == nil || carry == nil {
		return false
	}
	if intent.Kind != contract.ObjectiveMutation || !workspace.IsTaskFollowUp(intent.Objective) {
		return false
	}
	created.Context.Carryover = carry.Clone()
	created.Context.ensureVersion()
	return true
}
