package autonomy

import "testing"

func TestDecisionFrontierNeverAutomatesAuthorityOrTradeOffs(t *testing.T) {
	// The contract: adaptive autonomy removes questions about bounded layout,
	// never about authority, irreversible effects, or a trade-off the human
	// explicitly opened.
	cases := []struct {
		name      string
		facts     DecisionFacts
		wantCont  bool
		wantFront Frontier
	}{
		{
			name:      "bounded reversible layout",
			facts:     DecisionFacts{Bounded: true},
			wantCont:  true,
			wantFront: Machine,
		},
		{
			name:      "authority move",
			facts:     DecisionFacts{Bounded: true, MovesAuthority: true},
			wantCont:  false,
			wantFront: Human,
		},
		{
			name:      "user named alternatives",
			facts:     DecisionFacts{Bounded: true, UserNamedAlternatives: true},
			wantCont:  false,
			wantFront: Human,
		},
		{
			name:      "irreversible",
			facts:     DecisionFacts{Bounded: true, Irreversible: true},
			wantCont:  false,
			wantFront: Human,
		},
		{
			name:      "existing convention",
			facts:     DecisionFacts{Bounded: true, EstablishedConvention: true},
			wantCont:  false,
			wantFront: Human,
		},
		{
			name:      "unbounded",
			facts:     DecisionFacts{},
			wantCont:  false,
			wantFront: Human,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			frontier, _ := ClassifyDecision(tc.facts)
			if frontier != tc.wantFront {
				t.Fatalf("frontier = %s, want %s", frontier, tc.wantFront)
			}
			cont, _ := ContinueUnprompted(Adaptive, tc.facts)
			if cont != tc.wantCont {
				t.Fatalf("continue = %v, want %v", cont, tc.wantCont)
			}
			if tc.wantFront == Human {
				if cont, _ := ContinueUnprompted(Adaptive, tc.facts); cont {
					t.Fatal("a human frontier continued unprompted")
				}
			}
		})
	}
}

func TestDecisionFrontierManualAlwaysAsks(t *testing.T) {
	machine := DecisionFacts{Bounded: true}
	if cont, _ := ContinueUnprompted(Manual, machine); cont {
		t.Fatal("manual mode continued through a machine-resolvable decision")
	}
}
