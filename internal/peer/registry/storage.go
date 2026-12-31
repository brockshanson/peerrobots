package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

const MaxStoredRowBytes = 1 << 20
const maxStoredJSONTokens = 65536

var storedEngagementID = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)

var ErrStorageInvalid = errors.New("storage_invalid")
var ErrStorageUnsupported = errors.New("storage_unsupported")
var ErrStorageImmutable = errors.New("storage_immutable")
var ErrStorageTooLarge = errors.New("storage_too_large")

type MCPExecution struct {
	RepositoryRoot string `json:"repository_root"`
	BaseRef        string `json:"base_ref"`
	BaseCommit     string `json:"base_commit"`
	ArchiveRoot    string `json:"archive_root"`
}
type MCPAdmission struct {
	Origin     string                    `json:"origin"`
	RowRole    string                    `json:"row_role"`
	VoiceIndex *int                      `json:"voice_index"`
	Grant      admissionrecord.PlanGrant `json:"grant"`
	Execution  MCPExecution              `json:"execution"`
}
type storageDiscriminator struct {
	Encoding string `json:"encoding"`
	Version  string `json:"version"`
}
type storedMCPRow struct {
	Version   storageDiscriminator `json:"engagement_schema_version"`
	Row       json.RawMessage      `json:"row"`
	Admission MCPAdmission         `json:"admission"`
}

func cloneAdmission(a MCPAdmission) MCPAdmission {
	a.Grant.Slots = append([]admissionrecord.Slot(nil), a.Grant.Slots...)
	if a.VoiceIndex != nil {
		n := *a.VoiceIndex
		a.VoiceIndex = &n
	}
	return a
}

// MCPAdmissionOf returns original custody, never a launch permit. Deep copies
// prevent external mutation of the storage identity through slice aliases.
func MCPAdmissionOf(row *Row) (MCPAdmission, bool) {
	if row == nil || row.mcpAdmission == nil {
		return MCPAdmission{}, false
	}
	return cloneAdmission(*row.mcpAdmission), true
}
func WithMCPAdmission(row *Row, a MCPAdmission) (*Row, error) {
	if row == nil {
		return nil, ErrStorageInvalid
	}
	next := *row
	a = cloneAdmission(a)
	if row.mcpAdmission != nil && !reflect.DeepEqual(*row.mcpAdmission, a) {
		return nil, ErrStorageImmutable
	}
	next.mcpAdmission = &a
	if _, err := EncodeStoredRow(&next); err != nil {
		return nil, err
	}
	return &next, nil
}

// DecodeStoredRow consumes already acquired bytes. Secure reader containment and
// aggregate/cancellation bounds remain at the caller; this function opens nothing.
func DecodeStoredRow(data []byte) (*Row, error) {
	row, err := DecodeStoredRowForReading(data)
	if err != nil {
		return nil, err
	}
	if err := row.RefuseChange(); err != nil {
		return nil, err
	}
	return row, nil
}

// DecodeStoredRowForReading also accepts a row that a later peer saved, and
// leaves out what this version doesn't know. Never act on such a row: a limit
// it was held to may be among the parts left out. The record of what admitted
// the job is never trimmed: an unknown part there makes the row invalid.
func DecodeStoredRowForReading(data []byte) (*Row, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil || strictStoredJSON(data) != nil {
		return nil, ErrStorageInvalid
	}
	known, newer, err := knownPart(data)
	if err != nil {
		return nil, err
	}
	row, err := decodeKnownRow(known)
	if err != nil {
		return nil, err
	}
	if newer != "" {
		row.EngagementSchemaVersion, row.newerVersion = newer, newer
	}
	return row, nil
}

func decodeKnownRow(data []byte) (*Row, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	marker := bytes.TrimSpace(fields["engagement_schema_version"])
	isEnvelope := len(marker) > 0 && marker[0] == '{'
	if isEnvelope && len(data) > MaxStoredRowBytes {
		return nil, ErrStorageTooLarge
	}
	if !isEnvelope {
		// Reserved envelope fields cannot be laundered through permissive legacy
		// decoding. An ordinary plain row keeps its usual typed semantics.
		for _, k := range []string{"row", "admission", "encoding"} {
			if _, ok := fields[k]; ok {
				return nil, ErrStorageInvalid
			}
		}
		// New ask-plan custody is exact-key JSON. Select it before Go's
		// case-insensitive struct decoder can turn an unknown marker into authority.
		askBound := false
		for key := range fields {
			for _, reserved := range []string{"ask_plan_grant", "ask_plan_role", "parent_kind"} {
				if strings.EqualFold(key, reserved) {
					if key != reserved {
						return nil, ErrStorageInvalid
					}
					askBound = true
				}
			}
		}
		if askBound && exactAskRowKeys(data, reflect.TypeOf(Row{})) != nil {
			return nil, ErrStorageInvalid
		}
		var row Row
		if json.Unmarshal(data, &row) != nil {
			return nil, ErrStorageInvalid
		}
		if raw := fields["ask_plan_grant"]; raw != nil {
			g, e := admissionrecord.Decode(raw)
			if e != nil {
				return nil, ErrStorageInvalid
			}
			row.AskPlanGrant = &g
		}
		if validateAskPlanBinding(&row) != nil {
			return nil, ErrStorageInvalid
		}
		return &row, nil
	}
	var discriminator storageDiscriminator
	if json.Unmarshal(marker, &discriminator) != nil {
		return nil, ErrStorageInvalid
	}
	if discriminator.Encoding != "peer.mcp-admitted-row.v1" || discriminator.Version != "1.0.0" {
		return nil, ErrStorageUnsupported
	}
	if validateStorageSchema(data) != nil {
		return nil, ErrStorageInvalid
	}
	var stored storedMCPRow
	if json.Unmarshal(data, &stored) != nil {
		return nil, ErrStorageInvalid
	}
	var rawAdmission map[string]json.RawMessage
	if json.Unmarshal(fields["admission"], &rawAdmission) != nil {
		return nil, ErrStorageInvalid
	}
	grant, err := admissionrecord.Decode(rawAdmission["grant"])
	if err != nil {
		return nil, ErrStorageInvalid
	}
	stored.Admission.Grant = grant
	var row Row
	if json.Unmarshal(stored.Row, &row) != nil {
		return nil, ErrStorageInvalid
	}
	row.mcpAdmission = &stored.Admission
	var inner map[string]json.RawMessage
	_ = json.Unmarshal(stored.Row, &inner)
	// These are canonical optional fields not yet carried by Row's outward
	// projection. Retain their original structured values on every MCP write.
	row.mcpExtras = map[string]json.RawMessage{}
	for _, k := range []string{"promoted_from", "usage_cumulative"} {
		if v, ok := inner[k]; ok {
			row.mcpExtras[k] = append(json.RawMessage(nil), v...)
		}
	}
	if validateMCPBinding(&row) != nil {
		return nil, ErrStorageInvalid
	}
	return &row, nil
}
func EncodeStoredRow(row *Row) ([]byte, error) {
	if row == nil {
		return nil, ErrStorageInvalid
	}
	if err := row.RefuseChange(); err != nil {
		return nil, err
	}
	if validateAskPlanBinding(row) != nil {
		return nil, ErrStorageInvalid
	}
	if row.mcpAdmission != nil && !validMCPStrings(reflect.ValueOf(row), 0) {
		return nil, ErrStorageInvalid
	}
	data, err := json.MarshalIndent(row, "", "  ")
	if err != nil {
		return nil, ErrStorageInvalid
	}
	if row.mcpAdmission == nil {
		return append(data, '\n'), nil
	}
	if validateMCPBinding(row) != nil {
		return nil, ErrStorageInvalid
	}
	if len(row.mcpExtras) > 0 {
		var m map[string]json.RawMessage
		if json.Unmarshal(data, &m) != nil {
			return nil, ErrStorageInvalid
		}
		for k, v := range row.mcpExtras {
			if k != "promoted_from" && k != "usage_cumulative" {
				return nil, ErrStorageInvalid
			}
			m[k] = v
		}
		data, err = json.Marshal(m)
		if err != nil {
			return nil, ErrStorageInvalid
		}
	}
	stored := storedMCPRow{storageDiscriminator{"peer.mcp-admitted-row.v1", "1.0.0"}, data, cloneAdmission(*row.mcpAdmission)}
	out, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return nil, ErrStorageInvalid
	}
	out = append(out, '\n')
	if len(out) > MaxStoredRowBytes {
		return nil, ErrStorageTooLarge
	}
	if strictStoredJSON(out) != nil || validateStorageSchema(out) != nil {
		return nil, ErrStorageInvalid
	}
	return out, nil
}
func validateMCPBinding(row *Row) error {
	a := row.mcpAdmission
	if a == nil || a.Origin != "mcp_hire" || admissionrecord.Validate(a.Grant) != nil {
		return ErrStorageInvalid
	}
	if row.BaseCommit != "" && row.BaseCommit != a.Execution.BaseCommit {
		return ErrStorageInvalid
	}
	for _, value := range []string{a.Execution.RepositoryRoot, a.Execution.BaseRef, a.Execution.ArchiveRoot} {
		if len(value) == 0 || len(value) > 4096 || !utf8.ValidString(value) {
			return ErrStorageInvalid
		}
		for _, c := range value {
			if c < 32 || c == 127 {
				return ErrStorageInvalid
			}
		}
	}
	at, err := time.Parse(time.RFC3339, row.CreatedAt)
	if err != nil || at.UTC().Truncate(time.Second).Format(time.RFC3339) != row.CreatedAt {
		return ErrStorageInvalid
	}
	grantAt, _ := time.Parse(time.RFC3339, a.Grant.AdmittedAt)
	if at.Before(grantAt) || row.Verb != "hire" {
		return ErrStorageInvalid
	}
	if !storedEngagementID.MatchString(a.Grant.PlanID) {
		return ErrStorageInvalid
	}
	for _, slot := range a.Grant.Slots {
		if slot.Role != "judge" && !storedEngagementID.MatchString(slot.ID) {
			return ErrStorageInvalid
		}
	}
	slots := a.Grant.Slots
	n := len(slots)
	if n > 1 {
		n--
	}
	if a.RowRole == "parent" {
		if n < 2 || a.VoiceIndex != nil || row.EngagementID != a.Grant.PlanID || row.Voices != n || len(row.VoiceEngagementIDs) != n || row.ParentEngagementID != nil || row.Workdir != nil {
			return ErrStorageInvalid
		}
		for i := 0; i < n; i++ {
			if row.VoiceEngagementIDs[i] != slots[i].ID {
				return ErrStorageInvalid
			}
		}
	} else if a.RowRole == "voice" {
		if a.VoiceIndex == nil || *a.VoiceIndex < 0 || *a.VoiceIndex >= n || row.EngagementID != slots[*a.VoiceIndex].ID {
			return ErrStorageInvalid
		}
		if n == 1 {
			if row.ParentEngagementID != nil {
				return ErrStorageInvalid
			}
		} else if row.ParentEngagementID == nil || *row.ParentEngagementID != a.Grant.PlanID {
			return ErrStorageInvalid
		}
	} else {
		return ErrStorageInvalid
	}
	return nil
}
func sameStorageAdmission(before, after *Row) bool {
	return (before.AskPlanGrant == nil || sameAskExecution(before, after)) && reflect.DeepEqual(before.AskPlanGrant, after.AskPlanGrant) && before.AskPlanRole == after.AskPlanRole && before.ParentKind == after.ParentKind && reflect.DeepEqual(before.mcpAdmission, after.mcpAdmission) && reflect.DeepEqual(before.mcpExtras, after.mcpExtras)
}
func strictStoredJSON(data []byte) error {
	if !utf8.Valid(data) || !validSurrogates(data) {
		return ErrStorageInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	tokens := 0
	var walk func(int) error
	walk = func(depth int) error {
		tokens++
		if depth > 64 || tokens > maxStoredJSONTokens {
			return ErrStorageInvalid
		}
		t, e := d.Token()
		if e != nil {
			return ErrStorageInvalid
		}
		if q, ok := t.(json.Delim); ok {
			switch q {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					k, e := d.Token()
					tokens++
					if e != nil {
						return ErrStorageInvalid
					}
					s, ok := k.(string)
					if !ok || seen[s] {
						return ErrStorageInvalid
					}
					seen[s] = true
					if walk(depth+1) != nil {
						return ErrStorageInvalid
					}
				}
				t, e = d.Token()
				tokens++
				if e != nil || tokens > maxStoredJSONTokens || t != json.Delim('}') {
					return ErrStorageInvalid
				}
			case '[':
				for d.More() {
					if walk(depth+1) != nil {
						return ErrStorageInvalid
					}
				}
				t, e = d.Token()
				tokens++
				if e != nil || tokens > maxStoredJSONTokens || t != json.Delim(']') {
					return ErrStorageInvalid
				}
			default:
				return ErrStorageInvalid
			}
		}
		return nil
	}
	if walk(0) != nil {
		return ErrStorageInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrStorageInvalid
	}
	return nil
}

// encoding/json replaces malformed UTF-16 escapes. Reject them before decoding
// so identity or provenance cannot be changed by a lossy replacement character.
func validSurrogates(b []byte) bool {
	in := false
	for i := 0; i < len(b); i++ {
		if b[i] == '"' {
			in = !in
			continue
		}
		if !in || b[i] != '\\' {
			continue
		}
		i++
		if i >= len(b) {
			return false
		}
		if b[i] != 'u' {
			continue
		}
		if i+4 >= len(b) {
			return false
		}
		v, e := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
		if e != nil {
			return false
		}
		i += 4
		if v >= 0xdc00 && v <= 0xdfff {
			return false
		}
		if v >= 0xd800 && v <= 0xdbff {
			if i+6 >= len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
				return false
			}
			w, e := strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
			if e != nil || w < 0xdc00 || w > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return !in
}

func plainUnknownFields(data []byte) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil {
		return true
	}
	t := reflect.TypeOf(Row{})
	known := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		tag := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" {
			known[tag] = true
		}
	}
	for k := range m {
		if !known[k] {
			return true
		}
	}
	return false
}

func cloneStorageIdentity(row *Row) *Row {
	copy := *row
	if row.AskPlanGrant != nil {
		data, _ := json.Marshal(row)
		_ = json.Unmarshal(data, &copy)
	}
	if row.AskPlanGrant != nil {
		g := *row.AskPlanGrant
		g.Slots = append([]admissionrecord.Slot(nil), g.Slots...)
		copy.AskPlanGrant = &g
	}
	if row.mcpAdmission != nil {
		a := cloneAdmission(*row.mcpAdmission)
		copy.mcpAdmission = &a
	}
	if row.mcpExtras != nil {
		copy.mcpExtras = map[string]json.RawMessage{}
		for k, v := range row.mcpExtras {
			copy.mcpExtras[k] = append(json.RawMessage(nil), v...)
		}
	}
	return &copy
}

// Called only under the shared existing per-ID lock. The kind and immutable
// grant are checked in the same critical section as the replacing write.
func checkStoredReplacement(root, engagementID string, next *Row) error {
	if next.mcpAdmission != nil && next.EngagementID != engagementID {
		return ErrStorageImmutable
	}
	data, err := fsutil.ReadFile(rowPath(root, engagementID))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	old, err := DecodeStoredRow(data)
	if err != nil {
		return err
	}
	if old.AskPlanGrant != nil && !sameStorageAdmission(old, next) {
		return ErrStorageImmutable
	}
	if old.AskPlanGrant == nil && next.AskPlanGrant != nil {
		return ErrStorageImmutable
	}
	if old.mcpAdmission != nil && (old.EngagementID != engagementID || !sameStorageAdmission(old, next)) {
		return ErrStorageImmutable
	}
	if old.mcpAdmission == nil && next.mcpAdmission != nil {
		return ErrStorageImmutable
	}
	if old.mcpAdmission == nil && plainUnknownFields(data) {
		return ErrStorageImmutable
	}
	return nil
}

// Reject lossy string conversion before encoding/json can replace malformed
// UTF-8 in a server-created MCP row. Legacy encoding remains unchanged.
func validMCPStrings(v reflect.Value, depth int) bool {
	if depth > 64 {
		return false
	}
	if !v.IsValid() {
		return true
	}
	if v.Type() == reflect.TypeOf(json.RawMessage{}) && v.CanInterface() {
		raw := v.Interface().(json.RawMessage)
		return utf8.Valid(raw) && validSurrogates(raw)
	}
	switch v.Kind() {
	case reflect.String:
		return utf8.ValidString(v.String())
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			return true
		}
		return validMCPStrings(v.Elem(), depth+1)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !validMCPStrings(v.Field(i), depth+1) {
				return false
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			if !validMCPStrings(k, depth+1) || !validMCPStrings(v.MapIndex(k), depth+1) {
				return false
			}
		}
	case reflect.Array, reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			if !validMCPStrings(v.Index(i), depth+1) {
				return false
			}
		}
	}
	return true
}

func validateAskPlanBinding(row *Row) error {
	g := row.AskPlanGrant
	if g == nil {
		if row.AskPlanRole != "" || row.ParentKind == "ask" {
			return ErrStorageInvalid
		}
		return nil
	}
	if row.mcpAdmission != nil || g.Kind != admissionrecord.KindAskPlan || admissionrecord.Validate(*g) != nil || row.Verb != "ask" {
		return ErrStorageInvalid
	}
	at, e := time.Parse(time.RFC3339, row.CreatedAt)
	ga, _ := time.Parse(time.RFC3339, g.AdmittedAt)
	if e != nil || at.UTC().Truncate(time.Second).Format(time.RFC3339) != row.CreatedAt || at.Before(ga) {
		return ErrStorageInvalid
	}
	if row.AskPlanRole == "parent" {
		if row.ParentKind != "ask" || row.EngagementID != g.PlanID || row.ParentEngagementID != nil || row.Workdir != nil || row.FenceBasis != "no_invocation" || len(row.VoiceEngagementIDs) != len(g.Slots) {
			return ErrStorageInvalid
		}
		for i, s := range g.Slots {
			if row.VoiceEngagementIDs[i] != s.ID {
				return ErrStorageInvalid
			}
		}
		return nil
	}
	if row.ParentKind != "" || row.ParentEngagementID == nil || *row.ParentEngagementID != g.PlanID {
		return ErrStorageInvalid
	}
	for _, s := range g.Slots {
		if s.ID == row.EngagementID && s.Role == row.AskPlanRole {
			return nil
		}
	}
	return ErrStorageInvalid
}

func sameAskExecution(a, b *Row) bool {
	return a.EngagementID == b.EngagementID && a.Verb == b.Verb && a.Seat == b.Seat && a.ModelRequested == b.ModelRequested && a.EffortRequested == b.EffortRequested && a.DriverTier == b.DriverTier && a.Tenure == b.Tenure && a.Integration == b.Integration && a.CreatedAt == b.CreatedAt && a.Brief == b.Brief && reflect.DeepEqual(a.FenceRequest, b.FenceRequest) && reflect.DeepEqual(a.Workdir, b.Workdir) && reflect.DeepEqual(a.Attachments, b.Attachments) && reflect.DeepEqual(a.ParentEngagementID, b.ParentEngagementID) && reflect.DeepEqual(a.VoiceEngagementIDs, b.VoiceEngagementIDs) && a.Voices == b.Voices && reflect.DeepEqual(a.Role, b.Role) && a.ReadLimit == b.ReadLimit && a.SecretsLimit == b.SecretsLimit && reflect.DeepEqual(a.Project, b.Project) && a.WebSearch == b.WebSearch && slices.Equal(a.NetSites, b.NetSites) && a.CallerEngagementID == b.CallerEngagementID && reflect.DeepEqual(a.Grant, b.Grant)
}

func exactAskRowKeys(raw json.RawMessage, typ reflect.Type) error {
	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return ErrStorageInvalid
		}
		known := jsonFields(typ)
		for key, value := range fields {
			child, ok := known[key]
			if !ok || exactAskRowKeys(value, child) != nil {
				return ErrStorageInvalid
			}
		}
	case reflect.Slice, reflect.Array:
		if typ.Elem().Kind() == reflect.Uint8 {
			return nil
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return ErrStorageInvalid
		}
		for _, item := range items {
			if exactAskRowKeys(item, typ.Elem()) != nil {
				return ErrStorageInvalid
			}
		}
	case reflect.Map:
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return ErrStorageInvalid
		}
		for _, value := range fields {
			if exactAskRowKeys(value, typ.Elem()) != nil {
				return ErrStorageInvalid
			}
		}
	}
	return nil
}
