package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func runSeatsWhyJSON(t *testing.T) seatsWhyDoc {
	t.Helper()
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHelp([]string{"seats", "--why", "--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	dec := json.NewDecoder(strings.NewReader(readFile(t, stdout.Name())))
	dec.DisallowUnknownFields()
	var doc seatsWhyDoc
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode --why --json: %v", err)
	}
	return doc
}

func jsonEntry(doc seatsWhyDoc, seat string, slat fence.Slat) (seatsWhyEntry, bool) {
	for _, e := range doc.Entries {
		if e.Seat == seat && e.Slat == string(slat) {
			return e, true
		}
	}
	return seatsWhyEntry{}, false
}

func jsonSubClaim(doc seatsWhyDoc, seat string, slat fence.Slat, name fence.SubClaimName) (seatsWhySub, bool) {
	e, ok := jsonEntry(doc, seat, slat)
	if !ok {
		return seatsWhySub{}, false
	}
	for _, s := range e.SubClaims {
		if s.Name == string(name) {
			return s, true
		}
	}
	return seatsWhySub{}, false
}

func TestHelpSeatsWhyLinesStandOnTheirOwn(t *testing.T) {
	installOfflineNestForHelp(t)
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", got, exitOK, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	sections := 0
	for _, block := range strings.Split(out, "\n\n") {
		idx := strings.Index(block, "\n  why\n")
		if idx < 0 {
			continue
		}
		sections++
		lines := strings.Split(strings.TrimRight(block[idx+len("\n  why\n"):], "\n"), "\n")
		labels := []string{fence.Label(fence.SlatFS), fence.ReadsLabel}
		for _, slat := range fence.AllSlats[1:] {
			labels = append(labels, fence.Label(slat))
		}
		if len(lines) != len(labels) {
			t.Errorf("why section has %d lines, want writes, reads and one per other limit (%d):\n%s", len(lines), len(labels), block)
		}
		for i, line := range lines {
			if i >= len(labels) {
				break
			}
			prefix := "    " + padRight(labels[i], 11) + " "
			if !strings.HasPrefix(line, prefix) {
				t.Errorf("line %d does not start with %q:\n%s", i, prefix, line)
				continue
			}
			sentence := strings.TrimPrefix(line, prefix)
			if strings.HasPrefix(sentence, "[") {
				if end := strings.Index(sentence, "] "); end > 0 {
					sentence = sentence[end+2:]
				}
			}
			if err := fence.CheckUserText(sentence, fence.MaxSummaryLen); err != nil {
				t.Errorf("%s: %v:\n%s", labels[i], err, line)
			}
		}
	}
	if sections == 0 {
		t.Fatal("no seat printed a why section — this cell verified nothing")
	}
}

func padRight(s string, n int) string {
	for len(s) < n {
		s += " "
	}
	return s
}

func TestHelpSeatsWhyJSONShape(t *testing.T) {
	installOfflineNestForHelp(t)
	doc := runSeatsWhyJSON(t)
	if doc.Schema != seatsWhySchema || doc.Posture != "ask" {
		t.Fatalf("schema/posture = %q/%q, want %q/ask", doc.Schema, doc.Posture, seatsWhySchema)
	}
	unavailable := map[string]bool{}
	for _, u := range doc.Unavailable {
		unavailable[u.Seat] = true
		if u.Error == "" {
			t.Errorf("unavailable seat %q carries no error", u.Seat)
		}
	}
	getenv := func(string) string { return "" }
	want := 0
	for _, seat := range askSeatsUnderTest() {
		launcher, _, _, err := resolveAskLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			if !unavailable[seat] {
				t.Errorf("seat %q failed to resolve but is not listed unavailable", seat)
			}
			continue
		}
		_, profile, err := engage.AskLimits(getenv, launcher)
		if err != nil {
			if !unavailable[seat] {
				t.Errorf("seat %q fence failed but is not listed unavailable", seat)
			}
			continue
		}
		for _, slat := range fence.AllSlats {
			want++
			sp := profile[slat]
			e, ok := jsonEntry(doc, seat, slat)
			if !ok {
				t.Errorf("seat %q slat %q: no JSON entry", seat, slat)
				continue
			}
			if e.Mode != sp.Mode || e.Enforcement != string(sp.Enforcement) {
				t.Errorf("seat %q slat %q: mode/enforcement = %q/%q, live %q/%q", seat, slat, e.Mode, e.Enforcement, sp.Mode, sp.Enforcement)
			}
			if wantClass := map[bool]string{true: string(sp.HonorReason), false: ""}[sp.Enforcement == fence.Honor]; e.Class != wantClass {
				t.Errorf("seat %q slat %q: class = %q, want %q", seat, slat, e.Class, wantClass)
			}
			if e.Summary != fence.PlainSummary(slat, sp) || e.How != fence.PlainHow(sp) {
				t.Errorf("seat %q slat %q: summary/how do not match the live profile:\n%q\n%q", seat, slat, e.Summary, e.How)
			}
			if err := fence.CheckUserText(e.Summary, fence.MaxSummaryLen); err != nil {
				t.Errorf("seat %q slat %q summary: %v", seat, slat, err)
			}
			if err := fence.CheckUserText(e.How, 0); err != nil {
				t.Errorf("seat %q slat %q how: %v", seat, slat, err)
			}
			if len(e.SubClaims) != len(sp.SubClaims) {
				t.Errorf("seat %q slat %q: %d sub_claims, live %d", seat, slat, len(e.SubClaims), len(sp.SubClaims))
				continue
			}
			for i, sub := range sp.SubClaims {
				got := e.SubClaims[i]
				if got.Name != string(sub.Name) || got.Enforcement != string(sub.Enforcement) || got.EnforcedBy != string(sub.EnforcedBy) {
					t.Errorf("seat %q %s sub %d = %+v, live %+v", seat, slat, i, got, sub)
				}
				if (got.Class != "") != (sub.Enforcement == fence.Honor) {
					t.Errorf("seat %q %s/%s: class %q on enforcement %q", seat, slat, sub.Name, got.Class, sub.Enforcement)
				}
				if err := fence.CheckUserText(got.Summary, fence.MaxSummaryLen); err != nil {
					t.Errorf("seat %q %s/%s summary: %v", seat, slat, sub.Name, err)
				}
				if err := fence.CheckUserText(got.How, 0); err != nil {
					t.Errorf("seat %q %s/%s how: %v", seat, slat, sub.Name, err)
				}
			}
		}
	}
	if want == 0 {
		t.Fatal("no seat produced a fence — this cell verified nothing")
	}
	if len(doc.Entries) != want {
		t.Errorf("JSON carries %d entries, want %d (one per available seat and slat)", len(doc.Entries), want)
	}
}

func TestHelpSeatsWhyUsesAgyOverride(t *testing.T) {
	installOfflineNestForHelp(t)
	prior := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = prior })
	resolveAskLauncher = func(seat, model, effort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error) {
		launcher, resolved, resolvedEffort, err := prior(seat, model, effort, getenv, stderr)
		if g, ok := launcher.(*gemini.Driver); ok {
			g.SetVersionProbe(nil)
		}
		return launcher, resolved, resolvedEffort, err
	}
	root := t.TempDir()
	marker := filepath.Join(root, "agy-marker")
	writeAgy := func(name string) string {
		targetName := name + "-target"
		target := fakecli.Path(root, targetName)
		fakecli.Install(t, root, targetName, fakecli.Config{
			Record:    &fakecli.Record{Path: marker, Append: true, Text: target + "\n"},
			Responses: []fakecli.Response{{Args: []string{"--version"}, ExactArgs: true, Stdout: "agy " + gemini.CheckAgyVersion("").Pin + "\n"}},
		})
		path := fakecli.Path(root, name)
		if err := os.Symlink(target, path); err != nil {
			return target
		}
		return path
	}
	override := writeAgy("agy-override")
	pathAgy := writeAgy("agy")
	t.Setenv("PEER_AGY_BIN", override)
	t.Setenv("PATH", filepath.Dir(pathAgy))

	assertOnlyOverride := func(surface string) {
		t.Helper()
		resolvedOverride, err := filepath.EvalSymlinks(override)
		if err != nil {
			t.Fatalf("resolve %s override: %v", surface, err)
		}
		got := readFile(t, marker)
		probes := strings.Fields(got)
		if len(probes) == 0 {
			t.Fatalf("%s did not probe agy", surface)
		}
		for _, probe := range probes {
			if resolvedProbe, err := filepath.EvalSymlinks(probe); err == nil {
				probe = resolvedProbe
			}
			if probe != resolvedOverride {
				t.Fatalf("%s version probes = %q, want only the PEER_AGY_BIN executable", surface, got)
			}
		}
	}
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHelp([]string{"seats", "--why"}, stdout, stderr); got != exitOK {
		t.Fatalf("human --why exit = %d, stderr=%q", got, readFile(t, stderr.Name()))
	}
	assertOnlyOverride("human help")
	override = writeAgy("agy-override-json")
	t.Setenv("PEER_AGY_BIN", override)
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	doc := runSeatsWhyJSON(t)
	if len(doc.Entries) == 0 {
		t.Fatal("help seats produced no entries")
	}
	assertOnlyOverride("JSON help")
}

func TestHelpSeatsWhyJSONMatchesSchema(t *testing.T) {
	raw, err := os.ReadFile("../../schemas/help-seats-why.v1.json")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	type node struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
		Defs       map[string]json.RawMessage `json:"$defs"`
	}
	var root node
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	def := func(name string) node {
		var n node
		if err := json.Unmarshal(root.Defs[name], &n); err != nil {
			t.Fatalf("schema $defs/%s: %v", name, err)
		}
		return n
	}
	keysOf := func(v any) []string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return whyJSONKeys(m)
	}
	sub := seatsWhySub{Name: "net-local", Mode: "deny", Enforcement: "honor", EnforcedBy: "none", Class: "unset", Summary: "s", How: "h"}
	ev := &seatEvidence{Platform: "p", MeasuredPlatform: "m", CLIVersionMeasured: "1.0.0", MeasuredOn: "2026-01-01"}
	entry := seatsWhyEntry{Seat: "x", Slat: "net", Mode: "deny", Enforcement: "honor", Class: "unset", Summary: "s", How: "h", Reads: &seatsWhyRead{Summary: "r"}, Evidence: ev, SubClaims: []seatsWhySub{sub}}
	full := seatsWhyDoc{Schema: seatsWhySchema, SchemaVersion: seatsWhySchemaVersion, Posture: "ask", Entries: []seatsWhyEntry{entry}, Unavailable: []seatsWhyUnavailable{{Seat: "y", Error: "e"}}}
	for _, c := range []struct {
		what   string
		schema node
		value  any
		bare   any
	}{
		{"document", root, full, seatsWhyDoc{}},
		{"$defs/entry", def("entry"), entry, seatsWhyEntry{}},
		{"$defs/sub_claim", def("sub_claim"), sub, seatsWhySub{}},
		{"$defs/unavailable", def("unavailable"), seatsWhyUnavailable{Seat: "y", Error: "e"}, seatsWhyUnavailable{}},
		{"$defs/evidence", def("evidence"), *ev, seatEvidence{}},
		{"$defs/reads", def("reads"), seatsWhyRead{Summary: "r"}, seatsWhyRead{}},
	} {
		goKeys, schemaKeys := keysOf(c.value), whyJSONKeys(c.schema.Properties)
		if strings.Join(goKeys, ",") != strings.Join(schemaKeys, ",") {
			t.Errorf("%s: Go emits %v, schema describes %v", c.what, goKeys, schemaKeys)
		}
		emitted := map[string]bool{}
		for _, k := range keysOf(c.bare) {
			emitted[k] = true
		}
		for _, k := range c.schema.Required {
			if !emitted[k] {
				t.Errorf("%s: schema requires %q but a zero value does not emit it", c.what, k)
			}
		}
	}

	var consts struct {
		Properties struct {
			Schema struct {
				Const string `json:"const"`
			} `json:"schema"`
		} `json:"properties"`
		Defs struct {
			Class struct {
				Enum []string `json:"enum"`
			} `json:"class"`
			Summary struct {
				MaxLength int `json:"maxLength"`
			} `json:"summary"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &consts); err != nil {
		t.Fatal(err)
	}
	if consts.Properties.Schema.Const != seatsWhySchema {
		t.Errorf("schema const %q, Go emits %q", consts.Properties.Schema.Const, seatsWhySchema)
	}
	if consts.Defs.Summary.MaxLength != fence.MaxSummaryLen {
		t.Errorf("schema summary maxLength %d, fence.MaxSummaryLen %d", consts.Defs.Summary.MaxLength, fence.MaxSummaryLen)
	}
	reasons := []string{string(fence.ReasonUnset), string(fence.ReasonUnbuilt), string(fence.ReasonUnmeasured), string(fence.ReasonUnderived), string(fence.ReasonStructural)}
	sort.Strings(reasons)
	got := append([]string(nil), consts.Defs.Class.Enum...)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(reasons, ",") {
		t.Errorf("schema class enum %v, fence honor reasons %v", got, reasons)
	}
}

func whyJSONKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestHelpJSONRequiresWhyOnSeats(t *testing.T) {
	installOfflineNestForHelp(t)
	for _, args := range [][]string{{"seats", "--json"}, {"hire", "--why", "--json"}, {"--json"}} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runHelp(args, stdout, stderr); got != exitUsage {
			t.Errorf("%v: exit = %d, want %d", args, got, exitUsage)
		}
		if out := readFile(t, stdout.Name()); out != "" {
			t.Errorf("%v: wrote to stdout on a rejected flag: %q", args, out)
		}
		if errOut := readFile(t, stderr.Name()); !bytes.Contains([]byte(errOut), []byte("peer help")) {
			t.Errorf("%v: stderr does not explain: %q", args, errOut)
		}
	}
}

func TestHelpSeatsWhyJSONReportsReadsOnFSOnly(t *testing.T) {
	profile := fence.Profile{}
	for _, slat := range fence.AllSlats {
		profile[slat] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced}
	}
	for _, limit := range []string{"", "project", "worktree"} {
		_, summary := fence.ReadWords(limit)
		for _, e := range seatsWhyEntries("x", profile, limit) {
			if e.Slat != string(fence.SlatFS) {
				if e.Reads != nil {
					t.Errorf("%s entry carries reads: %+v", e.Slat, e.Reads)
				}
				continue
			}
			if e.Reads == nil || e.Reads.Limited != (limit != "") || e.Reads.Summary != summary {
				t.Errorf("fs entry reads = %+v, want limit %q with the disclosure", e.Reads, limit)
			}
		}
	}
}
