package contract

import "testing"

func TestDecomposeVerificationSeparatesTiers(t *testing.T) {
	reqs := []VerificationRequirement{
		{Kind: VerifyScope, Scope: "pkg"},
		{Kind: VerifyAny, Tier: TierTemporal},
		{Kind: VerifyAny, Tier: TierAdversarial, Adversarial: AdversarialSecrets},
		{Kind: VerifyAny, Tier: "unknown-future-tier"},
	}
	got := DecomposeVerification(reqs)
	if len(got.Invariant) != 2 || len(got.Temporal) != 1 || len(got.Adversarial) != 1 {
		t.Fatalf("decomposition = %d invariant, %d temporal, %d adversarial; want 2/1/1", len(got.Invariant), len(got.Temporal), len(got.Adversarial))
	}
	if got.Temporal[0].Tier != TierTemporal {
		t.Errorf("temporal requirement lost its tier: %+v", got.Temporal[0])
	}
	if got.Adversarial[0].Adversarial != AdversarialSecrets {
		t.Errorf("adversarial requirement lost its kind: %+v", got.Adversarial[0])
	}
	if (VerificationRequirement{}).EffectiveTier() != TierInvariant {
		t.Errorf("default tier = %q, want invariant", (VerificationRequirement{}).EffectiveTier())
	}
	if !TierInvariant.Valid() || !TierTemporal.Valid() || !TierAdversarial.Valid() || VerificationTier("x").Valid() {
		t.Error("tier validity table is wrong")
	}
	if !AdversarialSecrets.Valid() || !AdversarialScope.Valid() || !AdversarialTransaction.Valid() ||
		!AdversarialNegative.Valid() || AdversarialKind("x").Valid() {
		t.Error("adversarial kind validity table is wrong")
	}
}
