package tui

import (
	"io"
	"strings"
)

// Terminal mode control.
//
// The wheel and text selection are in tension: mouse reporting is the only
// route every terminal and multiplexer forwards reliably, because it puts the
// wheel in the input stream instead of the terminal's own scrollback. It costs
// the terminal's native drag-selection (drag needs a modifier such as Shift or
// Option), so "select" remains an explicit opt-out that falls back to alternate
// scroll mode (DEC private mode 1007).
//
// Reporting requests button-event tracking (?1002) and SGR encoding (?1006).
// ?1002 delivers wheel ticks, press, release, and motion only while a button
// is held, so a transcript drag updates its selection live. All-motion
// tracking (?1003) is deliberately never enabled: it sends a report per cell
// of every pointer move, which is needless traffic over SSH and takes hover
// away from the terminal.
const (
	mouseReportOn  = "\x1b[?1002h\x1b[?1006h"
	mouseReportOff = "\x1b[?1002l\x1b[?1006l"

	alternateScrollOn  = "\x1b[?1007h"
	alternateScrollOff = "\x1b[?1007l"
)

// setMouseReporting turns minimal SGR mouse reporting on or off.
//
// Like alternate scroll, it is written outside Bubble Tea's render loop, before
// and after the session, so it cannot interleave with a painted frame.
func setMouseReporting(w io.Writer, on bool) {
	writeTerminalMode(w, mouseReportOn, mouseReportOff, on)
}

// setAlternateScroll turns alternate scroll mode on or off. It is the explicit
// select-mode fallback for terminals that implement 1007.
func setAlternateScroll(w io.Writer, on bool) {
	writeTerminalMode(w, alternateScrollOn, alternateScrollOff, on)
}

func writeTerminalMode(w io.Writer, onSeq, offSeq string, on bool) {
	if w == nil {
		return
	}
	seq := offSeq
	if on {
		seq = onSeq
	}
	_, _ = io.WriteString(w, seq)
}

// ResolveMouse maps a configured mouse preference to an effective mode.
//
// Absence selects reporting: it is the route native terminals, tmux, and SSH
// all forward, so scrolling no longer depends on terminal support for 1007.
// An explicit value is normalised; an unrecognised value still degrades to
// select so a typo never silently costs the user drag-copy.
func ResolveMouse(configured string) string {
	if trimmed := strings.TrimSpace(configured); trimmed == "" {
		return MouseReport
	}
	return NormalizeMouse(configured)
}
