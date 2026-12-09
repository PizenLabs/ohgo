package tools

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/agent"
)

func selectorFixture(t *testing.T) string {
	t.Helper()
	return symbolsFixture(t, map[string]string{
		"go.mod": "module example.com/iface\n\ngo 1.22\n",
		"store.go": `package iface

type Saver interface {
	Save(v string) error
}

type MemStore struct{}
func (m *MemStore) Save(v string) error { return nil }

type Service struct{ saver Saver }
func (s *Service) Commit(v string) error { return s.saver.Save(v) }
`,
	})
}

func selectorDetails(t *testing.T, result agent.Result) map[string]any {
	t.Helper()
	details, ok := result.Details.(map[string]any)
	if !ok {
		t.Fatalf("Details = %T, want map[string]any", result.Details)
	}
	return details
}

// An interface method selector is not an addressable target, but the negative
// names the interface type. That distinction is what stops "not found" from
// reading as "this symbol does not exist".
func TestRefsReportsInterfaceBaseForUnindexedSelector(t *testing.T) {
	tool := NewRefsTool(NewStructuralSource(selectorFixture(t)))
	result := tool.Execute(testContext(), map[string]any{"symbol": "Saver.Save", "relation": "callers"})
	if result.IsError {
		t.Fatalf("refs error: %s", result.Text)
	}
	details := selectorDetails(t, result)
	if details["found"] != false {
		t.Fatalf("found = %v, want false", details["found"])
	}
	if details["base_found"] != true || details["base_kind"] != "interface" {
		t.Fatalf("base detail = %v/%v, want a found interface", details["base_found"], details["base_kind"])
	}
	if symbol, _ := details["base_symbol"].(string); symbol != "iface.Saver" {
		t.Fatalf("base_symbol = %q, want iface.Saver", symbol)
	}
	assertBaseCoordinate(t, details)
}

func assertBaseCoordinate(t *testing.T, details map[string]any) {
	t.Helper()
	coords, _ := details["coordinates"].([]map[string]any)
	if len(coords) != 1 {
		t.Fatalf("coordinates = %v, want the interface target coordinate", details["coordinates"])
	}
	if coords[0]["kind"] != "target" || coords[0]["path"] != "store.go" || coords[0]["symbol"] != "iface.Saver" {
		t.Fatalf("base coordinate = %v, want target iface.Saver at store.go", coords[0])
	}
}

// A concrete method is a target; no selector-base detail is needed or implied.
func TestRefsDoesNotMarkConcreteMethodAsInterfaceBase(t *testing.T) {
	tool := NewRefsTool(NewStructuralSource(selectorFixture(t)))
	result := tool.Execute(testContext(), map[string]any{"symbol": "MemStore.Save", "relation": "callers"})
	details := selectorDetails(t, result)
	if details["found"] != true {
		t.Fatalf("found = %v, want true", details["found"])
	}
	if _, ok := details["base_kind"]; ok {
		t.Fatalf("a resolved concrete method carried selector-base detail: %v", details["base_kind"])
	}
}

// A genuinely absent selector keeps the old behavior: not_found with no base.
func TestRefsAbsentSelectorHasNoBase(t *testing.T) {
	tool := NewRefsTool(NewStructuralSource(selectorFixture(t)))
	result := tool.Execute(testContext(), map[string]any{"symbol": "Missing.Save"})
	details := selectorDetails(t, result)
	if details["found"] != false {
		t.Fatalf("found = %v, want false", details["found"])
	}
	if _, ok := details["base_found"]; ok {
		t.Fatalf("an absent selector carried base detail: %v", details["base_found"])
	}
}

// The structure views report the same base distinction; a model that starts
// with relations instead of refs must receive the same truthful limitation.
func TestStructureRelationsReportsInterfaceBaseForUnindexedSelector(t *testing.T) {
	tool := NewStructureTool(NewStructuralSource(selectorFixture(t)))
	result := tool.Execute(testContext(), map[string]any{"view": "relations", "symbol": "Saver.Save"})
	if result.IsError {
		t.Fatalf("structure error: %s", result.Text)
	}
	details := selectorDetails(t, result)
	if details["found"] != false {
		t.Fatalf("found = %v, want false", details["found"])
	}
	if details["base_found"] != true || details["base_kind"] != "interface" {
		t.Fatalf("base detail = %v/%v, want a found interface", details["base_found"], details["base_kind"])
	}
	assertBaseCoordinate(t, details)
}

// The symbol lookup is usually the model's first structural query. It must
// publish the base coordinate for the same reason the reference and
// relationship tools do: the selector resolves to the declaring interface.
func TestSymbolsReportsInterfaceBaseAndTarget(t *testing.T) {
	tool := NewSymbolsToolWithSource(NewStructuralSource(selectorFixture(t)))
	result := tool.Execute(testContext(), map[string]any{"symbol": "Saver.Save"})
	details := selectorDetails(t, result)
	if details["status"] != "not_found" {
		t.Fatalf("status = %v, want not_found", details["status"])
	}
	if details["base_found"] != true || details["base_kind"] != "interface" {
		t.Fatalf("base detail = %v/%v, want a found interface", details["base_found"], details["base_kind"])
	}
	assertBaseCoordinate(t, details)
}
