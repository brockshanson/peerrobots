// components.go — `peer version --components`.
//
// "Claude bridge version" is ambiguous: one machine-readable
// runtime/cockpit/host-bridge/schema/adapter version report could mean
// the version this binary was BUILT to expect, or the version actually
// installed on the host.
//
// This report answers the first, and says so in its own field names and in
// `peer help version`. The reasons are not stylistic:
//
//   - The other reading requires peer-setup's detection machinery, which
//     lives in a SEPARATE BINARY precisely so the runtime does not
//     accumulate lifecycle behaviour. `peer version` reaching into host
//     plugin directories would undo that separation from the other side.
//   - `peer version` must stay usable when nothing is installed and when
//     the environment is empty: version/status must degrade honestly
//     under `env -i`; a report that probed the host would have to either
//     fail or lie there.
//   - Diagnosing a MISMATCH needs both numbers from two independent
//     sources. If this report already blended them, the comparison it
//     exists to enable would be impossible.
//
// So: `peer version --components` = what this peer speaks.
//
//	`peer-setup detect`         = what is actually out there.
package main

import (
	"fmt"
	"io"
	"sort"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type componentReport struct {
	buildinfo.Report
	Components componentSet `json:"components"`
}

type componentSet struct {
	Source string `json:"source"`

	Runtime string `json:"runtime"`
	Cockpit string `json:"cockpit"`

	BridgeContract   string `json:"bridge_contract"`
	BridgeCapability string `json:"bridge_capability"`

	HostBridges map[string]string `json:"host_bridges"`

	HostBridgeNotes map[string]string `json:"host_bridge_notes,omitempty"`

	Schemas  map[string]string `json:"schemas"`
	Adapters map[string]string `json:"adapters"`
}

func newComponentReport() componentReport {
	r := buildinfo.NewReport()

	hosts := make(map[string]string, len(pluginpkg.Layouts)+len(pluginpkg.HandMaintainedHosts))
	for id := range pluginpkg.Layouts {
		hosts[id] = bridge.ContractVersion
	}
	notes := make(map[string]string, len(pluginpkg.HandMaintainedHosts))
	for id, why := range pluginpkg.HandMaintainedHosts {
		hosts[id] = bridge.ContractVersion
		notes[id] = why
	}

	cockpit := r.Version
	if !r.Stamped {
		cockpit = "unstamped"
	}
	runtime := r.Version
	if !r.Stamped {
		runtime = "unstamped"
	}

	return componentReport{
		Report: r,
		Components: componentSet{
			Source:           "compiled in, not what is installed on this host; for that, run peer-setup detect",
			Runtime:          runtime,
			Cockpit:          cockpit,
			BridgeContract:   bridge.ContractVersion,
			BridgeCapability: bridge.CapabilityDocVersion,
			HostBridges:      hosts,
			HostBridgeNotes:  notes,
			Schemas: map[string]string{
				"event":      event.SchemaVersion,
				"engagement": registry.SchemaVersion,
				"lease":      supervisor.LeaseSchemaVersion,
			},
			Adapters: map[string]string{
				"events": event.SchemaVersion,
			},
		},
	}
}

func printComponents(w io.Writer, rep componentReport) {
	c := rep.Components
	fmt.Fprintln(w, "components in this build")
	fmt.Fprintf(w, "  runtime             %s\n", c.Runtime)
	fmt.Fprintf(w, "  cockpit             %s\n", c.Cockpit)
	fmt.Fprintf(w, "  bridge contract     %s\n", c.BridgeContract)
	fmt.Fprintf(w, "  bridge capability   %s\n", c.BridgeCapability)
	for _, id := range sortedKeys(c.HostBridges) {
		fmt.Fprintf(w, "  bridge for %-8s %s\n", id, c.HostBridges[id])
	}
	for _, name := range sortedKeys(c.Schemas) {
		fmt.Fprintf(w, "  schema %-12s %s\n", name, c.Schemas[name])
	}
	for _, name := range sortedKeys(c.Adapters) {
		fmt.Fprintf(w, "  adapter %-11s %s\n", name, c.Adapters[name])
	}
	fmt.Fprintln(w, "installed on this machine: peer-setup detect")
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
