package main

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/provider/catalog"
	"github.com/PizenLabs/ohgo/internal/suggest"
	"github.com/PizenLabs/ohgo/internal/vcs"
)

// suggestionRunner builds the post-turn suggestion worker over the SUP role's
// connection and the live workspace.
//
// The runner is a function rather than a constructed engine because the SUP
// role is resolved per request: a /model reassignment applies to the next
// suggestion without a restart. It keeps no conversation, so repeated asks
// share nothing but the provider transport.
func suggestionRunner(settings *config.Settings, registry *ai.Registry, workspaceState string, primary func() string) func(context.Context, suggest.Input) (suggest.Suggestion, error) {
	return func(ctx context.Context, input suggest.Input) (suggest.Suggestion, error) {
		resolve := dynamicResolver(ctx, registry)
		model, _, err := resolveSupModel(*settings, resolve)
		if err != nil {
			return suggest.Suggestion{}, err
		}
		// Local optimization: a model already loaded by the primary turn
		// avoids the unload/reload stall a different local model would cause.
		// It applies only when the primary model is served by this machine,
		// which is read from configuration/transport facts, never from a
		// model id.
		if primary != nil {
			if ref := strings.TrimSpace(primary()); ref != "" && localModel(*settings, ref) {
				if local, lerr := resolve(ref); lerr == nil && local.Ref() != model.Ref() {
					model = local
				}
			}
		}
		// The workspace probe runs once before the UI starts. Spawning git from
		// a Bubble Tea command goroutine wedges in this environment; the
		// startup snapshot is the same measured branch/dirty state the header
		// shows and costs no request latency.
		engine := suggest.Engine{
			Stream:    registry.StreamFn(),
			Model:     model,
			Workspace: func() string { return workspaceState },
			Timeout:   suggest.DefaultTimeout,
		}
		return engine.Propose(ctx, input)
	}
}

// localModel reports whether a model reference is served by a provider that
// runs on this machine. It reads the endpoint declaration or the bundled
// provider base URL; a model id is never inspected.
func localModel(settings config.Settings, ref string) bool {
	provider, _, ok := strings.Cut(strings.TrimSpace(ref), "/")
	if !ok || provider == "" {
		return false
	}
	if endpoint, found := settings.Endpoints[provider]; found {
		return loopbackURL(endpoint.BaseURL)
	}
	base, found := catalog.ProviderBaseURL(provider)
	return found && loopbackURL(base)
}

// loopbackURL reports a server on this machine: localhost, a loopback literal,
// or the wildcard address a local server prints when it binds every interface.
func loopbackURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		return true
	}
	return false
}

// workspaceSummary is the measured workspace fact in the suggestion context.
// It is bounded to branch plus dirty counts: the worker decides a next action,
// not a repository survey. A failed probe yields a quiet fallback rather than
// an invented clean tree.
func workspaceSummary(root string) func() string {
	return func() string {
		if strings.TrimSpace(root) == "" {
			return "workspace state unknown"
		}
		repo, err := vcs.Discover(root)
		if err != nil || repo == nil {
			return "not a git repository"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		branch, _ := repo.CurrentBranch(ctx)
		summary, err := repo.Summary(ctx)
		if err != nil {
			if branch != "" {
				return "branch " + branch + "; working tree state unknown"
			}
			return "workspace state unknown"
		}
		parts := []string{}
		if branch != "" {
			parts = append(parts, "branch "+branch)
		}
		switch {
		case summary.Clean():
			parts = append(parts, "working tree clean")
		default:
			parts = append(parts, plural(summary.Total(), "changed file"))
		}
		return strings.Join(parts, "; ")
	}
}

// plural renders a count with a singular or plural noun.
func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(count) + " " + noun + "s"
}

// gitWorkspaceState composes the startup branch and worktree summary into the
// one line the suggestion worker receives.
func gitWorkspaceState(branch, status string) string {
	branch = strings.TrimSpace(branch)
	status = strings.TrimSpace(status)
	switch {
	case branch != "" && status != "":
		return branch + "; " + status
	case branch != "":
		return branch
	case status != "":
		return status
	default:
		return "workspace state unknown"
	}
}
