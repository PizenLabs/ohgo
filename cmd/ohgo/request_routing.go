package main

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
)

// hostRequestContext builds the bounded routing context from the durable task
// controller. It is read-only: routing never grants authority or writes state.
func hostRequestContext(controller *task.Controller, text, previousUser string) workspace.RequestContext {
	ctx := workspace.RequestContext{
		Text:         text,
		PreviousUser: previousUser,
	}
	if controller == nil {
		return ctx
	}
	current, ok := controller.Current()
	if !ok || current.ID == "" {
		return ctx
	}
	// A completed planning task still owns its plan for the next execution
	// turn: the plan is the referent of "ok, let's do this", even though the
	// informational task itself is terminal.
	if current.Plan != nil && strings.TrimSpace(current.Plan.Goal) != "" {
		switch current.Plan.Status {
		case task.PlanDraft, task.PlanApproved, task.PlanStale:
			ctx.PlanReady = true
			ctx.PlanGoal = current.Plan.Goal
			for _, file := range current.Plan.FileMap {
				if path := strings.TrimSpace(file.Path); path != "" {
					ctx.PlanFiles = append(ctx.PlanFiles, path)
				}
			}
			for _, check := range current.Plan.VerificationContract {
				if check := strings.TrimSpace(check); check != "" {
					ctx.PlanVerification = append(ctx.PlanVerification, check)
				}
			}
		}
	}
	if current.Status.IsTerminal() {
		return ctx
	}
	ctx.TaskObjective = current.Objective
	if current.Contract != nil {
		cloned := *current.Contract
		ctx.TaskContract = &cloned
	}
	return ctx
}

// hostRequestRequirement is the one router seam shared by the TUI, REPL, and
// headless paths. It classifies the request against the open task and plan,
// without changing authority.
func hostRequestRequirement(controller *task.Controller, text, previousUser string) workspace.Requirement {
	return workspace.AnalyzeRequestWithContext(hostRequestContext(controller, text, previousUser))
}

// hostRequestContract derives the completion contract from the same routing
// context, including active plan execution and deictic task follow-ups.
func hostRequestContract(controller *task.Controller, text, previousUser string) workspace.IntentContract {
	return workspace.RequestContract(hostRequestContext(controller, text, previousUser), previousUser)
}

// headlessTaskController returns the task controller behind a headless task
// host, if one is attached.
func headlessTaskController(tasks *headlessTaskHost) *task.Controller {
	if tasks == nil {
		return nil
	}
	return tasks.controller
}

// headlessRequestContract is hostRequestContract for a headless task host.
func headlessRequestContract(tasks *headlessTaskHost, text, previousUser string) workspace.IntentContract {
	return hostRequestContract(headlessTaskController(tasks), text, previousUser)
}

// headlessRequestRequirement is hostRequestRequirement for a headless task
// host.
func headlessRequestRequirement(tasks *headlessTaskHost, text, previousUser string) workspace.Requirement {
	return hostRequestRequirement(headlessTaskController(tasks), text, previousUser)
}
