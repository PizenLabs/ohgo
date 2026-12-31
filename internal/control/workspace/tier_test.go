package workspace

import (
	"testing"

	"github.com/PizenLabs/ohgo/internal/control/contract"
)

func TestBuildIntentContractInfersVerificationTiers(t *testing.T) {
	intent := BuildIntentContract("Update the status panel. Wait until the ready indicator appears within 2000ms, never leak secrets, and do not change other files.")
	tiers := contract.DecomposeVerification(intent.Verification)
	if len(tiers.Temporal) != 1 {
		t.Fatalf("temporal requirements = %+v, want one from bounded wait language", tiers.Temporal)
	}
	var secrets, scope bool
	for _, requirement := range tiers.Adversarial {
		switch requirement.EffectiveAdversarial() {
		case contract.AdversarialSecrets:
			secrets = true
		case contract.AdversarialScope:
			scope = true
		}
	}
	if !secrets || !scope {
		t.Fatalf("adversarial requirements = %+v, want secrets and scope", tiers.Adversarial)
	}
}

// Naming a timeout as a feature to add is not a request for a bounded
// temporal verification. Inferring a tier from the word alone would make
// "add a timeout" demand polling evidence it never asked for.
func TestBuildIntentContractDoesNotInferTierFromCodeTimeout(t *testing.T) {
	intent := BuildIntentContract("Add a timeout of 30 seconds to the HTTP client.")
	for _, requirement := range intent.Verification {
		if requirement.EffectiveTier() != contract.TierInvariant {
			t.Fatalf("feature request inferred a verification tier: %+v", requirement)
		}
	}
}

func TestVerificationTierRequirementDeduplicates(t *testing.T) {
	existing := []VerificationRequirement{{Kind: VerifyAny, Tier: contract.TierTemporal}}
	got := verificationTierRequirements("wait until it settles", ObjectiveMutation, existing)
	if len(got) != 0 {
		t.Fatalf("duplicate tier requirement = %+v, want none", got)
	}
}
