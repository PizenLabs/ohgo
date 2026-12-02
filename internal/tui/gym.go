package tui

import "strings"

// GymChoice is one answer to a post-task learning question.
type GymChoice struct {
	ID    string
	Label string
}

// GymPrompt is the bounded human-learning intervention. It appears after a
// task, when the human's own decision contradicted an observed pattern. It is
// a reflection surface, never an execution gate: the task is already complete,
// and dismissing it records no answer and changes no authority.
type GymPrompt struct {
	ID        string
	Question  string
	Detail    string
	Choices   []GymChoice
	Selection int
}

// Move shifts the highlight, clamped to the choices.
func (g *GymPrompt) Move(delta int) {
	if g == nil || len(g.Choices) == 0 {
		return
	}
	g.Selection += delta
	if g.Selection < 0 {
		g.Selection = 0
	}
	if g.Selection >= len(g.Choices) {
		g.Selection = len(g.Choices) - 1
	}
}

// Selected returns the highlighted choice.
func (g *GymPrompt) Selected() (GymChoice, bool) {
	if g == nil || len(g.Choices) == 0 {
		return GymChoice{}, false
	}
	index := g.Selection
	if index < 0 || index >= len(g.Choices) {
		index = 0
	}
	return g.Choices[index], true
}

// GymProposed opens a post-task learning question.
type GymProposed struct{ Prompt GymPrompt }

func (GymProposed) eventKind() string { return "gym_proposed" }

// GymMoved shifts the learning-question highlight.
type GymMoved struct{ Delta int }

func (GymMoved) eventKind() string { return "gym_moved" }

// GymResolved closes the learning question.
type GymResolved struct{}

func (GymResolved) eventKind() string { return "gym_resolved" }

// gymChoiceLabel renders a choice without leaking its identity.
func gymChoiceLabel(choice GymChoice) string {
	return strings.TrimSpace(choice.Label)
}
