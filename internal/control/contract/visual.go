package contract

import "regexp"

// visualAppearancePattern names a rendered-appearance outcome. It is narrower
// than "any UI request": layout, behavior, and motion already have their own
// observation classes, and a request that only names those must not acquire a
// visual obligation.
//
// The vocabulary is deliberately surface-oriented. A request that asks for a
// soft edge, a border, a fade, a shadow, a colour, or a gradient names a visual
// property that a build or a behavioral check cannot establish.
var visualAppearancePattern = regexp.MustCompile(`(?i)\b(?:appearance|visual(?:ly)?|` +
	`soft(?:er|ly|en)?|soft[\s-]?edged?|soft[\s-]?edge|hard[\s-]?edged?|fade[ds]?|fading|gradient|` +
	`blur(?:red|ry)?|glow(?:ing)?|shadow|rounded|corner(?:s|ed)?|border(?:s|ed)?|` +
	`opacity|transparen(?:t|cy)|colou?r|palette)\b`)

// contrastVisualPattern keeps the common discourse phrase "in contrast to"
// from becoming an appearance request. Contrast is a surface property only
// when a change frame or a surface noun is present.
var contrastVisualPattern = regexp.MustCompile(`(?i)(?:` +
	`\b(?:lower|reduce|raise|increase|adjust|tweak|soften|harden|change)\b[^.]{0,30}\bcontrast\b` +
	`|\bcontrast\b[^.]{0,30}\b(?:colou?r|palette|border|background|text|ui|page|appearance)\b` +
	`)`)

// subtleNearVisualPattern keeps "subtle" from classifying an unrelated bug
// report. The adjective only names an appearance when a surface noun is in the
// same clause.
var subtleNearVisualPattern = regexp.MustCompile(`(?i)(?:` +
	`\bsubtle\b[^.]{0,40}\b(?:appearance|visual|edge|border|fade|shadow|glow|gradient|corner|colou?r|contrast)\b` +
	`|\b(?:appearance|visual|edge|border|fade|shadow|glow|gradient|corner|colou?r|contrast)\b[^.]{0,40}\bsubtle\b` +
	`)`)

// lookVisualPattern names the desire frame "it should look …" with a surface
// adjective. "Look at the code" has no such adjective and stays a read.
var lookVisualPattern = regexp.MustCompile(`(?i)\b(?:look|looks|looking|feel|feels)\b[^.]{0,20}\b(?:subtle|soft(?:er)?|sharp(?:er)?|harsh|flat|bright|dark|polished)\b`)

// visualVerificationPattern is the explicit request to verify the appearance
// itself: "verify visually", "check the appearance", "take a look at it".
// It is intentionally a verification verb plus a visual target. An ordinary
// visual outcome only asks for the result; it does not ask for a screenshot,
// so it must not become a hard evidence requirement.
var visualVerificationPattern = regexp.MustCompile(`(?i)(?:` +
	`\b(?:verify|check|confirm|inspect|review|validate|test)\b[^.]{0,60}\b(?:visual(?:ly)?|` +
	`appearance|by\s+eye|pixels?|screenshot|rendered\s+(?:page|result|output))\b` +
	`|\b(?:visually|by\s+eye)\s+(?:verify|check|confirm|inspect|review|validate)\b` +
	`|\b(?:look\s+at|take\s+a\s+look\s+at)\s+(?:it|the\s+(?:page|result|site|ui)|how\s+it\s+looks)\b` +
	`)`)

// VisualAppearanceObjective reports whether the request names a rendered
// appearance outcome.
//
// It is advisory, not a completion requirement: the caller records that the
// appearance was not directly observed instead of failing a change that was
// implemented and behaviorally verified. Only VisualVerificationRequested
// turns the appearance into a required observation.
func VisualAppearanceObjective(text string) bool {
	return visualAppearancePattern.MatchString(text) ||
		subtleNearVisualPattern.MatchString(text) ||
		contrastVisualPattern.MatchString(text) ||
		lookVisualPattern.MatchString(text)
}

// VisualVerificationRequested reports whether the request explicitly asks for
// the appearance to be verified. This is the narrow case where missing visual
// evidence is a review boundary rather than a stated limitation.
func VisualVerificationRequested(text string) bool {
	return visualVerificationPattern.MatchString(text)
}
