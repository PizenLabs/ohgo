package agent

import (
	"crypto/sha256"
	"reflect"
	"strings"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/security"
)

// maxRecordedSecretFindings bounds the structured observations attached to one
// tool result. Redaction still covers every span; this only bounds audit data.
const maxRecordedSecretFindings = 256

// sealToolResult is the Control Plane boundary between an execution result and
// anything model-visible, evidentiary, or durable.
//
// It redacts the result text and every string in the structured details, and
// attaches only structured findings (never secret values). The boundary runs
// once per executed call, after the host post-hook, so a tool, a delegated
// child, an MCP response, a browser observation, or a shell command cannot
// bypass it.
func sealToolResult(result Result, toolName string, args map[string]any, policy security.SecretPolicy) Result {
	policy = policy.Normalized()
	if !policy.Active() {
		return result
	}
	ctx := security.SecretContextFor(toolName, args)
	priorFindings := append([]security.SecretFinding(nil), result.SecretFindings...)
	priorStatus := result.SecretStatus
	priorVisibility := result.SecretVisibility
	priorTerminal := priorStatus == security.SecretScanFailure || priorStatus == security.SecretScanBlocked

	scan := policy.ScanSecrets(result.Text, ctx)
	findings := append(priorFindings, scan.Findings...)
	status := scan.Status
	visibility := scan.Visibility
	if scan.Redacted || scan.Blocked || scan.Failed || len(scan.Findings) > 0 {
		result.Text = scan.Text
	}
	// A second pass (for example after the workspace observer attaches a
	// diff) re-scans new details without downgrading the first pass's status.
	if !priorTerminal && priorStatus != "" && priorStatus != security.SecretScanClean &&
		priorStatus != security.SecretScanDisabled && (status == "" || status == security.SecretScanClean) {
		status, visibility = priorStatus, priorVisibility
	}
	if scan.Failed || scan.Blocked || priorTerminal {
		if priorTerminal {
			status, visibility = priorStatus, priorVisibility
		} else if scan.Failed {
			status = security.SecretScanFailure
			visibility = security.VisibilityBlocked
		} else {
			status = security.SecretScanBlocked
			visibility = security.VisibilityBlocked
		}
		result.IsError = true
		result.Details = nil
		clearResultStructuredFields(&result)
		switch status {
		case security.SecretScanFailure:
			result.FailureClass = ToolFailureSecretScan
		case security.SecretScanBlocked:
			result.Refused = true
			result.FailureClass = ToolFailureSecretBlocked
		}
		result.SecretFindings = boundSecretFindings(findings)
		result.SecretStatus = status
		result.SecretVisibility = visibility
		return result
	}

	state := &detailSealState{policy: policy, ctx: ctx}
	if result.Details != nil {
		sanitized := state.value(reflect.ValueOf(result.Details), 0)
		if sanitized.IsValid() && sanitized.CanInterface() {
			result.Details = sanitized.Interface()
		} else {
			result.Details = nil
		}
	}
	sealResultStructuredFields(&result, state)
	findings = append(findings, state.findings...)
	switch {
	case state.failed:
		result.IsError = true
		result.Details = nil
		clearResultStructuredFields(&result)
		result.FailureClass = ToolFailureSecretScan
		status = security.SecretScanFailure
		visibility = security.VisibilityBlocked
	case state.blocked:
		result.IsError = true
		result.Refused = true
		result.Details = nil
		clearResultStructuredFields(&result)
		result.FailureClass = ToolFailureSecretBlocked
		status = security.SecretScanBlocked
		visibility = security.VisibilityBlocked
	case len(state.findings) > 0 && (status == security.SecretScanClean || status == "" || status == security.SecretScanDisabled):
		switch policy.Visibility {
		case security.VisibilityMetadataOnly, security.VisibilityHumanOnly:
			status = security.SecretScanDetected
			visibility = policy.Visibility
		default:
			status = security.SecretScanRedacted
			visibility = security.VisibilityRedacted
		}
	}

	if len(findings) > 0 && (visibility == "" || visibility == security.VisibilityPublic) {
		visibility = security.VisibilityRedacted
	}
	result.SecretFindings = boundSecretFindings(findings)
	result.SecretStatus = status
	result.SecretVisibility = visibility
	return result
}

// clearResultStructuredFields removes every structured payload that could carry
// raw external content when the boundary must withhold an outcome. Boolean
// control facts (Mutates, Verifies, Executes, Finished) remain intact so the
// control plane still understands what ran.
func clearResultStructuredFields(result *Result) {
	result.AffectedPaths = nil
	result.StagedChanges = nil
	result.TransactionID = ""
	result.Candidates = nil
	result.Verification = nil
	result.Diagnosis = nil
	result.Runtime = nil
}

// sealResultStructuredFields applies the boundary to the result fields that
// are evidence or model-adjacent but outside Text and Details: paths, target
// candidates, verification/diagnosis evidence, and runtime observations.
func sealResultStructuredFields(result *Result, state *detailSealState) {
	if len(result.AffectedPaths) > 0 {
		sealed := state.value(reflect.ValueOf(result.AffectedPaths), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if paths, ok := sealed.Interface().([]string); ok {
				result.AffectedPaths = paths
			} else {
				result.AffectedPaths = nil
			}
		} else {
			result.AffectedPaths = nil
		}
	}
	if len(result.StagedChanges) > 0 {
		sealed := state.value(reflect.ValueOf(result.StagedChanges), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if changes, ok := sealed.Interface().([]StagedChange); ok {
				result.StagedChanges = changes
			} else {
				result.StagedChanges = nil
			}
		} else {
			result.StagedChanges = nil
		}
	}
	if len(result.Candidates) > 0 {
		sealed := state.value(reflect.ValueOf(result.Candidates), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if candidates, ok := sealed.Interface().([]TargetCandidate); ok {
				result.Candidates = candidates
			} else {
				result.Candidates = nil
			}
		} else {
			result.Candidates = nil
		}
	}
	if result.Verification != nil {
		sealed := state.value(reflect.ValueOf(result.Verification), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if evidence, ok := sealed.Interface().(*VerificationEvidence); ok {
				result.Verification = evidence
			} else {
				result.Verification = nil
			}
		} else {
			result.Verification = nil
		}
	}
	if result.Diagnosis != nil {
		sealed := state.value(reflect.ValueOf(result.Diagnosis), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if evidence, ok := sealed.Interface().(*VerificationEvidence); ok {
				result.Diagnosis = evidence
			} else {
				result.Diagnosis = nil
			}
		} else {
			result.Diagnosis = nil
		}
	}
	if result.Runtime != nil {
		sealed := state.value(reflect.ValueOf(result.Runtime), 0)
		if sealed.IsValid() && sealed.CanInterface() {
			if runtime, ok := sealed.Interface().(*RuntimeEvidence); ok {
				result.Runtime = runtime
			} else {
				result.Runtime = nil
			}
		} else {
			result.Runtime = nil
		}
	}
}

// boundSecretFindings deduplicates findings by identity and caps the list.
func boundSecretFindings(findings []security.SecretFinding) []security.SecretFinding {
	if len(findings) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(findings))
	out := make([]security.SecretFinding, 0, min(len(findings), maxRecordedSecretFindings))
	for _, finding := range findings {
		key := finding.Path + "\x00" + string(finding.Kind) + "\x00" +
			string(finding.Source) + "\x00" + string(finding.Confidence) + "\x00" +
			itoa(finding.Start.Offset) + "\x00" + itoa(finding.End.Offset)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, finding)
		if len(out) >= maxRecordedSecretFindings {
			break
		}
	}
	return out
}

// itoa renders a small int without importing strconv into the hot path.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// detailSealState walks structured tool details and records findings/outcomes.
type detailSealState struct {
	policy   security.SecretPolicy
	ctx      security.SecretContext
	findings []security.SecretFinding
	blocked  bool
	failed   bool
}

// value sanitizes one reflection value in place where safe and by copy where
// the value is not addressable. Depth is bounded so a pathological detail
// graph fails closed instead of recursing without limit.
func (s *detailSealState) value(v reflect.Value, depth int) reflect.Value {
	return s.valueWithKey(v, depth, "")
}

// scanString applies the boundary to one string. When a structured key such as
// "password" or "api_key" names the value, the key context is included so a
// short value with no standalone token shape is still classified and redacted.
func (s *detailSealState) scanString(text, keyHint string) (string, bool) {
	if text == "" {
		return text, false
	}
	sensitiveKey := keyHint != "" && security.SensitiveSecretKey(keyHint)
	probe := text
	prefix := ""
	if sensitiveKey {
		prefix = keyHint + "="
		probe = prefix + text
	}
	scan := s.policy.ScanSecrets(probe, s.ctx)
	if scan.Failed {
		s.failed = true
	}
	if scan.Blocked {
		s.blocked = true
	}
	if len(scan.Findings) > 0 {
		s.findings = append(s.findings, scan.Findings...)
	}
	if scan.Status == security.SecretScanClean || scan.Status == security.SecretScanDisabled {
		return text, false
	}
	if sensitiveKey {
		// A sensitive field value is a scalar secret. Replace the whole value
		// rather than risking a partial match that leaves a suffix behind.
		if scan.Redacted {
			return security.SecretMarker(1), true
		}
		if scan.Text == probe {
			return text, false
		}
		// Metadata/blocked/failure views contain no original content.
		out := scan.Text
		out = strings.TrimPrefix(out, prefix)
		return out, out != text
	}
	if scan.Text == text {
		return text, false
	}
	return scan.Text, true
}

// valueWithKey is value plus the enclosing structured key for credential
// context. Map and struct branches establish their own child key; pointer,
// interface, slice, and array branches preserve the key for scalar leaves.
func (s *detailSealState) valueWithKey(v reflect.Value, depth int, keyHint string) reflect.Value {
	if !v.IsValid() {
		return v
	}
	if depth > 64 {
		s.failed = true
		return v
	}
	switch v.Kind() {
	case reflect.String:
		text := v.String()
		out, changed := s.scanString(text, keyHint)
		if !changed {
			return v
		}
		return reflect.ValueOf(out).Convert(v.Type())

	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		elem := s.valueWithKey(v.Elem(), depth+1, keyHint)
		if !elem.IsValid() || !elem.CanInterface() || sameReflectValue(elem, v.Elem()) {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(elem)
		return out

	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		elem := s.valueWithKey(v.Elem(), depth+1, keyHint)
		if !elem.IsValid() || !elem.CanInterface() {
			return v
		}
		if elem.Type() == v.Elem().Type() && sameReflectValue(elem, v.Elem()) {
			return v
		}
		out := reflect.New(v.Type().Elem())
		if elem.CanInterface() {
			out.Elem().Set(elem)
		}
		return out

	case reflect.Map:
		if v.IsNil() {
			return v
		}
		// Build a sanitized map only when a value actually changes; an
		// unchanged details tree stays zero-allocation.
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		changed := false
		iter := v.MapRange()
		for iter.Next() {
			key := iter.Key()
			outKey := key
			childKey := ""
			if key.Kind() == reflect.String {
				text := key.String()
				childKey = text
				sealedKey, keyChanged := s.scanString(text, "")
				if keyChanged {
					outKey = reflect.ValueOf(sealedKey).Convert(key.Type())
					changed = true
				}
			}
			val := iter.Value()
			nv := s.valueWithKey(val, depth+1, childKey)
			if !nv.IsValid() || !nv.Type().AssignableTo(val.Type()) {
				nv = val
			}
			if !sameReflectValue(nv, val) {
				changed = true
			}
			out.SetMapIndex(outKey, nv)
		}
		if changed {
			return out
		}
		return v

	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			text := string(v.Bytes())
			out, changed := s.scanString(text, keyHint)
			if !changed {
				return v
			}
			return reflect.ValueOf([]byte(out)).Convert(v.Type())
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		changed := false
		for i := range v.Len() {
			item := v.Index(i)
			nv := s.valueWithKey(item, depth+1, keyHint)
			if !nv.IsValid() || !nv.Type().AssignableTo(item.Type()) {
				nv = item
			}
			if !sameReflectValue(nv, item) {
				changed = true
			}
			out.Index(i).Set(nv)
		}
		if changed {
			return out
		}
		return v

	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		changed := false
		for i := range v.Len() {
			nv := s.valueWithKey(v.Index(i), depth+1, keyHint)
			if nv.IsValid() && nv.Type().AssignableTo(out.Index(i).Type()) && !sameReflectValue(nv, v.Index(i)) {
				out.Index(i).Set(nv)
				changed = true
			}
		}
		if changed {
			return out
		}
		return v

	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		changed := false
		for i := range v.NumField() {
			field := v.Field(i)
			if !field.CanInterface() || !out.Field(i).CanSet() {
				continue
			}
			childKey := structFieldKey(v.Type().Field(i))
			nv := s.valueWithKey(field, depth+1, childKey)
			if nv.IsValid() && nv.Type().AssignableTo(out.Field(i).Type()) && !sameReflectValue(nv, field) {
				out.Field(i).Set(nv)
				changed = true
			}
		}
		if changed {
			return out
		}
		return v

	default:
		return v
	}
}

// structFieldKey derives a credential-context key from a struct field and its
// JSON tag. The field name is the fallback for formats without tags.
func structFieldKey(field reflect.StructField) string {
	if tag := field.Tag.Get("json"); tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			return name
		}
	}
	return field.Name
}

// sameReflectValue compares two values for identity at the representation
// level without panicking on uncomparable kinds (maps/slices/funcs).
func sameReflectValue(a, b reflect.Value) bool {
	if !a.IsValid() || !b.IsValid() {
		return false
	}
	if a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return a.Float() == b.Float()
	case reflect.Complex64, reflect.Complex128:
		return a.Complex() == b.Complex()
	case reflect.String:
		return a.String() == b.String()
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() && b.IsNil()
		}
		return a.Pointer() == b.Pointer()
	case reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() && b.IsNil()
		}
		return sameReflectValue(a.Elem(), b.Elem())
	case reflect.Struct, reflect.Array:
		if !a.Type().Comparable() || !a.CanInterface() || !b.CanInterface() {
			return false
		}
		return a.Interface() == b.Interface()
	default:
		return false
	}
}

// sealValueWithPolicy returns a sanitized copy of an arbitrary JSON-shaped
// value (tool arguments, history payloads, details). It never mutates input.
func sealValueWithPolicy(value any, policy security.SecretPolicy, ctx security.SecretContext) (any, []security.SecretFinding, bool, bool) {
	state := &detailSealState{policy: policy, ctx: ctx}
	sanitized := state.value(reflect.ValueOf(value), 0)
	if !sanitized.IsValid() || !sanitized.CanInterface() {
		return value, state.findings, state.blocked, state.failed
	}
	return sanitized.Interface(), state.findings, state.blocked, state.failed
}

// sealAssistantMessageWithPolicy redacts secret and secret-like material from
// model-authored content before it is replayed to a provider or persisted.
// Execution has already used the original tool-call arguments; this copy is
// the transcript and next-request representation.
func sealAssistantMessageWithPolicy(message ai.AssistantMessage, policy security.SecretPolicy) ai.AssistantMessage {
	policy = policy.Normalized()
	if len(message.Content) == 0 {
		return message
	}
	content := make([]ai.ContentBlock, len(message.Content))
	copy(content, message.Content)
	changed := false
	for i, block := range content {
		switch b := block.(type) {
		case ai.TextContent:
			sealed := security.StripSecretMarkers(b.Text)
			if policy.Active() {
				sealed = security.StripSecretMarkers(policy.ScanSecrets(b.Text, security.SecretContext{Tool: "assistant"}).Text)
			}
			if sealed != b.Text {
				b.Text = sealed
				content[i] = b
				changed = true
			}
		case ai.ThinkingContent:
			sealed := security.StripSecretMarkers(b.Thinking)
			if policy.Active() {
				sealed = security.StripSecretMarkers(policy.ScanSecrets(b.Thinking, security.SecretContext{Tool: "assistant"}).Text)
			}
			if sealed != b.Thinking {
				b.Thinking = sealed
				content[i] = b
				changed = true
			}
		case ai.ToolCall:
			if len(b.Arguments) == 0 {
				continue
			}
			ctx := security.SecretContextFor(b.Name, b.Arguments)
			sealed, _, blocked, failed := sealValueWithPolicy(b.Arguments, policy, ctx)
			args, ok := sealed.(map[string]any)
			if blocked || failed || !ok {
				b.Arguments = map[string]any{}
				content[i] = b
				changed = true
				continue
			}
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
	return message
}

// sealAssistantMessage applies the loop's Control Plane policy to an assistant
// message that will enter transcript, persistence, or a later request.
func (l *Loop) sealAssistantMessage(message ai.AssistantMessage) ai.AssistantMessage {
	if l == nil {
		return message
	}
	return sealAssistantMessageWithPolicy(message, l.cfg.SecretPolicy)
}

// secretMarkerFilter strips redaction markers from streamed assistant text.
// It holds an incomplete marker suffix across delta boundaries so a split
// marker cannot leak into live reasoning or answer text.
type secretMarkerFilter struct {
	pending string
}

func (f *secretMarkerFilter) Write(delta string) string {
	if delta == "" {
		return ""
	}
	text := f.pending + delta
	f.pending = ""
	if cut := secretMarkerPartialSuffix(text); cut >= 0 {
		f.pending = text[cut:]
		text = text[:cut]
	}
	return security.StripSecretMarkers(text)
}

func (f *secretMarkerFilter) Flush() string {
	out := security.StripSecretMarkers(f.pending)
	f.pending = ""
	return out
}

// secretMarkerPartialSuffix returns the start of a trailing string that could
// still become a complete serialized redaction marker, or -1.
func secretMarkerPartialSuffix(text string) int {
	if strings.HasSuffix(text, "$") && !strings.HasSuffix(text, "$$") {
		return len(text) - 1
	}
	for i := strings.LastIndex(text, "$$"); i >= 0; i = strings.LastIndex(text[:i], "$$") {
		if secretMarkerPrefix(text[i:]) {
			return i
		}
	}
	return -1
}

func secretMarkerPrefix(s string) bool {
	if !strings.HasPrefix(s, "$$") {
		return false
	}
	rest := s[2:]
	const keyword = "SECRET"
	if rest == "" {
		return true
	}
	if len(rest) < len(keyword) {
		return strings.HasPrefix(keyword, rest)
	}
	if !strings.HasPrefix(rest, keyword) {
		return false
	}
	tail := rest[len(keyword):]
	if tail == "" {
		return true
	}
	if strings.HasSuffix(tail, "$$") {
		core := strings.TrimSuffix(tail, "$$")
		return core != "" && !allDigits(core) // complete valid marker is not partial
	}
	if strings.HasSuffix(tail, "$") {
		core := strings.TrimSuffix(tail, "$")
		return core == "" || allDigits(core)
	}
	return allDigits(tail)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// sealToolArguments returns the transcript-safe form of a tool invocation's
// arguments. The loop has already executed the original arguments; this copy
// is only for evidence, UI progress, and durable task/bookkeeping state. A
// scanner failure or blocked policy fails closed to an empty argument map.
func sealToolArguments(args map[string]any, policy security.SecretPolicy, toolName string) (map[string]any, []security.SecretFinding, bool, bool) {
	if len(args) == 0 {
		return args, nil, false, false
	}
	policy = policy.Normalized()
	if !policy.Active() {
		return args, nil, false, false
	}
	ctx := security.SecretContextFor(toolName, args)
	sealed, findings, blocked, failed := sealValueWithPolicy(args, policy, ctx)
	if blocked || failed {
		return map[string]any{}, findings, blocked, failed
	}
	out, ok := sealed.(map[string]any)
	if !ok {
		return map[string]any{}, findings, false, true
	}
	return out, findings, false, false
}

// emitToolProgress seals a host-facing progress report before it can reach a
// UI, logger, telemetry sink, or test observer. Progress is not model context,
// but it is still an external-data egress seam; the final canonical seal still
// runs in dispatch after the host post-hook.
func (l *Loop) emitToolProgress(progress ToolProgress) {
	if l == nil || l.cfg.OnToolProgress == nil {
		return
	}
	policy := l.cfg.SecretPolicy.Normalized()
	if policy.Active() {
		progress.Result = sealToolResult(progress.Result, progress.ToolName, progress.Args, policy)
		progress.Args, _, _, _ = sealToolArguments(progress.Args, policy, progress.ToolName)
	}
	l.cfg.OnToolProgress(progress)
}

// sealPromptText runs model-facing prompt/runtime text through the boundary.
// It caches by SHA-256 of the input so a static system prompt is scanned once
// per loop without retaining the raw prompt in the cache.
func (l *Loop) sealPromptText(text, tool string) string {
	if l == nil || text == "" {
		return text
	}
	policy := l.cfg.SecretPolicy.Normalized()
	if !policy.Active() {
		return text
	}
	digest := sha256.Sum256([]byte(text))
	key := string(digest[:])
	l.secretMu.Lock()
	if cached, ok := l.secretCache[key]; ok {
		l.secretMu.Unlock()
		return cached
	}
	l.secretMu.Unlock()
	scan := policy.ScanSecrets(text, security.SecretContext{Tool: tool})
	out := scan.Text
	l.secretMu.Lock()
	if l.secretCache == nil || len(l.secretCache) >= 32 {
		l.secretCache = map[string]string{}
	}
	l.secretCache[key] = out
	l.secretMu.Unlock()
	return out
}

// sealSystemBlocks applies the boundary to every system-prompt block.
func (l *Loop) sealSystemBlocks(blocks []ai.SystemPromptBlock) []ai.SystemPromptBlock {
	if l == nil || len(blocks) == 0 {
		return blocks
	}
	out := make([]ai.SystemPromptBlock, len(blocks))
	for i, block := range blocks {
		out[i] = block
		out[i].Text = l.sealPromptText(block.Text, "system")
	}
	return out
}

// sealRuntimeBlocks applies the boundary to runtime briefing blocks.
func (l *Loop) sealRuntimeBlocks(blocks []string) []string {
	if l == nil || len(blocks) == 0 {
		return blocks
	}
	out := make([]string, len(blocks))
	for i, block := range blocks {
		out[i] = l.sealPromptText(block, "runtime")
	}
	return out
}
