package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ToolCallArgumentError classifies a streamed tool call whose argument JSON
// could not be decoded.
//
// It is deliberately a distinct failure class, not a generic stream error:
// the transport succeeded and the model produced a call, but the call is not
// executable. The runtime must not execute it, must not treat the task as a
// failed run, and must be able to tell a truncated payload from a malformed
// one so its recovery instruction is truthful.
type ToolCallArgumentError struct {
	// Tool is the call's name when it was known before decoding failed.
	Tool string
	// Incomplete reports that the payload ended before the JSON value did.
	// A truncated write is the common case; the bytes are not malformed, they
	// are unfinished.
	Incomplete bool
	// OutputLimit reports that the provider said the response stopped at the
	// model's output ceiling. It is evidence that retrying the identical
	// payload would truncate again, so the recovery must reduce or split it.
	OutputLimit bool
	// LimitExceeded reports that the runtime aborted the stream because the
	// argument payload crossed the post-failure hard byte cap. It is a
	// harness-enforced bound, distinct from a provider finish reason.
	LimitExceeded bool
	// ArgumentBytes is the accumulated raw argument JSON size observed for
	// this call, or the partial size when decoding failed. It makes truncation
	// diagnostics distinguish a small malformed call from an oversized one.
	ArgumentBytes int
	// FinishReason is the provider's raw stop/finish reason when it reported
	// one. Empty means the stream ended without one, which is itself evidence:
	// an incomplete payload then was not necessarily a provider output-limit
	// stop.
	FinishReason string
	// Limit is the hard byte cap that triggered LimitExceeded.
	Limit int
	// Err is the underlying decode error, retained for diagnostics.
	Err error
}

func (e *ToolCallArgumentError) Error() string {
	name := "a tool call"
	if e.Tool != "" {
		name = fmt.Sprintf("tool call %q", e.Tool)
	}
	reason := "its arguments could not be decoded"
	if e.Incomplete {
		reason = "its argument JSON is incomplete"
	}
	if e.LimitExceeded {
		reason = fmt.Sprintf("its argument JSON exceeded the %d-byte recovery limit at %d bytes", e.Limit, e.ArgumentBytes)
	}
	if e.OutputLimit {
		reason += " (the response hit the model's output limit)"
	}
	if e.ArgumentBytes > 0 || e.FinishReason != "" || e.LimitExceeded {
		finish := e.FinishReason
		if finish == "" {
			finish = "unset"
		}
		reason += fmt.Sprintf(" [%d argument bytes, finish_reason=%s]", e.ArgumentBytes, finish)
	}
	return "ai: " + name + ": " + reason
}

// Unwrap exposes the decoder error to errors.Is/As without making it the
// classification: the runtime switches on ToolCallArgumentError first.
func (e *ToolCallArgumentError) Unwrap() error { return e.Err }

// decodeJSONArgs decodes accumulated tool-call argument fragments.
//
// It returns a non-nil map for an empty or whitespace-only payload, because a
// tool with no parameters legitimately streams no argument text. A truncated
// payload is reported as an incomplete ToolCallArgumentError rather than a
// generic syntax error; the decoder is used instead of json.Unmarshal because
// it exposes io.ErrUnexpectedEOF for the truncated case.
func decodeJSONArgs(raw string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	var args map[string]any
	if err := decoder.Decode(&args); err != nil {
		incomplete := errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
		return nil, &ToolCallArgumentError{
			Incomplete:    incomplete,
			ArgumentBytes: len(raw),
			Err:           err,
		}
	}
	// A complete value followed by another token is not one argument object.
	// It is a malformed envelope, not a truncation, and must not execute.
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			err = errors.New("trailing data after the argument object")
		}
		return nil, &ToolCallArgumentError{
			Incomplete:    false,
			ArgumentBytes: len(raw),
			Err:           err,
		}
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

// classifyToolArgumentError attaches the call identity and the provider's
// output-limit verdict to a decode failure. It preserves an existing typed
// error so the classification is created once.
func classifyToolArgumentError(tool string, stopReason StopReason, err error) error {
	return classifyToolArgumentErrorWithFinish(tool, stopReason, string(stopReason), err)
}

// classifyToolArgumentErrorWithFinish is the same classification when the
// provider can supply its raw finish/stop reason. Keeping the raw value
// separates a truncated provider response from a stream that ended without a
// reason, which is the diagnostic question behind a repeated incomplete call.
func classifyToolArgumentErrorWithFinish(tool string, stopReason StopReason, finishReason string, err error) error {
	var argumentErr *ToolCallArgumentError
	if !errors.As(err, &argumentErr) {
		return err
	}
	if argumentErr.Tool == "" {
		argumentErr.Tool = tool
	}
	if argumentErr.FinishReason == "" {
		argumentErr.FinishReason = finishReason
	}
	argumentErr.OutputLimit = argumentErr.OutputLimit || stopReason == StopMaxTokens
	return argumentErr
}
