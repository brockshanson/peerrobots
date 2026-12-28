package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestResolveDelegationID_NoDelegationPrefixPassesThrough(t *testing.T) {
	root := t.TempDir()
	got, err := resolveDelegationID(root, "eng_01jq4z8k7m3fa9x2vb6ncwe1aa")
	if err != nil || got != "eng_01jq4z8k7m3fa9x2vb6ncwe1aa" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestResolveDelegationID_ZeroMatchesPassesThrough(t *testing.T) {
	root := t.TempDir()
	got, err := resolveDelegationID(root, "dlg_01jq4z8k7m3fa9x2vb6ncwe1aa")
	if err != nil || got != "dlg_01jq4z8k7m3fa9x2vb6ncwe1aa" {
		t.Fatalf("got=%q err=%v, want the unresolved dlg_ passed through so the caller's usual not-found path reports it", got, err)
	}
}

func TestResolveDelegationID_ExactlyOneMatchResolves(t *testing.T) {
	root := t.TempDir()
	row := statusTestRow("eng_01jq4z8k7m3fa9x2vb6ncwe2bb", registry.StateIdle)
	row.DelegationID = "dlg_01jq4z8k7m3fa9x2vb6ncwe2bb"
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	got, err := resolveDelegationID(root, "dlg_01jq4z8k7m3fa9x2vb6ncwe2bb")
	if err != nil || got != "eng_01jq4z8k7m3fa9x2vb6ncwe2bb" {
		t.Fatalf("got=%q err=%v", got, err)
	}
}

func TestResolveDelegationID_SeveralMatchesRefuseRatherThanGuess(t *testing.T) {
	root := t.TempDir()
	dlg := "dlg_01jq4z8k7m3fa9x2vb6ncwe3cc"
	for _, eng := range []string{"eng_01jq4z8k7m3fa9x2vb6ncwe4dd", "eng_01jq4z8k7m3fa9x2vb6ncwe5ee"} {
		row := statusTestRow(eng, registry.StateIdle)
		row.DelegationID = dlg
		if err := registry.Create(root, row); err != nil {
			t.Fatal(err)
		}
	}
	_, err := resolveDelegationID(root, dlg)
	var amb *ambiguousDelegationError
	if !errors.As(err, &amb) {
		t.Fatalf("err=%v, want *ambiguousDelegationError", err)
	}
	if len(amb.EngagementIDs) != 2 {
		t.Fatalf("EngagementIDs=%v, want both voices listed", amb.EngagementIDs)
	}
	for _, want := range []string{"eng_01jq4z8k7m3fa9x2vb6ncwe4dd", "eng_01jq4z8k7m3fa9x2vb6ncwe5ee"} {
		found := false
		for _, got := range amb.EngagementIDs {
			found = found || got == want
		}
		if !found {
			t.Fatalf("EngagementIDs=%v missing %s", amb.EngagementIDs, want)
		}
	}
}

func TestResultAcceptsADelegationIDThatResolvesToOneEngagement(t *testing.T) {
	id := "eng_01jq4z8k7m3fa9x2vb6ncwe6ff"
	dlg := "dlg_01jq4z8k7m3fa9x2vb6ncwe6ff"
	registryRoot, _, _ := resultFixture(t, id, registry.StateIdle, fixtureTurn{turn: 1, status: "success", body: "the answer"})
	if _, err := registry.Update(registryRoot, id, func(r *registry.Row) error {
		r.DelegationID = dlg
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"result", dlg}, out, errout); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	if readFile(t, out.Name()) != "the answer\n" {
		t.Fatalf("stdout=%q, want the resolved engagement's captured answer", readFile(t, out.Name()))
	}
}

func TestResultRefusesAnAmbiguousDelegationID(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	dlg := "dlg_01jq4z8k7m3fa9x2vb6ncwe7gg"
	for _, eng := range []string{"eng_01jq4z8k7m3fa9x2vb6ncwe8hh", "eng_01jq4z8k7m3fa9x2vb6ncwe9ii"} {
		row := statusTestRow(eng, registry.StateIdle)
		row.DelegationID = dlg
		if err := registry.Create(root, row); err != nil {
			t.Fatal(err)
		}
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"result", dlg}, out, errout); code != exitRefused {
		t.Fatalf("exit=%d, want exitRefused(%d) per STOP-AND-LIST(a); stderr=%s", code, exitRefused, readFile(t, errout.Name()))
	}
	stderr := readFile(t, errout.Name())
	if !strings.Contains(stderr, "eng_01jq4z8k7m3fa9x2vb6ncwe8hh") || !strings.Contains(stderr, "eng_01jq4z8k7m3fa9x2vb6ncwe9ii") {
		t.Fatalf("stderr=%q, want both eng_ choices named so the operator can pick one", stderr)
	}
}

func TestStatusAcceptsADelegationIDThatResolvesToOneEngagement(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	id, dlg := "eng_01jq4z8k7m3fa9x2vb6ncwebbj", "dlg_01jq4z8k7m3fa9x2vb6ncwebbj"
	row := statusTestRow(id, registry.StateIdle)
	row.DelegationID = dlg
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", dlg}, out, errout); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	if !strings.Contains(readFile(t, out.Name()), id) {
		t.Fatalf("stdout=%q, want the resolved engagement_id", readFile(t, out.Name()))
	}
}

func shortIDRow(t *testing.T, root, id string) {
	t.Helper()
	if err := registry.Create(root, statusTestRow(id, registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
}

func TestResolveShortIDFindsTheOneEngagement(t *testing.T) {
	root := t.TempDir()
	shortIDRow(t, root, "eng_01jq4z8k7m3fa9x2vb6ncwe2bb")
	shortIDRow(t, root, "eng_01jq4z8k7m3fa9x2vb6ncwe5ee")
	if got, err := resolveDelegationID(root, "cwe2bb"); err != nil || got != "eng_01jq4z8k7m3fa9x2vb6ncwe2bb" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	for _, miss := range []string{"zzzzzz", "we2bb", "cwe2bB", "eng_x"} {
		if got, err := resolveDelegationID(root, miss); err != nil || got != miss {
			t.Fatalf("%q resolved to %q, err=%v; want it passed through", miss, got, err)
		}
	}
}

func TestShortIDMatchingTwoEngagementsRefuses(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	ids := []string{"eng_01jq4z8k7m3fa9x2vb6ncwe2bb", "eng_01jq4z8k7m3fa9x2vb7ncwe2bb"}
	for _, id := range ids {
		shortIDRow(t, root, id)
	}
	for _, args := range [][]string{
		{"result", "cwe2bb"}, {"receipt", "cwe2bb"}, {"watch", "cwe2bb"}, {"ack", "cwe2bb"}, {"promote", "cwe2bb"},
		{"ask", "kill", "cwe2bb"}, {"hire", "kill", "cwe2bb"}, {"hire", "finish", "cwe2bb"}, {"hire", "harvest", "cwe2bb"}, {"hire", "land", "cwe2bb", "--preview"},
	} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		code := run(args, out, errout)
		stderr := readFile(t, errout.Name())
		if code == exitOK || !strings.Contains(stderr, ids[0]) || !strings.Contains(stderr, ids[1]) {
			t.Errorf("%v: exit=%d stderr=%q; want a refusal naming both ids", args, code, stderr)
		}
	}
}
