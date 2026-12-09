package catalog

import (
	"os"
	"strconv"
	"strings"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// localCeilingEnv overrides the memory-derived local context ceiling.
//
// It exists because the ceiling is a judgement about the machine, and the
// machine may be shared with other work the runtime cannot see: a user who
// knows their headroom must be able to state it rather than fight a heuristic.
const localCeilingEnv = "OHGO_LOCAL_NUM_CTX"

// localContextStart is the window a local model is budgeted at first.
//
// It sits below the hard ceiling deliberately. A server allocates KV cache for
// the full num_ctx at load, so reserving the ceiling on every request expends
// memory most turns never use; the loop widens the window only when a request
// actually needs it, bounded by the ceiling.
const localContextStart = 16384

// localContextCeiling is the largest window a local runtime may allocate.
//
// The two failures it sits between are symmetric: allocating the model's
// trained window (128k on many tags) expends KV-cache memory the machine may
// not have, which shows up as swap thrash rather than an error, while leaving
// the server's own default in place silently drops the front of a request the
// runtime measured as fitting. Physical memory is the only signal available
// without assuming a model's architecture, so it sets the tier and the
// environment overrides it.
func localContextCeiling(env string, memoryBytes uint64) int {
	if value, err := strconv.Atoi(strings.TrimSpace(env)); err == nil && value > 0 {
		return value
	}
	switch {
	case memoryBytes == 0:
		// Unknown memory is not a reason to starve the model. The upper tier
		// is reachable only by a request that needs it.
		return 32768
	case memoryBytes >= 16<<30:
		return 32768
	case memoryBytes >= 12<<30:
		return 16384
	default:
		return 8192
	}
}

// localContextAllocation resolves the initial window and the expandable
// ceiling a local model is given from its trained window and the machine's
// hard cap.
func localContextAllocation(trained, hardCap int) (start, ceiling int) {
	if trained <= 0 {
		return 0, 0
	}
	ceiling = trained
	if hardCap > 0 && hardCap < ceiling {
		ceiling = hardCap
	}
	start = ceiling
	if start > localContextStart {
		start = localContextStart
	}
	return start, ceiling
}

// ExpandLocalContext raises a local model's allocated context window so a
// request whose fixed overhead exceeds the current allocation can still be
// sent, and reports whether a larger window was available.
//
// The caller's budget and the server's allocation move together: the returned
// model carries the new window and the local transport sends it as num_ctx.
// A hosted model is never expanded — its window is the provider's, not the
// caller's. The model's ceiling already encodes the machine's bound, so this
// function needs no second opinion about memory.
func ExpandLocalContext(model ai.Model, requiredTokens int) (ai.Model, bool) {
	if !model.Local || requiredTokens <= model.ContextWindow {
		return ai.Model{}, false
	}
	limit := model.ContextCeiling
	// The environment bound applies to every allocation, including one the
	// provider would allow: it is the user's statement about this machine.
	if capped := localContextCeiling(os.Getenv(localCeilingEnv), availableMemory()); limit <= 0 || capped < limit {
		limit = capped
	}
	want := roundUpTokens(requiredTokens, 1024)
	if want > limit {
		want = limit
	}
	if want <= model.ContextWindow {
		return ai.Model{}, false
	}
	next := model
	next.ContextWindow = want
	if next.MaxOutputTokens > want {
		next.MaxOutputTokens = want
	}
	return next, true
}

// roundUpTokens rounds a token count up to a page, so an allocation is a
// stable size rather than an artefact of one request's measurement.
func roundUpTokens(tokens, page int) int {
	if page <= 0 || tokens <= 0 {
		return tokens
	}
	return (tokens + page - 1) / page * page
}
