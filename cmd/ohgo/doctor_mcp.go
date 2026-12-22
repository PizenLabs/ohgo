package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/mcp"
	"github.com/PizenLabs/ohgo/internal/external/knowledge"
)

// mcpDoctorProbeTimeout bounds one live diagnostic discovery. The manager
// remains lazy: only --mcp opens an enabled server, and every probe runs
// concurrently under this deadline. The manager is closed after the check.
const mcpDoctorProbeTimeout = mcp.DefaultTimeout

// mcpDoctorProbe is the live discovery seam for the MCP check.
type mcpDoctorProbe func(context.Context, *mcp.Manager, string) (mcp.Discovery, error)

func discoverDoctorMCP(ctx context.Context, manager *mcp.Manager, server string) (mcp.Discovery, error) {
	return manager.Discover(ctx, server, mcp.Meter{})
}

// doctorMCPServer is one configured MCP server in the diagnostic view.
type doctorMCPServer struct {
	Name            string `json:"name"`
	Enabled         bool   `json:"enabled"`
	Transport       string `json:"transport"`
	Trust           string `json:"trust"`
	State           string `json:"state"`
	Capabilities    int    `json:"capabilities,omitempty"`
	Truncated       bool   `json:"truncated,omitempty"`
	TruncatedReason string `json:"truncated_reason,omitempty"`
	FailureClass    string `json:"failure_class,omitempty"`
	Error           string `json:"error,omitempty"`
}

// doctorMCP is the MCP server section of the doctor diagnosis.
type doctorMCP struct {
	Servers []doctorMCPServer `json:"servers"`
}

// collectMCPDoctorReport reports configured MCP servers. Configuration is
// always inspected without connecting. A live probe discovers enabled servers
// through the shared manager, bounded and concurrent, and classifies each
// outcome: healthy, disabled, misconfigured, unavailable, unauthorized,
// unsupported, or failed.
func collectMCPDoctorReport(settings config.Settings, opts options, configErr string, probe bool, probeFn mcpDoctorProbe) (doctorReport, doctorMCP) {
	report := doctorReport{Section: doctorSectionIntelligence, Name: "mcp"}
	detail := doctorMCP{}
	if settings.MCP == nil {
		report.Status = doctorStatusOptional
		report.Detail = "no MCP servers configured"
		report.Verbose = "no MCP servers configured; add servers under mcp.servers in ~/.ohgo/settings.json"
		return report, detail
	}
	servers := settings.MCP.Servers
	if len(servers) == 0 {
		report.Status = doctorStatusWarn
		report.Detail = "MCP configuration has no servers"
		report.Verbose = "mcp block is present without servers; add a server or remove the block in ~/.ohgo/settings.json"
		return report, detail
	}

	detail.Servers = make([]doctorMCPServer, 0, len(servers))
	enabled, disabled := 0, 0
	for _, server := range servers {
		name := strings.TrimSpace(server.Name)
		if name == "" {
			name = "(unnamed)"
		}
		transport := strings.TrimSpace(server.Transport)
		if transport == "" {
			transport = string(mcp.TransportStdio)
		}
		row := doctorMCPServer{
			Name:      name,
			Enabled:   server.IsEnabled(),
			Transport: transport,
			Trust:     string(mcp.ParseTrust(server.Trust)),
		}
		if !row.Enabled {
			row.State = "disabled"
			disabled++
		} else {
			row.State = "configured"
			enabled++
		}
		detail.Servers = append(detail.Servers, row)
	}

	if configErr != "" {
		bounded := boundedMCPError(errors.New(configErr))
		for index := range detail.Servers {
			if detail.Servers[index].Enabled {
				detail.Servers[index].State = "misconfigured"
				detail.Servers[index].Error = bounded
			}
		}
		report.Status = doctorStatusWarn
		report.Detail = fmt.Sprintf("%d MCP server(s) configured; configuration error", len(servers))
		report.Verbose = "MCP configuration error: " + bounded + "; fix ~/.ohgo/settings.json"
		return report, detail
	}
	if enabled == 0 {
		report.Status = doctorStatusOptional
		report.Detail = fmt.Sprintf("%d MCP server(s) configured; 0 enabled", len(servers))
		report.Verbose = mcpServerSummary(detail.Servers)
		return report, detail
	}

	report.Status = doctorStatusOK
	report.Detail = fmt.Sprintf("%d MCP server(s) configured: %s",
		len(servers), compactList(enabledMCPServerNames(detail.Servers), 4))
	report.Verbose = mcpServerSummary(detail.Servers) + "; live health is probed by --mcp"
	if !probe {
		return report, detail
	}

	manager := (*mcp.Manager)(nil)
	if opts.mcpRuntime != nil {
		manager = opts.mcpRuntime.getManager()
	}
	if manager == nil {
		for index := range detail.Servers {
			if detail.Servers[index].Enabled {
				detail.Servers[index].State = "unavailable"
				detail.Servers[index].Error = "MCP manager is unavailable"
			}
		}
		report.Status = doctorStatusWarn
		report.Detail = "MCP health probe unavailable: no enabled manager"
		report.Verbose = mcpServerSummary(detail.Servers)
		return report, detail
	}
	if probeFn == nil {
		probeFn = discoverDoctorMCP
	}

	type probeResult struct {
		discovery mcp.Discovery
		err       error
	}
	results := make([]probeResult, len(detail.Servers))
	var wait sync.WaitGroup
	for index := range detail.Servers {
		if !detail.Servers[index].Enabled || detail.Servers[index].State != "configured" {
			continue
		}
		wait.Add(1)
		go func(index int, server string) {
			defer wait.Done()
			ctx, cancel := context.WithTimeout(context.Background(), mcpDoctorProbeTimeout)
			defer cancel()
			results[index].discovery, results[index].err = probeFn(ctx, manager, server)
		}(index, detail.Servers[index].Name)
	}
	wait.Wait()

	healthy, failed := 0, 0
	var failedNames []string
	for index := range detail.Servers {
		row := &detail.Servers[index]
		if !row.Enabled || row.State != "configured" {
			continue
		}
		if results[index].err != nil {
			row.State, row.FailureClass, row.Error = mcpProbeFailure(results[index].err)
			failed++
			failedNames = append(failedNames, row.Name)
			continue
		}
		row.State = "healthy"
		row.Capabilities = len(results[index].discovery.Capabilities)
		row.Truncated = results[index].discovery.Truncated
		row.TruncatedReason = results[index].discovery.Reason
		healthy++
	}

	report.Verbose = mcpServerSummary(detail.Servers)
	if failed > 0 {
		report.Status = doctorStatusWarn
		report.Detail = fmt.Sprintf("%d of %d enabled MCP server(s) healthy; %d failed (%s)",
			healthy, healthy+failed, failed, compactList(failedNames, 3))
		report.Verbose += "; inspect with /mcp inspect <server> or fix ~/.ohgo/settings.json"
	} else {
		report.Status = doctorStatusOK
		report.Detail = fmt.Sprintf("%d MCP server(s) healthy", healthy)
	}
	return report, detail
}

// mcpProbeFailure maps a discovery failure onto the capability taxonomy. The
// structured knowledge failure class is preserved verbatim; only state names
// are normalized for the doctor.
func mcpProbeFailure(err error) (state, class, message string) {
	state = "failed"
	var failure knowledge.Failure
	if errors.As(err, &failure) {
		class = string(failure.Class)
		switch failure.Class {
		case knowledge.FailureUnavailable:
			state = "unavailable"
		case knowledge.FailureAuthentication:
			state = "unauthorized"
		case knowledge.FailureUnsupported:
			state = "unsupported"
		case knowledge.FailureNotConfigured:
			state = "misconfigured"
		}
	}
	return state, class, boundedMCPError(err)
}

func enabledMCPServerNames(servers []doctorMCPServer) []string {
	names := make([]string, 0, len(servers))
	for _, server := range servers {
		if server.Enabled {
			names = append(names, server.Name)
		}
	}
	return names
}

// mcpServerSummary renders every configured server with its state. No command,
// URL, header, or environment value is included; trust and transport are the
// same non-secret metadata the /mcp panel shows.
func mcpServerSummary(servers []doctorMCPServer) string {
	parts := make([]string, 0, len(servers))
	for _, server := range servers {
		part := fmt.Sprintf("%s (%s; %s; trust %s; state %s",
			server.Name, boolWord(server.Enabled, "enabled", "disabled"),
			server.Transport, server.Trust, server.State)
		if server.State == "healthy" {
			part += fmt.Sprintf("; %d capabilities", server.Capabilities)
			if server.Truncated {
				part += "; truncated"
				if server.TruncatedReason != "" {
					part += ": " + server.TruncatedReason
				}
			}
		}
		if server.FailureClass != "" {
			part += "; class " + server.FailureClass
		}
		if server.Error != "" {
			part += "; " + server.Error
		}
		part += ")"
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func boolWord(value bool, yes, no string) string {
	if value {
		return yes
	}
	return no
}

func mcpServerDetail(server doctorMCPServer) string {
	if server.Error != "" {
		return server.Error
	}
	if server.State == "healthy" {
		detail := fmt.Sprintf("%d capabilities", server.Capabilities)
		if server.Truncated {
			detail += "; truncated"
			if server.TruncatedReason != "" {
				detail += ": " + server.TruncatedReason
			}
		}
		return detail
	}
	return server.State
}

// renderDoctorMCPDetails prints the --mcp drill-down.
func renderDoctorMCPDetails(out io.Writer, detail doctorMCP) {
	_, _ = fmt.Fprintf(out, "\nMCP Servers (%d)\n", len(detail.Servers))
	if len(detail.Servers) == 0 {
		_, _ = fmt.Fprintln(out, "  no MCP servers configured")
		return
	}
	_, _ = fmt.Fprintf(out, "  %-24s %-14s %-7s %-15s %-10s %-12s %s\n",
		"SERVER", "STATE", "ENABLED", "TRANSPORT", "TRUST", "CAPABILITIES", "DETAIL")
	for _, server := range detail.Servers {
		capabilities := "-"
		if server.State == "healthy" {
			capabilities = fmt.Sprintf("%d", server.Capabilities)
		}
		_, _ = fmt.Fprintf(out, "  %-24s %-14s %-7s %-15s %-10s %-12s %s\n",
			server.Name,
			server.State,
			boolWord(server.Enabled, "yes", "no"),
			server.Transport,
			server.Trust,
			capabilities,
			mcpServerDetail(server))
	}
}
