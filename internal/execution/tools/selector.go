package tools

import (
	"strings"

	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
)

// selectorBaseDetails describes the type part of a qualified method selector
// the structural index could not resolve as a target.
//
// A method declared on an interface has no concrete receiver, so the Go
// adapter does not index it as a separate symbol. "Saver.Save" is therefore
// not found even though the selector is real and its call sites exist. Without
// this distinction the only signal was not_found, which reads as "the symbol
// does not exist" and sends the model looking for a name the index never
// carried. The detail is data, not a resolution: it names the interface type so
// the caller can query that coordinate or report the dispatch as UNKNOWN.
func selectorBaseDetails(idx *ast.Index, symbol string) map[string]any {
	if idx == nil {
		return nil
	}
	base, method, ok := splitSelector(symbol)
	if !ok {
		return nil
	}
	for _, candidate := range []string{base, lastSelectorSegment(base)} {
		if candidate == "" {
			continue
		}
		matches, err := idx.Lookup(candidate)
		if err != nil || len(matches) == 0 {
			continue
		}
		// An interface is the case this detail exists for; prefer it over a
		// same-named concrete type. Any other kind is still useful context
		// (a method expression on a type), so report it with its canonical
		// kind rather than inventing an interface.
		chosen := matches[0]
		for _, match := range matches {
			if match.NativeKind == string(ast.SymbolInterface) {
				chosen = match
				break
			}
		}
		kind := chosen.NativeKind
		if kind == "" {
			kind = string(chosen.Canonical)
		}
		return map[string]any{
			"base_selector": base,
			"base_symbol":   chosen.QualifiedName,
			"base_kind":     kind,
			"base_found":    true,
			"base_path":     chosen.Path,
			"base_line":     chosen.Line,
			"base_end_line": chosen.EndLine,
			"method":        method,
		}
	}
	return nil
}

// splitSelector splits a qualified method selector into its type and method.
// The last dot is the only stable boundary: "pkg.Type.Method" has the type
// "pkg.Type" and the method "Method".
func splitSelector(symbol string) (base, method string, ok bool) {
	symbol = strings.TrimSpace(symbol)
	index := strings.LastIndexByte(symbol, '.')
	if index <= 0 || index == len(symbol)-1 {
		return "", "", false
	}
	return symbol[:index], symbol[index+1:], true
}

// lastSelectorSegment returns the final dotted segment of a selector.
func lastSelectorSegment(value string) string {
	if index := strings.LastIndexByte(value, '.'); index >= 0 {
		return value[index+1:]
	}
	return value
}

// applySelectorBase copies the selector-base detail into a result and records
// the base type as a structural target coordinate.
//
// The coordinate is the point of the routing: a selector the index cannot
// address is not a dead end, it resolves to the declaring type. Publishing that
// coordinate satisfies the target requirement and lets the model observe the
// interface's relations or report the concrete dispatch as a limitation.
func applySelectorBase(details, base map[string]any) {
	if details == nil || base == nil {
		return
	}
	for key, value := range base {
		details[key] = value
	}
	path, _ := base["base_path"].(string)
	if path == "" {
		return
	}
	coordinates, _ := details["coordinates"].([]map[string]any)
	details["coordinates"] = append(coordinates, map[string]any{
		"kind":     "target",
		"path":     path,
		"line":     base["base_line"],
		"end_line": base["base_end_line"],
		"symbol":   base["base_symbol"],
	})
}
