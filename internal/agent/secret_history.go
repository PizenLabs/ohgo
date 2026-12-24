package agent

import (
	"encoding/json"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// SanitizeHistory applies the default Control Plane secret boundary to
// restored conversation history.
//
// It is used when a durable transcript is replayed into a new run: a secret
// that entered an older session before the boundary existed must not become
// model-visible again, and replayed tool calls must not carry raw values.
func SanitizeHistory(messages []Message) []Message {
	return SanitizeHistoryWithPolicy(messages, security.DefaultSecretPolicy())
}

// SanitizeHistoryWithPolicy is SanitizeHistory with an explicit policy.
//
// Human-authored user turns are preserved as written (the human is the
// authority for their own input). Assistant text/thinking, tool calls, and
// tool results are sanitized because they may contain project-derived data.
func SanitizeHistoryWithPolicy(messages []Message, policy security.SecretPolicy) []Message {
	policy = policy.Normalized()
	if !policy.Active() || len(messages) == 0 {
		return messages
	}
	out := make([]Message, len(messages))
	for i, message := range messages {
		out[i] = sealHistoryMessage(message, policy)
	}
	return out
}

func sealHistoryMessage(message Message, policy security.SecretPolicy) Message {
	ctx := security.SecretContext{Tool: "history"}
	switch typed := message.(type) {
	case ToolResultMessage:
		content := make([]ai.ContentBlock, len(typed.Content))
		copy(content, typed.Content)
		changed := false
		for i, block := range content {
			switch b := block.(type) {
			case ai.TextContent:
				sealed := policy.ScanSecrets(b.Text, ctx).Text
				if sealed != b.Text {
					content[i] = ai.TextContent{Text: sealed}
					changed = true
				}
			case ai.ToolResultContent:
				sealed := policy.ScanSecrets(b.Text, ctx).Text
				if sealed != b.Text {
					b.Text = sealed
					content[i] = b
					changed = true
				}
			}
		}
		if changed {
			typed.Content = content
		}
		return typed
	case AssistantMessage:
		message := typed.Message
		content := make([]ai.ContentBlock, len(message.Content))
		copy(content, message.Content)
		changed := false
		for i, block := range content {
			switch b := block.(type) {
			case ai.TextContent:
				sealed := policy.ScanSecrets(b.Text, ctx).Text
				if sealed != b.Text {
					content[i] = ai.TextContent{Text: sealed}
					changed = true
				}
			case ai.ThinkingContent:
				sealed := policy.ScanSecrets(b.Thinking, ctx).Text
				if sealed != b.Thinking {
					b.Thinking = sealed
					content[i] = b
					changed = true
				}
			case ai.ToolCall:
				if len(b.Arguments) == 0 {
					continue
				}
				sealed, _, _, _ := sealValueWithPolicy(b.Arguments, policy, ctx)
				args, ok := sealed.(map[string]any)
				if !ok {
					continue
				}
				// Compare shallowly through the sanitized copy; the helper
				// returns a new map only when something changed.
				if !sameArguments(b.Arguments, args) {
					b.Arguments = args
					content[i] = b
					changed = true
				}
			}
		}
		if changed {
			message.Content = content
		}
		return AssistantMessage{Message: message}
	default:
		return message
	}
}

// sameArguments reports whether two argument maps carry the same values.
// Maps are JSON-shaped; a JSON marshal comparison is deterministic and cheap
// for the small argument trees a tool call carries.
func sameArguments(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	aj, aerr := json.Marshal(a)
	bj, berr := json.Marshal(b)
	if aerr != nil || berr != nil {
		return false
	}
	return string(aj) == string(bj)
}

// sealCompactionResult applies the boundary to a compaction output. The
// summary and rebuilt conversation are the only model-visible results of a
// compaction; scanning them once guarantees a summarizer or restored history
// cannot reintroduce a raw secret.
func sealCompactionResult(result CompactResult) CompactResult {
	policy := security.DefaultSecretPolicy()
	if result.Summary != "" {
		result.Summary = policy.ScanSecrets(result.Summary, security.SecretContext{Tool: "compaction"}).Text
	}
	if len(result.Messages) > 0 {
		result.Messages = sanitizeCompactionMessagesWithPolicy(result.Messages, policy)
	}
	return result
}

// sanitizeCompactionMessagesWithPolicy scans every message in a compaction
// input or output. Unlike restored history, the compaction model also sees the
// user-role summary and preserved turns, so no role is exempt.
func sanitizeCompactionMessagesWithPolicy(messages []Message, policy security.SecretPolicy) []Message {
	policy = policy.Normalized()
	if !policy.Active() || len(messages) == 0 {
		return messages
	}
	ctx := security.SecretContext{Tool: "compaction"}
	out := make([]Message, len(messages))
	for i, message := range messages {
		if user, ok := message.(UserMessage); ok {
			user.Text = policy.ScanSecrets(user.Text, ctx).Text
			out[i] = user
			continue
		}
		out[i] = sealHistoryMessage(message, policy)
	}
	return out
}

// sanitizeCompactionMessages is the default-policy compaction input guard.
func sanitizeCompactionMessages(messages []Message) []Message {
	return sanitizeCompactionMessagesWithPolicy(messages, security.DefaultSecretPolicy())
}
