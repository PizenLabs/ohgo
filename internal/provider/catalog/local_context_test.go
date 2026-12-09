package catalog

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/provider/ai"
)

// TestLocalContextCeiling pins the allocation bound: an explicit environment
// value always wins, memory picks one of the tiers, and unknown memory keeps a
// usable default rather than starving the model.
func TestLocalContextCeiling(t *testing.T) {
	tests := []struct {
		name   string
		env    string
		memory uint64
		want   int
	}{
		{name: "override wins over memory", env: "49152", memory: 16 << 30, want: 49152},
		{name: "invalid override falls back", env: "lots", memory: 64 << 30, want: 32768},
		{name: "non-positive override falls back", env: "0", memory: 16 << 30, want: 32768},
		{name: "unknown memory stays usable", memory: 0, want: 32768},
		{name: "large machine", memory: 32 << 30, want: 32768},
		{name: "mid machine", memory: 12 << 30, want: 16384},
		{name: "small machine", memory: 8 << 30, want: 8192},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := localContextCeiling(tt.env, tt.memory); got != tt.want {
				t.Errorf("localContextCeiling(%q, %d) = %d, want %d", tt.env, tt.memory, got, tt.want)
			}
		})
	}
}

// TestLocalContextAllocation proves the two bounds a local window has: the
// initial allocation never exceeds the hard cap, and neither exceeds what the
// model was trained for.
func TestLocalContextAllocation(t *testing.T) {
	tests := []struct {
		name             string
		trained, hardCap int
		wantStart        int
		wantCeiling      int
	}{
		{name: "start below the cap", trained: 32768, hardCap: 32768, wantStart: 16384, wantCeiling: 32768},
		{name: "hard cap cannot exceed training", trained: 8192, hardCap: 32768, wantStart: 8192, wantCeiling: 8192},
		{name: "memory cap wins", trained: 32768, hardCap: 8192, wantStart: 8192, wantCeiling: 8192},
		{name: "no hard cap", trained: 32768, hardCap: 0, wantStart: 16384, wantCeiling: 32768},
		{name: "unknown training", trained: 0, hardCap: 16384, wantStart: 0, wantCeiling: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, ceiling := localContextAllocation(tt.trained, tt.hardCap)
			if start != tt.wantStart || ceiling != tt.wantCeiling {
				t.Errorf("localContextAllocation(%d, %d) = %d/%d, want %d/%d",
					tt.trained, tt.hardCap, start, ceiling, tt.wantStart, tt.wantCeiling)
			}
		})
	}
}

// TestExpandLocalContext pins the expansion contract a preflight depends on:
// only a local model grows, the growth is rounded, the ceiling caps it, and a
// request already inside the window is not an expansion.
func TestExpandLocalContext(t *testing.T) {
	t.Setenv("OHGO_LOCAL_NUM_CTX", "24576")
	local := ai.Model{Provider: "ollama", API: ai.APIOllamaChat, Local: true, ContextWindow: 16384, ContextCeiling: 32768, MaxOutputTokens: 8192}

	next, ok := ExpandLocalContext(local, 20000)
	if !ok {
		t.Fatal("ExpandLocalContext refused a request under the ceiling")
	}
	if next.ContextWindow != 20480 {
		t.Errorf("window = %d, want 20480 rounded up from the requirement", next.ContextWindow)
	}
	if next.MaxOutputTokens > next.ContextWindow {
		t.Errorf("output %d exceeds window %d", next.MaxOutputTokens, next.ContextWindow)
	}

	if _, ok := ExpandLocalContext(local, 16000); ok {
		t.Error("expanded a request that already fits")
	}

	// The environment ceiling is a hard bound even when the model was trained
	// for more: allocating past it is the memory failure the bound exists for.
	next, ok = ExpandLocalContext(local, 90000)
	if !ok || next.ContextWindow != 24576 {
		t.Errorf("window = %d (ok=%v), want the 24576 environment ceiling", next.ContextWindow, ok)
	}

	cloud := local
	cloud.Local = false
	if _, ok := ExpandLocalContext(cloud, 20000); ok {
		t.Error("expanded a hosted model's provider-owned window")
	}

	// A model already at its ceiling cannot grow, so the caller must report
	// the constraint rather than retry the same request.
	pinned := local
	pinned.ContextWindow = 24576
	if _, ok := ExpandLocalContext(pinned, 90000); ok {
		t.Error("expanded past the ceiling")
	}
}

// TestParameterBillions proves the advisory reads the runtime's own label and
// leaves a shape it cannot interpret unknown.
func TestParameterBillions(t *testing.T) {
	tests := map[string]float64{
		"1.5B": 1.5,
		"480b": 480,
		"8.0B": 8,
		"8x7B": 0,
		"":     0,
		"LLM":  0,
	}
	for label, want := range tests {
		if got := parameterBillions(label); got != want {
			t.Errorf("parameterBillions(%q) = %v, want %v", label, got, want)
		}
	}
}
