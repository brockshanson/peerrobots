package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func validateHireLandCLI(t *testing.T, raw string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for schema validation")
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-land.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = hireHarvestCheckout
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hire land object violates schemas/peer-hire-land.v1.json: %v %s\n%s", err, out, raw)
	}
}

func TestParseHireLandArgs(t *testing.T) {
	parsed, id, err := parseHireLandArgs([]string{"--json", "--voice", "eng_voice", "--preview", "eng_family"})
	if err != nil || id != "eng_family" || !parsed.JSON || !parsed.Preview || parsed.Voice != "eng_voice" {
		t.Fatalf("parse = %+v id=%q err=%v", parsed, id, err)
	}
	parsed, _, err = parseHireLandArgs([]string{"eng_family", "--apply", "lnd_x"})
	if err != nil || parsed.Apply != "lnd_x" || parsed.Preview {
		t.Fatalf("parse apply = %+v err=%v", parsed, err)
	}
	parsed, _, err = parseHireLandArgs([]string{"eng_family", "--voice", "eng_voice"})
	if err != nil || parsed.Preview || parsed.Apply != "" || parsed.Voice != "eng_voice" {
		t.Fatalf("parse without a mode = %+v err=%v", parsed, err)
	}
	for _, args := range [][]string{
		{"--preview", "--apply", "lnd_x", "eng_family"},
		{"--apply", "lnd_x", "--voice", "eng_v", "eng_family"},
		{"--preview"},
		{"--preview", "eng_a", "eng_b"},
		{"--preview", "--push", "eng_a"},
		{"--apply"},
	} {
		if _, _, err := parseHireLandArgs(args); err == nil {
			t.Fatalf("expected usage error for %v", args)
		}
	}
}

func TestRunHireLand_JSONErrorsMatchSchema(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	trustedProject(t, t.TempDir())
	cliID := "eng_01m30landclirowwithoutbase"
	row := statusTestRow(cliID, registry.StateIdle)
	row.Verb = "hire"
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		exit int
		code string
	}{
		{name: "usage", args: []string{"--json", cliID}, exit: exitUsage, code: "usage_error"},
		{name: "missing row", args: []string{"--json", "--preview", "eng_01m30landabsent"}, exit: exitTransactionError, code: "transaction_failed"},
		{name: "cli row has no recorded base", args: []string{"--json", "--preview", cliID}, exit: exitRefused, code: engage.LandNoRecordedBase},
		{name: "unknown preview", args: []string{"--json", "--apply", "lnd_nope", cliID}, exit: exitRefused, code: engage.LandPreviewUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runHireLand(tc.args, stdout, stderr); got != tc.exit {
				t.Fatalf("exit=%d want=%d stderr=%s", got, tc.exit, readFile(t, stderr.Name()))
			}
			raw := readFile(t, stdout.Name())
			validateHireLandCLI(t, raw)
			var decoded struct {
				Kind  string `json:"kind"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Kind != "cli_error" || decoded.Error.Code != tc.code {
				t.Fatalf("JSON=%s err=%v", raw, err)
			}
		})
	}
}

func TestRunHireLand_PreviewAndApplyEncodeTheEngageResult(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	trustedProject(t, t.TempDir())
	id := "eng_01m30landstubbedfamily"
	row := statusTestRow(id, registry.StateIdle)
	row.Verb = "hire"
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	oid := strings.Repeat("a", 40)
	digest := strings.Repeat("b", 64)
	previewID := "lnd_" + strings.Repeat("c", 32)
	var gotVoice, gotApply string
	origPreview, origApply := previewHireLand, applyHireLand
	t.Cleanup(func() { previewHireLand, applyHireLand = origPreview, origApply })
	previewHireLand = func(_ context.Context, _ engage.HireOptions, gotID string, lo engage.HireLandOptions) (*engage.HireLandPreview, error) {
		gotVoice = lo.Voice
		return &engage.HireLandPreview{Kind: "hire_land_preview", PreviewID: previewID, FamilyEngagementID: gotID, VoiceEngagementID: id, VoiceSource: "override", RepositoryRoot: "/repo", BaseRef: "refs/heads/main", RecordedBaseOID: oid, BaseOID: oid, VoiceOID: oid, Diffstat: engage.HarvestDiffstat{Files: 1, Insertions: 2}, RefMove: "merge_ff_only", BeadAction: "none", Worktrees: []engage.HireLandWorktree{{EngagementID: id, Branch: "hire/codex-" + id, Path: "/w", Disposition: "archive_and_keep"}}, Effects: []engage.HireLandEffect{{Kind: "move_ref", Target: "refs/heads/main", Detail: "x"}}, EffectsDigest: digest, CreatedAt: "2026-12-07T00:00:00Z", ExpiresAt: "2026-12-07T00:10:00Z"}, nil
	}
	applyHireLand = func(_ context.Context, _ engage.HireOptions, gotID, preview string, _ engage.HireLandOptions) (*engage.HireLandReceipt, error) {
		gotApply = preview
		return &engage.HireLandReceipt{Kind: "hire_land_receipt", Outcome: "landed", PreviewID: preview, FamilyEngagementID: gotID, VoiceEngagementID: id, VoiceSource: "override", BaseRef: "refs/heads/main", BaseOIDBefore: oid, BaseOIDAfter: oid, RefMove: "merge_ff_only", Bead: engage.HireLandBead{Status: "none"}, Worktrees: []engage.HireLandWorktreeResult{{EngagementID: id, Status: "kept", Proof: "archived", Branch: "branch_kept", Archive: &engage.HireLandArchive{BundlePath: "/a.bundle", BundleSHA256: digest, TarPath: "/a.tar.gz", TarSHA256: digest}}}, EffectsDigest: digest, LandedAt: "2026-12-07T00:01:00Z"}, nil
	}
	for _, args := range [][]string{{"--json", "--preview", "--voice", id, id}, {"--json", "--apply", previewID, id}} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runHireLand(args, stdout, stderr); got != exitOK {
			t.Fatalf("exit=%d stderr=%s", got, readFile(t, stderr.Name()))
		}
		validateHireLandCLI(t, readFile(t, stdout.Name()))
	}
	if gotVoice != id || gotApply != previewID {
		t.Fatalf("voice=%q apply=%q", gotVoice, gotApply)
	}
}

func TestRunHireLand_AuthorityRefusalUsesTheRefusalEnvelope(t *testing.T) {
	registryRoot := filepath.Join(t.TempDir(), "registry")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	trustedProject(t, t.TempDir())
	id := "eng_01m30landauthorityrefused"
	row := statusTestRow(id, registry.StateIdle)
	row.Verb = "hire"
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatal(err)
	}
	original := previewHireLand
	t.Cleanup(func() { previewHireLand = original })
	previewHireLand = func(context.Context, engage.HireOptions, string, engage.HireLandOptions) (*engage.HireLandPreview, error) {
		return nil, fmt.Errorf("engage: hire land: %w", hireauth.Refuse("hire_authority_invalid"))
	}
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHireLand([]string{"--json", "--preview", id}, stdout, stderr); got != exitRefused {
		t.Fatalf("exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	raw := readFile(t, stdout.Name())
	validateHireLandCLI(t, raw)
	var decoded struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Error.Code != "hire_authority_invalid" {
		t.Fatalf("JSON=%s err=%v", raw, err)
	}
}
