package cognition

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// ExperienceAdvisor is the optional seam through which promoted execution
// experience may influence a projection.
//
// It is deliberately narrow. An advisor sees the task shape, evidence,
// execution summary, sufficiency verdict, the already-constructed tool surface,
// and the completed turns. It may return tool names to move earlier and bounded
// advisory hints. It cannot add a tool, remove a tool, authorize a call, change
// evidence, alter sufficiency, or decide completion.
type ExperienceAdvisor interface {
	Advise(AdviceRequest) Advice
}

// AdviceRequest is the read-only state an advisor may consult.
type AdviceRequest struct {
	// TaskID is the current task identity, when known. It binds a prediction
	// to the run that will be judged; it is not authority.
	TaskID      string
	Shape       TaskShape
	Evidence    *EvidenceState
	Execution   ExecutionState
	Sufficiency Sufficiency
	Tools       []agent.Tool
	Turns       []agent.Turn
}

// Advice is an advisory recommendation from promoted experience.
type Advice struct {
	// PreferredTools names tools already in the request's offered set.
	//
	// The projection renders them as one advisory line, never as a reordering
	// of the tool definitions. Tool definitions precede the conversation on
	// every wire protocol, so reordering them between turns invalidates the
	// provider's whole cached prefix to convey a preference the guidance line
	// carries for free.
	PreferredTools []string
	// Hints are bounded advisory lines for the runtime state block.
	Hints []string
	// Matched names the promoted records that produced this advice, for audit.
	Matched []string
}

// Empty reports whether the advice has no effect.
func (a Advice) Empty() bool {
	return len(a.PreferredTools) == 0 && len(a.Hints) == 0
}

// adviceFor consults the optional advisor and bounds its output.
func adviceFor(advisor ExperienceAdvisor, taskID string, shape TaskShape, evidence *EvidenceState, execution ExecutionState, suff Sufficiency, tools []agent.Tool, turns []agent.Turn) (advice Advice) {
	if advisor == nil {
		return Advice{}
	}
	// Experience is an optimization, never a prerequisite for correctness. A
	// faulty advisor degrades to cold start rather than aborting the turn.
	defer func() {
		if recover() != nil {
			advice = Advice{}
		}
	}()
	advice = advisor.Advise(AdviceRequest{
		TaskID:      taskID,
		Shape:       shape,
		Evidence:    evidence,
		Execution:   execution,
		Sufficiency: suff,
		Tools:       tools,
		Turns:       turns,
	})
	return boundAdvice(advice)
}

// boundAdvice keeps an advisor from crowding the state block or repeating a
// preferred tool. It never widens the effect vocabulary.
func boundAdvice(advice Advice) Advice {
	out := Advice{}
	seen := make(map[string]bool, len(advice.PreferredTools))
	for _, tool := range advice.PreferredTools {
		tool = strings.TrimSpace(tool)
		if tool == "" || seen[tool] {
			continue
		}
		seen[tool] = true
		out.PreferredTools = append(out.PreferredTools, tool)
		if len(out.PreferredTools) >= 8 {
			break
		}
	}
	for _, hint := range advice.Hints {
		hint = strings.TrimSpace(hint)
		if hint == "" {
			continue
		}
		out.Hints = append(out.Hints, bound(hint, 240))
		if len(out.Hints) >= 3 {
			break
		}
	}
	for _, id := range advice.Matched {
		id = strings.TrimSpace(id)
		if id != "" {
			out.Matched = append(out.Matched, id)
		}
		if len(out.Matched) >= 8 {
			break
		}
	}
	return out
}
