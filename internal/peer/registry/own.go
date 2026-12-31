package registry

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

// TrustCommand says that the jobs already saved in a project are the user's own.
const TrustCommand = "peer trust jobs"

const ownSuffix = ".own"

// ForeignRecordError refuses to act on a record that this user's peer didn't save on this computer. A project can arrive with records in it, and a record names folders, limits and commands.
type ForeignRecordError struct{ ID string }

func (e *ForeignRecordError) Error() string {
	return "peer didn't save this job on this computer, or an older peer did, so it can show the job but not act on it. If the jobs in this project are yours, run: " + TrustCommand
}

func ownPath(root, engagementID string) string {
	return filepath.Join(root, engagementID+ownSuffix)
}

var ownKeys sync.Map

// ownKey is a random key in the user's home. Its place doesn't follow XDG_CONFIG_HOME, because a desktop app and a terminal can disagree about that.
func ownKey(create bool) ([]byte, error) {
	seats, err := seatpaths.ConfigPath(func(name string) string {
		if name == "XDG_CONFIG_HOME" {
			return ""
		}
		return os.Getenv(name)
	}, nil)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(seats), "job-key")
	if key, ok := ownKeys.Load(path); ok {
		return key.([]byte), nil
	}
	key, err := readKey(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		key, err = newKey(path)
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, readOnly) {
		return tempKey(create, err)
	}
	if err != nil {
		return nil, err
	}
	ownKeys.Store(path, key)
	return key, nil
}

func tempKey(create bool, homeErr error) ([]byte, error) {
	dir, err := hidden.PrivateHomes()
	if err != nil {
		return nil, errors.Join(homeErr, err)
	}
	path := filepath.Join(dir, "peer-job-key")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		return newKey(path)
	}
	if err == nil && (!info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		err = fmt.Errorf("%s is not a private file", path)
	}
	if err != nil {
		return nil, errors.Join(homeErr, err)
	}
	return readKey(path)
}

func readKey(path string) ([]byte, error) {
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != sha256.Size {
		return nil, fmt.Errorf("%s is damaged; delete it, then run %s in each project whose jobs you want to go on with", path, TrustCommand)
	}
	return key, nil
}

func newKey(path string) ([]byte, error) {
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".job-key-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = temp.WriteString(hex.EncodeToString(key) + "\n")
	if err := errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return nil, err
	}
	if err := os.Link(temp.Name(), path); errors.Is(err, fs.ErrExist) {
		return readKey(path)
	} else if err != nil {
		return nil, err
	}
	return key, nil
}

const ownVersion = "1"

// ownFields holds each formula by version, because a changed one makes every saved job foreign: a released formula takes a new field only by name and only when set, a covered struct takes one only with omitempty, and any other change needs a new version beside the old.
var ownFields = map[string]func(string, *Row) map[string]any{"1": func(id string, row *Row) map[string]any {
	return map[string]any{
		"engagement_id": id, "verb": row.Verb, "seat": row.Seat, "created_at": row.CreatedAt, "brief": row.Brief, "attachments": row.Attachments, "source": row.Source,
		"workdir": row.Workdir, "project": row.Project, "base_commit": row.BaseCommit, "base_branch": row.BaseBranch,
		"parent_engagement_id": row.ParentEngagementID, "parent_kind": row.ParentKind, "voice_engagement_ids": row.VoiceEngagementIDs, "winner_engagement_id": row.WinnerEngagementID, "gate_source": row.GateSource,
		"ask_plan_grant": row.AskPlanGrant, "ask_plan_role": row.AskPlanRole, "admission": row.mcpAdmission, "caller_engagement_id": row.CallerEngagementID,
		"role": row.Role, "model_requested": row.ModelRequested, "effort_requested": row.EffortRequested, "read_limit": row.ReadLimit, "secrets_limit": row.SecretsLimit, "web_search": row.WebSearch, "net_sites": row.NetSites,
		"grant": row.Grant, "widest": row.Widest, "hire_reads": row.HireReads, "fence": row.Fence, "fence_basis": row.FenceBasis, "fence_request": row.FenceRequest, "post_run_fence_downgrade": row.PostRunFenceDowngrade,
		"continuation": row.Continuation, "bead_id": row.BeadID, "bead_actor": row.BeadActor, "ledger": row.Ledger,
	}
}}

func ownMark(key []byte, version, engagementID string, row *Row) (string, error) {
	fields := ownFields[version]
	if fields == nil {
		return "", fmt.Errorf("registry: unknown mark version %q", version)
	}
	set := map[string]any{}
	for name, value := range fields(engagementID, row) {
		if reflect.ValueOf(value).IsZero() {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return "", err
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var plain any
		if err := d.Decode(&plain); err != nil {
			return "", err
		}
		set[name] = plain
	}
	about, err := json.Marshal(set)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("peer job mark " + version + "\n"))
	mac.Write(about)
	return version + ":" + hex.EncodeToString(mac.Sum(nil)), nil
}

func markOwn(root, engagementID string, rows ...*Row) error {
	key, err := ownKey(true)
	if err != nil {
		return fmt.Errorf("registry: mark %s as this user's job: %w", engagementID, err)
	}
	var marks strings.Builder
	for _, row := range rows {
		mark, err := ownMark(key, ownVersion, engagementID, row)
		if err != nil {
			return err
		}
		marks.WriteString(mark + "\n")
	}
	return fsutil.WriteFile(ownPath(root, engagementID), []byte(marks.String()), 0o600)
}

// asLoaded is row as the next reader sees it: JSON drops the difference between an empty list and none.
func asLoaded(row *Row, data []byte) *Row {
	if loaded, err := DecodeStoredRowForReading(data); err == nil {
		return loaded
	}
	return row
}

// claim runs before the record is replaced. It keeps the old record's mark too, for a reader in between and for a peer killed in between.
func claim(root, engagementID string, row *Row) error {
	old, err := LoadForReading(root, engagementID)
	if err != nil {
		return markOwn(root, engagementID, row)
	}
	if old.foreign {
		return old.RefuseChange()
	}
	if isOwn(root, engagementID, row) {
		return nil
	}
	return markOwn(root, engagementID, row, old)
}

func isOwn(root, engagementID string, row *Row) bool {
	raw, err := fsutil.ReadFile(ownPath(root, engagementID))
	if err != nil {
		return false
	}
	key, err := ownKey(false)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(strings.Fields(string(raw)), func(saved string) bool {
		version, _, _ := strings.Cut(saved, ":")
		mark, err := ownMark(key, version, engagementID, row)
		return err == nil && hmac.Equal([]byte(saved), []byte(mark))
	})
}

// TrustAll marks every job saved in root as this user's own, except a newer peer's, whose mark covers what this one can't see. It calls accept, if there is one, with each job it marks or leaves out.
func TrustAll(root string, accept ...func(*Row)) (added int, err error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		id, isRow := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !isRow || !IsRowFileName(e.Name()) {
			continue
		}
		row, err := LoadForReading(root, id)
		if err != nil || !row.foreign {
			continue
		}
		for _, tell := range accept {
			tell(row)
		}
		if row.newerVersion != "" {
			continue
		}
		if err := markOwn(root, id, row); err != nil {
			return added, err
		}
		added++
	}
	return added, nil
}
