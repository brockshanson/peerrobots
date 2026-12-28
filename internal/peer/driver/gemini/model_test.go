package gemini

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestDefaultModel_IsSet(t *testing.T) {
	if DefaultModel == "" {
		t.Fatal("DefaultModel must not be empty")
	}
}

func TestResolveObservedLabel(t *testing.T) {
	log := []byte(`ERROR: logging before google.Init: I0806 15:52:25.384044     238 model_config_manager.go:311] Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"
ERROR: logging before google.Init: I0806 15:52:25.384185     292 model_config_manager.go:311] Propagating selected model override to backend: label="Gemini 3.6 Flash (Low)"
`)
	if got := ResolveObservedLabel(log); got != "Gemini 3.6 Flash (Low)" {
		t.Fatalf("got %q", got)
	}
}

func TestResolveObservedLabel_MissingLine(t *testing.T) {
	if got := ResolveObservedLabel([]byte("nothing useful here\n")); got != "" {
		t.Fatalf("expected empty on a missing Propagating line, got %q", got)
	}
}

func TestResolveObservedLabel_TakesLastOccurrence(t *testing.T) {
	log := []byte(`Propagating selected model override to backend: label="Gemini 3.1 Pro (High)"
Propagating selected model override to backend: label="Gemini 3.5 Flash (Medium)"
`)
	if got := ResolveObservedLabel(log); got != "Gemini 3.5 Flash (Medium)" {
		t.Fatalf("got %q, want the last occurrence", got)
	}
}

func TestNormalizeModel_LabelAndSlugConverge(t *testing.T) {
	cases := []struct{ label, slug string }{
		{"Gemini 3.5 Flash (Medium)", "gemini-3.5-flash-medium"},
		{"Gemini 3.6 Flash (Low)", "gemini-3.6-flash-low"},
		{"Gemini 3.1 Pro (High)", "gemini-3.1-pro-high"},
	}
	for _, c := range cases {
		if NormalizeModel(c.label) != NormalizeModel(c.slug) {
			t.Fatalf("normalize(%q)=%q != normalize(%q)=%q", c.label, NormalizeModel(c.label), c.slug, NormalizeModel(c.slug))
		}
		if NormalizeModel(c.slug) != c.slug {
			t.Fatalf("normalize(%q)=%q, want unchanged slug form", c.slug, NormalizeModel(c.slug))
		}
	}
}

func TestNormalizeModel_ActualSubstitutionStillDiffers(t *testing.T) {
	if NormalizeModel("Gemini 3.1 Pro (High)") == NormalizeModel("Gemini 3.6 Flash (High)") {
		t.Fatal("expected different models to normalize differently")
	}
}

func TestLabelNamesModel_OnlyAMissingVersionIsForgiven(t *testing.T) {
	for _, c := range []struct {
		label, slug string
		want        bool
	}{
		{"Gemini Hydrogen (Medium)", "gemini-4-hydrogen-medium", true},
		{"Gemini 4 Hydrogen (Medium)", "gemini-4-hydrogen-medium", true},
		{"Gemini 5 Hydrogen (Medium)", "gemini-4-hydrogen-medium", false},
		{"Gemini Hydrogen (Low)", "gemini-4-hydrogen-medium", false},
		{"Gemini Neon (Medium)", "gemini-4-hydrogen-medium", false},
	} {
		if got := labelNamesModel(c.label, c.slug); got != c.want {
			t.Errorf("labelNamesModel(%q, %q) = %v, want %v", c.label, c.slug, got, c.want)
		}
	}
}

func TestInvoke_VersionlessLabelNeedsTheStreamToNameTheModel(t *testing.T) {
	for _, c := range []struct {
		init      string
		telemetry bool
		want      envelope.ModelVerification
	}{
		{"gemini-4-hydrogen-medium", true, envelope.Observed}, {"gemini-4-hydrogen-medium", false, envelope.Observed},
		{"gemini-5-hydrogen-medium", true, envelope.Mismatch}, {"", true, envelope.Mismatch},
	} {
		var stderr bytes.Buffer
		stream := `{"event":"init","conversation_id":"conv-1","init":{"model":"` + c.init + `"}}
{"event":"result","result":{"conversation_id":"conv-1","status":"SUCCESS","response":"PONG"}}
`
		d := newTestDriver(Config{
			Runner:   &fakeRunner{stdout: []byte(stream), logLine: "Resolving model gemini-4-hydrogen-medium\n" + `Propagating selected model override to backend: label="Gemini Hydrogen (Medium)"` + "\n"},
			BlobRoot: t.TempDir(),
			Stderr:   &stderr,
		})
		if c.telemetry {
			d.EnableTelemetry(noopEmitter{})
		}
		e := testEngagement()
		e.ModelRequested = "gemini-4-hydrogen-medium"
		if !c.telemetry {
			e.FirstOutput = func(time.Time) {}
		}
		env, err := d.Invoke(context.Background(), e, "ping")
		if err != nil {
			t.Fatal(err)
		}
		if _, warned := warningByCode(env.Warnings, warningCodeStreamInitModelMismatch); env.Model.Verification != c.want || warned {
			t.Errorf("stream model %q: verification = %s, warned = %v; want %s with no disagreement", c.init, env.Model.Verification, warned, c.want)
		}
		if requested := strings.Contains(stderr.String(), "was requested"); requested != (c.want == envelope.Mismatch) {
			t.Errorf("stream model %q, telemetry %v: stderr = %q", c.init, c.telemetry, stderr.String())
		}
	}
}

func TestCheckInstalled_OnlyAMissingAgy(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	none := func(string) string { return "" }
	if err := New(Config{Getenv: none}).CheckInstalled(); driver.SignInCode(err) != driver.SignInSeatMissing || !strings.Contains(err.Error(), "agy CLI is not installed") {
		t.Fatalf("no agy = %v, want it named as not installed", err)
	}
	bad := func(key string) string {
		if key == agyBinEnv {
			return "/nonexistent/agy"
		}
		return ""
	}
	if err := New(Config{Getenv: bad}).CheckInstalled(); err != nil {
		t.Fatalf("a bad %s = %v, want the fence to report that setting instead", agyBinEnv, err)
	}
}
