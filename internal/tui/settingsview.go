package tui

// Settings: the preferences surface behind /settings.
//
// The surface is deliberately small and follows the shared modal family: a
// border-embedded title, section headers, and a ruled footer that names the
// keys which actually work. It shows only settings the runtime can apply
// immediately; configuration that belongs to a dedicated surface (/theme,
// /model, /permissions) is not repeated here.

import (
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	// settingsModalTitle is the border-embedded title, matching the other
	// framed modals.
	settingsModalTitle = "SETTINGS"

	// settingsSectionInterface groups presentation preferences that do not
	// change execution authority.
	settingsSectionInterface = "INTERFACE"

	// settingsSectionAutonomy groups the execution policy that decides whether
	// an already-permitted action needs a prompt. It never changes authority.
	settingsSectionAutonomy = "AUTONOMY"

	// settingsSectionVerification groups completion-time verification
	// policy. It does not change execution authority.
	settingsSectionVerification = "VERIFICATION"

	// settingsSectionExperience groups learned-behaviour visibility. It
	// configures nothing the engine does not already own.
	settingsSectionExperience = "EXPERIENCE"

	// settingsSectionCleanup groups transcript retention preferences.
	settingsSectionCleanup = "CLEANUP"

	// settingsPadX and settingsGutter alias the shared modal contract so the
	// preferences surface cannot drift from the other modals.
	settingsPadX = modalPadX

	settingsGutter = modalGutter

	settingsActiveMarker = modalActiveMarker

	// settingsMinGap keeps at least two cells between a row label and its
	// right-aligned value badge.
	settingsMinGap = 2

	// settingsTaskRailLabel and its descriptions name the trigger and the
	// fallback so the toggle never needs a second explanatory row.
	settingsTaskRailLabel = "Task rail"
	settingsTaskRailOn    = "Shown only while an execution request has open todos."
	settingsTaskRailOff   = "Hidden for every request; todos remain in /task."

	// The adaptive suggestion row cycles off -> auto -> always. Its note names
	// the trigger so the mode never needs a second row.
	settingsSuggestionLabel  = "Intelligent"
	settingsSuggestionOff    = "Off; only ordinary history completion is offered."
	settingsSuggestionAuto   = "After turns that executed an action."
	settingsSuggestionAlways = "After every settled turn."

	// Autonomy, experience, and activity rows. The notes state the policy
	// boundary once, so the settings screen never duplicates the security
	// kernel's rules. They stay one line on a normal terminal: the surface is
	// a control panel, not a document.
	settingsAutonomyLabel    = "Mode"
	settingsAutonomyManual   = "Every approval asks; /permissions owns authority."
	settingsAutonomyAdaptive = "Checks and bounded writes run unprompted; authority unchanged."
	// Agent-TX is one optional execution-boundary row. Its value is the
	// task-selection policy (disabled, auto, or enabled); the note names the
	// per-run rule or why the runtime fell back.
	settingsAgentTxLabel    = "Agent-TX"
	settingsAgentTxNote     = "Shell edits via agent-tx; writes agentTx.selection."
	settingsAgentTxAutoNote = "Auto: shadow only for multi-file or scripted edits."
	settingsAgentTxFallback = "tx is unavailable; using native shell."
	settingsExperienceLabel = "Lessons"
	settingsExperienceNote  = "Validated lessons; raw notes hidden."

	// The final syntax row opts into the external JS/TS parser fallback for
	// non-cgo builds. Compiled tree-sitter checks remain authoritative.
	settingsFinalSyntaxLabel = "JS/TS fallback"
	settingsFinalSyntaxNote  = "Non-cgo JS/TS check; writes finalSyntax.externalJSFallback."

	// Cleanup rows and their values. Labels are words, never bare glyphs.
	settingsAutoPruneLabel   = "Auto-Prune Sessions"
	settingsKeepRecentLabel  = "Keep Recent Max"
	settingsManualCleanLabel = "Run Manual Clean"
	settingsManualCleanValue = "press Enter"
	settingsCleanupNote      = "Protected sessions are never pruned. Explicit delete still works."
)

// Settings row indexes, in render order.
const (
	settingsRowTaskRail = iota
	settingsRowSuggestion
	settingsRowAutonomy
	settingsRowAgentTx
	settingsRowFinalSyntax
	settingsRowExperience
	settingsRowAutoPrune
	settingsRowKeepRecent
	settingsRowManualClean
	settingsRowCount
)

// DefaultKeepRecentSessions is the store-owned default when a host supplies no
// positive value.
const DefaultKeepRecentSessions = session.DefaultKeepRecent

// SettingsState is the open /settings surface.
//
// Cursor indexes the preference rows in render order. The row registry is
// intentionally small; a future setting is one row and one renderer entry, not
// a second modal.
type SettingsState struct {
	// Cursor is the highlighted preference row.
	Cursor int
	// Autonomy is the policy in force when the surface opened, refreshed after
	// an in-place toggle. It is a projection of the gate's policy, never a
	// second copy the settings screen may write on its own.
	Autonomy string
	// AgentTxPolicy is the stored task-selection policy: "disabled", "auto",
	// or "enabled". AgentTxStatus is the effective runtime boundary:
	// "enabled", "disabled", "auto", "env override", or "fallback".
	// AgentTxLocked means an active transaction owns the workspace so the
	// toggle is refused until it is committed or aborted.
	AgentTxPolicy string
	AgentTxStatus string
	AgentTxLocked bool
	// SuggestionMode is the projected adaptive-suggestion policy. The host
	// owns persistence; the surface only edits and displays it.
	SuggestionMode string
	// FinalSyntaxFallback mirrors finalSyntax.externalJSFallback while the
	// surface is open. The host owns persistence and the live checker.
	FinalSyntaxFallback bool
	// ExperienceUseful and ExperienceReview are the projected lesson counts;
	// the raw records stay out of settings.
	ExperienceUseful int
	ExperienceReview int
	// AutoPrune and KeepRecent mirror the durable cleanup values while the
	// surface is open. They are a snapshot of host-owned settings, refreshed
	// through state events when a row changes.
	AutoPrune  bool
	KeepRecent int
	// Notice reports the last manual-clean outcome, a selected detail view, or
	// a persistence failure.
	Notice string
}

// Move shifts the highlight, wrapping at both ends so the row list stays a
// cycle even when it grows.
func (s *SettingsState) Move(delta int) {
	if s == nil || settingsRowCount == 0 {
		return
	}
	s.Cursor = (s.Cursor + delta) % settingsRowCount
	if s.Cursor < 0 {
		s.Cursor += settingsRowCount
	}
}

// settingsCardWidth bounds the centered dialog. It is the same popup geometry
// as the status and help surfaces, so /settings reads as one more member of the
// modal family rather than a new visual language.
func settingsCardWidth(termWidth int) int {
	return centeredCardWidth(termWidth, 74, 44, statusMinContent+2)
}

// RenderSettingsModal composes the preferences surface as an ANSI string.
//
// width includes the border. height, when positive, bounds the total rendered
// height so a short viewport truncates the body rather than overflowing it.
func RenderSettingsModal(view SettingsState, taskRailEnabled bool, pal *Palette, width, height int) string {
	if pal == nil {
		pal = DarkPalette()
	}
	if width <= 0 {
		width = settingsCardWidth(0)
	}
	interior := width - 2
	if interior < statusMinContent {
		interior = statusMinContent
	}
	content := settingsContent(view, taskRailEnabled, pal, interior)
	// The title border, the footer rule, the footer bar, and the bottom
	// border claim four rows; everything else is body.
	if height > 0 {
		content = fitStatusRows(content, height-4)
	}
	return renderModalFrameWithFooter(settingsModalTitle, content, settingsFooterBar(pal, interior), pal, interior)
}

// settingsContent builds the dialog body: the interface preference, the two
// execution-policy domains (autonomy and learned experience), and cleanup.
// Activity is inspection, not configuration, so it stays on /activity rather
// than being embedded here.
func settingsContent(view SettingsState, taskRailEnabled bool, pal *Palette, interior int) []string {
	mode := normalizeAutonomyLabel(view.Autonomy)
	rows := []string{settingsSectionHeader(settingsSectionInterface, interior)}
	rows = append(rows, settingsToggleRow(view.Cursor == settingsRowTaskRail, settingsTaskRailLabel, taskRailEnabled, pal, interior))
	description := settingsTaskRailOn
	if !taskRailEnabled {
		description = settingsTaskRailOff
	}
	rows = append(rows, settingsDescription(description, pal, interior)...)
	suggestionMode := config.NormalizeSuggestionMode(view.SuggestionMode)
	suggestionStyle := pal.Muted
	switch suggestionMode {
	case config.SuggestionAuto:
		suggestionStyle = pal.Cyan
	case config.SuggestionAlways:
		suggestionStyle = pal.ToolDone
	}
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowSuggestion, settingsSuggestionLabel,
		suggestionMode, suggestionStyle, pal, interior))
	rows = append(rows, settingsDescription(settingsSuggestionNote(suggestionMode), pal, interior)...)

	rows = append(rows, "")
	rows = append(rows, settingsSectionHeader(settingsSectionAutonomy, interior))
	modeStyle := pal.Choice
	if mode == "adaptive" {
		modeStyle = pal.Cyan
	}
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowAutonomy, settingsAutonomyLabel,
		mode, modeStyle, pal, interior))
	autonomyNote := settingsAutonomyManual
	if mode == "adaptive" {
		autonomyNote = settingsAutonomyAdaptive
	}
	rows = append(rows, settingsDescription(autonomyNote, pal, interior)...)
	agentTxPolicy := normalizeAgentTxPolicy(view.AgentTxPolicy)
	if strings.TrimSpace(view.AgentTxPolicy) == "" {
		agentTxPolicy = normalizeAgentTxPolicy(view.AgentTxStatus)
	}
	agentTxStatus := normalizeAgentTxStatus(view.AgentTxStatus)
	agentTxStyle := pal.Muted
	switch agentTxPolicy {
	case agentTxPolicyEnabled:
		agentTxStyle = pal.ToolDone
	case agentTxPolicyAuto:
		agentTxStyle = pal.Cyan
	}
	if agentTxStatus == agentTxStatusFallback || agentTxStatus == agentTxStatusEnvOverride {
		agentTxStyle = pal.Warning
	}
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowAgentTx, settingsAgentTxLabel,
		agentTxPolicy, agentTxStyle, pal, interior))
	if agentTxPolicy != agentTxPolicyDisabled || agentTxStatus == agentTxStatusFallback ||
		agentTxStatus == agentTxStatusEnvOverride || view.AgentTxLocked {
		rows = append(rows, settingsDescription(settingsAgentTxStatusNote(view), pal, interior)...)
	}

	rows = append(rows, "")
	rows = append(rows, settingsSectionHeader(settingsSectionVerification, interior))
	rows = append(rows, settingsToggleRow(view.Cursor == settingsRowFinalSyntax,
		settingsFinalSyntaxLabel, view.FinalSyntaxFallback, pal, interior))
	rows = append(rows, settingsDescription(settingsFinalSyntaxNote, pal, interior)...)

	rows = append(rows, "")
	rows = append(rows, settingsSectionHeader(settingsSectionExperience, interior))
	experienceValue := fmt.Sprintf("%d useful · %d review", view.ExperienceUseful, view.ExperienceReview)
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowExperience, settingsExperienceLabel,
		experienceValue, pal.Choice, pal, interior))
	rows = append(rows, settingsDescription(settingsExperienceNote, pal, interior)...)

	rows = append(rows, "")
	rows = append(rows, settingsSectionHeader(settingsSectionCleanup, interior))
	rows = append(rows, settingsToggleRow(view.Cursor == settingsRowAutoPrune, settingsAutoPruneLabel, view.AutoPrune, pal, interior))
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowKeepRecent, settingsKeepRecentLabel,
		fmt.Sprintf("%d", normalizeKeepRecent(view.KeepRecent)), pal.Choice, pal, interior))
	rows = append(rows, settingsValueRow(view.Cursor == settingsRowManualClean, settingsManualCleanLabel,
		settingsManualCleanValue, pal.Muted, pal, interior))
	rows = append(rows, settingsDescription(settingsCleanupNote, pal, interior)...)
	if view.Notice != "" {
		indent := settingsPadX + settingsGutter
		rows = append(rows, strings.Repeat(" ", indent)+
			pal.ToolRun.Render(TruncateToWidth(sanitizeInline(view.Notice), settingsNoteWidth(interior))))
	}
	return rows
}

// settingsSuggestionNote returns the one-line trigger note for a mode.
func settingsSuggestionNote(mode string) string {
	switch mode {
	case config.SuggestionOff:
		return settingsSuggestionOff
	case config.SuggestionAlways:
		return settingsSuggestionAlways
	default:
		return settingsSuggestionAuto
	}
}

// Agent-tx policy and status vocabulary. The policy values are the words the
// settings row cycles; the status adds the effective runtime causes.
const (
	agentTxPolicyDisabled = "disabled"
	agentTxPolicyAuto     = "auto"
	agentTxPolicyEnabled  = "enabled"

	agentTxStatusEnabled     = "enabled"
	agentTxStatusDisabled    = "disabled"
	agentTxStatusAuto        = "auto"
	agentTxStatusEnvOverride = "env override"
	agentTxStatusFallback    = "fallback"
)

// normalizeAgentTxPolicy clamps an unknown or empty policy to disabled so the
// settings row never renders an invented state. A legacy fallback status maps
// to the enabled policy that requested the boundary.
func normalizeAgentTxPolicy(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case agentTxPolicyAuto:
		return agentTxPolicyAuto
	case agentTxPolicyEnabled, agentTxStatusFallback:
		return agentTxPolicyEnabled
	default:
		return agentTxPolicyDisabled
	}
}

// normalizeAgentTxStatus clamps an unknown or empty status to disabled so the
// settings row never renders an invented state.
func normalizeAgentTxStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case agentTxStatusEnabled:
		return agentTxStatusEnabled
	case agentTxStatusAuto:
		return agentTxStatusAuto
	case agentTxStatusEnvOverride:
		return agentTxStatusEnvOverride
	case agentTxStatusFallback:
		return agentTxStatusFallback
	default:
		return agentTxStatusDisabled
	}
}

// settingsAgentTxStatusNote explains the one line under the Agent-TX row.
func settingsAgentTxStatusNote(view SettingsState) string {
	if view.AgentTxLocked {
		return "Active transaction; commit or abort before toggling."
	}
	status := normalizeAgentTxStatus(view.AgentTxStatus)
	switch status {
	case agentTxStatusEnvOverride:
		return "OHGO_AGENT_TX overrides settings."
	case agentTxStatusFallback:
		return settingsAgentTxFallback
	}
	policy := normalizeAgentTxPolicy(view.AgentTxPolicy)
	if strings.TrimSpace(view.AgentTxPolicy) == "" {
		policy = normalizeAgentTxPolicy(view.AgentTxStatus)
	}
	if policy == agentTxPolicyAuto {
		return settingsAgentTxAutoNote
	}
	return settingsAgentTxNote
}

// normalizeAutonomyLabel clamps an unknown value to the safe default, so the
// settings screen can never render an empty or invented policy name.
func normalizeAutonomyLabel(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "adaptive") {
		return "adaptive"
	}
	return "manual"
}

// settingsBodyWidth is the content column inside the uniform horizontal
// padding. Every body line stays within it so nothing hugs the frame border.
func settingsBodyWidth(interior int) int {
	return modalBodyWidth(interior)
}

// settingsNoteWidth is the wrapped width for explanatory notes: they align
// with row labels after the reserved gutter and keep the right padding.
func settingsNoteWidth(interior int) int {
	return maxInt(settingsBodyWidth(interior)-settingsGutter, 8)
}

// settingsSectionHeader renders a section heading at the dialog's inner
// padding so it shares the same left inset as the rows below it.
func settingsSectionHeader(title string, interior int) string {
	return statusSectionHeader(title, interior)
}

// settingsDescription renders a muted explanatory paragraph on the label axis
// inside the dialog's horizontal padding.
func settingsDescription(text string, pal *Palette, interior int) []string {
	indent := settingsPadX + settingsGutter
	out := make([]string, 0, 2)
	for _, line := range WrapToWidth(text, settingsNoteWidth(interior)) {
		out = append(out, strings.Repeat(" ", indent)+pal.Muted.Render(line))
	}
	return out
}

// settingsToggleRow renders one boolean preference: the selection marker, its
// label, and a text value on the right. On/off is a word, never colour alone,
// so a monochrome terminal still reads the state.
func settingsToggleRow(selected bool, label string, enabled bool, pal *Palette, interior int) string {
	value := "off"
	valueStyle := pal.Muted
	if enabled {
		value = "on"
		valueStyle = pal.ToolDone
	}
	return settingsValueRow(selected, label, value, valueStyle, pal, interior)
}

// settingsValueRow renders one preference row with an arbitrary text value.
// The marker lives in a fixed gutter and the badge sits at the right edge of
// the body column, so labels stay on one vertical axis while focus moves. A
// selected row carries a surface tint across the full body column, with the
// label in crisp primary ink; inactive rows keep neutral labels and muted
// descriptions.
func settingsValueRow(selected bool, label, value string, valueStyle lipgloss.Style, pal *Palette, interior int) string {
	rowWidth := settingsBodyWidth(interior)
	badge := "[" + value + "]"
	badgeWidth := CellWidth(badge)
	labelWidth := maxInt(rowWidth-settingsGutter-badgeWidth-settingsMinGap, 1)
	labelText := TruncateToWidth(label, labelWidth)
	gap := rowWidth - settingsGutter - CellWidth(labelText) - badgeWidth
	if gap < settingsMinGap {
		gap = settingsMinGap
	}

	marker := strings.Repeat(" ", settingsGutter)
	markerStyle := pal.Muted
	labelStyle := pal.Choice
	gapText := strings.Repeat(" ", gap)
	gapStyle := lipgloss.NewStyle()
	if selected {
		marker = settingsActiveMarker
		bg := pal.UserBG.GetBackground()
		markerStyle = pal.Selected.Background(bg)
		labelStyle = pal.Choice.Bold(true).Background(bg)
		valueStyle = valueStyle.Background(bg)
		gapStyle = pal.UserBG
	}
	row := markerStyle.Render(marker) +
		labelStyle.Render(labelText) +
		gapStyle.Render(gapText) +
		valueStyle.Render(badge)
	return strings.Repeat(" ", settingsPadX) + row
}

// normalizeKeepRecent bounds a host-supplied retention count to a usable
// positive value. Zero and negatives are "unset", not "delete everything".
func normalizeKeepRecent(value int) int {
	if value <= 0 {
		return DefaultKeepRecentSessions
	}
	return value
}

// settingsFooterBar names exactly the keys the surface accepts: arrows move,
// enter/space toggles the highlighted row or runs the manual clean, and the
// left/right pair adjusts the numeric retention value.
func settingsFooterBar(pal *Palette, interior int) string {
	sep := pal.Muted.Render(" · ")
	line := strings.Repeat(" ", settingsPadX) +
		pal.Bold.Render("↑↓") + pal.Muted.Render(" move") + sep +
		pal.Bold.Render("enter / space") + pal.Muted.Render(" toggle / run") + sep +
		pal.Bold.Render("←→") + pal.Muted.Render(" adjust") + sep +
		pal.Bold.Render("Esc / q") + pal.Muted.Render(" close")
	return TruncateToWidth(line, maxInt(interior-settingsPadX, 1))
}

// renderSettingsArea draws /settings centered over the workbench. The
// transcript stays untouched behind it; closing returns to the same place.
func renderSettingsArea(sb *strings.Builder, state State, pal *Palette, layout Layout) {
	view := state.SettingsModal
	if view == nil {
		return
	}
	renderCardAreaWidth(sb, state, layout, settingsCardWidth, func(width, height int) string {
		return RenderSettingsModal(*view, !state.TaskRailDisabled, pal, width, height)
	})
}

// openSettings opens the preferences surface. It refuses while support owns
// the keyboard, matching the no-nested-overlays rule the other working modals
// follow.
func (p *Program) openSettings() {
	if p.state.SupportPanel != nil {
		p.state.Apply(Notice{Text: "close support first (Esc) before /settings"})
		return
	}
	p.state.Apply(SettingsOpened{})
	p.refreshSettingsSnapshot()
}

// refreshSettingsSnapshot projects the hooks' current values into the open
// settings surface. It never changes the policy it reports.
func (p *Program) refreshSettingsSnapshot() {
	view := p.state.SettingsModal
	if view == nil {
		return
	}
	if p.autonomy.Mode != nil {
		view.Autonomy = normalizeAutonomyLabel(p.autonomy.Mode())
	} else {
		view.Autonomy = normalizeAutonomyLabel(p.state.Status.Autonomy)
	}
	useful, review, _ := p.experienceCounts()
	view.ExperienceUseful, view.ExperienceReview = useful, review
	view.SuggestionMode = config.NormalizeSuggestionMode(p.state.SuggestionMode)
	view.FinalSyntaxFallback = p.state.FinalSyntaxExternalJSFallback
	if p.agentTxPolicyState != nil {
		policy, status, locked := p.agentTxPolicyState()
		view.AgentTxPolicy, view.AgentTxStatus, view.AgentTxLocked = policy, status, locked
		p.state.AgentTxPolicy, p.state.AgentTxStatus, p.state.AgentTxLocked = policy, status, locked
	} else if p.agentTxState != nil {
		status, locked := p.agentTxState()
		view.AgentTxPolicy = normalizeAgentTxPolicy(status)
		view.AgentTxStatus, view.AgentTxLocked = status, locked
		p.state.AgentTxPolicy, p.state.AgentTxStatus, p.state.AgentTxLocked = view.AgentTxPolicy, status, locked
	}
}

// experienceCounts projects the optional experience layer to the two counts
// settings exposes. A host without the layer reports zero, not an invented
// history.
func (p *Program) experienceCounts() (useful, review, dismissed int) {
	if p.experience.List == nil {
		return 0, 0, 0
	}
	return ExperienceCounts(p.experience.List())
}

// closeSettings dismisses the preferences surface.
func (p *Program) closeSettings() {
	p.state.Apply(SettingsClosed{})
}

// handleSettingsKey routes keys to the open preferences surface.
func (p *Program) handleSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		p.state.Apply(SettingsMoved{Delta: -1})
	case "shift+tab":
		// Shift+Tab is the global autonomy chord, so it means the same thing
		// inside settings as it does on the composer: toggle the policy.
		p.toggleAutonomy()
	case "down", "j":
		p.state.Apply(SettingsMoved{Delta: 1})
	case "left", "h", "-":
		p.adjustKeepRecent(-1)
	case "right", "l", "+", "=":
		p.adjustKeepRecent(1)
	case "enter", " ":
		p.activateSettingsRow()
	case "esc", "ctrl+c", "q":
		p.closeSettings()
	}
	return p, nil
}

// activateSettingsRow performs the action the highlighted row names.
func (p *Program) activateSettingsRow() {
	view := p.state.SettingsModal
	if view == nil {
		return
	}
	switch view.Cursor {
	case settingsRowTaskRail:
		p.toggleTaskRail()
	case settingsRowSuggestion:
		p.cycleSuggestionMode()
	case settingsRowAutonomy:
		p.toggleAutonomy()
	case settingsRowAgentTx:
		p.toggleAgentTx()
	case settingsRowFinalSyntax:
		p.toggleFinalSyntaxFallback()
	case settingsRowExperience:
		p.state.Apply(SettingsNoticed{Text: FormatExperienceReport(p.experienceList())})
	case settingsRowAutoPrune:
		p.setCleanupSettings(!p.state.AutoPruneEnabled, p.state.KeepRecentMax)
	case settingsRowManualClean:
		p.runManualClean()
	}
}

// experienceList returns the hook's snapshot, or nil when the host did not
// install the optional layer.
func (p *Program) experienceList() []ExperienceView {
	if p.experience.List == nil {
		return nil
	}
	return p.experience.List()
}

// toggleAgentTx cycles the durable task-selection policy disabled -> auto ->
// enabled -> disabled through the host seam.
//
// An active transaction owns the shadow workspace, so the toggle is refused
// until it is committed or aborted. An environment override is authoritative
// and cannot be changed from settings. The host returns the effective status
// after applying the setting so the row never claims a state that did not land.
func (p *Program) toggleAgentTx() {
	view := p.state.SettingsModal
	if view == nil {
		return
	}
	if view.AgentTxLocked {
		p.state.Apply(SettingsNoticed{Text: "active transaction in progress; commit or abort it before toggling agent-tx"})
		return
	}
	if normalizeAgentTxStatus(view.AgentTxStatus) == agentTxStatusEnvOverride {
		p.state.Apply(SettingsNoticed{Text: "OHGO_AGENT_TX overrides agentTx.selection"})
		return
	}
	policy := normalizeAgentTxPolicy(view.AgentTxPolicy)
	if strings.TrimSpace(view.AgentTxPolicy) == "" {
		policy = normalizeAgentTxPolicy(view.AgentTxStatus)
	}
	nextPolicy := agentTxPolicyDisabled
	switch policy {
	case agentTxPolicyDisabled:
		nextPolicy = agentTxPolicyAuto
	case agentTxPolicyAuto:
		nextPolicy = agentTxPolicyEnabled
	}
	if p.onAgentTxPolicyChanged != nil {
		next, status, locked, err := p.onAgentTxPolicyChanged(nextPolicy)
		if err != nil {
			p.state.Apply(SettingsNoticed{Text: "agent-tx: " + err.Error()})
			return
		}
		p.state.Apply(AgentTxChanged{Policy: next, Status: status, Locked: locked})
		view.Notice = ""
		return
	}
	if p.onAgentTxChanged == nil {
		p.state.Apply(SettingsNoticed{Text: "agent-tx control is unavailable in this session"})
		return
	}
	if nextPolicy == agentTxPolicyAuto {
		p.state.Apply(SettingsNoticed{Text: "agent-tx auto policy requires host support"})
		return
	}
	enabled := nextPolicy == agentTxPolicyEnabled
	status, locked, err := p.onAgentTxChanged(enabled)
	if err != nil {
		p.state.Apply(SettingsNoticed{Text: "agent-tx: " + err.Error()})
		return
	}
	p.state.Apply(AgentTxChanged{Policy: nextPolicy, Status: status, Locked: locked})
	view.Notice = ""
}

// SetAgentTxPolicyState publishes the task-selection policy and effective
// runtime status without writing the setting back.
func (p *Program) SetAgentTxPolicyState(policy, status string, locked bool) {
	p.state.Apply(AgentTxChanged{Policy: policy, Status: status, Locked: locked})
}

// SetAgentTxPolicyStateProvider projects policy plus runtime status whenever
// settings opens, so an active transaction or binary availability is observed
// at open time.
func (p *Program) SetAgentTxPolicyStateProvider(provider func() (policy, status string, locked bool)) {
	p.agentTxPolicyState = provider
}

// SetAgentTxPolicyChangedHandler installs the persistence and runtime-apply
// seam behind the Agent-TX row policy cycle.
func (p *Program) SetAgentTxPolicyChangedHandler(onChange func(policy string) (nextPolicy, status string, locked bool, err error)) {
	p.onAgentTxPolicyChanged = onChange
}

// SetAgentTxState publishes the effective agent-tx status without writing the
// setting back. It is kept for hosts that only project the binary boundary.
func (p *Program) SetAgentTxState(status string, locked bool) {
	p.state.Apply(AgentTxChanged{Policy: normalizeAgentTxPolicy(status), Status: status, Locked: locked})
}

// SetAgentTxStateProvider projects the current status whenever settings opens,
// so an active transaction or binary availability is observed at open time.
func (p *Program) SetAgentTxStateProvider(provider func() (status string, locked bool)) {
	p.agentTxState = provider
}

// SetAgentTxChangedHandler installs the legacy enabled/disabled persistence
// seam behind the Agent-TX row.
func (p *Program) SetAgentTxChangedHandler(onChange func(enabled bool) (status string, locked bool, err error)) {
	p.onAgentTxChanged = onChange
}

// toggleFinalSyntaxFallback flips the opt-in JS/TS completion parser fallback
// and persists it through the host seam. The modal stays open so the new value
// is visible immediately.
func (p *Program) toggleFinalSyntaxFallback() {
	enabled := !p.state.FinalSyntaxExternalJSFallback
	p.state.Apply(FinalSyntaxFallbackChanged{Enabled: enabled})
	if p.onFinalSyntaxFallbackChanged != nil {
		p.onFinalSyntaxFallbackChanged(enabled)
	}
}

// SetFinalSyntaxFallback applies the saved preference at startup. It does not
// call the persistence handler: loading a value must not write it back.
func (p *Program) SetFinalSyntaxFallback(enabled bool) {
	p.state.Apply(FinalSyntaxFallbackChanged{Enabled: enabled})
}

// SetFinalSyntaxFallbackChangedHandler installs the persistence behind the
// /settings row. Nil keeps the toggle session-only for tests and embedded hosts.
func (p *Program) SetFinalSyntaxFallbackChangedHandler(onChange func(enabled bool)) {
	p.onFinalSyntaxFallbackChanged = onChange
}

// toggleTaskRail flips the preference and persists it through the host seam.
// The modal stays open so the new value is visible immediately.
func (p *Program) toggleTaskRail() {
	enabled := p.state.TaskRailDisabled
	p.state.Apply(TaskRailToggled{Enabled: enabled})
	if p.onTaskRailChanged != nil {
		p.onTaskRailChanged(enabled)
	}
}

// cycleSuggestionMode advances the adaptive-suggestion policy off -> auto ->
// always -> off and persists it through the host seam. The modal stays open so
// the new mode and its trigger note are visible immediately.
func (p *Program) cycleSuggestionMode() {
	mode := config.NormalizeSuggestionMode(p.state.SuggestionMode)
	switch mode {
	case config.SuggestionOff:
		mode = config.SuggestionAuto
	case config.SuggestionAuto:
		mode = config.SuggestionAlways
	default:
		mode = config.SuggestionOff
	}
	p.state.Apply(SuggestionModeChanged{Mode: mode})
	if p.onSuggestionModeChanged != nil {
		p.onSuggestionModeChanged(mode)
	}
}

// adjustKeepRecent changes the retention count by one, clamped so a manual
// clean can never be configured to retain nothing.
func (p *Program) adjustKeepRecent(delta int) {
	if p.state.SettingsModal == nil || p.state.SettingsModal.Cursor != settingsRowKeepRecent {
		return
	}
	keep := normalizeKeepRecent(p.state.KeepRecentMax)
	keep += delta
	if keep < 1 {
		keep = 1
	}
	if keep == p.state.KeepRecentMax {
		return
	}
	p.setCleanupSettings(p.state.AutoPruneEnabled, keep)
}

// setCleanupSettings applies and persists the cleanup preferences through the
// host seams. A missing persistence handler keeps the change session-only.
func (p *Program) setCleanupSettings(autoPrune bool, keepRecent int) {
	keepRecent = normalizeKeepRecent(keepRecent)
	p.state.Apply(CleanupSettingsChanged{AutoPrune: autoPrune, KeepRecent: keepRecent})
	if p.onCleanupChanged != nil {
		p.onCleanupChanged(autoPrune, keepRecent)
	}
}

// runManualClean asks the host to prune immediately with the configured
// retention count and reports the measured outcome in the modal.
func (p *Program) runManualClean() {
	if p.onCleanupRun == nil {
		p.state.Apply(SettingsNoticed{Text: "cleanup is unavailable"})
		return
	}
	keep := normalizeKeepRecent(p.state.KeepRecentMax)
	// The live conversation is exempt from the count as well as deletion:
	// manually pruning from /settings must never remove the session the user
	// is working in.
	deleted, err := p.onCleanupRun(keep, p.activeSessionID())
	if err != nil {
		p.state.Apply(SettingsNoticed{Text: "clean: " + err.Error()})
		return
	}
	p.state.Apply(SettingsNoticed{Text: fmt.Sprintf("pruned %d session(s); kept the %d most recent", deleted, keep)})
}

// SetCleanupSettings applies saved retention values at startup. It does not
// save them back: loading a preference is not a write.
func (p *Program) SetCleanupSettings(autoPrune bool, keepRecent int) {
	p.state.Apply(CleanupSettingsChanged{AutoPrune: autoPrune, KeepRecent: normalizeKeepRecent(keepRecent)})
}

// SetCleanupChangedHandler installs persistence behind the cleanup controls.
// Nil keeps changes session-only for tests and embedded hosts.
func (p *Program) SetCleanupChangedHandler(onChange func(autoPrune bool, keepRecent int)) {
	p.onCleanupChanged = onChange
}

// SetCleanupRunner installs the immediate pruning pass behind "Run Manual
// Clean". The returned count is the number of deleted sessions. activeSessionID
// is passed so the host can exempt the live conversation.
func (p *Program) SetCleanupRunner(run func(keepRecent int, activeSessionID int64) (int, error)) {
	p.onCleanupRun = run
}

// SetTaskRailEnabled applies the saved preference at startup. It does not call
// the persistence handler: loading a value must not write it back.
func (p *Program) SetTaskRailEnabled(enabled bool) {
	p.state.Apply(TaskRailToggled{Enabled: enabled})
}

// SetTaskRailChangedHandler installs the persistence behind /settings. Nil
// keeps the toggle session-only, which is useful for tests and embedded hosts.
func (p *Program) SetTaskRailChangedHandler(onChange func(enabled bool)) {
	p.onTaskRailChanged = onChange
}
