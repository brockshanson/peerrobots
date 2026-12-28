// components_test.go — the version-report half.
package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func TestPlainVersionJSONIsUnchanged(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runVersion([]string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", got, readFile(t, stderr.Name()))
	}
	out := strings.TrimSpace(readFile(t, stdout.Name()))

	if strings.Contains(out, ": ") {
		t.Errorf("plain --json is no longer COMPACT — the install self-check greps for\n"+
			`  "stamped":true  and  "dirty":false`+"\nand a space after the colon breaks both:\n%s", out)
	}
	if strings.Contains(out, "components") {
		t.Errorf("plain --json grew a components key; --components must be opt-in:\n%s", out)
	}
	var probe map[string]any
	if err := json.Unmarshal([]byte(out), &probe); err != nil {
		t.Fatalf("plain --json does not parse: %v", err)
	}
	for _, k := range []string{"stamped", "version", "commit", "dirty", "release", "goos", "goarch", "go_version"} {
		if _, ok := probe[k]; !ok {
			t.Errorf("plain --json lost the %q field", k)
		}
	}
}

func TestComponentsJSONIsASupersetOfTheBuildStamp(t *testing.T) {
	plainOut, plainErr := withFakeStdio(t, t.TempDir(), "")
	if got := runVersion([]string{"--json"}, plainOut, plainErr); got != exitOK {
		t.Fatalf("plain: exit %d", got)
	}
	fullOut, fullErr := withFakeStdio(t, t.TempDir(), "")
	if got := runVersion([]string{"--json", "--components"}, fullOut, fullErr); got != exitOK {
		t.Fatalf("components: exit %d", got)
	}

	var plain, full map[string]any
	if err := json.Unmarshal([]byte(readFile(t, plainOut.Name())), &plain); err != nil {
		t.Fatalf("plain parse: %v", err)
	}
	if err := json.Unmarshal([]byte(readFile(t, fullOut.Name())), &full); err != nil {
		t.Fatalf("components parse: %v", err)
	}
	for k, v := range plain {
		got, ok := full[k]
		if !ok {
			t.Errorf("--components dropped the top-level field %q", k)
			continue
		}
		if got != v {
			t.Errorf("--components changed %q: %v -> %v", k, v, got)
		}
	}
	if _, ok := full["components"]; !ok {
		t.Error("--components did not add a components key")
	}
}

func TestComponentsReportsEveryComponentTheACNames(t *testing.T) {
	c := newComponentReport().Components

	if c.Runtime == "" {
		t.Error("no runtime version")
	}
	if c.Cockpit == "" {
		t.Error("no cockpit version")
	}
	if c.BridgeContract != bridge.ContractVersion {
		t.Errorf("bridge contract = %q, want %q", c.BridgeContract, bridge.ContractVersion)
	}
	if c.BridgeCapability != bridge.CapabilityDocVersion {
		t.Errorf("bridge capability = %q, want %q", c.BridgeCapability, bridge.CapabilityDocVersion)
	}

	for _, host := range []string{"claude", "codex"} {
		if _, ok := c.HostBridges[host]; !ok {
			t.Errorf("host_bridges omits %q", host)
		}
	}
	for id := range pluginpkg.Layouts {
		if _, ok := c.HostBridges[id]; !ok {
			t.Errorf("host_bridges omits the layout host %q", id)
		}
	}
	for id, why := range pluginpkg.HandMaintainedHosts {
		if _, ok := c.HostBridges[id]; !ok {
			t.Errorf("host_bridges omits the hand-maintained host %q", id)
		}
		if c.HostBridgeNotes[id] != why {
			t.Errorf("host %q lost its reason: %q", id, c.HostBridgeNotes[id])
		}
	}

	wantSchemas := map[string]string{
		"event":      event.SchemaVersion,
		"engagement": registry.SchemaVersion,
		"lease":      supervisor.LeaseSchemaVersion,
	}
	for name, want := range wantSchemas {
		if got := c.Schemas[name]; got != want {
			t.Errorf("schema %q = %q, want %q", name, got, want)
		}
	}
	if got := c.Adapters["events"]; got != event.SchemaVersion {
		t.Errorf("adapters[events] = %q, want %q (event.SchemaVersion)", got, event.SchemaVersion)
	}
}

func TestComponentsSaysWhatItIsReportingOn(t *testing.T) {
	c := newComponentReport().Components
	lower := strings.ToLower(c.Source)
	for _, want := range []string{"not what is installed", "peer-setup detect"} {
		if !strings.Contains(lower, want) {
			t.Errorf("components.source does not say %q:\n%s", want, c.Source)
		}
	}

	dir := t.TempDir()
	stdout, stderr := withFakeStdio(t, dir, "")
	if got := runVersion([]string{"--components"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit %d (stderr=%q)", got, readFile(t, stderr.Name()))
	}
	out := readFile(t, stdout.Name())
	if !strings.Contains(out, "peer-setup detect") {
		t.Errorf("the human report does not point at peer-setup detect:\n%s", out)
	}
	if i, j := strings.Index(out, "peer "), strings.Index(out, "components in this build"); i < 0 || j < 0 || i > j {
		t.Errorf("the build stamp no longer precedes the component block:\n%s", out)
	}
}
