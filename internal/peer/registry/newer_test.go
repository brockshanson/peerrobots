package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func rewriteRecord(t *testing.T, data []byte, change func(record, row map[string]any)) []byte {
	t.Helper()
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	row := record
	if inner, ok := record["row"].(map[string]any); ok {
		row = inner
	}
	change(record, row)
	out, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func laterRecord(record, row map[string]any) {
	row["engagement_schema_version"] = "3.99.0"
	row["later_field"] = map[string]any{"turn": 1}
	row["brief"].(map[string]any)["later_field"] = true
}

func askPlanRecord(t *testing.T) []byte {
	t.Helper()
	at := "2026-12-27T00:00:00Z"
	grant := admissionrecord.PlanGrant{GrantVersion: 2, Kind: admissionrecord.KindAskPlan, PlanID: "eng_parent", RequestSHA256: strings.Repeat("a", 64), AdmittedAt: at, Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountAfter: 1, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 1, Slots: []admissionrecord.Slot{{ID: "eng_one", Role: "ask_0"}}}
	data, err := EncodeStoredRow(&Row{EngagementSchemaVersion: SchemaVersion, EngagementID: "eng_parent", Verb: "ask", CreatedAt: at, ParentKind: "ask", AskPlanGrant: &grant, AskPlanRole: "parent", FenceBasis: fence.BasisNoInvocation, VoiceEngagementIDs: []string{"eng_one"}})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestNewerRowsAreReadButNeverWritten(t *testing.T) {
	records := map[string][]byte{"ask plan": askPlanRecord(t)}
	for _, name := range []string{"valid-single.json", "valid-parent-two.json", "valid-voice-two-0.json", "valid-cli-plain.json"} {
		records[name] = fixtureBytes(t, name)
	}
	for name, data := range records {
		t.Run(name, func(t *testing.T) {
			want, err := DecodeStoredRow(data)
			if err != nil {
				t.Fatal(err)
			}
			newer := rewriteRecord(t, data, laterRecord)
			var refused *NewerRecordError
			if row, err := DecodeStoredRow(newer); row != nil || !errors.As(err, &refused) || refused.Version != "3.99.0" {
				t.Fatalf("a changing reader got %v, %v", row, err)
			}
			row, err := DecodeStoredRowForReading(newer)
			if err != nil {
				t.Fatal(err)
			}
			if row.EngagementSchemaVersion != "3.99.0" || row.EngagementID != want.EngagementID || row.State != want.State || row.Brief != want.Brief {
				t.Errorf("read %+v, want %+v", row, want)
			}
			if _, err := EncodeStoredRow(row); !errors.As(err, &refused) {
				t.Errorf("encoded a newer row: %v", err)
			}

			root, id := t.TempDir(), want.EngagementID
			if err := os.WriteFile(rowPath(root, id), newer, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root, id); !errors.As(err, &refused) {
				t.Errorf("Load: %v", err)
			}
			if _, err := LoadForReading(root, id); err != nil {
				t.Errorf("LoadForReading: %v", err)
			}
			if _, err := Update(root, id, func(r *Row) error { r.State = StateError; return nil }); !errors.As(err, &refused) {
				t.Errorf("Update: %v", err)
			}
			if err := Save(root, want); !errors.As(err, &refused) {
				t.Errorf("Save over a newer row: %v", err)
			}
			if got, err := os.ReadFile(rowPath(root, id)); err != nil || !bytes.Equal(got, newer) {
				t.Errorf("newer row changed: %v %s", err, got)
			}
		})
	}
}

func TestNewerRowsKeepTheChecksOnTheirAdmission(t *testing.T) {
	rename := func(m map[string]any, from, to string) { m[to] = m[from]; delete(m, from) }
	for name, change := range map[string]func(record, row map[string]any){
		"unknown grant field":  func(_, row map[string]any) { row["ask_plan_grant"].(map[string]any)["later_field"] = true },
		"renamed grant":        func(_, row map[string]any) { rename(row, "ask_plan_grant", "Ask_Plan_Grant") },
		"renamed role":         func(_, row map[string]any) { rename(row, "ask_plan_role", "ASK_PLAN_ROLE") },
		"another panel's seat": func(_, row map[string]any) { row["voice_engagement_ids"] = []any{"eng_two"} },
		"admission field":      func(_, row map[string]any) { row["admission"] = map[string]any{} },
		"wrong type":           func(_, row map[string]any) { row["turns"] = "one" },
	} {
		t.Run(name, func(t *testing.T) {
			data := rewriteRecord(t, askPlanRecord(t), func(record, row map[string]any) { laterRecord(record, row); change(record, row) })
			if row, err := DecodeStoredRowForReading(data); err == nil {
				t.Fatalf("accepted %+v", row)
			}
		})
	}
	mcp := fixtureBytes(t, "valid-single.json")
	for name, change := range map[string]func(record, row map[string]any){
		"unknown admission field": func(record, _ map[string]any) { record["admission"].(map[string]any)["later_field"] = true },
		"unknown outer field":     func(record, _ map[string]any) { record["later_field"] = true },
		"invalid state":           func(_, row map[string]any) { row["state"] = "paused" },
	} {
		t.Run(name, func(t *testing.T) {
			data := rewriteRecord(t, mcp, func(record, row map[string]any) { laterRecord(record, row); change(record, row) })
			if row, err := DecodeStoredRowForReading(data); err == nil {
				t.Fatalf("accepted %+v", row)
			}
		})
	}
}

func TestUnknownFieldsNeedANewerVersion(t *testing.T) {
	for _, version := range []string{SchemaVersion, "3.9.0", "4.0.0", "later", ""} {
		data := rewriteRecord(t, askPlanRecord(t), func(record, row map[string]any) {
			laterRecord(record, row)
			row["engagement_schema_version"] = version
		})
		if row, err := DecodeStoredRowForReading(data); err == nil {
			t.Errorf("version %q: accepted %+v", version, row)
		}
	}
}
