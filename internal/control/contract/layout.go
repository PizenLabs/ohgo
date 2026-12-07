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
	`|\b(?:stuck|glued|pinned|flush)\b[^.]{0,40}\bedge\b|\bsymmetric(?:al|ally)?\b|` +
	`\basymmetric(?:al|ally)?\b|\bmisalign(?:ed|ment)?\b|\boff[\s-]?center\b|` +
	`\buneven\b|\bmargins?\b|\bpadding\b)`)

// LayoutObjective reports whether the request names a rendered layout outcome.
//
// It is advisory, not a completion requirement: a request can describe or ask
// about a layout without asking to change it. The mutation classifier pairs
// this vocabulary with an explicit change frame; an explicit visual
// verification remains the narrow case that makes rendered evidence mandatory.
func LayoutObjective(text string) bool {
	return layoutOutcomePattern.MatchString(text)
}

// layoutCodeSubject names a source-code subject rather than a rendered page.
// "Move the layout package" is a repository change, but it is not a rendered
// geometry outcome; demanding a browser observation would make a correct
// refactor incomplete.
var layoutCodeSubjectPattern = regexp.MustCompile(
	`(?i)\b(?:module|package|function|struct|class|directory|file|source|codebase|repository|repo|code)\b`)

// RenderedLayoutObjective reports whether the request names a layout of a
// rendered surface. It is the narrow form that can require a live geometry
// observation; the plain LayoutObjective vocabulary also appears in source-code
// subjects.
func RenderedLayoutObjective(text string) bool {
	return LayoutObjective(text) && !layoutCodeSubjectPattern.MatchString(text)
}
