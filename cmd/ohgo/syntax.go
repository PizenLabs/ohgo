package main

import (
	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
)

// sourceSyntaxCheckerForSettings builds the final source syntax checker from
// the user's opt-in configuration. The checker reads the live settings pointer
// on each completion, so /settings toggles take effect without a restart. The
// built-in Go/JSON/tree-sitter checks remain enabled; only the external JS/TS
// fallback is opt-in.
func sourceSyntaxCheckerForSettings(settings *config.Settings) func(root string, paths []string) []agent.SourceSyntaxIssue {
	return func(root string, paths []string) []agent.SourceSyntaxIssue {
		return tools.CheckSourceSyntaxWithOptions(root, paths, sourceSyntaxOptions(settings))
	}
}

func sourceSyntaxOptions(settings *config.Settings) tools.SourceSyntaxOptions {
	return tools.SourceSyntaxOptions{
		ExternalJSFallback: settings != nil &&
			settings.FinalSyntax != nil &&
			settings.FinalSyntax.ExternalJSFallback,
	}
}

// setFinalSyntaxFallback persists the opt-in JS/TS fallback preference.
func setFinalSyntaxFallback(settings *config.Settings, enabled bool) error {
	if settings == nil {
		return nil
	}
	if enabled {
		settings.FinalSyntax = &config.FinalSyntaxSettings{ExternalJSFallback: true}
	} else {
		settings.FinalSyntax = nil
	}
	return config.Save(*settings)
}
