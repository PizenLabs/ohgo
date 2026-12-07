package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ResponsesDefaultBaseURL is the official OpenAI endpoint root. A catalog row
// always names its own base; this keeps a bare model callable.
const ResponsesDefaultBaseURL = "https://api.openai.com/v1"

// OpenAIResponsesProvider implements the OpenAI Responses API over SSE.
//
// The transport exists because a Chat Completions shim that translates into
// the Responses protocol cannot be trusted with tool results: OpenCode Go's
// bridge accepts the non-standard `output` field on a tool message but delivers
// an empty function output to the model, and a non-empty standard `content`
// field fails its translation. Models whose catalog entry declares the
// `responses` protocol speak the native shape, where a function_call_output
// item carries the tool text directly.
type OpenAIResponsesProvider struct {
	// Client is the HTTP client used for every request.
	Client *http.Client
	// APIKey is the credential sent as Authorization: Bearer.
	APIKey string
	// Organization is forwarded as OpenAI-Organization when non-empty.
	Organization string
	// BaseURL is the protocol root; /responses is appended. It is the
	// endpoint the catalog's `api.responses.base_url` names, not a chat route.
	BaseURL string
	// ExtraHeaders are sent with every request.
	ExtraHeaders map[string]string
	// SessionID is the fallback session identity for a request that does not
	// carry one.
	SessionID string
}

// NewOpenAIResponsesProvider returns a provider for the given credential.
func NewOpenAIResponsesProvider(apiKey string) *OpenAIResponsesProvider {
	return &OpenAIResponsesProvider{Client: newHTTPClient(DefaultResponseHeaderTimeout), APIKey: apiKey}
}

type responsesRequest struct {
	Model        string           `json:"model"`
	Instructions string           `json:"instructions,omitempty"`
	Input        []responsesInput `json:"input"`
	Tools        []responsesTool  `json:"tools,omitempty"`
	ToolChoice   any              `json:"tool_choice,omitempty"`
	// MaxOutputTokens is the Responses spelling of the completion cap.
	MaxOutputTokens int                 `json:"max_output_tokens,omitempty"`
	Temperature     *float64            `json:"temperature,omitempty"`
	Stop            []string            `json:"stop,omitempty"`
	Reasoning       *responsesReasoning `json:"reasoning,omitempty"`
	// Store is explicit: this transport replays the whole conversation, so
	// server-side response state would only duplicate history off-machine.
	Store  bool `json:"store"`
	Stream bool `json:"stream"`
}

type responsesReasoning struct {
	Effort string `json:"effort"`
}

// responsesInput is one Responses input item. The union is serialized by the
// fields that apply to its type: a message uses Role/Content, a function call
// uses CallID/Name/Arguments, and a function call output uses CallID/Output.
type responsesInput struct {
	Type      string          `json:"type,omitempty"`
	Role      string          `json:"role,omitempty"`
	Content   []responsesPart `json:"content,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Output    *string         `json:"output,omitempty"`
}

type responsesPart struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type responsesTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

// Stream implements Provider.
func (p *OpenAIResponsesProvider) Stream(ctx context.Context, req Request) (*Stream, error) {
	if p.Client == nil {
		p.Client = newHTTPClient(DefaultResponseHeaderTimeout)
	}
	base := p.BaseURL
	if base == "" {
		base = ResponsesDefaultBaseURL
	}

	instructions, input, err := toResponsesInput(req.Messages, req.System)
	if err != nil {
		return nil, err
	}
	tools := toResponsesTools(req.Tools)
	choice, tools := toResponsesToolChoice(req.ToolChoice, tools)
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens(req.Model)
	}

	body := responsesRequest{
		Model:           req.Model.ID,
		Instructions:    instructions,
		Input:           input,
		Tools:           tools,
		ToolChoice:      choice,
		MaxOutputTokens: maxTokens,
		Store:           false,
		Stream:          true,
	}
	if req.Temperature != nil {
		body.Temperature = req.Temperature
	}
	body.Stop = append([]string(nil), req.Stop...)
	if req.Reasoning && req.Model.Reasoning && req.ReasoningEffort != "" {
		body.Reasoning = &responsesReasoning{Effort: req.ReasoningEffort}
	}

	headers := map[string]string{}
	if p.APIKey != "" {
		headers["Authorization"] = "Bearer " + p.APIKey
	}
	if p.Organization != "" {
		headers["OpenAI-Organization"] = p.Organization
	}
	for key, value := range p.ExtraHeaders {
		if value != "" {
			headers[key] = value
		}
	}
	if header := req.Model.SessionHeader; header != "" {
		if session := sessionIdentity(req.SessionID, p.SessionID); session != "" {
			headers[header] = session
		}
	}

	resp, err := doJSON(ctx, p.Client, strings.TrimRight(base, "/")+"/responses", body, headers)
	if err != nil {
		return nil, err
	}

	stream := newStream(64)
	go func() {
		defer func() { _ = resp.Body.Close() }()
		state := newResponsesAccumulator(req.Model)

		streamErr := readSSE(ctx, resp.Body, func(event sseEvent) error {
			if err := state.apply(event); err != nil {
				return err
			}
			for _, pending := range state.pending {
				if !stream.publish(ctx, pending) {
					return ctx.Err()
				}
			}
			state.pending = nil
			return nil
		})

		if streamErr == nil && !state.completed {
			streamErr = errors.New("ai: responses stream ended before response.completed")
		}
		if streamErr != nil {
			partial := state.partialMessage()
			partial.StopReason = StopError
			partial.ErrorMessage = streamErr.Error()
			stream.finish(partial, streamErr)
			return
		}

		// A completed response is authoritative. Publish any content the
		// gateway only reported in its final object, so a consumer that builds
		// its transcript from deltas still sees the whole answer.
		for _, event := range state.missingEvents() {
			if !stream.publish(ctx, event) {
				stream.finish(state.partialMessage(), ctx.Err())
				return
			}
		}
		msg, err := state.finalMessage()
		if err != nil {
			msg.StopReason = StopError
			msg.ErrorMessage = err.Error()
			stream.finish(msg, err)
			return
		}
		stream.publish(ctx, EventDone{Message: msg})
		stream.finish(msg, nil)
	}()

	return stream, nil
}

// toResponsesInput converts the canonical conversation into Responses input
// items.
//
// An assistant turn is not one message item: the protocol replays its visible
// text as a message and every tool call as a separate function_call item, which
// the following function_call_output answers by call id. A tool result's text
// travels in Output, the field the Responses protocol defines and delivers.
func toResponsesInput(messages []Message, system []SystemPromptBlock) (string, []responsesInput, error) {
	instructions := joinSystem(system)
	out := make([]responsesInput, 0, len(messages))

	for _, msg := range messages {
		switch m := msg.(type) {
		case UserMessage:
			parts, err := toResponsesUserParts(m.Content)
			if err != nil {
				return "", nil, err
			}
			out = append(out, responsesInput{Role: "user", Content: parts})
		case AssistantMessage:
			if text := m.Text(); text != "" {
				out = append(out, responsesInput{
					Role:    "assistant",
					Content: []responsesPart{{Type: "output_text", Text: text}},
				})
			}
			for _, call := range m.ToolCalls() {
				out = append(out, responsesInput{
					Type:      "function_call",
					CallID:    call.ID,
					Name:      call.Name,
					Arguments: marshalToolArguments(call.Arguments),
				})
			}
		case ToolResultMessage:
			text := m.Text()
			out = append(out, responsesInput{
				Type:   "function_call_output",
				CallID: m.ToolCallID,
				Output: &text,
			})
		case RuntimeStateMessage:
			// Responses has no runtime role, so the briefing travels as a user
			// message and carries its own envelope, matching every other
			// transport.
			if m.Text != "" {
				out = append(out, responsesInput{
					Role:    "user",
					Content: []responsesPart{{Type: "input_text", Text: m.Text}},
				})
			}
		default:
			return "", nil, fmt.Errorf("ai: unsupported message type %T", msg)
		}
	}
	return instructions, out, nil
}

func toResponsesUserParts(content []ContentBlock) ([]responsesPart, error) {
	parts := make([]responsesPart, 0, len(content))
	for _, block := range content {
		switch b := block.(type) {
		case TextContent:
			if b.Text == "" {
				continue
			}
			parts = append(parts, responsesPart{Type: "input_text", Text: b.Text})
		case ImageContent:
			parts = append(parts, responsesPart{
				Type:     "input_image",
				ImageURL: "data:" + b.MediaType + ";base64," + b.base64(),
			})
		default:
			return nil, fmt.Errorf("ai: unsupported user content block %T", block)
		}
	}
	if len(parts) == 0 {
		return nil, errors.New("ai: user message has no sendable content")
	}
	return parts, nil
}

func toResponsesTools(specs []ToolSpec) []responsesTool {
	if len(specs) == 0 {
		return nil
	}
	out := make([]responsesTool, 0, len(specs))
	for _, spec := range specs {
		schema := spec.Parameters
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out = append(out, responsesTool{
			Type:        "function",
			Name:        spec.Name,
			Description: spec.Description,
			Parameters:  schema,
		})
	}
	return out
}

// toResponsesToolChoice maps the protocol-neutral choice onto the Responses
// wire shape.
//
// A pinned capability is advertised alone and requested with "required". That
// preserves the caller's exact intent on every gateway, including ones whose
// model metadata lists only auto/none, and avoids the named-function choice
// that OpenCode Go's translation rejects.
func toResponsesToolChoice(choice ToolChoice, tools []responsesTool) (any, []responsesTool) {
	if len(tools) == 0 {
		return nil, nil
	}
	if choice.ToolName != "" {
		index := -1
		for i, tool := range tools {
			if tool.Name == choice.ToolName {
				index = i
				break
			}
		}
		if index < 0 {
			return nil, tools
		}
		return "required", []responsesTool{tools[index]}
	}
	switch choice.Type {
	case "none":
		return "none", tools
	case "any":
		return "required", tools
	default:
		return nil, tools
	}
}

func marshalToolArguments(args map[string]any) string {
	if len(args) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// responsesStreamEvent is the union of the fields the stream emits. The type
// field discriminates; unknown fields are ignored.
type responsesStreamEvent struct {
	Type      string               `json:"type"`
	Item      *responsesOutputItem `json:"item"`
	Response  *responsesResponse   `json:"response"`
	Delta     string               `json:"delta"`
	ItemID    string               `json:"item_id"`
	Arguments string               `json:"arguments"`
	Text      string               `json:"text"`
	Message   string               `json:"message"`
	Code      string               `json:"code"`
}

type responsesOutputItem struct {
	ID               string                 `json:"id"`
	Type             string                 `json:"type"`
	Role             string                 `json:"role"`
	Name             string                 `json:"name"`
	CallID           string                 `json:"call_id"`
	Arguments        string                 `json:"arguments"`
	Content          []responsesContentPart `json:"content"`
	Summary          []responsesSummaryPart `json:"summary"`
	EncryptedContent string                 `json:"encrypted_content"`
}

type responsesContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

type responsesSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesResponse struct {
	Status            string                  `json:"status"`
	Error             *responsesResponseError `json:"error"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []responsesOutputItem `json:"output"`
	Usage  *responsesUsage       `json:"usage"`
}

type responsesResponseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// responsesAccumulator turns Responses SSE events into canonical events and
// one authoritative final message.
type responsesAccumulator struct {
	model   Model
	pending []StreamEvent

	// blocks holds live state keyed by the item id the protocol streams under.
	// It is used for the partial message when a stream fails mid-flight.
	blocks map[string]*responsesBlock
	order  []string
	// callIDByItem maps a streamed function-call item id to its call id, which
	// is what the canonical events and the following tool result use.
	callIDByItem map[string]string
	// streamed records that live content arrived for an item, so the final
	// object does not republish the same text.
	streamed map[string]bool
	// started and ended de-duplicate tool-call events across output_item.done
	// and the final response.
	started map[string]bool
	ended   map[string]bool

	completed bool
	response  *responsesResponse
}

type responsesBlock struct {
	kind   string
	text   string
	callID string
	name   string
	args   string
}

func newResponsesAccumulator(model Model) *responsesAccumulator {
	return &responsesAccumulator{
		model:        model,
		blocks:       map[string]*responsesBlock{},
		callIDByItem: map[string]string{},
		streamed:     map[string]bool{},
		started:      map[string]bool{},
		ended:        map[string]bool{},
	}
}

func (a *responsesAccumulator) ensure(id, kind string) *responsesBlock {
	if block, ok := a.blocks[id]; ok {
		return block
	}
	block := &responsesBlock{kind: kind}
	a.blocks[id] = block
	a.order = append(a.order, id)
	return block
}

func (a *responsesAccumulator) apply(event sseEvent) error {
	a.pending = nil
	if event.Data == "" || strings.TrimSpace(event.Data) == "[DONE]" {
		return nil
	}
	var data responsesStreamEvent
	if err := json.Unmarshal([]byte(event.Data), &data); err != nil {
		return fmt.Errorf("ai: decode responses event: %w", err)
	}
	kind := data.Type
	if kind == "" {
		kind = event.Name
	}

	switch kind {
	case "response.output_item.added":
		if data.Item == nil {
			return nil
		}
		switch data.Item.Type {
		case "message":
			a.ensure(data.Item.ID, "text")
		case "reasoning":
			a.ensure(data.Item.ID, "thinking")
		case "function_call":
			block := a.ensure(data.Item.ID, "call")
			block.callID = data.Item.CallID
			block.name = data.Item.Name
			block.args = data.Item.Arguments
			a.callIDByItem[data.Item.ID] = data.Item.CallID
			a.startCall(data.Item.CallID, data.Item.Name)
		}
	case "response.content_part.added":
		if data.ItemID != "" {
			a.ensure(data.ItemID, "text")
		}
	case "response.output_text.delta", "response.refusal.delta":
		if data.ItemID == "" || data.Delta == "" {
			return nil
		}
		block := a.ensure(data.ItemID, "text")
		block.text += data.Delta
		a.streamed[data.ItemID] = true
		a.pending = append(a.pending, EventTextDelta{Delta: data.Delta})
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if data.ItemID == "" || data.Delta == "" {
			return nil
		}
		block := a.ensure(data.ItemID, "thinking")
		block.text += data.Delta
		a.streamed[data.ItemID] = true
		a.pending = append(a.pending, EventThinkingDelta{Delta: data.Delta})
	case "response.function_call_arguments.delta":
		if data.ItemID == "" || data.Delta == "" {
			return nil
		}
		block := a.ensure(data.ItemID, "call")
		block.args += data.Delta
		if callID := a.callIDByItem[data.ItemID]; callID != "" {
			a.pending = append(a.pending, EventToolCallDelta{ID: callID, Delta: data.Delta})
		}
	case "response.function_call_arguments.done":
		block := a.ensure(data.ItemID, "call")
		if data.Arguments != "" {
			block.args = data.Arguments
		}
	case "response.output_item.done":
		if data.Item == nil {
			return nil
		}
		switch data.Item.Type {
		case "message":
			a.finishMessage(data.Item)
		case "reasoning":
			a.finishThinking(data.Item)
		case "function_call":
			block := a.ensure(data.Item.ID, "call")
			block.callID = data.Item.CallID
			block.name = data.Item.Name
			block.args = data.Item.Arguments
			a.callIDByItem[data.Item.ID] = data.Item.CallID
			a.startCall(data.Item.CallID, data.Item.Name)
			a.endCall(data.Item.CallID, data.Item.Name, data.Item.Arguments)
		}
	case "response.completed", "response.incomplete":
		if data.Response != nil {
			if data.Response.Status == "failed" {
				return responsesFailure(data.Response)
			}
			a.response = data.Response
		}
		a.completed = true
	case "response.failed":
		if data.Response != nil {
			return responsesFailure(data.Response)
		}
		return errors.New("ai: responses request failed")
	case "error":
		message := data.Message
		if message == "" {
			message = "unknown provider error"
		}
		return fmt.Errorf("ai: responses %s: %s", data.Code, message)
	}
	return nil
}

func responsesFailure(response *responsesResponse) error {
	message := "responses request failed"
	if response.Error != nil {
		switch {
		case response.Error.Message != "":
			message = response.Error.Message
		case response.Error.Code != "":
			message = response.Error.Code
		}
	}
	return fmt.Errorf("ai: responses failed: %s", message)
}

func (a *responsesAccumulator) startCall(callID, name string) {
	if callID == "" || a.started[callID] {
		return
	}
	a.started[callID] = true
	a.pending = append(a.pending, EventToolCallStart{ID: callID, Name: name})
}

// endCall publishes a closed call. Malformed argument JSON is not published as
// an executable call; finalMessage re-decodes it after the stop reason is
// known, so an output-limit truncation is classified as such.
func (a *responsesAccumulator) endCall(callID, name, arguments string) {
	if callID == "" || a.ended[callID] {
		return
	}
	args, err := decodeJSONArgs(arguments)
	if err != nil {
		return
	}
	a.ended[callID] = true
	a.pending = append(a.pending, EventToolCallEnd{ID: callID, Name: name, Arguments: args})
}

func (a *responsesAccumulator) finishMessage(item *responsesOutputItem) {
	text := joinResponsesContent(item.Content)
	block := a.ensure(item.ID, "text")
	if a.streamed[item.ID] {
		// The final object is authoritative even when deltas were seen.
		block.text = text
		return
	}
	block.text = text
	if text != "" {
		a.streamed[item.ID] = true
		a.pending = append(a.pending, EventTextDelta{Delta: text})
	}
}

func (a *responsesAccumulator) finishThinking(item *responsesOutputItem) {
	summary := joinResponsesSummary(item.Summary)
	block := a.ensure(item.ID, "thinking")
	if text := summary; text != "" {
		if a.streamed[item.ID] {
			block.text = text
			return
		}
		block.text = text
		a.streamed[item.ID] = true
		a.pending = append(a.pending, EventThinkingDelta{Delta: text})
	}
}

func joinResponsesContent(parts []responsesContentPart) string {
	var out []string
	for _, part := range parts {
		switch part.Type {
		case "output_text":
			if part.Text != "" {
				out = append(out, part.Text)
			}
		case "refusal":
			if part.Refusal != "" {
				out = append(out, part.Refusal)
			}
		}
	}
	return strings.Join(out, "\n")
}

func joinResponsesSummary(parts []responsesSummaryPart) string {
	var out []string
	for _, part := range parts {
		if part.Text != "" {
			out = append(out, part.Text)
		}
	}
	return strings.Join(out, "\n")
}

// partialMessage assembles what streamed before a failure. Argument JSON that
// never completed is retained as raw evidence for the tool-call classifier.
func (a *responsesAccumulator) partialMessage() AssistantMessage {
	msg := AssistantMessage{Model: a.model}
	for _, id := range a.order {
		block := a.blocks[id]
		switch block.kind {
		case "text":
			if block.text != "" {
				msg.Content = append(msg.Content, TextContent{Text: block.text})
			}
		case "thinking":
			if block.text != "" {
				msg.Content = append(msg.Content, ThinkingContent{Thinking: block.text})
			}
		case "call":
			call := ToolCall{ID: block.callID, Name: block.name, Origin: ToolCallNative}
			if args, err := decodeJSONArgs(block.args); err == nil {
				call.Arguments = args
			} else {
				call.argumentsJSON = block.args
			}
			msg.Content = append(msg.Content, call)
		}
	}
	msg.StopReason = StopError
	return msg
}

// missingEvents reports live content that appeared only in the final response
// object. A gateway that emits no deltas still produces a complete transcript.
func (a *responsesAccumulator) missingEvents() []StreamEvent {
	if a.response == nil {
		return nil
	}
	var out []StreamEvent
	for _, item := range a.response.Output {
		switch item.Type {
		case "message":
			text := joinResponsesContent(item.Content)
			if text != "" && !a.streamed[item.ID] {
				a.streamed[item.ID] = true
				out = append(out, EventTextDelta{Delta: text})
			}
		case "reasoning":
			text := joinResponsesSummary(item.Summary)
			if text != "" && !a.streamed[item.ID] {
				a.streamed[item.ID] = true
				out = append(out, EventThinkingDelta{Delta: text})
			}
		case "function_call":
			if !a.started[item.CallID] {
				a.started[item.CallID] = true
				out = append(out, EventToolCallStart{ID: item.CallID, Name: item.Name})
			}
			if !a.ended[item.CallID] {
				if args, err := decodeJSONArgs(item.Arguments); err == nil {
					a.ended[item.CallID] = true
					out = append(out, EventToolCallEnd{ID: item.CallID, Name: item.Name, Arguments: args})
				}
			}
		}
	}
	return out
}

// finalMessage builds the authoritative assistant turn from the completed
// response, so a missing delta cannot lose content or a tool call.
func (a *responsesAccumulator) finalMessage() (AssistantMessage, error) {
	msg := AssistantMessage{Model: a.model}
	if a.response == nil {
		msg.StopReason = StopEndTurn
		return msg, nil
	}
	refused := false
	for _, item := range a.response.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "refusal" {
					refused = true
				}
			}
			if text := joinResponsesContent(item.Content); text != "" {
				msg.Content = append(msg.Content, TextContent{Text: text})
			}
		case "reasoning":
			summary := joinResponsesSummary(item.Summary)
			if summary != "" || item.EncryptedContent != "" {
				msg.Content = append(msg.Content, ThinkingContent{
					Thinking:  summary,
					Signature: item.EncryptedContent,
				})
			}
		case "function_call":
			call := ToolCall{ID: item.CallID, Name: item.Name, Origin: ToolCallNative}
			args, err := decodeJSONArgs(item.Arguments)
			if err != nil {
				return msg, classifyToolArgumentError(item.Name, a.stopReason(), err)
			}
			call.Arguments = args
			msg.Content = append(msg.Content, call)
		}
	}
	msg.StopReason = a.stopReason()
	if refused {
		msg.StopReason = StopRefusal
	}
	msg.Usage = a.usage()
	return msg, nil
}

func (a *responsesAccumulator) stopReason() StopReason {
	if a.response == nil {
		return StopEndTurn
	}
	reason := StopEndTurn
	switch a.response.Status {
	case "incomplete":
		if details := a.response.IncompleteDetails; details != nil {
			switch details.Reason {
			case "max_output_tokens":
				reason = StopMaxTokens
			case "content_filter":
				reason = StopRefusal
			}
		}
	case "failed":
		reason = StopError
	}
	if reason == StopEndTurn {
		for _, item := range a.response.Output {
			if item.Type == "function_call" {
				return StopToolUse
			}
		}
	}
	return reason
}

func (a *responsesAccumulator) usage() Usage {
	if a.response == nil || a.response.Usage == nil {
		return Usage{}
	}
	usage := a.response.Usage
	out := Usage{
		Input:  usage.InputTokens,
		Output: usage.OutputTokens,
		Total:  usage.TotalTokens,
	}
	if usage.InputTokensDetails != nil {
		out.CacheRead = usage.InputTokensDetails.CachedTokens
	}
	if usage.OutputTokensDetails != nil {
		out.Reasoning = usage.OutputTokensDetails.ReasoningTokens
	}
	if out.Total == 0 {
		out.Total = out.Input + out.Output + out.CacheRead
	}
	return out
}
