package fence

import "testing"

func testCeiling() Ceiling {
	return Ceiling{
		SlatFS:       {Mode: "readonly", Enforcement: Enforced},
		SlatLedger:   {Mode: "none", Enforcement: Enforced},
		SlatNet:      {Mode: "deny", Enforcement: Enforced},
		SlatServices: {Mode: "deny", Enforcement: Honor},
		SlatSecrets:  {Mode: "inherit", Enforcement: Honor},
	}
}

func TestGrant_WithinCeilingSucceeds(t *testing.T) {
	profile, err := Grant(MinimalRequest(), testCeiling())
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	if profile[SlatFS].Mode != "readonly" {
		t.Fatalf("got fs mode %q", profile[SlatFS].Mode)
	}
	if HasHonorSlat(profile) == false {
		t.Fatal("expected services/secrets honor slats to be visible in the granted profile")
	}
}

func TestGrant_ExceedingCeilingRefuses(t *testing.T) {
	req := MinimalRequest()
	req[SlatLedger] = "write"
	profile, err := Grant(req, testCeiling())
	if err == nil {
		t.Fatal("expected a fence_violation refusal")
	}
	v, ok := err.(Violation)
	if !ok {
		t.Fatalf("expected a Violation, got %T: %v", err, err)
	}
	if v.Slat != SlatLedger {
		t.Fatalf("expected violation on ledger, got %q", v.Slat)
	}
	if len(profile) != len(AllSlats) {
		t.Fatalf("expected a full ceiling profile on violation, got %d slats", len(profile))
	}
}

func TestGrant_NeverGrantsWiderThanRequested(t *testing.T) {
	req := MinimalRequest()
	ceil := testCeiling()
	ceil[SlatFS] = SlatProfile{Mode: "live", Enforcement: Enforced}
	profile, err := Grant(req, ceil)
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	if profile[SlatFS].Mode != "readonly" {
		t.Fatalf("granted %q, want the requested readonly mode even though the ceiling allows live", profile[SlatFS].Mode)
	}
}

func TestDegenerateProfile_UsesUnknownMode(t *testing.T) {
	p := DegenerateProfile()
	if len(p) != len(AllSlats) {
		t.Fatalf("expected a full five-slat profile, got %d slats", len(p))
	}
	for _, slat := range AllSlats {
		sp, ok := p[slat]
		if !ok {
			t.Fatalf("degenerate profile missing slat %q", slat)
		}
		if sp.Mode != ModeUnknown {
			t.Fatalf("slat %q: expected mode %q (nothing ran), got %q", slat, ModeUnknown, sp.Mode)
		}
		if sp.Enforcement != Honor {
			t.Fatalf("slat %q: expected honor enforcement, got %q", slat, sp.Enforcement)
		}
	}
}

func TestIsComplete(t *testing.T) {
	if IsComplete(nil) {
		t.Fatal("nil profile must not be complete")
	}
	if IsComplete(Profile{}) {
		t.Fatal("empty profile must not be complete")
	}
	full := DegenerateProfile()
	if !IsComplete(full) {
		t.Fatal("a full five-slat profile must be complete")
	}
	partial := DegenerateProfile()
	delete(partial, SlatSecrets)
	if IsComplete(partial) {
		t.Fatal("a profile missing a required slat must not be complete")
	}
}

func TestGrant_EchoesBrokeredEnforcement(t *testing.T) {
	ceil := testCeiling()
	ceil[SlatLedger] = SlatProfile{Mode: "write", Enforcement: Brokered, Detail: Detail("seat writes intents to .peerrobots/ledger-intents.jsonl; orchestrator applies on harvest")}
	req := MinimalRequest()
	req[SlatLedger] = "write"

	profile, err := Grant(req, ceil)
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	got := profile[SlatLedger]
	if got.Enforcement != Brokered {
		t.Fatalf("expected ledger enforcement %q, got %q", Brokered, got.Enforcement)
	}
	if got.Mode != "write" {
		t.Fatalf("expected ledger mode %q, got %q", "write", got.Mode)
	}
	if got.Detail == nil || *got.Detail == "" {
		t.Fatal("a brokered slat must name its broker in detail")
	}
}

func TestGrant_ViolationWithIncompleteCeilingYieldsPartialProfile(t *testing.T) {
	req := MinimalRequest()
	req[SlatFS] = "live"
	ceil := testCeiling()
	delete(ceil, SlatSecrets)
	profile, err := Grant(req, ceil)
	if err == nil {
		t.Fatal("expected a fence_violation refusal")
	}
	if _, ok := err.(Violation); !ok {
		t.Fatalf("expected a Violation, got %T: %v", err, err)
	}
	if IsComplete(profile) {
		t.Fatal("expected a partial ceilingProfile (missing secrets) to demonstrate the gap IsComplete must catch")
	}
	if len(profile) != len(AllSlats)-1 {
		t.Fatalf("expected exactly one missing slat, got %d present of %d", len(profile), len(AllSlats))
	}
}

func TestHonorAll(t *testing.T) {
	modes := map[Slat]string{
		SlatFS:       "live",
		SlatLedger:   "write",
		SlatNet:      "allow",
		SlatServices: "allow",
		SlatSecrets:  "inherit",
	}
	ceil := HonorAll(modes, "some reason", ReasonUnmeasured)

	if !IsComplete(Profile(ceil)) {
		t.Fatal("expected HonorAll to cover every slat in AllSlats")
	}
	for _, slat := range AllSlats {
		got := ceil[slat]
		if got.Mode != modes[slat] {
			t.Errorf("slat %q: got mode %q, want %q", slat, got.Mode, modes[slat])
		}
		if got.Enforcement != Honor {
			t.Errorf("slat %q: got enforcement %q, want %q", slat, got.Enforcement, Honor)
		}
		if got.HonorReason != ReasonUnmeasured {
			t.Errorf("slat %q: got honor_reason %q, want %q", slat, got.HonorReason, ReasonUnmeasured)
		}
		if got.Detail == nil || *got.Detail != "some reason" {
			t.Errorf("slat %q: expected detail %q, got %v", slat, "some reason", got.Detail)
		}
	}
}

func TestHonorAll_MissingModeYieldsEmptyString(t *testing.T) {
	ceil := HonorAll(map[Slat]string{SlatFS: "readonly"}, "reason", ReasonUnbuilt)
	if len(ceil) != len(AllSlats) {
		t.Fatalf("expected all %d slats present, got %d", len(AllSlats), len(ceil))
	}
	if ceil[SlatNet].Mode != "" {
		t.Fatalf("expected zero-value mode for an unset slat, got %q", ceil[SlatNet].Mode)
	}
	if ceil[SlatNet].Enforcement != Honor {
		t.Fatalf("expected honor enforcement even for an unset slat, got %q", ceil[SlatNet].Enforcement)
	}
}
