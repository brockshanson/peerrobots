package claude

import "testing"

func TestDefaultModel_IsSet(t *testing.T) {
	if DefaultModel == "" {
		t.Fatal("DefaultModel must not be empty")
	}
}

func TestModelMatches_AliasResolvesToFamily(t *testing.T) {
	if !ModelMatches("opus", "claude-opus-4-5-20260101") {
		t.Fatal("expected an opus alias to match a claude-opus-* observed id")
	}
}

func TestModelMatches_CrossFamilyDowngradeIsCaught(t *testing.T) {
	if ModelMatches("haiku", "claude-sonnet-4-6") {
		t.Fatal("expected a haiku request against a sonnet observed id to NOT match")
	}
}

func TestModelMatches_EmptyIsNeverAMatch(t *testing.T) {
	if ModelMatches("", "claude-opus-4-5") || ModelMatches("opus", "") {
		t.Fatal("an empty requested or observed value must never match")
	}
}

func TestSessionModelSwitched_IgnoresSnapshotAndContextMarkers(t *testing.T) {
	if SessionModelSwitched("claude-opus-5-6[1m]", "claude-opus-5-6-20261221") {
		t.Fatal("a context-window marker and a dated snapshot name the same model")
	}
}

func TestSessionModelSwitched_CatchesAGenerationChangeInsideOneFamily(t *testing.T) {
	if !SessionModelSwitched("claude-opus-5-6[1m]", "claude-opus-5") {
		t.Fatal("opus 5.6 -> opus 5 is a switch, even though both are opus")
	}
	if !ModelMatches("opus", "claude-opus-5") {
		t.Fatal("precondition: the substring rule accepts it, which is why the init record is needed")
	}
}

func TestSessionModelSwitched_MissingEitherIDIsNeverASwitch(t *testing.T) {
	if SessionModelSwitched("", "claude-opus-5") || SessionModelSwitched("claude-opus-5", "") {
		t.Fatal("an absent id is an absence, not evidence of a switch")
	}
}
