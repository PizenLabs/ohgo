package tools

import "github.com/PizenLabs/ohgo/internal/control/contract"

// normalizeVerifyReplayArgs builds the semantic identity of a verification
// plan for replay.
//
// The exact wire arguments are not the identity a replay guard needs: a check
// label and a server port are presentation details, not new propositions.
// Renaming a check or restarting the same service on another port previously
// produced a new signature and bypassed the replay cache, so every port and
// command port flag folds to one placeholder and the cosmetic check name is
// dropped. Selectors, URLs paths, commands, assertions, viewports, and
// thresholds stay significant: a different proposition is a different plan.
func normalizeVerifyReplayArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args))
	for key, value := range args {
		switch key {
		case "service":
			if service, ok := value.(map[string]any); ok {
				out[key] = normalizeVerifyServiceArgs(service)
				continue
			}
		case "checks":
			if checks, ok := value.([]any); ok {
				normalized := make([]any, len(checks))
				for i, raw := range checks {
					if check, ok := raw.(map[string]any); ok {
						normalized[i] = normalizeVerifyCheckArgs(check)
						continue
					}
					normalized[i] = normalizeVerifyReplayValue(raw)
				}
				out[key] = normalized
				continue
			}
		}
		out[key] = normalizeVerifyReplayValue(value)
	}
	return out
}

// normalizeVerifyServiceArgs folds the service command's volatile port while
// retaining its program and arguments; readiness URLs fold through the value
// normalizer.
func normalizeVerifyServiceArgs(service map[string]any) map[string]any {
	out := make(map[string]any, len(service))
	for key, value := range service {
		if key == "command" {
			if command, ok := value.(string); ok {
				out[key] = contract.NormalizeCommandStrategy(command)
				continue
			}
		}
		out[key] = normalizeVerifyReplayValue(value)
	}
	return out
}

// normalizeVerifyCheckArgs drops the cosmetic check label and folds volatile
// values in the assertion itself.
func normalizeVerifyCheckArgs(check map[string]any) map[string]any {
	out := make(map[string]any, len(check))
	for key, value := range check {
		if key == "name" {
			continue
		}
		if key == "command" {
			if command, ok := value.(string); ok {
				out[key] = contract.NormalizeCommandStrategy(command)
				continue
			}
		}
		out[key] = normalizeVerifyReplayValue(value)
	}
	return out
}

func normalizeVerifyReplayValue(value any) any {
	switch typed := value.(type) {
	case string:
		return contract.NormalizeVolatileText(typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = normalizeVerifyReplayValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = normalizeVerifyReplayValue(item)
		}
		return out
	case []string:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = contract.NormalizeVolatileText(item)
		}
		return out
	default:
		return value
	}
}
