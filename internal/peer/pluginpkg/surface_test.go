package pluginpkg

import "testing"

func TestSurfacesAndLayoutsAgree(t *testing.T) {
	for id := range Layouts {
		if _, ok := Surfaces[id]; !ok {
			t.Errorf("host %q has a Layout (we can emit a plugin for it) but no Surface (we cannot find it on disk); add a Surfaces entry", id)
		}
	}
	for id := range Surfaces {
		if _, ok := Layouts[id]; ok {
			continue
		}
		if _, declared := HandMaintainedHosts[id]; !declared {
			t.Errorf("host %q has a Surface but no Layout and no HandMaintainedHosts entry; either add a Layout or state why this host ships differently", id)
		}
	}
	for id := range HandMaintainedHosts {
		if _, ok := Surfaces[id]; !ok {
			t.Errorf("HandMaintainedHosts names %q, which is not a Surface at all", id)
		}
		if _, ok := Layouts[id]; ok {
			t.Errorf("host %q is declared hand-maintained but DOES have a Layout; remove the HandMaintainedHosts entry rather than leaving a stale exemption", id)
		}
	}
}

func TestSurfaceFieldsPopulated(t *testing.T) {
	for id, s := range Surfaces {
		if s.ID != id {
			t.Errorf("Surfaces[%q].ID is %q; the key and the ID must match", id, s.ID)
		}
		if s.Display == "" {
			t.Errorf("Surfaces[%q].Display is empty", id)
		}
		if s.Command == "" {
			t.Errorf("Surfaces[%q].Command is empty", id)
		}
		if len(s.VersionArgs) == 0 {
			t.Errorf("Surfaces[%q].VersionArgs is empty; detection cannot report an effective version", id)
		}
		if s.ConfigDirRel == "" {
			t.Errorf("Surfaces[%q].ConfigDirRel is empty", id)
		}
	}
}

func TestAgyHasNoConfigDirOverride(t *testing.T) {
	if got := Surfaces["agy"].ConfigDirEnv; got != "" {
		t.Fatalf("agy ConfigDirEnv is now %q; agy's isolation was measured as $HOME-only against 1.1.15 — update the runbook and this test together with the new measurement", got)
	}
}
