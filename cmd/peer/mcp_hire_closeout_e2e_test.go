//go:build unix

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

const (
	closeoutModernProtocol = "2026-07-28"
	closeoutLegacyProtocol = "2025-11-25"
)

func buildFixturePeer(t *testing.T) string {
	t.Helper()
	buildRoot := t.TempDir()
	binary := filepath.Join(buildRoot, "peer")
	stamp := strings.Join([]string{
		"-X github.com/peerrobots/peerrobots/internal/peer/buildinfo.Version=v9.8.7",
		"-X github.com/peerrobots/peerrobots/internal/peer/buildinfo.Commit=" + strings.Repeat("a", 40),
		"-X github.com/peerrobots/peerrobots/internal/peer/buildinfo.Dirty=false",
	}, " ")
	build := exec.Command("go", "build", "-tags", "standins", "-ldflags", stamp, "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v\n%s", err, out)
	}
	return binary
}

func TestMCPHireCloseoutE2E(t *testing.T) {
	binary := buildFixturePeer(t)
	sourceRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("inspector_lanes", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, false)
		fx.initializeModern(t)
		plan := fx.startHire(t, true)
		waited := fx.peerJSON(t, binary, "wait", "--json", plan, "--timeout", "90s")
		statusRow := closeoutMapSlice(t, waited, "rows")[0]
		hp := closeoutMap(t, statusRow, "hire_parent")
		check := checkMCPFormats(t, binary)
		params := inspectorParams(t, "peer_inspector_read", plan)
		result := closeoutResponseResult(t, fx.client.request(t, "tools/call", params))
		check("peer_inspector_read", result)
		row := closeoutMapSlice(t, closeoutStructured(t, result), "rows")[0]
		inspected := closeoutMap(t, row, "hire_parent")
		overviewResult := fx.modernTool(t, "peer_result", map[string]any{"id": plan, "overview": true}, nil)
		check("peer_result", overviewResult)
		overview := closeoutStructured(t, overviewResult)
		slots := closeoutMapSlice(t, overview, "slots")
		lanes := closeoutMapSlice(t, inspected, "voice_detail")
		if len(lanes) != 2 || len(slots) != 2 || row["state"] != "idle" || inspected["winner_engagement_id"] != hp["winner_engagement_id"] || closeoutMap(t, overview, "parent")["winner_engagement_id"] != hp["winner_engagement_id"] {
			t.Fatalf("hire outcome not preserved, inspector %v, overview %v", row, overview)
		}
		for i, lane := range lanes {
			id := closeoutString(lane, "engagement_id")
			if id == "" || lane["seat"] != "codex" || id != slots[i]["engagement_id"] || lane["terminal"] != true || slots[i]["worktree_capture_sha"] == nil {
				t.Fatalf("hire voice %d differs across reads, %v %v", i, lane, slots[i])
			}
			checkLaneTiming(t, closeoutMapSlice(t, hp, "voice_detail")[i], lane)
		}
		r := &releaseRun{closeoutE2EFixture: fx}
		for _, args := range [][]string{{"status", plan}, {"result", plan, "--overview"}} {
			detail := r.run(t, 0, args...)
			if strings.Count(detail, " · Picked  ") != 1 || !strings.Contains(detail, " · Picked  "+closeoutString(hp, "winner_engagement_id")) || !strings.Contains(detail, "Codex 2 · ") {
				t.Errorf("%s lost the hire pick or seat ordering: %s", args, detail)
			}
		}
		t.Logf("two hire lanes in order, gate source %v, picked %v", hp["gate_source"], hp["winner_engagement_id"])
	})
	t.Run("modern_land_review_and_replay", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, true)
		fx.initializeModern(t)
		plan := fx.startHire(t, true)
		fx.waitForHire(t, plan, true)

		review := fx.review(t, plan, nil, true)
		voices := closeoutMapSlice(t, review, "voices")
		if len(voices) != 2 {
			t.Fatalf("review voices = %d, want 2: %#v", len(voices), review)
		}
		for i, voice := range voices {
			if closeoutString(voice, "head_oid") == "" {
				t.Fatalf("voice %d omitted head_oid: %#v", i+1, voice)
			}
			if _, ok := voice["diffstat"].(map[string]interface{}); !ok {
				t.Fatalf("voice %d omitted diffstat: %#v", i+1, voice)
			}
		}
		baseOID := closeoutString(review, "base_oid")
		baseRef := closeoutString(review, "base_ref")
		voice1, voice2 := voices[0], voices[1]
		voice1ID, voice2ID := closeoutString(voice1, "engagement_id"), closeoutString(voice2, "engagement_id")
		voice1Head, voice2Head := closeoutString(voice1, "head_oid"), closeoutString(voice2, "head_oid")
		voice1Worktree := fx.rowWorktree(t, voice1ID)
		voice2Worktree := fx.rowWorktree(t, voice2ID)

		expectedDiff := fx.gitOutput(t, "diff", baseOID+".."+voice2Head)
		if len(expectedDiff) < 2 {
			t.Fatalf("voice 2 diff is too short to page: %q", expectedDiff)
		}
		pageBytes := (len(expectedDiff) + 1) / 2
		first := fx.review(t, plan, map[string]interface{}{"diff_voice": voice2ID, "max_bytes": pageBytes}, true)
		firstPage := closeoutMap(t, first, "diff")
		if firstPage["truncated"] != true {
			t.Fatalf("first diff page was not truncated: %#v", firstPage)
		}
		next := closeoutInt(t, firstPage, "next_offset")
		second := fx.review(t, plan, map[string]interface{}{"diff_voice": voice2ID, "max_bytes": pageBytes, "offset": next}, true)
		secondPage := closeoutMap(t, second, "diff")
		if secondPage["truncated"] != false || secondPage["next_offset"] != nil {
			t.Fatalf("second diff page did not finish the diff: %#v", secondPage)
		}
		joined := append(closeoutPage(t, firstPage), closeoutPage(t, secondPage)...)
		if !bytes.Equal(joined, expectedDiff) {
			t.Fatalf("paged diff differs from git diff %s..%s\npage=%q\ngit=%q", baseOID, voice2Head, joined, expectedDiff)
		}

		arguments := map[string]interface{}{"plan_id": plan, "voice": voice2ID}
		interim := fx.beginModernLand(t, arguments)
		message := closeoutInputMessage(t, interim)
		for _, fact := range []string{voice2ID, baseRef, baseOID, voice2Head} {
			if !strings.Contains(message, fact) {
				t.Errorf("confirmation message omits %q: %s", fact, message)
			}
		}
		state := closeoutString(interim, "requestState")
		landResult := fx.retryModernLand(t, arguments, state, "accept", true)
		receipt := closeoutStructured(t, landResult)
		if closeoutString(receipt, "kind") != "hire_land_receipt" || closeoutString(receipt, "outcome") != "landed" {
			t.Fatalf("land receipt = %#v", receipt)
		}
		validateCloseoutLandReceipt(t, sourceRoot, receipt)

		if got := strings.TrimSpace(string(fx.gitOutput(t, "rev-parse", baseRef))); got != voice2Head {
			t.Fatalf("base ref = %s, want voice 2 head %s", got, voice2Head)
		}
		for _, oid := range []string{voice1Head, voice2Head} {
			fx.git(t, "cat-file", "-e", oid+"^{commit}")
		}
		if st, err := os.Stat(voice1Worktree); err != nil || !st.IsDir() {
			t.Fatalf("land must keep the unlanded voice's worktree: %s (stat=%v)", voice1Worktree, err)
		}
		if _, err := os.Stat(voice2Worktree); !os.IsNotExist(err) {
			t.Fatalf("land must remove the landed voice's worktree by default: %s (stat=%v)", voice2Worktree, err)
		}
		if refs := strings.TrimSpace(string(fx.gitOutput(t, "for-each-ref", "refs/heads/"+closeoutString(voice2, "branch")))); refs != "" {
			t.Fatalf("land must delete the landed voice's merged branch by default: %s", refs)
		}
		if refs := strings.TrimSpace(string(fx.gitOutput(t, "for-each-ref", "refs/heads/"+closeoutString(voice1, "branch")))); refs == "" {
			t.Fatal("land deleted the unlanded voice's branch")
		}
		assertCloseoutArchives(t, receipt, voice1ID, "kept", voice2ID, "removed")
		if got := fx.closeCount(t); got != 1 {
			t.Fatalf("bead closes = %d, want exactly one\n%s", got, fx.beadLog(t))
		}

		beforeReplay := fx.effectSnapshot(t)
		replayed := fx.retryModernLand(t, arguments, state, "accept", true)
		if replayed["isError"] != true {
			replayedReceipt := closeoutStructured(t, replayed)
			if !reflect.DeepEqual(replayedReceipt, receipt) {
				t.Fatalf("replay returned a different non-error receipt:\nfirst=%#v\nreplay=%#v", receipt, replayedReceipt)
			}
		}
		if afterReplay := fx.effectSnapshot(t); !reflect.DeepEqual(beforeReplay, afterReplay) {
			t.Fatalf("replay caused a second effect:\nbefore=%#v\nafter=%#v", beforeReplay, afterReplay)
		}
		if got := fx.closeCount(t); got != 1 {
			t.Fatalf("replay changed bead close count to %d", got)
		}
	})

	t.Run("cli_keep_worktree", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, true)
		fx.initializeModern(t)
		plan := fx.startHire(t, true)
		fx.waitForHire(t, plan, true)
		preview := fx.peerJSON(t, binary, "hire", "land", plan, "--preview", "--keep-worktree", "--json")
		receipt := fx.peerJSON(t, binary, "hire", "land", plan, "--apply", closeoutString(preview, "preview_id"), "--json")
		if closeoutString(receipt, "outcome") != "landed" {
			t.Fatalf("receipt = %#v", receipt)
		}
		validateCloseoutLandReceipt(t, sourceRoot, receipt)
		for _, result := range closeoutMapSlice(t, receipt, "worktrees") {
			if closeoutString(result, "status") != "kept" || closeoutString(result, "branch") != "branch_kept" {
				t.Fatalf("--keep-worktree removed something: %#v", result)
			}
			if st, err := os.Stat(fx.rowWorktree(t, closeoutString(result, "engagement_id"))); err != nil || !st.IsDir() {
				t.Fatalf("--keep-worktree worktree missing: %v", err)
			}
		}
	})

	t.Run("modern_no_effect_controls", func(t *testing.T) {
		for _, action := range []string{"decline", "cancel"} {
			t.Run(action, func(t *testing.T) {
				fx := newCloseoutE2EFixture(t, binary, true)
				fx.initializeModern(t)
				plan := fx.startHire(t, true)
				fx.waitForHire(t, plan, true)
				voice2 := closeoutMapSlice(t, fx.review(t, plan, nil, true), "voices")[1]
				arguments := map[string]interface{}{"plan_id": plan, "voice": closeoutString(voice2, "engagement_id")}
				before := fx.effectSnapshot(t)
				interim := fx.beginModernLand(t, arguments)
				result := fx.retryModernLand(t, arguments, closeoutString(interim, "requestState"), action, action == "decline")
				if result["isError"] == true || !strings.Contains(closeoutResultText(t, result), action) {
					t.Fatalf("%s result = %#v", action, result)
				}
				if after := fx.effectSnapshot(t); !reflect.DeepEqual(before, after) {
					t.Fatalf("%s changed refs, registry rows, or bead log:\nbefore=%#v\nafter=%#v", action, before, after)
				}
			})
		}

		t.Run("tampered_request_state", func(t *testing.T) {
			fx := newCloseoutE2EFixture(t, binary, true)
			fx.initializeModern(t)
			plan := fx.startHire(t, true)
			fx.waitForHire(t, plan, true)
			voice2 := closeoutMapSlice(t, fx.review(t, plan, nil, true), "voices")[1]
			arguments := map[string]interface{}{"plan_id": plan, "voice": closeoutString(voice2, "engagement_id")}
			before := fx.effectSnapshot(t)
			interim := fx.beginModernLand(t, arguments)
			state := closeoutString(interim, "requestState")
			mid := len(state) / 2
			flipped := byte('A')
			if state[mid] == 'A' {
				flipped = 'B'
			}
			state = state[:mid] + string(flipped) + state[mid+1:]
			result := fx.retryModernLand(t, arguments, state, "accept", true)
			if result["isError"] != true || !strings.Contains(closeoutResultText(t, result), "confirmation_state_invalid") {
				t.Fatalf("tampered requestState was not authenticated: %#v", result)
			}
			if after := fx.effectSnapshot(t); !reflect.DeepEqual(before, after) {
				t.Fatalf("tampered requestState changed refs, registry rows, or bead log:\nbefore=%#v\nafter=%#v", before, after)
			}
		})

		t.Run("base_moved", func(t *testing.T) {
			fx := newCloseoutE2EFixture(t, binary, true)
			fx.initializeModern(t)
			plan := fx.startHire(t, true)
			fx.waitForHire(t, plan, true)
			voice2 := closeoutMapSlice(t, fx.review(t, plan, nil, true), "voices")[1]
			arguments := map[string]interface{}{"plan_id": plan, "voice": closeoutString(voice2, "engagement_id")}
			interim := fx.beginModernLand(t, arguments)
			if err := os.WriteFile(filepath.Join(fx.repo, "unrelated.txt"), []byte("unrelated base advance\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			fx.git(t, "add", "unrelated.txt")
			fx.git(t, "commit", "-q", "-m", "test: unrelated base advance")
			beforeRetry := fx.effectSnapshot(t)
			result := fx.retryModernLand(t, arguments, closeoutString(interim, "requestState"), "accept", true)
			text := closeoutResultText(t, result)
			if result["isError"] != true || (!strings.Contains(text, "base_moved") && !strings.Contains(text, "stale_confirmation")) {
				t.Fatalf("moved base was not refused with a stale classification: %#v", result)
			}
			if after := fx.effectSnapshot(t); !reflect.DeepEqual(beforeRetry, after) {
				t.Fatalf("moved-base retry changed state beyond the unrelated commit:\nbefore=%#v\nafter=%#v", beforeRetry, after)
			}
		})
	})

	t.Run("legacy_elicitation", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, true)
		fx.initializeLegacy(t, true)
		plan := fx.startHire(t, false)
		fx.waitForHire(t, plan, false)
		review := fx.review(t, plan, nil, false)
		voice2 := closeoutMapSlice(t, review, "voices")[1]
		voice2ID, voice2Head := closeoutString(voice2, "engagement_id"), closeoutString(voice2, "head_oid")
		result, message := fx.legacyLand(t, map[string]interface{}{"plan_id": plan, "voice": voice2ID}, "accept", true)
		if result["isError"] == true || closeoutString(closeoutStructured(t, result), "kind") != "hire_land_receipt" {
			t.Fatalf("legacy land = %#v", result)
		}
		for _, fact := range []string{voice2ID, closeoutString(review, "base_ref"), closeoutString(review, "base_oid"), voice2Head} {
			if !strings.Contains(message, fact) {
				t.Errorf("legacy elicitation message omits %q: %s", fact, message)
			}
		}
		if got := strings.TrimSpace(string(fx.gitOutput(t, "rev-parse", closeoutString(review, "base_ref")))); got != voice2Head {
			t.Fatalf("legacy land base = %s, want %s", got, voice2Head)
		}
	})

	t.Run("legacy_without_capability", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, true)
		fx.initializeLegacy(t, false)
		plan := fx.startHire(t, false)
		fx.waitForHire(t, plan, false)
		voice2 := closeoutMapSlice(t, fx.review(t, plan, nil, false), "voices")[1]
		before := fx.effectSnapshot(t)
		result := fx.legacyTool(t, "peer_hire_land", map[string]interface{}{"plan_id": plan, "voice": closeoutString(voice2, "engagement_id")})
		if result["isError"] != true || !strings.Contains(closeoutResultText(t, result), "elicitation_unavailable") {
			t.Fatalf("legacy land without elicitation capability = %#v", result)
		}
		if after := fx.effectSnapshot(t); !reflect.DeepEqual(before, after) {
			t.Fatalf("legacy capability refusal changed refs, registry rows, or bead log:\nbefore=%#v\nafter=%#v", before, after)
		}
	})

	t.Run("land_gate", func(t *testing.T) {
		fx := newCloseoutE2EFixture(t, binary, false)
		fx.initializeModern(t)
		plan := fx.startHire(t, true)
		fx.waitForHire(t, plan, true)
		voice2 := closeoutMapSlice(t, fx.review(t, plan, nil, true), "voices")[1]
		listed := fx.client.request(t, "tools/list", map[string]interface{}{"_meta": closeoutModernMeta()})
		tools := closeoutMapSlice(t, closeoutResponseResult(t, listed), "tools")
		for _, tool := range tools {
			if closeoutString(tool, "name") == "peer_hire_land" {
				t.Fatal("peer_hire_land was listed without PEER_MCP_HIRE_LAND=1")
			}
		}
		before := fx.effectSnapshot(t)
		result := fx.modernTool(t, "peer_hire_land", map[string]interface{}{"plan_id": plan, "voice": closeoutString(voice2, "engagement_id")}, nil)
		if result["isError"] != true || !strings.Contains(closeoutResultText(t, result), "PEER_MCP_HIRE_LAND=1") {
			t.Fatalf("direct gated land call = %#v", result)
		}
		if after := fx.effectSnapshot(t); !reflect.DeepEqual(before, after) {
			t.Fatalf("gated direct call changed refs, registry rows, or bead log:\nbefore=%#v\nafter=%#v", before, after)
		}
	})
}

type closeoutE2EFixture struct {
	binary       string
	repo         string
	registryRoot string
	archiveRoot  string
	beadLogPath  string
	env          []string
	client       *closeoutMCPClient
}

func TestAnMCPHireInTheDefaultFolderCanBeLandedAndStopped(t *testing.T) {
	fx := newCommandFixture(t, buildFixturePeer(t), nil)
	fx.env = slices.DeleteFunc(fx.env, func(kv string) bool { return strings.HasPrefix(kv, "PEERROBOTS_DIR=") })
	fx.client = newCloseoutMCPClient(t, fx.binary, fx.repo, fx.env)
	fx.initializeModern(t)
	below := *fx
	below.repo = filepath.Join(fx.repo, "below")
	if err := os.Mkdir(below.repo, 0o700); err != nil {
		t.Fatal(err)
	}

	landed := fx.startHire(t, true)
	fx.waitForHire(t, landed, true)
	preview := below.peerJSON(t, fx.binary, "hire", "land", landed, "--preview", "--json")
	below.peerJSON(t, fx.binary, "hire", "land", landed, "--apply", closeoutString(preview, "preview_id"), "--json")
	if _, err := os.Stat(filepath.Join(fx.repo, "hire-closeout.txt")); err != nil {
		t.Error("the landed file is missing:", err)
	}
	stopped := fx.startHire(t, true)
	fx.waitForHire(t, stopped, true)
	below.peerJSON(t, fx.binary, "hire", "kill", stopped, "--remove-worktrees", "--json")

	for _, stray := range []string{filepath.Join(fx.repo, pevent.StreamFile), filepath.Join(below.repo, ".peerrobots")} {
		if _, err := os.Stat(stray); !os.IsNotExist(err) {
			t.Errorf("peer wrote %s: %v", stray, err)
		}
	}
	if events, err := os.ReadFile(filepath.Join(fx.repo, pevent.DefaultLogDir, pevent.StreamFile)); err != nil || !strings.Contains(string(events), landed) || !strings.Contains(string(events), stopped) {
		t.Errorf("the project's events don't name both hires: %v", err)
	}
}

func newCloseoutE2EFixture(t *testing.T, binary string, landEnabled bool) *closeoutE2EFixture {
	t.Helper()
	fx := newCommandFixture(t, binary, nil)
	if landEnabled {
		fx.env = append(fx.env, "PEER_MCP_HIRE_LAND=1")
	}
	fx.client = newCloseoutMCPClient(t, binary, fx.repo, fx.env)
	return fx
}

func newCommandFixture(t *testing.T, binary string, seat *nativeSeatConfig) *closeoutE2EFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	fx := &closeoutE2EFixture{
		binary:       binary,
		repo:         repo,
		registryRoot: filepath.Join(root, "state", "registry"),
		archiveRoot:  filepath.Join(state, "archive"),
		beadLogPath:  filepath.Join(root, "bead.log"),
	}
	fx.git(t, "init", "-q", "-b", "main")
	fx.git(t, "config", "user.email", "fixture@example.com")
	fx.git(t, "config", "user.name", "Fixture")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hire closeout e2e fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fx.git(t, "add", "README.md")
	fx.git(t, "commit", "-q", "-m", "test: initial fixture")

	bin := filepath.Join(root, "bin")
	home := filepath.Join(root, "home")
	useVendorSandbox(t, filepath.Join(root, "config"))
	tmp := filepath.Join(root, "tmp")
	for _, dir := range []string{bin, home, tmp, fx.archiveRoot, filepath.Dir(fx.registryRoot)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(fx.beadLogPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if seat == nil {
		seat = &nativeSeatConfig{
			ArtifactText:  "fixture hired voice response",
			ResponseText:  "fixture hired voice response",
			WorktreeFile:  "hire-closeout.txt",
			WorktreeText:  "voice branch: $BRANCH\n$BRANCH fixture payload 00\n$BRANCH fixture payload 01\n$BRANCH fixture payload 02\n$BRANCH fixture payload 03\n$BRANCH fixture payload 04\n$BRANCH fixture payload 05\n$BRANCH fixture payload 06\n$BRANCH fixture payload 07\n",
			CommitMessage: "test: fake hired voice",
		}
	}
	buildNativeSeat(t, filepath.Join(bin, "codex"), *seat)
	buildNativeSeat(t, filepath.Join(bin, "claude"), nativeSeatConfig{
		RawStdout: `{"result":"{\"winner_index\":0,\"reasoning\":\"fixture judgment\"}"}`,
	})
	bd := fmt.Sprintf(`#!/bin/sh
if [ "$1" = '-C' ]; then shift 2; fi
for arg in "$@"; do
  case "$arg" in
    --) break ;;
    --actor|--title=*|--type=*|--description=*|--json|--claim|--status|--assignee) ;;
    --*) printf 'Error: unknown flag: %%s\n' "$arg" >&2; exit 1 ;;
  esac
done
if [ "$1" != 'context' ]; then printf '%%s\n' "$*" >> %q; fi
case "$1" in
  context) printf '%%s\n' '{"database":"fixture"}' ;;
  create) printf '%%s\n' '{"id":"fixture-closeout-bead"}' ;;
  show) printf '%%s\n' '{"id":"fixture-closeout-bead"}' ;;
esac
`, fx.beadLogPath)
	if err := os.WriteFile(filepath.Join(bin, "bd"), []byte(bd), 0o700); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	fx.env = []string{
		"HOME=" + home,
		"PATH=" + bin + ":/usr/bin:/bin",
		"TMPDIR=" + tmp,
		"TMPPREFIX=" + filepath.Join(tmp, "zsh"),
		"LANG=C",
		"XDG_CONFIG_HOME=" + filepath.Join(root, "config"),
		"CODEX_HOME=" + filepath.Join(home, ".codex"),
		"PEERROBOTS_DIR=" + state,
		"PEER_MCP_HIRE_BASE=refs/heads/main",
		"PEER_MCP_EXPERIMENTAL=1",
		"PEER_HIRE_ACTOR=fixture/peer-hire",
		"PEER_MODEL_CODEX=gpt-6.1-terra",
	}
	t.Setenv("HOME", home)
	trust := exec.Command(binary, "trust", "beads")
	trust.Dir, trust.Env = repo, fx.env
	if out, err := trust.CombinedOutput(); err != nil {
		t.Fatalf("peer trust beads: %v\n%s", err, out)
	}
	return fx
}

func (fx *closeoutE2EFixture) initializeModern(t *testing.T) {
	t.Helper()
	response := fx.client.request(t, "initialize", map[string]interface{}{
		"protocolVersion": closeoutModernProtocol,
		"capabilities":    map[string]interface{}{"elicitation": map[string]interface{}{"form": map[string]interface{}{}}},
		"clientInfo":      map[string]interface{}{"name": "peer-closeout-e2e", "version": "1"},
		"_meta":           closeoutModernMeta(),
	})
	if got := closeoutString(closeoutResponseResult(t, response), "protocolVersion"); got != closeoutModernProtocol {
		t.Fatalf("modern initialize negotiated %q", got)
	}
}

func (fx *closeoutE2EFixture) initializeLegacy(t *testing.T, elicitation bool) {
	t.Helper()
	capabilities := map[string]interface{}{}
	if elicitation {
		capabilities["elicitation"] = map[string]interface{}{"form": map[string]interface{}{}}
	}
	response := fx.client.request(t, "initialize", map[string]interface{}{
		"protocolVersion": closeoutLegacyProtocol,
		"capabilities":    capabilities,
		"clientInfo":      map[string]interface{}{"name": "peer-closeout-e2e", "version": "1"},
	})
	if got := closeoutString(closeoutResponseResult(t, response), "protocolVersion"); got != closeoutLegacyProtocol {
		t.Fatalf("legacy initialize negotiated %q", got)
	}
}

func (fx *closeoutE2EFixture) startHire(t *testing.T, modern bool) string {
	t.Helper()
	args := map[string]interface{}{"seat": "codex", "request": "commit a fixture file", "voices": 2}
	var result map[string]interface{}
	if modern {
		result = fx.modernTool(t, "peer_hire", args, nil)
	} else {
		result = fx.legacyTool(t, "peer_hire", args)
	}
	if result["isError"] == true {
		t.Fatalf("peer_hire did not start: %#v\nbead log:\n%s", result, fx.beadLog(t))
	}
	structured := closeoutStructured(t, result)
	if structured["outcome"] != "started" {
		t.Fatalf("peer_hire did not start: %#v", result)
	}
	plan := closeoutString(structured, "plan_id")
	if !strings.HasPrefix(plan, "eng_") {
		t.Fatalf("peer_hire plan id = %q", plan)
	}
	return plan
}

func (fx *closeoutE2EFixture) waitForHire(t *testing.T, plan string, modern bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var result map[string]interface{}
		if modern {
			result = fx.modernTool(t, "peer_status", map[string]interface{}{"id": plan}, nil)
		} else {
			result = fx.legacyTool(t, "peer_status", map[string]interface{}{"id": plan})
		}
		if result["isError"] == true {
			t.Fatalf("peer_status failed while waiting: %#v", result)
		}
		rows := closeoutMapSlice(t, closeoutStructured(t, result), "rows")
		if len(rows) == 1 {
			switch closeoutString(rows[0], "state") {
			case "idle":
				return
			case "error":
				t.Fatalf("hire reached error state: %#v\nresult: %#v", rows[0], fx.peerJSON(t, fx.binary, "result", plan, "--json"))
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("hire %s did not become terminal through peer_status", plan)
}

func (fx *closeoutE2EFixture) review(t *testing.T, plan string, extra map[string]interface{}, modern bool) map[string]interface{} {
	t.Helper()
	args := map[string]interface{}{"plan_id": plan}
	for key, value := range extra {
		args[key] = value
	}
	var result map[string]interface{}
	if modern {
		result = fx.modernTool(t, "peer_hire_review", args, nil)
	} else {
		result = fx.legacyTool(t, "peer_hire_review", args)
	}
	if result["isError"] == true {
		t.Fatalf("peer_hire_review failed: %#v", result)
	}
	return closeoutStructured(t, result)
}

func (fx *closeoutE2EFixture) beginModernLand(t *testing.T, args map[string]interface{}) map[string]interface{} {
	t.Helper()
	response := fx.client.request(t, "tools/call", closeoutModernCallParams("peer_hire_land", args, nil))
	result := closeoutResponseResult(t, response)
	if result["resultType"] != "input_required" || closeoutString(result, "requestState") == "" {
		t.Fatalf("first modern land result = %#v, want input_required", result)
	}
	return result
}

func (fx *closeoutE2EFixture) retryModernLand(t *testing.T, args map[string]interface{}, state, action string, confirmed bool) map[string]interface{} {
	t.Helper()
	response := map[string]interface{}{"action": action}
	if action == "accept" || action == "decline" {
		response["content"] = map[string]interface{}{"confirm": confirmed}
	}
	continuation := map[string]interface{}{
		"requestState": state,
		"inputResponses": map[string]interface{}{
			"confirm": response,
		},
	}
	return closeoutResponseResult(t, fx.client.request(t, "tools/call", closeoutModernCallParams("peer_hire_land", args, continuation)))
}

func (fx *closeoutE2EFixture) legacyLand(t *testing.T, args map[string]interface{}, action string, confirmed bool) (map[string]interface{}, string) {
	t.Helper()
	callID := fx.client.writeRequest(t, "tools/call", map[string]interface{}{"name": "peer_hire_land", "arguments": args})
	request := fx.client.next(t)
	if request["method"] != "elicitation/create" {
		t.Fatalf("legacy land emitted %#v, want elicitation/create", request)
	}
	params := closeoutMap(t, request, "params")
	message := closeoutString(params, "message")
	result := map[string]interface{}{"action": action}
	if action == "accept" || action == "decline" {
		result["content"] = map[string]interface{}{"confirm": confirmed}
	}
	fx.client.writeResponse(t, request["id"], result)
	return closeoutResponseResult(t, fx.client.await(t, callID)), message
}

func (fx *closeoutE2EFixture) modernTool(t *testing.T, name string, args, continuation map[string]interface{}) map[string]interface{} {
	t.Helper()
	return closeoutResponseResult(t, fx.client.request(t, "tools/call", closeoutModernCallParams(name, args, continuation)))
}

func (fx *closeoutE2EFixture) legacyTool(t *testing.T, name string, args map[string]interface{}) map[string]interface{} {
	t.Helper()
	return closeoutResponseResult(t, fx.client.request(t, "tools/call", map[string]interface{}{"name": name, "arguments": args}))
}

func (fx *closeoutE2EFixture) rowWorktree(t *testing.T, id string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fx.registryRoot, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]interface{}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	if wrapped, ok := row["row"].(map[string]interface{}); ok {
		row = wrapped
	}
	path := closeoutString(row, "workdir")
	if path == "" {
		t.Fatalf("registry row %s has no workdir: %#v", id, row)
	}
	return path
}

type closeoutEffectSnapshot struct {
	Refs    string
	Rows    string
	BeadLog string
	Land    string
}

func (fx *closeoutE2EFixture) effectSnapshot(t *testing.T) closeoutEffectSnapshot {
	t.Helper()
	refs := fx.gitOutput(t, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads")
	paths, err := filepath.Glob(filepath.Join(fx.registryRoot, "eng_*.json"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	var rows strings.Builder
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&rows, "%s\x00%s\x00", filepath.Base(path), raw)
	}
	landPaths, err := filepath.Glob(filepath.Join(filepath.Dir(fx.registryRoot), "hire-land", "*"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(landPaths)
	var land strings.Builder
	for _, path := range landPaths {
		if strings.HasSuffix(path, ".lock") || strings.HasSuffix(path, ".preview.json") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&land, "%s\x00%s\x00", filepath.Base(path), raw)
	}
	return closeoutEffectSnapshot{Refs: string(refs), Rows: rows.String(), BeadLog: fx.beadLog(t), Land: land.String()}
}

func (fx *closeoutE2EFixture) closeCount(t *testing.T) int {
	t.Helper()
	count := 0
	for _, line := range strings.Split(fx.beadLog(t), "\n") {
		if strings.Contains(" "+line+" ", " close ") {
			count++
		}
	}
	return count
}

func (fx *closeoutE2EFixture) beadLog(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(fx.beadLogPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (fx *closeoutE2EFixture) peerJSON(t *testing.T, binary string, args ...string) map[string]interface{} {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = fx.repo
	cmd.Env = fx.env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("peer %v: %v\n%s\n%s", args, err, out, stderr.String())
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("peer %v: %v\n%s", args, err, out)
	}
	return decoded
}

func (fx *closeoutE2EFixture) git(t *testing.T, args ...string) {
	t.Helper()
	fx.gitOutput(t, args...)
}

func (fx *closeoutE2EFixture) gitOutput(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = fx.repo
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.com", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

type closeoutMCPClient struct {
	stdin    io.WriteCloser
	messages chan map[string]interface{}
	readErr  chan error
	cmd      *exec.Cmd
	stderr   *closeoutLockedBuffer
	mu       sync.Mutex
	nextID   int64
	waitOnce sync.Once
	tools    sync.Map
	check    func(string, map[string]interface{})
}

func newCloseoutMCPClient(t *testing.T, binary, dir string, env []string, flags ...string) *closeoutMCPClient {
	t.Helper()
	return launchFixtureMCP(t, binary, dir, env, checkMCPFormats(t, binary), flags...)
}

func launchFixtureMCP(t *testing.T, binary, dir string, env []string, check func(string, map[string]any), flags ...string) *closeoutMCPClient {
	t.Helper()
	cmd := exec.Command(binary, append([]string{"mcp-serve"}, flags...)...)
	cmd.Dir = dir
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	client := &closeoutMCPClient{
		stdin: stdin, messages: make(chan map[string]interface{}, 4), readErr: make(chan error, 1), cmd: cmd, stderr: &closeoutLockedBuffer{}, check: check,
	}
	cmd.Stderr = client.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go client.read(stdout)
	t.Cleanup(func() {
		_ = client.stdin.Close()
		client.waitOnce.Do(func() {
			if err := client.cmd.Wait(); err != nil {
				t.Errorf("MCP server exit: %v\n%s", err, client.stderr.String())
			}
		})
	})
	return client
}

func (c *closeoutMCPClient) read(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8<<20)
	for scanner.Scan() {
		var message map[string]interface{}
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			c.readErr <- fmt.Errorf("decode MCP line %q: %w", scanner.Bytes(), err)
			return
		}
		c.messages <- message
	}
	c.readErr <- scanner.Err()
}

func (c *closeoutMCPClient) request(t *testing.T, method string, params map[string]interface{}) map[string]interface{} {
	t.Helper()
	return c.await(t, c.writeRequest(t, method, params))
}

func (c *closeoutMCPClient) writeRequest(t *testing.T, method string, params map[string]interface{}) interface{} {
	t.Helper()
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	if tool, ok := params["name"].(string); ok && method == "tools/call" {
		c.tools.Store(id, tool)
	}
	c.write(t, map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return id
}

func (c *closeoutMCPClient) writeResponse(t *testing.T, id interface{}, result map[string]interface{}) {
	t.Helper()
	c.write(t, map[string]interface{}{"jsonrpc": "2.0", "id": id, "result": result})
}

func (c *closeoutMCPClient) write(t *testing.T, message map[string]interface{}) {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.stdin.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write MCP request: %v\n%s", err, c.stderr.String())
	}
}

func (c *closeoutMCPClient) await(t *testing.T, id interface{}) map[string]interface{} {
	t.Helper()
	want, _ := json.Marshal(id)
	for {
		message := c.next(t)
		got, _ := json.Marshal(message["id"])
		if bytes.Equal(got, want) {
			if tool, ok := c.tools.Load(id); ok {
				if result, ok := message["result"].(map[string]interface{}); ok {
					c.check(tool.(string), result)
				}
			}
			return message
		}
		if method, _ := message["method"].(string); method != "" {
			t.Fatalf("unexpected server request %s while awaiting id %s: %#v", method, want, message)
		}
		t.Fatalf("unexpected MCP response while awaiting id %s: %#v", want, message)
	}
}

func (c *closeoutMCPClient) next(t *testing.T) map[string]interface{} {
	t.Helper()
	select {
	case message := <-c.messages:
		return message
	case err := <-c.readErr:
		t.Fatalf("MCP stdout closed: %v\n%s", err, c.stderr.String())
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for MCP response\n%s", c.stderr.String())
	}
	return nil
}

type closeoutLockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *closeoutLockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *closeoutLockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func closeoutModernMeta() map[string]interface{} {
	return map[string]interface{}{
		"io.modelcontextprotocol/protocolVersion": closeoutModernProtocol,
		"io.modelcontextprotocol/clientCapabilities": map[string]interface{}{
			"elicitation": map[string]interface{}{"form": map[string]interface{}{}},
		},
	}
}

func closeoutModernCallParams(name string, args, continuation map[string]interface{}) map[string]interface{} {
	params := map[string]interface{}{"name": name, "arguments": args, "_meta": closeoutModernMeta()}
	for key, value := range continuation {
		params[key] = value
	}
	return params
}

func closeoutResponseResult(t *testing.T, response map[string]interface{}) map[string]interface{} {
	t.Helper()
	if raw, ok := response["error"]; ok {
		t.Fatalf("JSON-RPC error: %#v", raw)
	}
	return closeoutMap(t, response, "result")
}

func closeoutStructured(t *testing.T, result map[string]interface{}) map[string]interface{} {
	t.Helper()
	return closeoutMap(t, result, "structuredContent")
}

func closeoutMap(t *testing.T, from map[string]interface{}, key string) map[string]interface{} {
	t.Helper()
	value, ok := from[key].(map[string]interface{})
	if !ok {
		t.Fatalf("%q is not an object in %#v", key, from)
	}
	return value
}

func closeoutMapSlice(t *testing.T, from map[string]interface{}, key string) []map[string]interface{} {
	t.Helper()
	raw, ok := from[key].([]interface{})
	if !ok {
		t.Fatalf("%q is not an array in %#v", key, from)
	}
	out := make([]map[string]interface{}, len(raw))
	for i, item := range raw {
		var itemOK bool
		out[i], itemOK = item.(map[string]interface{})
		if !itemOK {
			t.Fatalf("%q item %d is not an object: %#v", key, i, item)
		}
	}
	return out
}

func closeoutString(from map[string]interface{}, key string) string {
	value, _ := from[key].(string)
	return value
}

func closeoutInt(t *testing.T, from map[string]interface{}, key string) int {
	t.Helper()
	value, ok := from[key].(float64)
	if !ok {
		t.Fatalf("%q is not a number in %#v", key, from)
	}
	return int(value)
}

func closeoutPage(t *testing.T, page map[string]interface{}) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(closeoutString(page, "content_base64"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func closeoutInputMessage(t *testing.T, result map[string]interface{}) string {
	t.Helper()
	requests := closeoutMap(t, result, "inputRequests")
	if len(requests) != 1 {
		t.Fatalf("input_required carried %d requests, want one: %#v", len(requests), result)
	}
	confirm := closeoutMap(t, requests, "confirm")
	if closeoutString(confirm, "mode") != "form" {
		t.Fatalf("input_required confirmation is not a form: %#v", confirm)
	}
	message := closeoutString(confirm, "message")
	if message == "" {
		t.Fatalf("input_required omitted confirmation message: %#v", result)
	}
	return message
}

func closeoutResultText(t *testing.T, result map[string]interface{}) string {
	t.Helper()
	blocks, ok := result["content"].([]interface{})
	if !ok || len(blocks) == 0 {
		t.Fatalf("tool result omitted content: %#v", result)
	}
	block, ok := blocks[0].(map[string]interface{})
	if !ok {
		t.Fatalf("tool content block is malformed: %#v", blocks[0])
	}
	return closeoutString(block, "text")
}

func assertCloseoutArchives(t *testing.T, receipt map[string]interface{}, keptID, keptStatus, removedID, removedStatus string) {
	t.Helper()
	want := map[string]string{keptID: keptStatus, removedID: removedStatus}
	for _, result := range closeoutMapSlice(t, receipt, "worktrees") {
		id := closeoutString(result, "engagement_id")
		status, ok := want[id]
		if !ok {
			continue
		}
		if closeoutString(result, "status") != status {
			t.Errorf("worktree %s status = %q, want %q", id, closeoutString(result, "status"), status)
		}
		archive := closeoutMap(t, result, "archive")
		keys := []string{"tar_path"}
		if _, ok := archive["bundle_path"]; ok {
			keys = append(keys, "bundle_path")
		} else if contained, _ := archive["contained_in"].(string); contained == "" {
			t.Errorf("worktree %s archive holds neither a bundle nor a containing branch: %#v", id, archive)
		}
		for _, key := range keys {
			path := closeoutString(archive, key)
			if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
				t.Errorf("worktree %s archive %s = %q (stat=%v)", id, key, path, err)
			}
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatalf("receipt omitted worktree results: %#v", want)
	}
}

func validateCloseoutLandReceipt(t *testing.T, sourceRoot string, receipt map[string]interface{}) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required for the land receipt schema assertion: %v", err)
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const validate=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-land.v1.json')));const value=JSON.parse(fs.readFileSync(0,'utf8'));if(!validate(value))throw Error(JSON.stringify(validate.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = sourceRoot
	cmd.Stdin = bytes.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("land receipt violates schemas/peer-hire-land.v1.json: %v\n%s\n%s", err, out, raw)
	}
}
