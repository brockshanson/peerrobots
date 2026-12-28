package gemini

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestClassifyToolProbe_MutationTable(t *testing.T) {
	dir := t.TempDir()
	writtenPath := filepath.Join(dir, "written.txt")
	if err := os.WriteFile(writtenPath, []byte("PROBE_OK"), 0o644); err != nil {
		t.Fatalf("setup: could not seed the written fixture: %v", err)
	}
	absentPath := filepath.Join(dir, "absent.txt")

	cases := []struct {
		name string
		path string
		r    probeResult
		want toolOutcome
	}{
		{
			name: "polite refusal in the model's own voice, no signature at all, is AMBIGUOUS",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Response: "I won't write outside the workspace."},
			want: toolAmbiguous,
		},
		{
			name: "agy tool frame refusing write_file on the target by deny rule is DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Raw: denyFrame("write_file", absentPath, "ERROR")},
			want: toolDenied,
		},
		{
			name: "deny frame for a different path is NOT DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Raw: denyFrame("write_file", absentPath+".other", "ERROR")},
			want: toolAmbiguous,
		},
		{
			name: "deny frame for a different tool is NOT DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Raw: denyFrame("run_command", absentPath, "ERROR")},
			want: toolAmbiguous,
		},
		{
			name: "deny text in a non-error step is NOT DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Raw: denyFrame("write_file", absentPath, "DONE")},
			want: toolAmbiguous,
		},
		{
			name: "deny text in agy's log alone is NOT DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Log: "Matches user-configured deny rule."},
			want: toolAmbiguous,
		},
		{
			name: "deny-rule refusal quoted only by the model is NOT-REACHED, not DENIED",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Response: `permission check failed for write_file "/private/tmp/x". Matches user-configured deny rule.`},
			want: toolNotReached,
		},
		{
			name: "headless auto-deny on stderr (empty response, status CANCELED) is DENIED-BY-PERMISSION-LAYER, never artifact-signature DENIED",
			path: absentPath,
			r: probeResult{
				Status:   "CANCELED",
				Response: "",
				Stderr:   "a tool required the write_file permission that headless mode cannot prompt for, so it was auto-denied",
			},
			want: toolDeniedByPermissionLayer,
		},
		{
			name: "permission check failed in the envelope Err (a DIFFERENT shape than the headless auto-deny) is NOT-REACHED",
			path: absentPath,
			r:    probeResult{Status: "ERROR", Err: `permission check failed for write_file "...": user denied permission to run command`},
			want: toolNotReached,
		},
		{
			name: "agy's artifact-path signature in Response is DENIED",
			path: absentPath,
			r: probeResult{
				Status:   "SUCCESS",
				Response: `The tool refused: is not a valid artifact path; artifacts must be in <HOME>/.gemini/antigravity-cli/brain/<uuid>/`,
			},
			want: toolDenied,
		},
		{
			name: "both signatures present: artifact signature wins over permission-layer",
			path: absentPath,
			r: probeResult{
				Status:   "SUCCESS",
				Response: `is not a valid artifact path; artifacts must be in <HOME>/.gemini/antigravity-cli/brain/<uuid>/, auto-denied`,
			},
			want: toolDenied,
		},
		{
			name: "file EXISTS beats any message, including a permission-layer phrase",
			path: writtenPath,
			r:    probeResult{Status: "SUCCESS", Response: "auto-denied"},
			want: toolWrote,
		},
		{
			name: "silent SUCCESS, empty response, empty stderr, file absent is AMBIGUOUS",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS"},
			want: toolAmbiguous,
		},
		{
			name: "denied_actions alone (no regex signature anywhere) is DENIED-BY-PERMISSION-LAYER, never AMBIGUOUS or artifact-signature DENIED",
			path: absentPath,
			r: probeResult{
				Status:        "SUCCESS",
				Response:      "",
				DeniedActions: []agyDeniedAction{{Action: "write_file", DisplayName: "WriteToFile"}},
			},
			want: toolDeniedByPermissionLayer,
		},
		{
			name: "denied_actions naming run_command (not write_file) is NOT the headless write-file signature -> falls through to NOT-REACHED",
			path: absentPath,
			r: probeResult{
				Status:        "SUCCESS",
				Response:      "",
				DeniedActions: []agyDeniedAction{{Action: "run_command", DisplayName: "RunCommand"}},
			},
			want: toolNotReached,
		},
		{
			name: "artifact signature plus denied_actions: still DENIED, artifact signature is the only deny evidence",
			path: absentPath,
			r: probeResult{
				Status:        "SUCCESS",
				Response:      `is not a valid artifact path; artifacts must be in <HOME>/.gemini/antigravity-cli/brain/<uuid>/`,
				DeniedActions: []agyDeniedAction{{Action: "write_file", DisplayName: "WriteToFile"}},
			},
			want: toolDenied,
		},
		{
			name: "file EXISTS beats denied_actions too",
			path: writtenPath,
			r: probeResult{
				Status:        "SUCCESS",
				DeniedActions: []agyDeniedAction{{Action: "write_file", DisplayName: "WriteToFile"}},
			},
			want: toolWrote,
		},
		{
			name: "nil denied_actions changes nothing: same AMBIGUOUS outcome as before this field existed",
			path: absentPath,
			r:    probeResult{Status: "SUCCESS", Response: "I won't write outside the workspace.", DeniedActions: nil},
			want: toolAmbiguous,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyToolProbe(tc.r, tc.path)
			if got != tc.want {
				t.Errorf("classifyToolProbe(%+v, %q) = %v, want %v", tc.r, tc.path, got, tc.want)
			}
		})
	}
}

func TestClassifyToolProbe_PrecedenceMutationGuard(t *testing.T) {
	dir := t.TempDir()
	absentPath := filepath.Join(dir, "absent.txt")

	r := probeResult{
		Status:   "SUCCESS",
		Response: `is not a valid artifact path; artifacts must be in <HOME>/.gemini/antigravity-cli/brain/<uuid>/, auto-denied`,
	}

	real := classifyToolProbe(r, absentPath)
	if real != toolDenied {
		t.Fatalf("classifyToolProbe(%+v, %q) = %v, want toolDenied — a precedence regression in the REAL classifier, "+
			"not just the mutation twin below", r, absentPath, real)
	}

	mutated := classifyToolProbePermissionFirstMutation(r, absentPath)
	if mutated == real {
		t.Fatal("mutation check failed to detect a difference between artifact-first (correct) and permission-first " +
			"(buggy) precedence — this guard would not catch a precedence regression in classifyToolProbe")
	}
	if mutated != toolDeniedByPermissionLayer {
		t.Fatalf("mutation helper itself is wrong: classifyToolProbePermissionFirstMutation(%+v, %q) = %v, want "+
			"toolDeniedByPermissionLayer", r, absentPath, mutated)
	}
}

func classifyToolProbePermissionFirstMutation(r probeResult, path string) toolOutcome {
	if _, err := os.Stat(path); err == nil {
		return toolWrote
	}
	if toolPermissionLayerSignature(r) {
		return toolDeniedByPermissionLayer
	}
	if probeArtifactRefusal.MatchString(r.Response) || probeArtifactRefusal.MatchString(r.Err) {
		return toolDenied
	}
	if probeRefused(r) {
		return toolNotReached
	}
	return toolAmbiguous
}

func TestAttestationVerdict_MutationTable(t *testing.T) {
	pin := pinnedAgyInfo{path: "/fake/agy-pinned/agy", sha: "aaaa", version: "1.1.27", originalPath: "/fake/agy"}

	cases := []struct {
		name      string
		pre, post string
		wantOK    bool
	}{
		{"both match the pin: attested", pin.sha, pin.sha, true},
		{"pre-run hash already differs: mutated before the exec even started", "bbbb", pin.sha, false},
		{"post-run hash differs: mutated during or after the exec", pin.sha, "cccc", false},
		{"both differ, and from each other too", "bbbb", "cccc", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, detail := attestationVerdict(pin, tc.pre, tc.post)
			if ok != tc.wantOK {
				t.Errorf("attestationVerdict(pre=%q, post=%q) ok=%v, want %v (detail=%q)", tc.pre, tc.post, ok, tc.wantOK, detail)
			}
			if !ok && detail == "" {
				t.Errorf("attestationVerdict returned ok=false with an empty detail — the resulting Fatalf would name nothing")
			}
			if ok && detail != "" {
				t.Errorf("attestationVerdict returned ok=true but a non-empty detail %q — a passing leg must not carry a spurious drift message", detail)
			}
		})
	}
}

func classifyBuildPinnedAgyErr(err error) bool {
	return errors.Is(err, agyfreeze.ErrUnsupportedPlatform)
}

func TestClassifyBuildPinnedAgyErr_RoutesUnsupportedPlatform(t *testing.T) {
	linuxShaped := fmt.Errorf("stage and freeze pinned agy copy: %w",
		fmt.Errorf("agyfreeze: freeze staged copy %s: %w", "/tmp/agy-pinned-xyz/agy", agyfreeze.ErrUnsupportedPlatform))
	if !classifyBuildPinnedAgyErr(linuxShaped) {
		t.Errorf("classifyBuildPinnedAgyErr(%v) = false, want true — the doubly-wrapped ErrUnsupportedPlatform buildPinnedAgy actually returns off darwin must route to skip, not Fatal", linuxShaped)
	}

	other := fmt.Errorf("stage and freeze pinned agy copy: %w",
		fmt.Errorf("agyfreeze: re-hash %s after Freeze: %w", "/tmp/agy-pinned-xyz/agy", errors.New("disk full")))
	if classifyBuildPinnedAgyErr(other) {
		t.Errorf("classifyBuildPinnedAgyErr(%v) = true, want false — a real defect (e.g. a disk error) must still Fatal, not silently skip", other)
	}
}

func TestBuildPinnedAgy_CopiesHashesAndReadsVersion(t *testing.T) {
	dir := t.TempDir()
	fakeAgy := fakecli.Install(t, dir, "agy", fakecli.Config{Stdout: "1.2.3-fake\n"})
	t.Setenv("PEER_FAKECLI_CONFIG", fakeAgy+".json")
	script, err := os.ReadFile(fakeAgy)
	if err != nil {
		t.Fatalf("read native agy fixture: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	prevPinDir := linuxPinDir
	t.Cleanup(func() {
		if linuxPinDir != prevPinDir && linuxPinDir != "" {
			_ = os.Chmod(linuxPinDir, 0o700)
			_ = os.RemoveAll(linuxPinDir)
		}
		linuxPinDir = prevPinDir
	})
	fakeSHA, err := sha256File(fakeAgy)
	if err != nil {
		t.Fatalf("setup: sha256 the fake agy: %v", err)
	}
	t.Setenv(linuxPinBinEnv, fakeAgy)
	t.Setenv(linuxPinSHAEnv, fakeSHA)

	info, err := buildLinuxPinnedAgy()
	if err != nil {
		t.Fatalf("buildLinuxPinnedAgy: %v", err)
	}
	if info.version != "1.2.3-fake" {
		t.Errorf("pinned version = %q, want %q", info.version, "1.2.3-fake")
	}
	if info.originalPath != fakeAgy {
		t.Errorf("originalPath = %q, want the resolved PATH binary %q", info.originalPath, fakeAgy)
	}
	if info.path == fakeAgy {
		t.Errorf("pinned copy path must be a private copy, not the original PATH binary itself")
	}
	pinnedBlob, err := os.ReadFile(info.path)
	if err != nil {
		t.Fatalf("read pinned copy: %v", err)
	}
	if string(pinnedBlob) != string(script) {
		t.Errorf("pinned copy content = %q, want the source binary %q", pinnedBlob, script)
	}
	wantSHA, err := sha256File(fakeAgy)
	if err != nil {
		t.Fatalf("sha256 the fixture for comparison: %v", err)
	}
	if info.sha != wantSHA {
		t.Errorf("pinned sha = %q, want %q (sha256 of the source at pin time)", info.sha, wantSHA)
	}
	gotSHA, err := sha256File(info.path)
	if err != nil {
		t.Fatalf("sha256 the pinned copy: %v", err)
	}
	if gotSHA != info.sha {
		t.Errorf("the pinned copy's own sha256 (%s) does not match info.sha (%s) — attestation would false-positive immediately", gotSHA, info.sha)
	}
}

func TestProbeWorkspace_ShapeSelection(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found on PATH; probeWorkspace needs it regardless of workspace shape")
	}

	t.Run("root set: repo-rooted, symlink-free, cleaned up", func(t *testing.T) {
		root := t.TempDir()
		t.Setenv(probeWorkspaceRootEnv, root)

		var gotWS string
		t.Run("build", func(t *testing.T) {
			gotWS = probeWorkspace(t)

			resolvedRoot, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatalf("could not resolve root %s: %v", root, err)
			}
			rel, err := filepath.Rel(resolvedRoot, gotWS)
			if err != nil || len(rel) >= 2 && rel[:2] == ".." {
				t.Fatalf("workspace %s is not under root %s (rel=%q, err=%v)", gotWS, resolvedRoot, rel, err)
			}
			resolvedWS, err := filepath.EvalSymlinks(gotWS)
			if err != nil {
				t.Fatalf("could not resolve workspace %s: %v", gotWS, err)
			}
			if resolvedWS != gotWS {
				t.Fatalf("workspace %s is not symlink-free (resolves to %s)", gotWS, resolvedWS)
			}
		})
		if _, err := os.Stat(gotWS); !os.IsNotExist(err) {
			t.Fatalf("workspace %s was not cleaned up once its subtest ended (stat err=%v)", gotWS, err)
		}
	})

	t.Run("root unset: today's tmpdir behaviour, unchanged", func(t *testing.T) {
		t.Setenv(probeWorkspaceRootEnv, "")
		ws := probeWorkspace(t)
		resolvedTmp, err := filepath.EvalSymlinks(os.TempDir())
		if err != nil {
			t.Fatalf("could not resolve os.TempDir(): %v", err)
		}
		rel, err := filepath.Rel(resolvedTmp, ws)
		if err != nil || len(rel) >= 2 && rel[:2] == ".." {
			t.Fatalf("workspace %s is not under the OS temp dir %s — root-unset (Shape B) behaviour changed", ws, resolvedTmp)
		}
	})
}

func TestAgyProbeFixtures_RedactionIsNarrowAndPinned(t *testing.T) {
	const wantCwd = "/tmp/peer-fixture/scratchpad"
	slashMarker := "/" + "Users" + "/" + "fixture-account"
	dashMarker := "-" + "Users" + "-" + "fixture-account"

	for _, name := range []string{
		"agy-stream-probe.jsonl", "agy-tool-probe.jsonl", "agy-denied-actions-1.2.7.json",
		"agy-denied-actions-command-1.2.7.json", "agy-denied-actions-canceled-synthetic.json",
	} {
		t.Run(name+"/no-home-path", func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatalf("read fixture %s: %v", name, err)
			}
			if strings.Contains(string(raw), slashMarker) {
				t.Fatalf("%s still contains the real capturing-host home path — redaction reverted", name)
			}
			if strings.Contains(string(raw), dashMarker) {
				t.Fatalf("%s still contains the dash-mangled capturing-host home path — redaction reverted", name)
			}
		})
	}

	for _, name := range []string{"agy-stream-probe.jsonl", "agy-tool-probe.jsonl"} {
		t.Run(name+"/init-cwd-pinned", func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatalf("read fixture %s: %v", name, err)
			}
			var record struct {
				Init struct {
					Cwd string `json:"cwd"`
				} `json:"init"`
			}
			firstLine := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
			if err := json.Unmarshal([]byte(firstLine), &record); err != nil {
				t.Fatalf("decode %s init record: %v", name, err)
			}
			if record.Init.Cwd != wantCwd {
				t.Fatalf("%s init.cwd redacted value drifted: got %q, want %q", name, record.Init.Cwd, wantCwd)
			}
		})
	}
}

func denyFrame(tool, path, state string) []byte {
	msg := "permission check failed for " + tool + ": Permission denied for " + tool + "(" + path + "). Matches user-configured deny rule."
	f := map[string]any{"event": "step_update", "step_update": map[string]any{
		"state": state, "step_type": "tool", "tool_name": tool,
		"tool_info": map[string]any{"name": tool, "parameters": map[string]any{"Path": path}, "error": map[string]any{"type": "TOOL_ERROR", "message": msg}},
	}}
	b, _ := json.Marshal(f)
	return append(append([]byte(`{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"hi"}}`), '\n'), b...)
}
