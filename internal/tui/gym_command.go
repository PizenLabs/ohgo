package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// handleGymKey answers the post-task learning question. The task is already
// complete, so this dialog cannot gate execution: Esc closes it without an
// answer, and any produced choice only updates the human-decision model.
func (p *Program) handleGymKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k", "shift+tab", "left", "h":
		p.state.Apply(GymMoved{Delta: -1})
		return p, nil
	case "down", "j", "tab", "right", "l":
		p.state.Apply(GymMoved{Delta: 1})
		return p, nil
	case "enter":
		prompt := p.state.Gym
		if prompt == nil {
			return p, nil
		}
		choice, ok := prompt.Selected()
		if !ok {
			p.state.Apply(GymResolved{})
			return p, nil
		}
		if p.autonomy.GymAnswer != nil {
			p.autonomy.GymAnswer(prompt.ID, choice.ID)
		}
		p.state.Apply(GymResolved{})
		if label := strings.TrimSpace(choice.Label); label != "" {
			p.state.Apply(Notice{Text: "learning: " + label})
		}
		return p, nil
	case "esc", "ctrl+c":
		p.state.Apply(GymResolved{})
		return p, nil
	}
	return p, nil
}
