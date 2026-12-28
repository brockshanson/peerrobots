package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const maxIdempotencyKeyBytes = 128

func extractIdempotencyKeyFlag(args []string) (key string, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--idempotency-key":
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", nil, fmt.Errorf("--idempotency-key requires a value")
			}
			key = args[i]
		case strings.HasPrefix(arg, "--idempotency-key="):
			key = strings.TrimPrefix(arg, "--idempotency-key=")
			if key == "" {
				return "", nil, fmt.Errorf("--idempotency-key requires a value")
			}
		default:
			rest = append(rest, arg)
		}
	}
	return key, rest, nil
}

func validIdempotencyKey(key string) error {
	if key == "" || len(key) > maxIdempotencyKeyBytes || !utf8.ValidString(key) {
		return fmt.Errorf("--idempotency-key must be 1 to %d bytes of UTF-8", maxIdempotencyKeyBytes)
	}
	return nil
}

func askKeyRootFromEnv(getenv func(string) string) string {
	return stateroot.Legacy(getenv, "PEER_ASK_KEY_ROOT", "ask-keys", nil)
}

type askIdemVoice struct {
	Seat    string `json:"seat"`
	Persona string `json:"persona"`
	Model   string `json:"model"`
	Role    string `json:"role_sha256,omitempty"`
}

type askIdempotencyInput struct {
	Detach         bool           `json:"detach"`
	Request        string         `json:"request"`
	ReviewRange    string         `json:"review_range"`
	ContextSHA256  string         `json:"context_sha256"`
	AnswerFmtSHA   string         `json:"answer_format_sha256"`
	Attachments    []string       `json:"attachments"`
	Voices         []askIdemVoice `json:"voices"`
	ExternalVoices []string       `json:"external_voices"`
}

func askIdempotencyDigest(opts engage.AskOptions, launchers []driver.Launcher, target askTarget, reviewRange string, panelContext, panelFormat *panelInput, externalVoices []askExternalVoice) string {
	in := askIdempotencyInput{Detach: true, Request: opts.Request, ReviewRange: reviewRange}
	if panelContext != nil {
		in.ContextSHA256 = panelContext.SHA256
	}
	if panelFormat != nil {
		in.AnswerFmtSHA = panelFormat.SHA256
	}
	for _, a := range opts.Attachments {
		in.Attachments = append(in.Attachments, a.Metadata.Name+":"+a.Metadata.SHA256)
	}
	for i, voice := range target.Voices {
		seat, model := voice.Seat, voice.Model
		if i < len(launchers) {
			seat = string(launchers[i].Seat())
		}
		idem := askIdemVoice{Seat: seat, Persona: voice.Persona, Model: model}
		if voice.Role != nil {
			idem.Role = voice.Role.SHA256
		}
		in.Voices = append(in.Voices, idem)
	}
	for _, v := range externalVoices {
		in.ExternalVoices = append(in.ExternalVoices, v.Label+":"+v.SHA256)
	}
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type askKeyRecord struct {
	Version      int    `json:"version"`
	ArgsSHA256   string `json:"args_sha256"`
	ClaimantPID  int    `json:"claimant_pid"`
	EngagementID string `json:"engagement_id,omitempty"`
	Done         bool   `json:"done"`
	ExitCode     int    `json:"exit_code"`
	Stdout       []byte `json:"stdout,omitempty"`
}

type askKeyRefusal struct {
	Message      string
	EngagementID string
}

type askKeyOutcome struct {
	Replay  *askKeyRecord
	Refusal *askKeyRefusal
	Claim   *askKeyClaim
}

type askKeyClaim struct {
	path       string
	argsDigest string
}

func (c *askKeyClaim) RecordEngagementID(id string) {
	c.write(askKeyRecord{Version: 1, ArgsSHA256: c.argsDigest, ClaimantPID: os.Getpid(), EngagementID: id})
}

func (c *askKeyClaim) Admitted(engagementID string, exitCode int, stdout []byte) {
	c.write(askKeyRecord{Version: 1, ArgsSHA256: c.argsDigest, ClaimantPID: os.Getpid(), EngagementID: engagementID, Done: true, ExitCode: exitCode, Stdout: stdout})
}

func (c *askKeyClaim) Release() {
	_ = os.Remove(c.path)
}

func (c *askKeyClaim) write(rec askKeyRecord) {
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	nonce := make([]byte, 8)
	_, _ = rand.Read(nonce)
	tmp := c.path + ".tmp-" + hex.EncodeToString(nonce)
	if os.WriteFile(tmp, raw, 0o600) != nil {
		_ = os.Remove(tmp)
		return
	}
	if fsutil.RenameReplace(tmp, c.path) != nil {
		_ = os.Remove(tmp)
	}
}

const maxAskKeyTakeoverAttempts = 100

func claimAskKey(root, key, argsDigest string) (askKeyOutcome, error) {
	if err := stateroot.MkdirAll(root, 0o700); err != nil {
		return askKeyOutcome{}, err
	}
	sum := sha256.Sum256([]byte(key))
	path := filepath.Join(root, hex.EncodeToString(sum[:])+".json")
	for attempt := 0; attempt < maxAskKeyTakeoverAttempts; attempt++ {
		outcome, torn, err := tryClaimAskKey(path, argsDigest)
		if err != nil {
			return askKeyOutcome{}, err
		}
		if !torn {
			return outcome, nil
		}
	}
	return askKeyOutcome{}, fmt.Errorf("idempotency_key: too much contention claiming %s", key)
}

func tryClaimAskKey(path, argsDigest string) (outcome askKeyOutcome, torn bool, err error) {
	claim := askKeyRecord{Version: 1, ArgsSHA256: argsDigest, ClaimantPID: os.Getpid()}
	raw, _ := json.Marshal(claim)
	f, ferr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if ferr == nil {
		_, werr := f.Write(raw)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return askKeyOutcome{}, false, werr
		}
		return askKeyOutcome{Claim: &askKeyClaim{path: path, argsDigest: argsDigest}}, false, nil
	}
	if !errors.Is(ferr, os.ErrExist) {
		return askKeyOutcome{}, false, ferr
	}
	existing, rerr := fsutil.ReadFile(path)
	var rec askKeyRecord
	if rerr != nil || len(existing) == 0 || json.Unmarshal(existing, &rec) != nil {
		return askKeyOutcome{Refusal: &askKeyRefusal{Message: "a request with this idempotency_key was already admitted and its outcome is not recorded; check peer_status before retrying with a new key"}}, false, nil
	}
	if rec.ArgsSHA256 != argsDigest {
		return askKeyOutcome{Refusal: &askKeyRefusal{Message: "this idempotency_key was already used for a different request; use a new key for a new request"}}, false, nil
	}
	if rec.Done {
		return askKeyOutcome{Replay: &rec}, false, nil
	}
	if rec.EngagementID != "" {
		return askKeyOutcome{Refusal: &askKeyRefusal{
			Message:      "a request with this idempotency_key already started engagement " + rec.EngagementID + "; check peer_status or peer_result, or wait on it, before retrying with a new key",
			EngagementID: rec.EngagementID,
		}}, false, nil
	}
	if supervisor.DefaultPidProbe(rec.ClaimantPID) {
		return askKeyOutcome{Refusal: &askKeyRefusal{Message: "a request with this idempotency_key was already admitted and is still in flight; check peer_status before retrying with a new key"}}, false, nil
	}
	if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return askKeyOutcome{}, false, rerr
	}
	return askKeyOutcome{}, true, nil
}
