package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

type fixtureTurn struct {
	turn   int
	status envelope.Status
	body   string
	errMsg string
}

func resultFixture(t *testing.T, id string, state registry.State, turns ...fixtureTurn) (registryRoot, envelopeRoot, blobRoot string) {
	t.Helper()
	t.Setenv("PEERROBOTS_DIR", "")
	return resultFixtureAtRoot(t, t.TempDir(), id, state, turns...)
}

func resultFixtureAtRoot(t *testing.T, root, id string, state registry.State, turns ...fixtureTurn) (registryRoot, envelopeRoot, blobRoot string) {
	t.Helper()
	registryRoot = filepath.Join(root, "registry")
	envelopeRoot = filepath.Join(root, "envelopes")
	blobRoot = filepath.Join(root, "blobs")

	row := statusTestRow(id, state)
	for _, ft := range turns {
		row.Turns = max(row.Turns, ft.turn)
	}
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}

	for _, ft := range turns {
		env := &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    id,
			Turn:            ft.turn,
			Seat:            "codex",
			DriverTier:      "cli",
			Status:          ft.status,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel("gpt-6.1-terra"),
			Usage:           reportedUsage(1200, 340),
			Fence:           fence.Profile{},
			FenceBasis:      fence.BasisApplied,
			StartedAt:       "2026-08-22T10:00:00Z",
			EndedAt:         "2026-08-22T10:01:00Z",
		}
		if ft.body != "" {
			ref, err := blob.Write(blobRoot, []byte(ft.body))
			if err != nil {
				t.Fatalf("write blob: %v", err)
			}
			env.Response = &envelope.Response{
				SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes,
			}
		}
		if ft.status != envelope.StatusSuccess || ft.body == "" {
			msg := ft.errMsg
			if msg == "" {
				msg = "the seat did not finish"
			}
			env.Error = &envelope.Error{Code: "provider_failed", Message: msg}
		}
		if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
			t.Fatalf("store envelope turn %d: %v", ft.turn, err)
		}
	}

	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)
	t.Setenv("PEER_BLOB_ROOT", blobRoot)
	return registryRoot, envelopeRoot, blobRoot
}

func copyStateRoot(t *testing.T, source, destination string) {
	t.Helper()
	if err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	}); err != nil {
		t.Fatalf("copy state root: %v", err)
	}
}

func reportedUsage(in, out int64) envelope.Usage {
	return envelope.Usage{Availability: envelope.UsageReported, Input: &in, Output: &out}
}

func resultRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code = runResult(args, o, e)
	o.Close()
	e.Close()
	return code, readFile(t, filepath.Join(dir, "stdout")), readFile(t, filepath.Join(dir, "stderr"))
}

func TestResultPrintsTheAnswerAfterTheSessionThatAskedIsGone(t *testing.T) {
	resultFixture(t, "eng_done", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the answer is 42\n"})

	code, stdout, stderr := resultRun(t, "eng_done")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitOK, stderr)
	}
	if stdout != "the answer is 42\n" {
		t.Errorf("stdout = %q, want the response body verbatim", stdout)
	}
	for _, want := range []string{"codex  gpt-6.1-terra (unconfirmed)  1m00s", "unreviewed  eng_done", "1,540 tokens  "} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q; got:\n%s", want, stderr)
		}
	}
}

func TestResultWireAndHumanOutputNameSelectedSeatIdentity(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_seat_identity", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "answer"})
	env, err := envelope.LoadLatest(envelopeRoot, "eng_seat_identity")
	if err != nil {
		t.Fatalf("load fixture envelope: %v", err)
	}
	sha := strings.Repeat("a", 64)
	version := "0.175.0"
	logSHA := strings.Repeat("b", 64)
	env.DriverTier, env.SeatSHA256, env.SeatVersion, env.AuthSource = "process", &sha, &version, "codex_home_login"
	env.VendorLog = &envelope.VendorLog{SHA256: logSHA, Store: blob.StoreName, BlobPath: ".peerrobots/blobs/sha256/" + logSHA + ".raw", Bytes: 42}
	if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
		t.Fatalf("store provenance envelope: %v", err)
	}

	code, stdout, stderr := resultRun(t, "eng_seat_identity", "--json")
	if code != exitOK {
		t.Fatalf("result --json exit=%d stderr=%q", code, stderr)
	}
	var wire map[string]interface{}
	if err := json.Unmarshal([]byte(stdout), &wire); err != nil {
		t.Fatalf("decode result wire: %v\n%s", err, stdout)
	}
	if wire["driver_tier"] != "process" || wire["seat_sha256"] != sha || wire["seat_version"] != version || wire["auth_source"] != "codex_home_login" {
		t.Fatalf("seat identity missing from result wire: %s", stdout)
	}
	if log, ok := wire["vendor_log"].(map[string]interface{}); !ok || log["sha256"] != logSHA {
		t.Fatalf("redacted vendor log missing from result wire: %s", stdout)
	}

	code, _, stderr = resultRun(t, "eng_seat_identity")
	if code != exitOK {
		t.Fatalf("result human exit=%d stderr=%q", code, stderr)
	}
	if strings.Contains(stderr, sha) {
		t.Fatalf("readable result should leave the seat digest to --json:\n%s", stderr)
	}
}

func TestResultReadsTheSameAroundTheAnswer(t *testing.T) {
	t.Setenv("COLUMNS", "")
	resultFixture(t, "eng_layout", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first\n"},
		fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "second\n"})
	code, stdout, stderr := resultRun(t, "eng_layout")
	if code != exitOK || stdout != "second\n" {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	if len(lines) != 3 || !strings.HasSuffix(lines[0], "  1m00s  turn 2") || !strings.HasSuffix(lines[1], " unreviewed  eng_layout") || !strings.HasPrefix(lines[2], "1,540 tokens  ") {
		t.Fatalf("want the header, its state right-aligned below when too long, then the usage:\n%s", stderr)
	}
	for _, line := range lines {
		if displayWidth(line) > layoutWidth {
			t.Errorf("%d columns: %q", displayWidth(line), line)
		}
	}
}

func TestResultHeaderSaysTheAnswerIsNotWhole(t *testing.T) {
	resultFixture(t, "eng_cut", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusTruncated, body: "half", errMsg: "cut short"})
	_, _, stderr := resultRun(t, "eng_cut")
	for _, want := range []string{"truncated  eng_cut"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("missing %q:\n%s", want, stderr)
		}
	}
}

func TestResultTokenTotalFollowsSeatComposition(t *testing.T) {
	for _, tc := range []struct {
		seat   string
		tokens int64
	}{
		{"codex", 1540},
		{"gemini", 1540},
		{"claude", 1965},
		{"copilot", 1965},
	} {
		tc := tc
		t.Run(tc.seat, func(t *testing.T) {
			input, output, cacheRead, cacheWrite, thinking := int64(1200), int64(340), int64(400), int64(25), int64(20)
			usage := envelope.Usage{Availability: envelope.UsageReported, Input: &input, Output: &output, CacheRead: &cacheRead, CacheWrite: &cacheWrite, Thinking: &thinking}
			cost := pricing.Of(tc.seat, envelope.UnverifiedModel("fixture"), usage, time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC))
			if cost.Tokens == nil || *cost.Tokens != tc.tokens {
				t.Fatalf("%s pricing tokens = %v, want %d", tc.seat, cost.Tokens, tc.tokens)
			}
		})
	}
}

func TestResultRawIsExactBytes(t *testing.T) {
	resultFixture(t, "eng_raw", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "no trailing newline"})

	code, rawOut, rawErr := resultRun(t, "eng_raw", "--raw")
	if code != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, rawErr)
	}
	if rawOut != "no trailing newline" {
		t.Errorf("--raw stdout = %q, want the exact bytes with no newline fixup", rawOut)
	}
	if strings.Contains(rawErr, "sha256=") {
		t.Errorf("--raw printed the header; it is meant to be bytes and nothing else:\n%s", rawErr)
	}

	code, defOut, _ := resultRun(t, "eng_raw")
	if code != exitOK || defOut != "no trailing newline\n" {
		t.Errorf("default stdout = %q, want the trailing newline added for a terminal", defOut)
	}
}

func TestResultJSONCarriesUsageAndText(t *testing.T) {
	resultFixture(t, "eng_json", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "structured answer"})

	code, stdout, stderr := resultRun(t, "eng_json", "--json")
	if code != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, stderr)
	}
	var got struct {
		EngagementID   string  `json:"engagement_id"`
		Turn           int     `json:"turn"`
		Status         string  `json:"status"`
		DigestVerified *bool   `json:"digest_verified"`
		ResponseText   *string `json:"response_text"`
		HarvestedAt    *string `json:"harvested_at"`
		Usage          struct {
			Availability string `json:"availability"`
			Input        *int64 `json:"input"`
		} `json:"usage"`
		Response struct {
			SHA256 string `json:"sha256"`
			Bytes  int64  `json:"bytes"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if got.ResponseText == nil || *got.ResponseText != "structured answer" {
		t.Errorf("response_text = %v, want the body inline", got.ResponseText)
	}
	if got.DigestVerified == nil || !*got.DigestVerified {
		t.Error("digest_verified must be reported true after a successful check, not omitted")
	}
	if got.Usage.Availability != "reported" || got.Usage.Input == nil || *got.Usage.Input != 1200 {
		t.Errorf("usage did not survive into --json: %+v", got.Usage)
	}
	if got.HarvestedAt != nil {
		t.Error("reading a result must not acknowledge it")
	}
	if got.Response.Bytes != 17 || got.Response.SHA256 == "" {
		t.Errorf("response metadata missing: %+v", got.Response)
	}
}

func TestResult_FenceDowngradeAppearsInJSONAndHumanOutput(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_frozen_agy", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "retained provider answer"})
	stored, err := envelope.LoadLatest(envelopeRoot, "eng_frozen_agy")
	if err != nil {
		t.Fatal(err)
	}
	stored.Fence = make(fence.Profile, len(fence.AllSlats))
	request := fence.MinimalRequest()
	for _, slat := range fence.AllSlats {
		stored.Fence[slat] = fence.SlatProfile{
			Mode:        request[slat],
			Enforcement: fence.Honor,
			HonorReason: fence.ReasonUnmeasured,
			Detail:      fence.Detail("frozen agy SHA-256 changed after the provider started"),
		}
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envelopeRoot, "eng_frozen_agy", "1.json"), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := resultRun(t, "eng_frozen_agy", "--json")
	if code != exitOK {
		t.Fatalf("JSON result exit=%d stderr=%q", code, stderr)
	}
	var wire struct {
		Fence *struct {
			Honor []struct {
				Slat        fence.Slat        `json:"slat"`
				HonorReason fence.HonorReason `json:"honor_reason"`
			} `json:"honor"`
		} `json:"fence"`
	}
	if err := json.Unmarshal([]byte(stdout), &wire); err != nil {
		t.Fatalf("result JSON: %v\n%s", err, stdout)
	}
	if wire.Fence == nil || len(wire.Fence.Honor) != len(fence.AllSlats) {
		t.Fatalf("result JSON fence = %+v, want every slat disclosed as honor", wire.Fence)
	}
	for _, slat := range wire.Fence.Honor {
		if slat.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("result JSON fence[%s].honor_reason = %q, want %q", slat.Slat, slat.HonorReason, fence.ReasonUnmeasured)
		}
	}

	code, _, stderr = resultRun(t, "eng_frozen_agy")
	if code != exitOK {
		t.Fatalf("human result exit=%d stderr=%q", code, stderr)
	}
	for _, slat := range fence.AllSlats {
		want := fence.Label(slat)
		if _, limits, _ := strings.Cut(stderr, "not enforced  "); !strings.Contains(limits, want) {
			t.Errorf("human result omitted %q:\n%s", want, stderr)
		}
	}
}

func TestResultRefusesADigestMismatch(t *testing.T) {
	_, _, blobRoot := resultFixture(t, "eng_tamper", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the original answer"})

	entries, err := os.ReadDir(filepath.Join(blobRoot, "sha256"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one blob, got %v (%v)", entries, err)
	}
	path := filepath.Join(blobRoot, "sha256", entries[0].Name())
	if err := os.WriteFile(path, []byte("a substituted answer"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := resultRun(t, "eng_tamper")
	if code != exitTransactionError {
		t.Errorf("exit = %d, want %d — a digest mismatch is a failure, not a note", code, exitTransactionError)
	}
	if stdout != "" {
		t.Errorf("stdout = %q; unverified bytes must not reach stdout at all", stdout)
	}
	if !strings.Contains(stderr, "failed its integrity check; answer withheld") {
		t.Errorf("stderr must name the mismatch:\n%s", stderr)
	}

	code, stdout, _ = resultRun(t, "eng_tamper", "--json")
	if code != exitTransactionError {
		t.Errorf("--json exit = %d, want %d", code, exitTransactionError)
	}
	if strings.Contains(stdout, "substituted answer") {
		t.Error("--json handed back unverified bytes; the JSON path must refuse identically")
	}
}

func TestResultReadsResponseAfterStateRootRelocation(t *testing.T) {
	source := filepath.Join(t.TempDir(), "before-restore")
	resultFixtureAtRoot(t, source, "eng_relocated", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "answer recovered from relocated state\n"})

	restored := filepath.Join(t.TempDir(), "after-restore")
	copyStateRoot(t, source, restored)
	if err := os.RemoveAll(source); err != nil {
		t.Fatalf("remove original state root: %v", err)
	}
	t.Setenv("PEERROBOTS_DIR", restored)
	t.Setenv("PEER_REGISTRY_ROOT", "")
	t.Setenv("PEER_ENVELOPE_ROOT", "")
	t.Setenv("PEER_BLOB_ROOT", "")

	code, stdout, stderr := resultRun(t, "eng_relocated")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitOK, stderr)
	}
	if stdout != "answer recovered from relocated state\n" {
		t.Fatalf("stdout = %q, want response from restored root", stdout)
	}
	if _, wire, _ := resultRun(t, "eng_relocated", "--json"); !strings.Contains(wire, `"digest_verified": true`) {
		t.Fatalf("result did not report a verified digest: %s", wire)
	}
}

// An envelope is data, not a filesystem-read capability.
func TestResultNeverReadsResponseBlobPathOutsideActiveRoot(t *testing.T) {
	_, envelopeRoot, blobRoot := resultFixture(t, "eng_outside", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the verified response\n"})
	env, err := envelope.ReadTurn(envelopeRoot, "eng_outside", 1)
	if err != nil {
		t.Fatalf("read envelope: %v", err)
	}
	sentinel := filepath.Join(t.TempDir(), "not-a-response.raw")
	if err := os.WriteFile(sentinel, []byte("SENTINEL OUTSIDE ACTIVE ROOT\n"), 0o600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	if err := os.Remove(filepath.Join(blobRoot, "sha256", env.Response.SHA256+".raw")); err != nil {
		t.Fatalf("remove canonical response: %v", err)
	}
	env.Response.BlobPath = sentinel
	if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
		t.Fatalf("store rewritten envelope: %v", err)
	}

	code, stdout, stderr := resultRun(t, "eng_outside")
	if code != exitTransactionError {
		t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitTransactionError, stderr)
	}
	if strings.Contains(stdout, "SENTINEL OUTSIDE ACTIVE ROOT") {
		t.Fatalf("outside recorded path was read: %q", stdout)
	}
}

func TestResultReadsLegacyInRootBlobPath(t *testing.T) {
	_, envelopeRoot, blobRoot := resultFixture(t, "eng_legacy_path", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "legacy in-root response\n"})
	env, err := envelope.ReadTurn(envelopeRoot, "eng_legacy_path", 1)
	if err != nil {
		t.Fatalf("read envelope: %v", err)
	}
	legacyPath := filepath.Join(filepath.Dir(blobRoot), "legacy-response.raw")
	canonicalPath := filepath.Join(blobRoot, "sha256", env.Response.SHA256+".raw")
	if err := os.Rename(canonicalPath, legacyPath); err != nil {
		t.Fatalf("move canonical response to legacy in-root path: %v", err)
	}
	env.Response.BlobPath = legacyPath
	if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
		t.Fatalf("store legacy envelope: %v", err)
	}

	code, stdout, stderr := resultRun(t, "eng_legacy_path")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitOK, stderr)
	}
	if stdout != "legacy in-root response\n" {
		t.Fatalf("stdout = %q, want verified legacy bytes", stdout)
	}
}

func TestResultReportsFailuresWithAskExitCodes(t *testing.T) {
	for _, tc := range []struct {
		status   envelope.Status
		wantExit int
	}{
		{envelope.StatusError, exitProviderFailed},
		{envelope.StatusTimeout, exitProviderFailed},
		{envelope.StatusRefused, exitRefused},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			resultFixture(t, "eng_bad", registry.StateError,
				fixtureTurn{turn: 1, status: tc.status, errMsg: "the seat refused the fence"})

			code, stdout, stderr := resultRun(t, "eng_bad")
			if code != tc.wantExit {
				t.Errorf("exit = %d, want %d (stderr=%q)", code, tc.wantExit, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q; a failed turn has no answer to print", stdout)
			}
			if !strings.Contains(stderr, "the seat refused the fence") {
				t.Errorf("the recorded error detail must be reported:\n%s", stderr)
			}
		})
	}
}

func TestResultDefaultsToTheLastTurnAndNamesTheOlderSuccess(t *testing.T) {
	resultFixture(t, "eng_two", registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "the first answer"},
		fixtureTurn{turn: 2, status: envelope.StatusError, errMsg: "the follow-up died"})

	code, stdout, stderr := resultRun(t, "eng_two")
	if code != exitProviderFailed {
		t.Errorf("exit = %d, want %d — the LAST turn failed", code, exitProviderFailed)
	}
	if strings.Contains(stdout, "the first answer") {
		t.Fatal("an older success was substituted for the turn that was asked about")
	}
	if !strings.Contains(stderr, "--turn 1") {
		t.Errorf("the older answer must be NAMED so it is one flag away:\n%s", stderr)
	}

	code, stdout, _ = resultRun(t, "eng_two", "--turn", "1")
	if code != exitOK || !strings.Contains(stdout, "the first answer") {
		t.Errorf("--turn 1 exit=%d stdout=%q, want the earlier answer", code, stdout)
	}
}

func TestResultRefusesWhenNothingIsCapturedYet(t *testing.T) {
	resultFixture(t, "eng_live", registry.StateInvoking)

	code, stdout, stderr := resultRun(t, "eng_live")
	if code != exitTransactionError {
		t.Errorf("exit = %d, want %d", code, exitTransactionError)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing", stdout)
	}
	if !strings.Contains(stderr, "is still running") || !strings.Contains(stderr, "peer wait") {
		t.Errorf("a live run must be told what to do instead:\n%s", stderr)
	}
}

func TestResultUnknownEngagementFails(t *testing.T) {
	resultFixture(t, "eng_real", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "x"})

	if code, _, _ := resultRun(t, "eng_nope"); code != exitTransactionError {
		t.Errorf("exit = %d, want %d for an unknown id", code, exitTransactionError)
	}
}

func TestResultDoesNotAcknowledgeUnlessAsked(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_ack", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "an answer"})

	if code, _, _ := resultRun(t, "eng_ack"); code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if at := harvestedAt(t, registryRoot, "eng_ack"); at != "" {
		t.Fatalf("reading acknowledged the row (harvested_at=%q); fetch and ack are separate concepts", at)
	}

	code, stdout, stderr := resultRun(t, "eng_ack", "--ack")
	if code != exitOK {
		t.Fatalf("--ack exit = %d (stderr=%q)", code, stderr)
	}
	if stdout != "an answer\n" {
		t.Errorf("--ack must still print the result: stdout=%q", stdout)
	}
	if harvestedAt(t, registryRoot, "eng_ack") == "" {
		t.Error("--ack did not acknowledge the row")
	}
	if !strings.Contains(stderr, "marked seen: eng_ack") {
		t.Errorf("the acknowledgement must be announced:\n%s", stderr)
	}
}

func TestResultAckObeysAcksPrecondition(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_midflight", registry.StateInvoking,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "turn one landed"})

	code, stdout, stderr := resultRun(t, "eng_midflight", "--ack")
	if code == exitOK {
		t.Error("--ack on a live row exited OK; a run still in flight cannot have had its result taken")
	}
	if stdout != "turn one landed\n" {
		t.Errorf("the read succeeded and must still print: stdout=%q", stdout)
	}
	if at := harvestedAt(t, registryRoot, "eng_midflight"); at != "" {
		t.Errorf("a live row was acknowledged through --ack (harvested_at=%q)", at)
	}
	if !strings.Contains(stderr, "still running") {
		t.Errorf("the refusal must say why:\n%s", stderr)
	}
}

func TestResultLatestNamesWhatItChose(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	blobRoot := filepath.Join(root, "blobs")

	older := statusTestRow("eng_older", registry.StateIdle)
	older.CreatedAt = "2026-08-22T09:00:00Z"
	newer := statusTestRow("eng_newer", registry.StateIdle)
	newer.CreatedAt = "2026-08-22T10:00:00Z"
	freshest := statusTestRow("eng_freshest", registry.StateMinting)
	freshest.CreatedAt = "2026-08-22T11:00:00Z"
	for _, row := range []*registry.Row{older, newer, freshest} {
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	for id, body := range map[string]string{"eng_older": "old answer", "eng_newer": "new answer"} {
		ref, err := blob.Write(blobRoot, []byte(body))
		if err != nil {
			t.Fatal(err)
		}
		env := &envelope.Envelope{
			EnvelopeVersion: envelope.Version, EngagementID: id, Turn: 1, Seat: "codex",
			DriverTier: "cli", Status: envelope.StatusSuccess,
			Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("m"),
			Usage: envelope.UnreportedUsage(), Fence: fence.Profile{}, FenceBasis: fence.BasisApplied,
			Response:  &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
			StartedAt: "2026-08-22T10:00:00Z", EndedAt: "2026-08-22T10:01:00Z",
		}
		if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)
	t.Setenv("PEER_BLOB_ROOT", blobRoot)

	code, stdout, stderr := resultRun(t, "--latest")
	if code != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, stderr)
	}
	if stdout != "new answer\n" {
		t.Errorf("stdout = %q; --latest must skip the minting row that has produced nothing", stdout)
	}
	if !strings.Contains(stderr, "latest: eng_newer") {
		t.Errorf("--latest must name the engagement it chose:\n%s", stderr)
	}

	code, stdout, stderr = resultRun(t, "--latest", "--json")
	if code != exitOK {
		t.Fatalf("JSON exit = %d (stderr=%q)", code, stderr)
	}
	var jsonResult resultJSONOutput
	if err := json.Unmarshal([]byte(stdout), &jsonResult); err != nil {
		t.Fatalf("decode JSON result: %v\n%s", err, stdout)
	}
	if jsonResult.Selection == nil || jsonResult.Selection.Mode != "latest_guess" || !strings.Contains(jsonResult.Selection.Message, "not necessarily the run in question") {
		t.Errorf("JSON does not disclose the latest guess: %+v", jsonResult.Selection)
	}
}

func TestResultUsageIsNotFlattenedToZero(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	blobRoot := filepath.Join(root, "blobs")
	if err := registry.Create(registryRoot, statusTestRow("eng_nousage", registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
	ref, err := blob.Write(blobRoot, []byte("answer"))
	if err != nil {
		t.Fatal(err)
	}
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: "eng_nousage", Turn: 1, Seat: "gemini",
		DriverTier: "cli", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(),
		Model: envelope.UnverifiedModel("m"), Usage: envelope.CaptureFailedUsage(),
		Fence: fence.Profile{}, FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt: "2026-08-22T10:00:00Z", EndedAt: "2026-08-22T10:01:00Z",
	}
	if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)

	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	_, _, stderr := resultRun(t, "eng_nousage")
	if !strings.Contains(stderr, "tokens unavailable") {
		t.Errorf("a lost usage figure must be reported as lost, not as zero:\n%s", stderr)
	}
	if strings.Contains(stderr, "Tokens          0") {
		t.Errorf("usage was flattened to an invented zero:\n%s", stderr)
	}
}

func TestResultArgumentValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no id and no --latest", nil},
		{"two ids", []string{"a", "b"}},
		{"--latest with an id", []string{"--latest", "eng_x"}},
		{"--raw and --json together", []string{"eng_x", "--raw", "--json"}},
		{"--turn without a value", []string{"eng_x", "--turn"}},
		{"--turn zero", []string{"eng_x", "--turn", "0"}},
		{"unknown flag", []string{"eng_x", "--bogus"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, _, _ := resultRun(t, tc.args...); code != exitUsage {
				t.Errorf("exit = %d, want %d", code, exitUsage)
			}
		})
	}
}

func TestVerbsResolveTheDefaultRegistryRoot(t *testing.T) {
	if got := registryRootFromEnv(func(string) string { return "" }); got != filepath.Join(stateroot.Resolve(), "registry") {
		t.Fatalf("registryRootFromEnv() = %q with no override, want %q — a relative-to-cwd row path is how the verb loses every row", got, registry.DefaultRoot)
	}

	dir := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(cwd) })
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	t.Setenv("PEERROBOTS_DIR", "")
	t.Setenv("PEER_REGISTRY_ROOT", "")
	t.Setenv("PEER_ENVELOPE_ROOT", "")

	root := filepath.Join(dir, ".peerrobots")
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_default", registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
	ref, err := blob.Write(filepath.Join(root, "blobs"), []byte("found without an override\n"))
	if err != nil {
		t.Fatal(err)
	}
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version, EngagementID: "eng_default", Turn: 1, Seat: "codex",
		DriverTier: "cli", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(),
		Model: envelope.UnverifiedModel("m"), Usage: envelope.UnreportedUsage(),
		Fence: fence.Profile{}, FenceBasis: fence.BasisApplied,
		Response:  &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
		StartedAt: "2026-08-22T10:00:00Z", EndedAt: "2026-08-22T10:01:00Z",
	}
	if _, _, err := envelope.Store(filepath.Join(root, "envelopes"), env); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := resultRun(t, "eng_default")
	if code != exitOK || stdout != "found without an override\n" {
		t.Errorf("peer result exit=%d stdout=%q (stderr=%q); the default root must be reachable with no env set", code, stdout, stderr)
	}
	if code, _, stderr := ackRun(t, "eng_default"); code != exitOK {
		t.Errorf("peer ack exit=%d (stderr=%q); it could not address a row in the default registry", code, stderr)
	}
}
