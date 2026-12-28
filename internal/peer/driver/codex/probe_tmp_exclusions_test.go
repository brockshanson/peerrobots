package codex

import (
	"slices"
	"testing"
)

// workspace-write probes must not make /tmp a writable root, or codex's
// Linux sandbox creates /tmp/.git for the probe's whole
// life and breaks every go build under /tmp that runs beside it.
func TestWithShippedTmpExclusions(t *testing.T) {
	const slash = "sandbox_workspace_write.exclude_slash_tmp=true"
	const tmpdir = "sandbox_workspace_write.exclude_tmpdir_env_var=true"

	ww := withShippedTmpExclusions([]string{"sandbox_mode=workspace-write", netDenyFlag})
	if !slices.Contains(ww, slash) || !slices.Contains(ww, tmpdir) {
		t.Fatalf("workspace-write probe args lack the shipped /tmp exclusions: %v", ww)
	}

	ro := []string{"sandbox_mode=read-only"}
	if got := withShippedTmpExclusions(ro); !slices.Equal(got, ro) {
		t.Fatalf("read-only probe args changed: %v", got)
	}

	keep := []string{"sandbox_mode=workspace-write", "sandbox_workspace_write.exclude_slash_tmp=false"}
	if got := withShippedTmpExclusions(keep); !slices.Equal(got, keep) {
		t.Fatalf("an explicit exclude_slash_tmp was overridden: %v", got)
	}
}

const netDenyFlag = "sandbox_workspace_write.network_access=false"

func sandboxConfigArgs() []string { return []string{"-c", netDenyFlag} }

func tmpExcludeArgs() []string {
	return []string{
		"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
		"-c", "sandbox_workspace_write.exclude_slash_tmp=true",
	}
}
