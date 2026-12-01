package agent

import "strings"

// TargetCandidate is one plausible component a reference-bound task may
// address.
//
// It is an observation, never a selection: the runtime enumerates candidates
// from source and the model binds one by id. The candidate id is stable for the
// run so a check can name the exact component it observed.
type TargetCandidate struct {
	// ID is the stable enumeration identity.
	ID string `json:"id"`
	// Selector is the source selector (CSS class/id selector).
	Selector string `json:"selector"`
	// Label is the human-facing name derived from the selector/class.
	Label string `json:"label,omitempty"`
	// Role is the structural role, for example "animated row".
	Role string `json:"role,omitempty"`
	// Animation is the animation/value that made it a candidate.
	Animation string `json:"animation,omitempty"`
	// Source is the repository-relative file and line.
	Source string `json:"source,omitempty"`
}

// Key returns the stable candidate identity.
func (c TargetCandidate) Key() string { return c.ID }

// SearchText returns the selector and label normalized for a lexical match
// against a named component. It is used by arbitration and reference binding
// so the two decisions cannot disagree about what a candidate is called.
func (c TargetCandidate) SearchText() string {
	text := strings.ToLower(c.Selector + " " + c.Label)
	return strings.NewReplacer("__", " ", "_", " ", "-", " ").Replace(text)
}
