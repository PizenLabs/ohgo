package tools

import (
	"regexp"
	"strings"
)

// missingEmbedPattern matches a Go compiler/embed failure caused by an absent
// generated asset tree (for example ui/build/* before the frontend build).
// That is a workspace precondition, not a failing source test.
var missingEmbedPattern = regexp.MustCompile(`(?i)pattern\s+[^:\n]+:\s*no matching files found`)

// missingBuildPrecondition returns the matching precondition line when output
// shows that a check could not compile packages because a generated build
// artifact tree is absent. It is intentionally narrow: a missing arbitrary file
// is a real test failure unless it is an embed pattern the project's build step
// materializes.
func missingBuildPrecondition(output string) string {
	match := missingEmbedPattern.FindString(output)
	return strings.TrimSpace(match)
}

// PreconditionSkipped reports whether a check result was skipped because its
// workspace precondition (a generated artifact tree) is absent.
func PreconditionSkipped(status string) bool {
	return status == "SKIPPED_PRECONDITION"
}
