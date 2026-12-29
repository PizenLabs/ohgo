package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// Assistant reasoning/answers must never echo the runtime's redaction marker
// or a raw secret, whether the content is sealed after streaming or filtered
// live across delta boundaries.
func TestSecretMarkersNeverReachAssistantReasoningOrAnswer(t *testing.T) {
	message := ai.AssistantMessage{Content: []ai.ContentBlock{
		ai.ThinkingContent{Thinking: "thinking about $$SECRET1$$ and " + secretBoundaryCanary},
		ai.TextContent{Text: "answer $$SECRET2$$ " + secretBoundaryCanary},
	}}
	sealed := sealAssistantMessageWithPolicy(message, security.DefaultSecretPolicy())
	encoded, _ := json.Marshal(sealed)
	if strings.Contains(string(encoded), "$$SECRET") || strings.Contains(string(encoded), secretBoundaryCanary) {
		t.Fatalf("assistant content retained secret material or marker: %s", encoded)
	}
	if !strings.Contains(sealed.ThinkingText(), security.SecretRedactedText) ||
		!strings.Contains(sealed.Text(), security.SecretRedactedText) {
		t.Fatalf("assistant content lost the neutral redaction text: %+v", sealed)
	}

	var filter secretMarkerFilter
	var live strings.Builder
	for _, delta := range []string{"before $$SEC", "RET1$$ middle ", "$$SECRET2$$ after"} {
		live.WriteString(filter.Write(delta))
	}
	live.WriteString(filter.Flush())
	if strings.Contains(live.String(), "$$SECRET") {
		t.Fatalf("live stream exposed a redaction marker: %q", live.String())
	}
	if live.String() != "before [redacted] middle [redacted] after" {
		t.Fatalf("live stream = %q", live.String())
	}
}
