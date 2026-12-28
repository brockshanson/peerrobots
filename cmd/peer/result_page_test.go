package main

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type pagedResult struct {
	Truncated      bool    `json:"truncated"`
	Hint           string  `json:"hint"`
	ResponseText   *string `json:"response_text"`
	DigestVerified *bool   `json:"digest_verified"`
	Trust          string  `json:"trust"`
	Warnings       []string
	RetrievalURI   string `json:"retrieval_uri"`
	Page           *struct {
		Offset     int64 `json:"offset"`
		EndOffset  int64 `json:"end_offset"`
		MaxBytes   int   `json:"max_bytes"`
		TotalBytes int64 `json:"total_bytes"`
	} `json:"page"`
	Next *struct {
		ID             string `json:"id"`
		Turn           int    `json:"turn"`
		Offset         int64  `json:"offset"`
		MaxBytes       int    `json:"max_bytes"`
		ExpectedSHA256 string `json:"expected_sha256"`
		URI            string `json:"uri"`
	} `json:"next"`
}

func decodePaged(t *testing.T, stdout string) pagedResult {
	t.Helper()
	var got pagedResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	return got
}

func TestResultPagesReassembleTheVerifiedBody(t *testing.T) {
	body := "first page of the answer — then the second — and a tail"
	resultFixture(t, "eng_paged", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: body})

	args := []string{"eng_paged", "--json", "--max-bytes", "16"}
	var assembled strings.Builder
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("paging did not terminate")
		}
		code, stdout, stderr := resultRun(t, args...)
		if code != exitOK {
			t.Fatalf("page %d exit = %d (stderr=%q)", pages, code, stderr)
		}
		got := decodePaged(t, stdout)
		if got.Page == nil || got.ResponseText == nil || got.DigestVerified == nil || !*got.DigestVerified {
			t.Fatalf("page %d lacks verified page facts: %s", pages, stdout)
		}
		if got.Trust != "provider_authored" || !strings.HasPrefix(got.RetrievalURI, "peer://engagements/eng_paged/turns/1/result?") {
			t.Fatalf("page %d trust/locator: %q %q", pages, got.Trust, got.RetrievalURI)
		}
		if int64(len(*got.ResponseText)) != got.Page.EndOffset-got.Page.Offset || got.Page.TotalBytes != int64(len(body)) {
			t.Fatalf("page %d bounds disagree with its text: %+v %q", pages, got.Page, *got.ResponseText)
		}
		assembled.WriteString(*got.ResponseText)
		// A host that shows only the object still sees that this page is
		// not the whole answer, and the signal leads the object.
		if got.Truncated != (got.Next != nil) || (got.Hint != "") != (got.Next != nil) {
			t.Fatalf("page %d: truncated/hint must accompany next exactly: %s", pages, stdout)
		}
		if got.Next != nil && (strings.Index(stdout, `"truncated"`) > strings.Index(stdout, `"engagement_id"`) ||
			!strings.Contains(got.Hint, "peer_result id "+got.Next.ID) || !strings.Contains(got.Hint, got.Next.ExpectedSHA256) ||
			!strings.Contains(got.Hint, "--offset "+strconv.FormatInt(got.Next.Offset, 10))) {
			t.Fatalf("page %d: hint must lead and name the exact continuation: %s", pages, stdout)
		}
		if got.Next == nil {
			break
		}
		if got.Next.ID != "eng_paged" || got.Next.Turn != 1 || got.Next.Offset != got.Page.EndOffset || len(got.Next.ExpectedSHA256) != 64 {
			t.Fatalf("next is not the exact continuation: %+v", got.Next)
		}
		args = []string{got.Next.ID, "--json", "--turn", strconv.Itoa(got.Next.Turn), "--offset", strconv.FormatInt(got.Next.Offset, 10),
			"--max-bytes", strconv.Itoa(got.Next.MaxBytes), "--expected-sha256", got.Next.ExpectedSHA256}
	}
	if assembled.String() != body {
		t.Fatalf("pages reassemble to %q, want %q", assembled.String(), body)
	}
}

func TestResultContinuationRefusesAChangedOrUnnamedDigest(t *testing.T) {
	resultFixture(t, "eng_stale", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "0123456789abcdefghij"})

	wrong := strings.Repeat("0", 64)
	if code, stdout, _ := resultRun(t, "eng_stale", "--json", "--turn", "1", "--offset", "4", "--max-bytes", "4", "--expected-sha256", wrong); code != exitTransactionError {
		t.Fatalf("stale continuation exit = %d, want refusal (%s)", code, stdout)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--json", "--turn", "1", "--offset", "4", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("continuation without --expected-sha256 exit = %d, want usage", code)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("paging without --json exit = %d, want usage", code)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--json", "--metadata-only", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("--metadata-only with paging exit = %d, want usage", code)
	}
}

func TestResultMetadataOnlyOpensNoBlob(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_meta", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "recorded but not opened"})
	env, err := envelope.ReadTurn(envelopeRoot, "eng_meta", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(env.Response.BlobPath); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := resultRun(t, "eng_meta", "--json", "--metadata-only")
	if code != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, stderr)
	}
	got := decodePaged(t, stdout)
	if got.ResponseText != nil || got.DigestVerified != nil || got.Trust != "metadata" || got.Page != nil {
		t.Fatalf("metadata-only claimed a read: %s", stdout)
	}
	if strings.Contains(stderr, "RAW response") {
		t.Fatalf("metadata-only printed the raw-response boundary warning: %q", stderr)
	}
}

func TestResultJSONLabelsProviderErrorsAsWarnings(t *testing.T) {
	resultFixture(t, "eng_warn", registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusError, errMsg: "upstream said no"})
	_, stdout, _ := resultRun(t, "eng_warn", "--json", "--metadata-only")
	var got struct {
		Trust    string   `json:"trust"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if got.Trust != "metadata" || len(got.Warnings) != 2 || !strings.HasPrefix(got.Warnings[0], "provider_authored error provider_failed: upstream said no") || got.Warnings[1] != "ask admission record unavailable; budget is uncertain" {
		t.Fatalf("warnings = %#v", got)
	}
}
