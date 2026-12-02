package autonomy

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/security"
)

func request(cap security.Capability, risk security.Risk, scope security.ScopeClass, mutates bool) security.Request {
	return security.Request{Capability: cap, Risk: risk, Scope: security.Scope{Class: scope}, Mutates: mutates}
}

func TestManualNeverAutomates(t *testing.T) {
	// The regression this defends: a pre-existing session must behave exactly
	// as before. Nothing new may run without a prompt until the human selects
	// adaptive autonomy.
	for _, req := range []security.Request{
		request(security.CapabilityRead, security.RiskLow, security.ScopeInside, false),
		request(security.CapabilityWrite, security.RiskMedium, security.ScopeInside, true),
		request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false),
	} {
		v := Evaluate(Input{Mode: Manual, Request: req})
		if v.Auto {
			t.Fatalf("%s under manual mode was auto-eligible", req.Capability)
		}
	}
}

func TestAdaptiveAutomatesOnlyBoundedLocalActions(t *testing.T) {
	cases := []struct {
		name    string
		input   Input
		want    bool
		wantCls Class
	}{
		{
			name:    "workspace read",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityRead, security.RiskLow, security.ScopeInside, false)},
			want:    true,
			wantCls: Observe,
		},
		{
			name:    "local non-mutating check",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false)},
			want:    true,
			wantCls: Verify,
		},
		{
			name:    "bounded workspace write",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityWrite, security.RiskMedium, security.ScopeInside, true)},
			want:    true,
			wantCls: SafeWrite,
		},
		{
			name:    "network egress stays prompted",
			input:   Input{Mode: Adaptive, Network: true, Request: request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false)},
			want:    false,
			wantCls: Sensitive,
		},
		{
			name:    "credential-shaped command stays prompted",
			input:   Input{Mode: Adaptive, Sensitive: true, Request: request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false)},
			want:    false,
			wantCls: Sensitive,
		},
		{
			name:    "opaque program stays prompted",
			input:   Input{Mode: Adaptive, Opaque: true, Request: request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false)},
			want:    false,
			wantCls: Sensitive,
		},
		{
			name:    "external read stays prompted",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityNetwork, security.RiskMedium, security.ScopeExternal, false)},
			want:    false,
			wantCls: Sensitive,
		},
		{
			name:    "destructive stays prompted",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityExec, security.RiskHigh, security.ScopeInside, true)},
			want:    false,
			wantCls: Destructive,
		},
		{
			name:    "outside-workspace write stays prompted",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityWrite, security.RiskHigh, security.ScopeOutside, true)},
			want:    false,
			wantCls: Destructive,
		},
		{
			name:    "unknown risk fails closed",
			input:   Input{Mode: Adaptive, Request: request(security.CapabilityWrite, security.Risk("other"), security.ScopeInside, true)},
			want:    false,
			wantCls: Sensitive,
		},
		{
			name:    "unknown capability fails closed",
			input:   Input{Mode: Adaptive, Request: request(security.Capability("teleport"), security.RiskMedium, security.ScopeInside, false)},
			want:    false,
			wantCls: Sensitive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Evaluate(tc.input)
			if v.Auto != tc.want {
				t.Fatalf("auto = %v, want %v (%s)", v.Auto, tc.want, v.Reason)
			}
			if v.Class != tc.wantCls {
				t.Fatalf("class = %s, want %s", v.Class, tc.wantCls)
			}
		})
	}
}

func TestParseModeRefusesUnknownValues(t *testing.T) {
	// A typo must never widen autonomy: an unparsed value is not adaptive.
	for _, value := range []string{"adaptive", " Adaptive ", "MANUAL"} {
		if _, ok := ParseMode(value); !ok {
			t.Fatalf("ParseMode(%q) rejected a known mode", value)
		}
	}
	for _, value := range []string{"", "auto", "yes", "hardened", "A2"} {
		if mode, ok := ParseMode(value); ok {
			t.Fatalf("ParseMode(%q) = %q, wanted refusal", value, mode)
		}
	}
}

func BenchmarkEvaluate(b *testing.B) {
	// Eligibility runs once per tool call, so it must stay far below the cost
	// of the model or the execution it gates.
	req := request(security.CapabilityExec, security.RiskMedium, security.ScopeInside, false)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		Evaluate(Input{Mode: Adaptive, Request: req})
	}
}
