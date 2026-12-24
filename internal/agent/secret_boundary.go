package agent

import (
	"crypto/sha256"
	"reflect"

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
	scan := policy.ScanSecrets(result.Text, ctx)
	findings := append([]security.SecretFinding(nil), scan.Findings...)
	status := scan.Status
	visibility := scan.Visibility

	if scan.Redacted || scan.Blocked || scan.Failed || len(scan.Findings) > 0 {
		result.Text = scan.Text
	}
	if scan.Failed || scan.Blocked {
		result.IsError = true
		result.Details = nil
		switch {
		case scan.Failed:
			result.FailureClass = ToolFailureSecretScan
		case scan.Blocked:
			result.Refused = true
			result.FailureClass = ToolFailureSecretBlocked
		}
		result.SecretFindings = boundSecretFindings(findings)
		result.SecretStatus = status
		result.SecretVisibility = visibility
		return result
	}

	if result.Details != nil {
		state := &detailSealState{policy: policy, ctx: ctx}
		sanitized := state.value(reflect.ValueOf(result.Details), 0)
		if sanitized.IsValid() && sanitized.CanInterface() {
			result.Details = sanitized.Interface()
		} else {
			result.Details = nil
		}
		findings = append(findings, state.findings...)
		if state.failed {
			result.IsError = true
			result.Details = nil
			result.FailureClass = ToolFailureSecretScan
			status = security.SecretScanFailure
			visibility = security.VisibilityBlocked
		} else if state.blocked {
			result.IsError = true
			result.Refused = true
			result.FailureClass = ToolFailureSecretBlocked
			status = security.SecretScanBlocked
			visibility = security.VisibilityBlocked
		} else if len(state.findings) > 0 && (status == security.SecretScanClean || status == "") {
			switch policy.Visibility {
			case security.VisibilityMetadataOnly, security.VisibilityHumanOnly:
				status = security.SecretScanDetected
				visibility = policy.Visibility
			default:
				status = security.SecretScanRedacted
				visibility = security.VisibilityRedacted
			}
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
		if text == "" {
			return v
		}
		scan := s.policy.ScanSecrets(text, s.ctx)
		if scan.Failed {
			s.failed = true
		}
		if scan.Blocked {
			s.blocked = true
		}
		if len(scan.Findings) > 0 {
			s.findings = append(s.findings, scan.Findings...)
		}
		if scan.Status == security.SecretScanClean || scan.Status == security.SecretScanDisabled || scan.Text == text {
			return v
		}
		return reflect.ValueOf(scan.Text).Convert(v.Type())

	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		elem := s.value(v.Elem(), depth+1)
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
		elem := s.value(v.Elem(), depth+1)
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
			val := iter.Value()
			nv := s.value(val, depth+1)
			if !nv.IsValid() || !nv.Type().AssignableTo(val.Type()) {
				nv = val
			}
			if !sameReflectValue(nv, val) {
				changed = true
			}
			out.SetMapIndex(key, nv)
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
			if text == "" {
				return v
			}
			scan := s.policy.ScanSecrets(text, s.ctx)
			if scan.Failed {
				s.failed = true
			}
			if scan.Blocked {
				s.blocked = true
			}
			if len(scan.Findings) > 0 {
				s.findings = append(s.findings, scan.Findings...)
			}
			if !scan.Redacted && !scan.Blocked && !scan.Failed && len(scan.Findings) == 0 {
				return v
			}
			out := reflect.MakeSlice(v.Type(), len(scan.Text), len(scan.Text))
			reflect.Copy(out, reflect.ValueOf([]byte(scan.Text)))
			return out
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		changed := false
		for i := range v.Len() {
			item := v.Index(i)
			nv := s.value(item, depth+1)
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
		for i := range v.Len() {
			nv := s.value(v.Index(i), depth+1)
			if nv.IsValid() && nv.Type().AssignableTo(out.Index(i).Type()) && !sameReflectValue(nv, v.Index(i)) {
				out.Index(i).Set(nv)
			}
		}
		return out

	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		changed := false
		for i := range v.NumField() {
			field := v.Field(i)
			if !field.CanInterface() || !out.Field(i).CanSet() {
				continue
			}
			nv := s.value(field, depth+1)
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
