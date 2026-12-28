package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestVersionAliasMatchesCanonicalVerb(t *testing.T) {
	for _, flags := range [][]string{nil, {"--json"}, {"--components", "--json"}} {
		var baseline string
		for _, verb := range []string{"version", "--version"} {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if code := run(append([]string{verb}, flags...), out, errout); code != exitOK || readFile(t, errout.Name()) != "" {
				t.Fatalf("%s %v exit=%d stderr=%s", verb, flags, code, readFile(t, errout.Name()))
			}
			text := readFile(t, out.Name())
			if text == "" {
				t.Fatal("empty version positive control")
			}
			if verb == "version" {
				baseline = text
			} else if text != baseline {
				t.Fatalf("alias output=%s canonical=%s", text, baseline)
			}
		}
	}
}

func TestUnknownAckCreatesNoRegistryDirectory(t *testing.T) {
	checkUnknownMutationCreatesNothing(t, "ack")
}
func TestUnknownPromoteCreatesNoRegistryDirectory(t *testing.T) {
	checkUnknownMutationCreatesNothing(t, "promote")
}
func checkUnknownMutationCreatesNothing(t *testing.T, verb string) {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)
	t.Setenv("PEER_REGISTRY_ROOT", "")
	t.Setenv("PEER_DEBUG", "")
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{verb, "eng_absent"}, out, errout); code != exitTransactionError {
		t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("failed %s created state: entries=%v err=%v", verb, entries, err)
	}
}

func TestPublicJSONEmptyCollectionsAreArrays(t *testing.T) {
	root := t.TempDir()
	regRoot := filepath.Join(root, "registry")
	t.Setenv("PEER_REGISTRY_ROOT", regRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", writeRawLog(t, root, rawLine("eng_other", "start", "2026-10-14T00:00:00Z", "positive control")))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	read := func(args ...string) map[string]json.RawMessage {
		t.Helper()
		out, errout := withFakeStdio(t, t.TempDir(), "")
		if code := run(args, out, errout); code != exitOK {
			t.Fatalf("%v exit=%d stderr=%s", args, code, readFile(t, errout.Name()))
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal([]byte(readFile(t, out.Name())), &document); err != nil {
			t.Fatal(err)
		}
		return document
	}
	assertEmpty := func(document map[string]json.RawMessage, key string) {
		t.Helper()
		if string(document[key]) != "[]" {
			t.Fatalf("%s=%s want[]", key, document[key])
		}
	}
	assertEmpty(read("status", "--json"), "rows")
	row := statusTestRow("eng_empty", registry.StateInvoking)
	if err := registry.Create(regRoot, row); err != nil {
		t.Fatal(err)
	}
	report := read("status", "--json")
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(report["rows"], &rows); err != nil || len(rows) != 1 {
		t.Fatalf("populated rows=%s err=%v", report["rows"], err)
	}
	assertEmpty(read("events", "eng_empty", "--json"), "raw")
	var version string
	if err := json.Unmarshal(report["status_version"], &version); err != nil {
		t.Fatal(err)
	}
	assertEmpty(read("status", "--json", "--if-version", version), "rows")
	parent := statusTestRow("eng_parent_empty", registry.StateIdle)
	parent.FenceBasis = fence.BasisNoInvocation
	parent.Verb = "hire"
	parent.Voices = 2
	if err := registry.Create(regRoot, parent); err != nil {
		t.Fatal(err)
	}
	report = read("status", "eng_parent_empty", "--json")
	if err := json.Unmarshal(report["rows"], &rows); err != nil || len(rows) != 1 {
		t.Fatalf("parent rows=%s err=%v", report["rows"], err)
	}
	var details map[string]json.RawMessage
	if err := json.Unmarshal(rows[0]["hire_parent"], &details); err != nil {
		t.Fatal(err)
	}
	assertEmpty(details, "voice_engagement_ids")
	assertEmpty(details, "voice_detail")
	assertEmpty(read("hire", "harvest", "eng_parent_empty", "--json"), "voices")
}
