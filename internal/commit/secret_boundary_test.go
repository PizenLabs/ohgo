package commit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// The commit proposal is a direct provider call outside the agent loop. Its
// diff evidence still crosses the Control Plane secret boundary before the
// model request is serialized.
func TestCommitProviderRequestSealsOrdinaryFileSecret(t *testing.T) {
	const canary = "OHGO_TEST_SECRET_7f3d9c1e2b3a4c5d6e7f8091"
	repo := newTestRepo(t)
	initialCommit(t, repo, "a.txt", "one\n")
	writeTestFile(t, repo, "a.txt", "one\nDATABASE_PASSWORD="+canary+"\n")
	var requests []ai.Request
	service := &Service{
		Root:  repo,
		Model: ai.Model{Provider: "test", ID: "commit-model", API: "test"},
		Stream: func(_ context.Context, req ai.Request) (*ai.Stream, error) {
			requests = append(requests, req)
			return ai.NewCompletedStream(ai.AssistantMessage{
				Content: []ai.ContentBlock{ai.TextContent{Text: "feat(scope): update a\n\n- update a"}},
			}), nil
		},
	}
	snapshot, err := service.Propose(context.Background())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if strings.Contains(snapshot.Snapshot.Evidence(), canary) {
		t.Fatalf("commit evidence retained raw secret: %s", snapshot.Snapshot.Evidence())
	}
	if len(requests) == 0 {
		t.Fatal("commit model was not invoked")
	}
	for i, req := range requests {
		body, _ := json.Marshal(req)
		if strings.Contains(string(body), canary) {
			t.Fatalf("commit provider request %d leaked raw secret: %s", i, body)
		}
		if !strings.Contains(string(body), "$$SECRET") {
			t.Fatalf("commit provider request %d lost redaction marker: %s", i, body)
		}
		if !strings.Contains(string(body), "DATABASE_PASSWORD") {
			t.Fatalf("commit provider request %d lost safe context: %s", i, body)
		}
	}
}
