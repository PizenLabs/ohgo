package contract

import "regexp"

// layoutOutcomePattern names a rendered-geometry outcome: where a region sits,
// how much room it takes, and whether it shares space with another region.
//
// It is deliberately separate from visualAppearancePattern. A border, colour,
// or shadow is a surface property; "above", "full-width", and "its own
// dedicated space" are geometry. A read request may discuss a layout, so this
// vocabulary alone is advisory — the caller pairs it with a change frame
// before treating the request as a mutation.
var layoutOutcomePattern = regexp.MustCompile(`(?i)(?:\b(?:layout|spacing|space|position(?:ing|ed)?|placement|` +
	`above|below|beside|preceding|attached|detached|separated?|independent|stacked|aligned?|alignment|` +
	`centered?|full[\s-]?width|full[\s-]?viewport|viewport|content\s+(?:section|region|area)|` +
	`dedicated\s+(?:space|area|band|section)|own\s+(?:dedicated\s+)?(?:space|area|band|section))\b` +
	`|\b(?:screen|page|site|website|viewport)\s+edge\b|\bedge\s+of\s+(?:the\s+)?(?:screen|page|site|website|viewport)\b` +
	`|\b(?:stuck|glued|pinned|flush)\b[^.]{0,40}\bedge\b|\bsymmetric(?:al|ally)?\b|\bmargins?\b|\bpadding\b)`)

// LayoutObjective reports whether the request names a rendered layout outcome.
//
// It is advisory, not a completion requirement: a request can describe or ask
// about a layout without asking to change it. The mutation classifier pairs
// this vocabulary with an explicit change frame; an explicit visual
// verification remains the narrow case that makes rendered evidence mandatory.
func LayoutObjective(text string) bool {
	return layoutOutcomePattern.MatchString(text)
}
