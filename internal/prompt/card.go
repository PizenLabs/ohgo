package prompt

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/project"
)

// ProjectCardContext renders a Project Card as one compact system-prompt
// block, or "" when the card carries no orientation.
//
// The card is orientation, not proof: the block states its own limit so a
// model never turns a manifest-derived fact into evidence about behavior. The
// control plane still requires a read or a check before a behavioral claim is
// accepted, and the card grants no authority.
func ProjectCardContext(card project.Card) string {
	if card.Empty() {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("# Project Card — session-start orientation, not proof\n\n")
	writeCardLine(&sb, "Name", card.Name, card.Provenance["name"])
	writeCardLine(&sb, "Purpose", card.Purpose, card.Provenance["purpose"])
	writeCardList(&sb, "Languages", card.Languages, card.Provenance["languages"])
	writeCardList(&sb, "Signals", card.Signals, card.Provenance["signals"])
	writeCardList(&sb, "Entry points", card.EntryPoints, card.Provenance["entryPoints"])
	writeCardList(&sb, "Areas", card.Areas, card.Provenance["areas"])
	writeCardList(&sb, "Build", card.Build, card.Provenance["build"])
	if card.RootError != "" {
		sb.WriteString("- Root not enumerable: " + card.RootError + "\n")
	}
	sb.WriteString("\nUse only to choose the next investigation; verify in source or a check before claiming behavior.\n")
	return sb.String()
}

// writeCardLine appends one labeled scalar field with its provenance.
func writeCardLine(sb *strings.Builder, label, value, provenance string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	sb.WriteString("- ")
	sb.WriteString(label)
	sb.WriteString(": ")
	sb.WriteString(value)
	sb.WriteString(formatCardProvenance(provenance))
	sb.WriteString("\n")
}

// writeCardList appends one labeled list field with its provenance.
func writeCardList(sb *strings.Builder, label string, values []string, provenance string) {
	if len(values) == 0 {
		return
	}
	sb.WriteString("- ")
	sb.WriteString(label)
	sb.WriteString(": ")
	sb.WriteString(strings.Join(values, ", "))
	sb.WriteString(formatCardProvenance(provenance))
	sb.WriteString("\n")
}

// formatCardProvenance renders a "<class>[:<source>]" marker as
// " (class: source)". An empty provenance produces nothing.
func formatCardProvenance(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	class, source, ok := strings.Cut(raw, ":")
	if ok && strings.TrimSpace(source) != "" {
		return " (" + class + ": " + strings.TrimSpace(source) + ")"
	}
	return " (" + class + ")"
}
