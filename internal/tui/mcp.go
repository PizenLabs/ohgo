package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// MCPCapabilityRow is one discovered MCP capability for /mcp inspect.
type MCPCapabilityRow struct {
	// ID is the stable server:capability identity.
	ID string
	// Name is the capability name without the server prefix.
	Name string
	// Kind is tool, resource, or prompt.
	Kind string
	// Classification is the configured safety class.
	Classification string
	// Authority is the normalized admission class.
	Authority string
}

// MCPServerRow is one configured MCP server for /mcp list.
type MCPServerRow struct {
	// Name is the configured server name.
	Name string
	// Transport is stdio or streamable-http.
	Transport string
	// Trust is local, external, or untrusted. It is provenance, not authority.
	Trust string
	// Enabled reports whether the server contributes capabilities.
	Enabled bool
	// Connected reports whether this session holds a live connection.
	Connected bool
	// Cached reports whether a capability snapshot exists.
	Cached bool
	// Capabilities is the cached capability count.
	Capabilities int
	// DiscoveredAt is when the snapshot was observed.
	DiscoveredAt time.Time
	// CacheExpiresAt is when the cached snapshot becomes stale. Zero means
	// the server has no cached snapshot.
	CacheExpiresAt time.Time
	// Error is a bounded, non-secret failure from the last connect or
	// discovery attempt. It marks the row as an error without pretending the
	// configured enabled state changed.
	Error string
}

// MCPAddValue is the picker value of the empty state's configuration row.
const MCPAddValue = "__mcp_add__"

// MCPAddTitle is the empty state's action row.
const MCPAddTitle = "+ Add server"

// MCPDefaultSettingsPath is the canonical machine-scoped settings file. The
// empty state points at it rather than opening an inline editor or creating a
// second configuration store.
const MCPDefaultSettingsPath = "~/.ohgo/settings.json"

// MCPAddHintText names the configuration file and the expected mcp.servers
// shape. An empty path falls back to the canonical location; a caller with a
// resolved path passes it so the hint is directly actionable.
func MCPAddHintText(path string) string {
	if strings.TrimSpace(path) == "" {
		path = MCPDefaultSettingsPath
	}
	return fmt.Sprintf(
		"Add MCP servers in %s under \"mcp\": {\"servers\": [{\"name\": \"<name>\", \"command\": \"<command>\", \"trust\": \"local\"}]}, then run /mcp again.",
		path,
	)
}

// mcpPickerItems converts the cheap server rows into management rows.
//
// The row carries only what a manager needs: state, name, provenance, and a
// known capability count. It deliberately omits transport details, commands,
// URLs, headers, and secrets.
func mcpPickerItems(rows []MCPServerRow) []PickerItem {
	if len(rows) == 0 {
		return []PickerItem{{
			Title:  MCPAddTitle,
			Detail: "configure an MCP server",
			Value:  MCPAddValue,
		}}
	}
	items := make([]PickerItem, 0, len(rows))
	for _, row := range rows {
		state := "disabled"
		if row.Enabled {
			state = "enabled"
		}
		if row.Error != "" {
			state = "error"
		}
		trust := row.Trust
		if trust == "" {
			trust = "untrusted"
		}
		items = append(items, PickerItem{
			Title:         row.Name,
			Value:         row.Name,
			State:         state,
			Trust:         trust,
			Count:         row.Capabilities,
			Cached:        row.Cached,
			Connected:     row.Connected,
			Active:        row.Enabled,
			InitialActive: row.Enabled,
			InitialKnown:  true,
			Error:         row.Error,
		})
	}
	return items
}

// mcpPickerChanges returns the pending transitions from the picker.
func mcpPickerChanges(picker *PickerState, before map[string]bool) []MCPChange {
	if picker == nil {
		return nil
	}
	var changes []MCPChange
	for _, item := range picker.Items {
		if item.Value == MCPAddValue {
			continue
		}
		was, known := before[item.Value]
		if !known || was == item.Active {
			continue
		}
		changes = append(changes, MCPChange{Name: item.Value, Enabled: item.Active})
	}
	return changes
}

// MCPChange is one desired enable/disable transition for /mcp apply.
type MCPChange struct {
	// Name is the configured server name.
	Name string
	// Enabled is the desired state.
	Enabled bool
}

// MCPApplyResult is the truthful outcome of one applied change.
//
// Enabled still reports what the user asked for; Error reports why the actual
// state differs. A saved configuration never implies Connected.
type MCPApplyResult struct {
	// Name is the configured server name.
	Name string
	// Enabled is the desired state the change asked for.
	Enabled bool
	// Connected reports whether discovery succeeded after enabling.
	Connected bool
	// Capabilities is the freshly discovered capability count.
	Capabilities int
	// Error is a bounded, non-secret failure. It never contains a command,
	// URL, header, or credential.
	Error string
}

// MCPInspection is the result of one /mcp inspect or /mcp refresh.
type MCPInspection struct {
	// Server is the inspected server.
	Server string
	// Transport is the configured transport.
	Transport string
	// Trust is the configured provenance label.
	Trust string
	// Cached reports that the answer came from the capability cache.
	Cached bool
	// DiscoveredAt is when the snapshot was observed.
	DiscoveredAt time.Time
	// Capabilities are the advertised capabilities.
	Capabilities []MCPCapabilityRow
	// Truncated reports that a configured bound cut the capability list.
	Truncated bool
	// Reason names the bound that cut it.
	Reason string
	// Error is a bounded failure description. It never contains a secret.
	Error string
}

// MCPHooks connects /mcp to the session's one MCP manager.
//
// Both hooks are nil-safe: a session without MCP reports that MCP is not
// configured instead of starting a second registry.
type MCPHooks struct {
	// Servers lists configured servers without connecting to any of them.
	Servers func() []MCPServerRow
	// Inspect discovers one server. refresh bypasses the capability cache.
	Inspect func(ctx context.Context, server string, refresh bool) MCPInspection
	// Apply commits only the supplied changes. It must persist the new
	// configuration through the existing settings file and must not reconnect
	// servers whose desired state did not change.
	Apply func(ctx context.Context, changes []MCPChange) []MCPApplyResult
	// AddHint names the existing configuration path and syntax for the empty
	// state's "+ Add server" row. It is a diagnostic, not an editor.
	AddHint func() string
}

// RenderMCPServers renders the /mcp list view.
//
// The view is deliberately table-like and monochrome-safe: a state marker, a
// name column, provenance, the cached capability count, and a live-connected
// claim only when one exists. It uses the shared modal inner padding and
// vertical section spacing; transport, commands, URLs, headers, and secrets
// stay out of the management surface. /mcp inspect is the deliberate diagnostic
// path that may name the transport.
func RenderMCPServers(rows []MCPServerRow) string {
	indent := strings.Repeat(" ", modalPadX)
	if len(rows) == 0 {
		return indent + "MCP\n\n" +
			indent + "No MCP servers are configured.\n\n" +
			indent + "Add servers to your ohgo settings, then run /mcp again."
	}
	var b strings.Builder
	b.WriteString(indent + "MCP SERVERS\n\n")
	for _, row := range rows {
		marker, state := mcpRowState(row)
		facts := []string{mcpTrust(row.Trust)}
		if row.Cached {
			count := mcpCapabilityLabel(row.Capabilities)
			if !row.CacheExpiresAt.IsZero() && time.Now().After(row.CacheExpiresAt) {
				count += " (stale)"
			}
			facts = append(facts, count)
		}
		if state != "" {
			facts = append(facts, state)
		}
		fmt.Fprintf(&b, "%s%s %-12s %s\n",
			indent, marker, sanitizeInline(row.Name), strings.Join(facts, " · "))
	}
	b.WriteString("\n" + indent + "● enabled  ○ disabled  ! error\n\n")
	b.WriteString(indent + "Trust is provenance, not authority. /mcp inspect <server> discovers capabilities.")
	return strings.TrimRight(b.String(), "\n")
}

// mcpRowState resolves the row's glyph and the one state fact worth naming.
//
// A failure always wins: a row whose last connect failed is never rendered as
// healthy even if configuration still says enabled. "connected" is the only
// healthy state claim, and it is emitted only for a live client.
func mcpRowState(row MCPServerRow) (marker, state string) {
	switch {
	case row.Error != "":
		return "!", sanitizeInline(strings.TrimSpace(row.Error))
	case !row.Enabled:
		return "○", "disabled"
	case row.Connected:
		return "●", "connected"
	default:
		return "●", ""
	}
}

// mcpTrust normalizes an absent provenance label to the fail-closed default.
func mcpTrust(trust string) string {
	if strings.TrimSpace(trust) == "" {
		return "untrusted"
	}
	return sanitizeInline(trust)
}

// mcpCapabilityLabel renders a cached capability count with its unit.
func mcpCapabilityLabel(count int) string {
	if count == 1 {
		return "1 capability"
	}
	return fmt.Sprintf("%s capabilities", formatCount(count))
}

// RenderMCPApplyResults reports applied MCP changes truthfully.
//
// A failed change prints the bounded failure and never a connected claim. A
// successful enable reports the connection result separately from the desired
// configuration state.
func RenderMCPApplyResults(results []MCPApplyResult) string {
	indent := strings.Repeat(" ", modalPadX)
	if len(results) == 0 {
		return indent + "no MCP changes"
	}
	var b strings.Builder
	b.WriteString(indent + "MCP\n\n")
	for _, result := range results {
		name := result.Name
		if name == "" {
			name = "unknown server"
		}
		name = sanitizeInline(name)
		if result.Error != "" {
			fmt.Fprintf(&b, "%s! %s · %s\n", indent, name, sanitizeInline(result.Error))
			continue
		}
		if !result.Enabled {
			fmt.Fprintf(&b, "%s○ %s · disabled\n", indent, name)
			continue
		}
		if result.Connected {
			fmt.Fprintf(&b, "%s● %s · enabled · %s\n", indent, name, mcpCapabilityLabel(result.Capabilities))
			continue
		}
		fmt.Fprintf(&b, "%s● %s · enabled · connect on first use\n", indent, name)
	}
	return strings.TrimRight(b.String(), "\n")
}

// RenderMCPInspection renders one server's capabilities with their authority
// class. It follows the shared modal inner padding, section separation, and
// aligned capability table while staying a plain, monochrome-safe text
// surface for both the full-screen notice and the REPL.
func RenderMCPInspection(view MCPInspection) string {
	indent := strings.Repeat(" ", modalPadX)
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s\n", indent, view.Server)
	b.WriteString(indent + strings.Repeat("─", min(28, max(8, CellWidth(view.Server)))) + "\n")
	metadata := make([]string, 0, 4)
	if view.Transport != "" {
		metadata = append(metadata, fmt.Sprintf("transport: %s", view.Transport))
	}
	if view.Trust != "" {
		metadata = append(metadata, fmt.Sprintf("trust: %s (provenance, not authority)", view.Trust))
	}
	if view.Cached {
		metadata = append(metadata, "source: capability cache")
	}
	if !view.DiscoveredAt.IsZero() {
		metadata = append(metadata, fmt.Sprintf("discovered: %s", view.DiscoveredAt.Format(time.RFC3339)))
	}
	for _, line := range metadata {
		b.WriteString(indent + line + "\n")
	}
	if view.Error != "" {
		b.WriteString("\n" + indent + "failed: " + view.Error)
		return b.String()
	}
	if len(view.Capabilities) == 0 {
		b.WriteString("\n" + indent + "No capabilities advertised.")
		return b.String()
	}
	if view.Truncated {
		b.WriteString("\n" + indent + fmt.Sprintf("truncated: true (%s)\n", view.Reason))
	}
	b.WriteString("\n")
	for _, capability := range view.Capabilities {
		authority := capability.Authority
		if authority == "" {
			authority = strings.ToUpper(capability.Classification)
		}
		fmt.Fprintf(&b, "%s%-28s %-6s %s\n", indent,
			truncateText(capability.Name, 28), capability.Kind, authority)
	}
	return strings.TrimRight(b.String(), "\n")
}

// truncateText bounds a table cell without changing the full name shown in
// discovery.
func truncateText(value string, max int) string {
	if max <= 0 || len([]rune(value)) <= max {
		return value
	}
	runes := []rune(value)
	if max <= 1 {
		return string(runes[:max])
	}
	return string(runes[:max-1]) + "~"
}

// mcpCommand routes /mcp manage, list, inspect, refresh, enable, and disable.
//
// The default opens the interactive manager from the cheap configuration and
// cached-status view; it never connects. Listing stays textual for scripts and
// the plain REPL. Inspect, refresh, and apply run off the update goroutine so a
// slow server cannot freeze the UI; the result arrives as a notice, exactly
// like /doctor and /compact.
func (p *Program) mcpCommand(args []string) tea.Cmd {
	if p.mcp.Servers == nil && p.mcp.Inspect == nil && p.mcp.Apply == nil {
		p.state.Apply(Notice{Text: "MCP is not configured in this session"})
		return nil
	}
	sub := "manage"
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}
	switch sub {
	case "manage":
		if p.mcp.Servers == nil {
			p.state.Apply(Notice{Text: "MCP is not configured in this session"})
			return nil
		}
		rows := p.mcp.Servers()
		p.mcpBefore = make(map[string]bool, len(rows))
		for _, row := range rows {
			p.mcpBefore[row.Name] = row.Enabled
		}
		p.state.Apply(PickerOpened{
			Kind:  PickerMCP,
			Title: "MCP",
			Items: mcpPickerItems(rows),
		})
		return nil
	case "list":
		if p.mcp.Servers == nil {
			p.state.Apply(Notice{Text: "MCP is not configured in this session"})
			return nil
		}
		p.state.Apply(Notice{Text: RenderMCPServers(p.mcp.Servers())})
		return nil
	case "enable", "disable":
		if p.mcp.Apply == nil {
			p.state.Apply(Notice{Text: "applying MCP changes is unavailable in this session"})
			return nil
		}
		target := ""
		if len(args) > 1 {
			target = strings.TrimSpace(args[1])
		}
		if target == "" {
			p.state.Apply(Notice{Text: "usage: /mcp " + sub + " <server>"})
			return nil
		}
		change := MCPChange{Name: target, Enabled: sub == "enable"}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			p.publish(Notice{Text: RenderMCPApplyResults(p.mcp.Apply(ctx, []MCPChange{change}))})
			p.publishIntegrations()
			return nil
		}
	case "inspect", "refresh":
		if p.mcp.Inspect == nil {
			p.state.Apply(Notice{Text: "MCP inspection is unavailable in this session"})
			return nil
		}
		refresh := sub == "refresh"
		target := ""
		if len(args) > 1 {
			target = strings.TrimSpace(args[1])
		}
		if target == "" {
			var servers []MCPServerRow
			if p.mcp.Servers != nil {
				servers = p.mcp.Servers()
			}
			if !refresh {
				if len(servers) == 0 {
					p.state.Apply(Notice{Text: "no MCP servers are configured"})
					return nil
				}
				if len(servers) != 1 {
					p.state.Apply(Notice{Text: "usage: /mcp inspect <server>"})
					return nil
				}
				target = servers[0].Name
			} else {
				var names []string
				for _, server := range servers {
					if server.Enabled {
						names = append(names, server.Name)
					}
				}
				if len(names) == 0 {
					p.state.Apply(Notice{Text: "no enabled MCP servers to refresh"})
					return nil
				}
				return func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
					defer cancel()
					var views []string
					for _, name := range names {
						views = append(views, RenderMCPInspection(p.mcp.Inspect(ctx, name, true)))
					}
					p.publish(Notice{Text: strings.Join(views, "\n\n")})
					p.publishIntegrations()
					return nil
				}
			}
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			p.publish(Notice{Text: RenderMCPInspection(p.mcp.Inspect(ctx, target, refresh))})
			p.publishIntegrations()
			return nil
		}
	default:
		p.state.Apply(Notice{Text: "usage: /mcp [manage|list|inspect <server>|refresh [server]|enable <server>|disable <server>]"})
		return nil
	}
}
