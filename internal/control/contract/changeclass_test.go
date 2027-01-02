package contract

import (
	"slices"
	"testing"
)

// Change classes come from the request plus the actual diff; the same inputs
// always produce the same ordered classes, and unrelated inputs stay general.
func TestChangeClassesDerivesFromRequestAndDiff(t *testing.T) {
	ui := ChangeClasses("fix the page button", []string{"index.html", "styles.css"}, nil)
	if len(ui) != 1 || ui[0] != ChangeUIBrowser {
		t.Fatalf("UI classes = %v, want [ui_browser]", ui)
	}
	api := ChangeClasses("update the API endpoint", []string{"api/handler.go"}, nil)
	if !slices.Contains(api, ChangeAPIContract) {
		t.Fatalf("API classes = %v, want api_contract", api)
	}
	cli := ChangeClasses("fix the race in the CLI command", []string{"cmd/app/main.go"}, nil)
	if !slices.Contains(cli, ChangeCLIRaceBench) {
		t.Fatalf("CLI classes = %v, want cli_race_bench", cli)
	}
	perf := ChangeClasses("improve the latency performance baseline", nil, nil)
	if !slices.Contains(perf, ChangePerformanceBaseline) {
		t.Fatalf("performance classes = %v, want performance_baseline", perf)
	}
	general := ChangeClasses("update the README", []string{"README.md"}, nil)
	if len(general) != 1 || general[0] != ChangeGeneral {
		t.Fatalf("general classes = %v, want [general]", general)
	}
}

// Every change class carries its tailored proof obligations; the invariant
// diff-scoped obligations are always present for a mutation.
func TestProofObligationsAreTailoredToChangeClass(t *testing.T) {
	cases := []struct {
		classes []ChangeClass
		want    []ProofKind
	}{
		{[]ChangeClass{ChangeUIBrowser}, []ProofKind{ProofReadAfterEdit, ProofCheckAfterChange, ProofOracleIndependence, ProofConsoleClean}},
		{[]ChangeClass{ChangeAPIContract}, []ProofKind{ProofReadAfterEdit, ProofCheckAfterChange, ProofOracleIndependence, ProofHTTPStatus}},
		{[]ChangeClass{ChangeCLIRaceBench}, []ProofKind{ProofReadAfterEdit, ProofCheckAfterChange, ProofOracleIndependence, ProofExitStatus}},
		{[]ChangeClass{ChangePerformanceBaseline}, []ProofKind{ProofReadAfterEdit, ProofCheckAfterChange, ProofOracleIndependence, ProofPerformanceBaseline}},
		{[]ChangeClass{ChangeGeneral}, []ProofKind{ProofReadAfterEdit, ProofCheckAfterChange, ProofOracleIndependence}},
	}
	for _, tc := range cases {
		got := ProofObligations(tc.classes, true)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("ProofObligations(%v) = %v, want %v", tc.classes, got, tc.want)
		}
	}
	// Without a verification contract, only the diff-scoped read remains.
	if got := ProofObligations([]ChangeClass{ChangeGeneral}, false); !slices.Equal(got, []ProofKind{ProofReadAfterEdit}) {
		t.Fatalf("unverified obligations = %v, want only read_after_edit", got)
	}
}

// A UI/browser class from a verification observation requirement is recognized
// even when the diff has no recognized extension yet.
func TestChangeClassesReadsObservationRequirement(t *testing.T) {
	classes := ChangeClasses("verify the result", []string{"README.md"}, []VerificationRequirement{{
		Kind:        VerifyAny,
		Observation: ObserveInteraction,
	}})
	if len(classes) == 0 || classes[0] != ChangeUIBrowser {
		t.Fatalf("classes = %v, want ui_browser from the interaction observation", classes)
	}
}
