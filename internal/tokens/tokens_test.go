package tokens

import (
	"strings"
	"testing"
)

const testEncoding = "unit-test-bytes"

type byteTokenizer struct{}

func (byteTokenizer) Count(text string) int { return len(text) }
func (byteTokenizer) Exact() bool           { return true }

func TestTokenizerForUnknownEncodingFallsBackToHeuristic(t *testing.T) {
	for _, encoding := range []string{"", "   ", "unregistered-encoding"} {
		tokenizer := TokenizerFor(encoding)
		if tokenizer == nil {
			t.Fatalf("TokenizerFor(%q) returned nil", encoding)
		}
		if tokenizer.Exact() {
			t.Errorf("TokenizerFor(%q) claims an exact count for an unknown encoding", encoding)
		}
		if got, want := tokenizer.Count("abcdefgh"), Count("abcdefgh", ModeEstimate); got != want {
			t.Errorf("TokenizerFor(%q).Count = %d, want heuristic %d", encoding, got, want)
		}
	}
}

func TestRegisteredTokenizerResolvesAndRestores(t *testing.T) {
	restore := RegisterTokenizer(testEncoding, byteTokenizer{})
	t.Cleanup(restore)

	resolved := TokenizerFor(testEncoding)
	if !resolved.Exact() {
		t.Fatal("registered tokenizer did not report exact")
	}
	if got := resolved.Count("abcdefgh"); got != 8 {
		t.Errorf("registered count = %d, want 8 bytes", got)
	}

	// Restoring must return the encoding to the heuristic fallback, and the
	// restore function is idempotent so cleanup cannot erase another test.
	restore()
	restore()
	fallback := TokenizerFor(testEncoding)
	if fallback.Exact() {
		t.Error("restored encoding still reports an exact tokenizer")
	}
	if got := fallback.Count("abcdefgh"); got != 2 {
		t.Errorf("restored count = %d, want the 2-token heuristic", got)
	}
}

func TestCountBlocksWithCountsFraming(t *testing.T) {
	texts := []string{"a", "bb"}
	const wantExact = 4 + (3 + 1) + (3 + 2)
	if got := CountBlocksWith(byteTokenizer{}, texts, ModeEstimate); got != wantExact {
		t.Errorf("CountBlocksWith = %d, want %d including framing", got, wantExact)
	}
	if got := CountBlocksWith(nil, texts, ModeEstimate); got != CountBlocks(texts, ModeEstimate) {
		t.Errorf("nil CountBlocksWith = %d, want legacy %d", got, CountBlocks(texts, ModeEstimate))
	}
}

func TestTruncateToBudgetWithExactTokenizerFits(t *testing.T) {
	text := strings.Repeat("界", 20)
	got := TruncateToBudgetWith(byteTokenizer{}, text, 10)
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("result %q does not mark the truncation", got)
	}
	if count := (byteTokenizer{}).Count(got); count > 10 {
		t.Errorf("truncated count = %d, want <= 10", count)
	}
}
