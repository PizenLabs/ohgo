package tui

// The /usage modal: a centered, read-only inspector that reports the token
// ledger and the provider roster in one card.
//
// It is a modal in the same family as the /status card and the model control
// plane: while open it owns the keyboard and the middle of the screen, the
// composer hides behind it, and any key dismisses it without changing
// anything. It deliberately reuses the status card's frame primitives — the
// border-embedded title, the cyan section headers, full-width rules between
// blocks, and the structured footer bar — so the two surfaces read as one
// system. The facts are a snapshot taken when the card opens: an unmeasured
// metric stays omitted rather than rendering as a fabricated zero.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	tea "github.com/charmbracelet/bubbletea"
)

// usageModalTitle is the border-embedded title, matching the /status card's
// "SYSTEM STATUS" treatment.
const usageModalTitle = "USAGE & PROVIDER INSPECTOR"

// usageLabelWidth is the label column the usage metrics share. It is wider
// than the status card's grid column so the longer metric names ("Session
// Cost", "Total Tokens") keep every value on one axis.
const usageLabelWidth = 12

// usageHint is the provider block's footnote: it names the one path that
// actually switches a provider, so the roster never reads as an action list.
const usageHint = "Provider switching is automatic via /models."

// UsageView is the snapshot behind the /usage modal.
//
// It is a plain value so the render stays pure and a test can build one
// directly. Every field is producer-owned: the card reports what it is given
// and hides what is absent rather than substituting a guess.
type UsageView struct {
	// Provider is the active provider key, e.g. "openrouter". Empty renders
	// as "no model".
	Provider string
	// Model is the active "provider/id" reference.
	Model string
	// MaxTokens is the model's completion budget. A non-positive value renders
	// as unknown rather than a fabricated limit.
	MaxTokens int
	// HasUsage reports the ledger measured at least one request. False renders
	// the empty state instead of zeros that read as measured.
	HasUsage bool
	// UsageUnknown reports that this session's prior usage was not persisted.
	// A resumed transcript starts here; new turns are measured from that point.
	UsageUnknown bool
	// TurnCount is the number of completed turns folded into the ledger.
	TurnCount int
	// LastRequest is the most recent measured request, valid when HasUsage.
	LastRequest ai.Usage
	// CostKnown reports a price schedule resolved, so a zero cost is a real
	// zero rather than an unknown price.
	CostKnown bool
	// CostFree reports a resolved schedule that bills nothing, so the card
	// names the model free instead of printing a zero price.
	CostFree bool
	// TotalCost is the lifetime ledger cost in USD.
	TotalCost float64
	// SessionCost is the current session's cost in USD.
	SessionCost float64
	// Providers lists the known providers with credential status. The card
	// renders one row per entry.
	Providers []ProviderRow
	// HasCache reports a measured per-request cache sample exists. The
	// provider owns prompt caching; this reports only the share of the last
	// prompt it served from cache and whether that share moved.
	HasCache bool
	// CacheRatio is the cached share of the last prompt, in [0, 1].
	CacheRatio float64
	// UncachedInput is the input the provider had to process on the last
	// request: the number that costs latency when cache locality is lost.
	UncachedInput int
	// CacheDelta is the change in cached tokens since the previous request.
	CacheDelta int
	// CacheVerdict classifies that change: STABLE, EXPECTED, or SUSPICIOUS.
	// Empty when fewer than two requests have been measured.
	CacheVerdict string
	// CacheCause explains the verdict in one short phrase.
	CacheCause string
}

// RenderUsageModal composes the /usage card as an ANSI string.
//
// width is the total rendered width, border included; height, when positive,
// bounds the total rendered height so the card never overflows a short
// viewport. The caller centers the returned block in the terminal. The frame
// is the shared modal frame, so it matches renderStatusModal exactly.
func RenderUsageModal(view UsageView, pal *Palette, width, height int) string {
	if pal == nil {
		pal = DarkPalette()
	}
	if width <= 0 {
		width = statusCardHiWidth
	}
	interior := width - 2
	if interior < statusMinContent {
		interior = statusMinContent
	}
	content := usageModalContent(view, pal, interior)
	// The title border, the footer rule, the footer bar, and the bottom
	// border claim four rows; everything else is body.
	if height > 0 {
		content = fitStatusRows(content, height-4)
	}
	return renderModalFrame(usageModalTitle, content, pal, interior)
}

// usageModalContent builds the card body: the usage inspector first, then the
// provider roster, separated by a full-width rule.
func usageModalContent(view UsageView, pal *Palette, interior int) []string {
	field := func(label, value string) []string {
		return modalField(label, value, pal, interior, 0, usageLabelWidth)
	}
	usage := [][]string{
		field("Provider", statusValueOr(view.Provider, "no model")),
		field("Model", statusValueOr(view.Model, "no model")),
		field("Max Tokens", usageMaxTokensLine(view.MaxTokens)),
	}
	if view.HasUsage {
		usage = append(usage,
			field("Last Input", formatCount(view.LastRequest.Input)),
			field("Last Output", formatCount(view.LastRequest.Output)),
			field("Cache Read", formatCount(view.LastRequest.CacheRead)),
			field("Cache Write", formatCount(view.LastRequest.CacheWrite)),
			field("Total Tokens", formatCount(usageRequestTotal(view.LastRequest))),
			field("Turns", formatCount(view.TurnCount)),
		)
		if view.HasCache {
			usage = append(usage,
				field("Cache Reuse", usageCacheReuseLine(view)),
				field("Uncached", formatCount(view.UncachedInput)),
				field("Cache Change", usageCacheChangeLine(view)),
			)
		}
	} else if view.UsageUnknown {
		usage = append(usage, field("Activity", "unavailable after restart (usage is not persisted)"))
	} else {
		usage = append(usage, field("Activity", "no requests measured yet"))
	}
	if view.UsageUnknown && view.HasUsage {
		usage = append(usage, field("Activity", "partial since restart; prior turns unavailable"))
	}
	usage = append(usage,
		field("Total Cost", usageCostLine(view.CostKnown, view.CostFree, view.TotalCost)),
		field("Session Cost", usageCostLine(view.CostKnown, view.CostFree, view.SessionCost)),
	)

	providers := usageProviderLines(view, pal, interior)
	providers = append(providers, usageHintLine(pal, interior))

	blocks := [][]string{
		statusBlock("USAGE INSPECTOR", pal, interior, usage...),
		statusBlock("PROVIDER STATUS", pal, interior, providers),
	}
	return modalJoinSections(pal, interior, blocks)
}

// usageProviderLines renders the provider roster grouped by operational
// state: the active provider first, configured inactive providers next, and
// missing-key entries last. Missing-key entries compact into columns when the
// width allows, so a long list of unconfigured providers does not inflate the
// card's height.
func usageProviderLines(view UsageView, pal *Palette, interior int) []string {
	if len(view.Providers) == 0 {
		return []string{strings.Repeat(" ", modalPadX) +
			pal.Muted.Render(TruncateToWidth("no providers known", modalBodyWidth(interior)))}
	}
	activeID := strings.TrimSpace(view.Provider)
	var active, configured, missing []ProviderRow
	for _, provider := range view.Providers {
		switch {
		case !provider.Configured:
			missing = append(missing, provider)
		case activeID != "" && usageProviderID(provider) == activeID:
			active = append(active, provider)
		default:
			configured = append(configured, provider)
		}
	}
	rows := make([]string, 0, len(view.Providers))
	for _, provider := range active {
		rows = append(rows, usageProviderRow(provider, true, pal, interior))
	}
	for _, provider := range configured {
		rows = append(rows, usageProviderRow(provider, false, pal, interior))
	}
	rows = append(rows, usageMissingProviderRows(missing, pal, interior)...)
	return rows
}

// usageProviderID resolves the display key for a provider row without
// inventing one when both fields are empty.
func usageProviderID(provider ProviderRow) string {
	if id := strings.TrimSpace(provider.ID); id != "" {
		return id
	}
	return strings.TrimSpace(provider.Name)
}

// usageProviderRow renders one configured provider line: the credential
// marker, the provider id, and the plain-language status. Active providers use
// the green success accent; configured inactive providers use cyan; the row
// keeps the state in text as well as colour.
func usageProviderRow(provider ProviderRow, active bool, pal *Palette, interior int) string {
	id := usageProviderID(provider)
	if id == "" {
		id = "unknown"
	}
	bodyWidth := modalBodyWidth(interior)
	marker := "[✓]"
	markerStyle := pal.Cyan
	idStyle := pal.Choice
	status := "configured (inactive)"
	statusStyle := pal.Muted
	if active {
		markerStyle = pal.ToolDone
		idStyle = pal.Choice.Bold(true)
		status = "configured (active)"
		statusStyle = pal.ToolDone
	}
	fixed := CellWidth(marker) + 1 + CellWidth(" — "+status)
	id = TruncateToWidth(id, maxInt(bodyWidth-fixed, 1))
	line := markerStyle.Render(marker) + " " + idStyle.Render(id) +
		statusStyle.Render(" — "+status)
	return strings.Repeat(" ", modalPadX) + line
}

// usageMissingProviderEntry renders one missing-key provider compactly. The
// muted marker and text keep missing entries visible without competing with
// the active/configured rows above them.
func usageMissingProviderEntry(provider ProviderRow, pal *Palette, width int) string {
	id := usageProviderID(provider)
	if id == "" {
		id = "unknown"
	}
	suffix := " — missing API key"
	fixed := CellWidth("[×]") + 1 + CellWidth(suffix)
	id = TruncateToWidth(id, maxInt(width-fixed, 1))
	return pal.Muted.Render("[×]") + " " + pal.Muted.Render(id) + pal.Muted.Render(suffix)
}

// usageMissingProviderRows lays missing-key providers out in columns when the
// card is wide enough; otherwise it renders one per row.
func usageMissingProviderRows(missing []ProviderRow, pal *Palette, interior int) []string {
	if len(missing) == 0 {
		return nil
	}
	bodyWidth := modalBodyWidth(interior)
	const gap = 3
	maxEntry := 0
	for _, provider := range missing {
		id := usageProviderID(provider)
		if id == "" {
			id = "unknown"
		}
		width := CellWidth("[×]") + 1 + CellWidth(id) + CellWidth(" — missing API key")
		if width > maxEntry {
			maxEntry = width
		}
	}
	columns := maxInt((bodyWidth+gap)/(maxEntry+gap), 1)
	if columns > len(missing) {
		columns = len(missing)
	}
	rows := make([]string, 0, (len(missing)+columns-1)/columns)
	if columns == 1 {
		for _, provider := range missing {
			rows = append(rows, strings.Repeat(" ", modalPadX)+
				usageMissingProviderEntry(provider, pal, bodyWidth))
		}
		return rows
	}
	for i := 0; i < len(missing); i += columns {
		end := min(i+columns, len(missing))
		parts := make([]string, 0, end-i)
		for _, provider := range missing[i:end] {
			parts = append(parts, usageMissingProviderEntry(provider, pal, bodyWidth))
		}
		rows = append(rows, strings.Repeat(" ", modalPadX)+
			strings.Join(parts, strings.Repeat(" ", gap)))
	}
	return rows
}

// usageHintLine renders the provider block's footnote in the muted metadata
// style inside the shared horizontal padding.
func usageHintLine(pal *Palette, interior int) string {
	return strings.Repeat(" ", modalPadX) +
		pal.Muted.Render(TruncateToWidth(usageHint, modalBodyWidth(interior)))
}

// usageCacheCause renders the shortest honest explanation of a verdict.
func usageCacheCause(regression agent.CacheRegression) string {
	switch regression.Class {
	case agent.CacheExpected:
		if len(regression.Causes) > 0 {
			return strings.Join(regression.Causes, ", ")
		}
		return "prefix changed"
	case agent.CacheSuspicious:
		return "request unchanged"
	default:
		return ""
	}
}

// usageCacheReuseLine renders the cached share of the last prompt.
func usageCacheReuseLine(view UsageView) string {
	return fmt.Sprintf("%.1f%%", view.CacheRatio*100)
}

// usageCacheChangeLine renders the cached-token change with its verdict.
//
// A drop is not automatically a fault: a role switch, a tool change, or a
// compaction rebuilds the prefix on purpose. The verdict only says SUSPICIOUS
// when the request repeated the previous prefix and still reused less.
func usageCacheChangeLine(view UsageView) string {
	if view.CacheVerdict == "" {
		return "— (first request)"
	}
	sign := "+"
	if view.CacheDelta < 0 {
		sign = ""
	}
	line := sign + formatCount(view.CacheDelta) + " " + view.CacheVerdict
	if view.CacheCause != "" {
		line += " · " + view.CacheCause
	}
	return line
}

// usageMaxTokensLine renders the completion budget, or unknown when the model
// published none.
func usageMaxTokensLine(maxTokens int) string {
	if maxTokens <= 0 {
		return "unknown"
	}
	return formatCount(maxTokens)
}

// usageCostLine renders a dollar amount, "free" for a verified zero-price
// schedule, or an em dash when no price schedule resolved: an unknown price is
// not a free one.
func usageCostLine(known, free bool, cost float64) string {
	if !known {
		return "—"
	}
	if free {
		return "free"
	}
	return fmt.Sprintf("$%.4f", cost)
}

// usageRequestTotal sums a request's billable tokens. It prefers the
// provider's own total and falls back to input+output+cache-read, matching the
// agent's usage contract rather than trusting a possibly-absent field.
func usageRequestTotal(usage ai.Usage) int {
	if usage.Total > 0 {
		return usage.Total
	}
	return usage.Input + usage.Output + usage.CacheRead
}

// renderUsageArea draws the /usage card centered over the workbench, using the
// same placement as the /status card.
func renderUsageArea(sb *strings.Builder, state State, pal *Palette, layout Layout) {
	view := state.UsageModal
	if view == nil {
		return
	}
	renderCardArea(sb, state, layout, func(width, height int) string {
		return RenderUsageModal(*view, pal, width, height)
	})
}

// openUsage opens the /usage inspector with a snapshot of the current facts
// and kicks a background probe of the active endpoint.
//
// It is read-only and safe mid-turn: the card reports the in-flight state
// instead of blocking on a turn boundary. The probe runs off the update
// goroutine so a slow endpoint never freezes the modal; its outcome reaches
// the header chrome through ProbeFinished.
func (p *Program) openUsage() {
	p.state.Apply(UsageModalOpened{View: p.usageView()})
	if p.probe != nil {
		p.state.Apply(ProbeStarted{})
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			result := p.probe(ctx)
			p.publish(ProbeFinished{OK: result.OK, Detail: result.Detail})
		}()
	}
}

// usageView captures the facts the card reports. History and the ledger are
// read through their own locks because the turn goroutine writes to them while
// the UI renders.
func (p *Program) usageView() UsageView {
	model := strings.TrimSpace(p.state.Status.Model)
	view := UsageView{
		Provider:  currentProvider(model),
		Model:     model,
		MaxTokens: p.state.Status.ContextWindow,
	}
	if p.providers != nil {
		view.Providers = p.providers()
	}
	if p.usage != nil {
		turns, _, _, _, _ := p.usage.Totals()
		view.TurnCount = turns
		view.HasUsage = turns > 0
		view.UsageUnknown = p.state.UsageUnknown
		view.CostKnown = p.usage.CostKnown()
		view.CostFree = p.usage.Free()
		view.TotalCost = p.usage.Cost()
		view.SessionCost = p.usage.CostOf(p.state.SessionIn, liveSessionOut(p.state), 0, 0)
		if last, ok := p.usage.Last(); ok {
			view.LastRequest = last
		}
		if sample, ok := p.usage.LastCache(); ok {
			view.HasCache = true
			view.CacheRatio = sample.CacheRatio()
			view.UncachedInput = sample.UncachedInput()
			view.CacheDelta = sample.CacheRead
			if regression, _, ok := p.usage.CacheRegression(); ok {
				view.CacheDelta = regression.Delta
				view.CacheVerdict = regression.Class
				view.CacheCause = usageCacheCause(regression)
			}
		}
	}
	return view
}

// handleUsageKey dismisses the card on any key.
//
// The card is read-only, so there is nothing to navigate and nothing to
// confirm: every key means "close". Swallowing the key here keeps a stray
// space or Enter from reaching the composer hidden underneath.
func (p *Program) handleUsageKey(_ tea.KeyMsg) (tea.Model, tea.Cmd) {
	p.state.Apply(UsageModalClosed{})
	return p, nil
}
