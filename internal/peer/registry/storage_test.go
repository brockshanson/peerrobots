package registry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func fixtureBytes(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile(filepath.Join("testdata", "mcp_storage", name))
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func fixtureRow(t *testing.T, name string) *Row {
	t.Helper()
	r, e := DecodeStoredRow(fixtureBytes(t, name))
	if e != nil {
		t.Fatal(name, e)
	}
	return r
}
func TestStoredFixtureContract(t *testing.T) {
	var index []struct {
		File  string `json:"file"`
		Layer string `json:"layer"`
	}
	if json.Unmarshal(fixtureBytes(t, "index.json"), &index) != nil {
		t.Fatal("index")
	}
	for _, item := range index {
		t.Run(item.File, func(t *testing.T) {
			r, e := DecodeStoredRow(fixtureBytes(t, item.File))
			valid := item.Layer == "valid" || item.Layer == "legacy"
			if valid && (e != nil || r == nil) {
				t.Fatal(e)
			}
			if !valid && (e == nil || r != nil) {
				t.Fatal("invalid returned row", e)
			}
		})
	}
}
func TestStoredPlainExactBytesAndMinimalCompatibility(t *testing.T) {
	b := fixtureBytes(t, "valid-cli-plain.json")
	r, e := DecodeStoredRow(b)
	if e != nil {
		t.Fatal(e)
	}
	out, e := EncodeStoredRow(r)
	if e != nil || !bytes.Equal(b, out) {
		t.Fatal("plain bytes changed", e, string(out))
	}
	r, e = DecodeStoredRow([]byte(`{"engagement_id":"eng_minimal","name":"historical"}`))
	if e != nil || r.Name != "historical" {
		t.Fatal(r, e)
	}
	if _, e = DecodeStoredRow([]byte("{not json")); e == nil {
		t.Fatal("malformed succeeded")
	}
}
func TestStoredWritersPreserveGrantAndRejectDowngrade(t *testing.T) {
	for _, name := range []string{"valid-single.json", "valid-parent-two.json", "valid-voice-two-0.json"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			r := fixtureRow(t, name)
			if r.ParentEngagementID != nil {
				p := fixtureRow(t, "valid-parent-two.json")
				if e := Create(root, p); e != nil {
					t.Fatal(e)
				}
			}
			if e := Create(root, r); e != nil {
				t.Fatal(e)
			}
			before, _ := MCPAdmissionOf(r)
			if _, e := Update(root, r.EngagementID, func(x *Row) error { x.Name = "renamed"; return nil }); e != nil {
				t.Fatal(e)
			}
			got, e := Load(root, r.EngagementID)
			if e != nil {
				t.Fatal(e)
			}
			after, _ := MCPAdmissionOf(got)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("lost grant")
			}
			if e := Save(root, got); e != nil {
				t.Fatal(e)
			}
			path := rowPath(root, r.EngagementID)
			original, _ := os.ReadFile(path)
			plain := *got
			plain.mcpAdmission = nil
			plain.mcpExtras = nil
			if e := Save(root, &plain); e != ErrStorageImmutable {
				t.Fatal("downgrade", e)
			}
			if _, e := Update(root, r.EngagementID, func(x *Row) error { x.mcpAdmission.Grant.Mode = "off"; return nil }); e != ErrStorageImmutable {
				t.Fatal("grant change", e)
			}
			current, _ := os.ReadFile(path)
			if !bytes.Equal(original, current) {
				t.Fatal("failed write changed row")
			}
			a, _ := MCPAdmissionOf(got)
			a.Grant.Slots[0].ID = "eng_forged"
			again, _ := MCPAdmissionOf(got)
			if again.Grant.Slots[0].ID == "eng_forged" {
				t.Fatal("alias")
			}
			outward, _ := json.Marshal(got)
			if bytes.Contains(outward, []byte("grant_version")) || bytes.Contains(outward, []byte("repository_root")) {
				t.Fatal("private provenance leaked")
			}
		})
	}
}
func TestStoredCanonicalExtrasRoundtrip(t *testing.T) {
	r := fixtureRow(t, "valid-single.json")
	r.State = StateIdle
	r.Turns = 1
	r.mcpExtras = map[string]json.RawMessage{"promoted_from": json.RawMessage(`{"verb":"ask","at":"2026-10-17T07:01:00Z"}`), "usage_cumulative": json.RawMessage(`{"availability":"unreported","input":null,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"billing":{"mode":"unknown","evidence":"none","observed":""},"charged_micros":null,"list_equivalent_micros":null,"list_basis":null}`)}
	b, e := EncodeStoredRow(r)
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	if e = Create(root, r); e != nil {
		t.Fatal(e)
	}
	if _, e = Update(root, r.EngagementID, func(x *Row) error { x.Name = "extra-preserved"; return nil }); e != nil {
		t.Fatal(e)
	}
	got, e := Load(root, r.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	for key, original := range r.mcpExtras {
		var before, after interface{}
		if json.Unmarshal(original, &before) != nil || json.Unmarshal(got.mcpExtras[key], &after) != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("structured canonical extra lost", key, string(b))
		}
	}
	if e = Save(root, got); e != nil {
		t.Fatal(e)
	}
}
func TestStoredSaveCreateAndTwentyWriters(t *testing.T) {
	root := t.TempDir()
	r := minimalRow("eng_new_save", StateIdle, nil)
	if e := Save(root, r); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- Save(root, minimalRow("eng_new_save", StateIdle, nil)) }()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	if _, e := Load(root, r.EngagementID); e != nil {
		t.Fatal(e)
	}
}
func TestStoredUnsupportedVocabularyAndReferences(t *testing.T) {
	docs := storageDocuments
	for _, s := range []map[string]interface{}{{"contains": map[string]interface{}{}}, {"$ref": "https://untrusted.invalid/schema"}, {"$ref": "#/$defs/missing"}, {"format": "unrecognized"}} {
		if checkStorageVocabulary(s, docs, "https://peerrobots/schemas/mcp-admitted-row.v1.json") == nil {
			t.Fatal("unsupported accepted", s)
		}
	}
}

func TestStoredDifferentialAjv(t *testing.T) {
	var cases []struct {
		Name         string          `json:"name"`
		Data         json.RawMessage `json:"data"`
		Document     string          `json:"document"`
		Pointer      string          `json:"pointer"`
		Codec        bool            `json:"codec"`
		SchemaAccept bool            `json:"schema_accept"`
		CodecAccept  bool            `json:"codec_accept"`
	}
	if json.Unmarshal(fixtureBytes(t, "differential-cases.json"), &cases) != nil {
		t.Fatal("cases")
	}
	results := []map[string]interface{}{}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			doc := "https://peerrobots/schemas/" + c.Document
			var schema interface{} = storageDocuments[doc]
			if c.Pointer != "" {
				for _, part := range strings.Split(strings.TrimPrefix(c.Pointer, "/"), "/") {
					if m, ok := schema.(map[string]interface{}); ok {
						schema = m[part]
					} else if a, ok := schema.([]interface{}); ok {
						i, e := strconv.Atoi(part)
						if e != nil || i >= len(a) {
							t.Fatal("pointer")
						}
						schema = a[i]
					} else {
						t.Fatal("pointer")
					}
				}
			}
			var v interface{}
			d := json.NewDecoder(bytes.NewReader(c.Data))
			d.UseNumber()
			if d.Decode(&v) != nil {
				t.Fatal("data")
			}
			_, err := checkStoredSchema(schema.(map[string]interface{}), v, doc, 0)
			accepted := err == nil
			if accepted != c.SchemaAccept {
				t.Errorf("pinned schema disagrees with independent Ajv: Go=%v Ajv=%v", accepted, c.SchemaAccept)
			}
			result := map[string]interface{}{"name": c.Name, "schema_go": accepted, "schema_ajv": c.SchemaAccept, "codec_case": c.Codec}
			if c.Codec {
				_, e := DecodeStoredRow(c.Data)
				result["codec_go"] = e == nil
				result["codec_expected"] = c.CodecAccept
				if (e == nil) != c.CodecAccept {
					t.Errorf("codec mismatch got=%v expected=%v err=%v", e == nil, c.CodecAccept, e)
				}
			}
			results = append(results, result)
		})
	}
	if path := os.Getenv("PEER_CODEC_DIFFERENTIAL_OUTPUT"); path != "" {
		b, _ := json.MarshalIndent(results, "", "  ")
		if e := os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

func TestStoredUpdatePinsReplacementPath(t *testing.T) {
	root := t.TempDir()
	id := "eng_pinned_path"
	r := minimalRow(id, StateIdle, nil)
	if e := Create(root, r); e != nil {
		t.Fatal(e)
	}
	path := rowPath(root, id)
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]interface{}
	_ = json.Unmarshal(b, &fields)
	fields["future_field"] = "must survive"
	b, _ = json.Marshal(fields)
	if os.WriteFile(path, b, 0600) != nil {
		t.Fatal("write")
	}
	_, e = Update(root, id, func(row *Row) error { row.EngagementID = "eng_missing_replacement"; return nil })
	if e != ErrStorageImmutable {
		t.Fatal("replacement path escaped original provenance check", e)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(b, after) {
		t.Fatal("original record erased")
	}
}

func TestStoredRawBudgetsAndLexicalIntegerPolicy(t *testing.T) {
	b := append([]byte(`{"padding":[`), bytes.Repeat([]byte(`"x",`), 66000)...)
	b = append(b, []byte(`"end"]}`)...)
	if strictStoredJSON(b) == nil {
		t.Fatal("token budget ignored")
	}
	if _, e := DecodeStoredRow(fixtureBytes(t, "exponent-integer.json")); e == nil {
		t.Fatal("schema-valid numeric value bypassed lexical integer policy")
	}
	r := fixtureRow(t, "valid-single.json")
	r.Brief.Path = string([]byte{255})
	if _, e := EncodeStoredRow(r); e == nil {
		t.Fatal("lossy UTF8 conversion")
	}
}

func TestStoredKnownLegacyTypeBoundary(t *testing.T) {
	type oldRow struct {
		Version string `json:"engagement_schema_version"`
		ID      string `json:"engagement_id"`
	}
	plain := fixtureBytes(t, "valid-cli-plain.json")
	var old oldRow
	if json.Unmarshal(plain, &old) != nil {
		t.Fatal("plain old positive")
	}
	r := fixtureRow(t, "valid-single.json")
	b, e := EncodeStoredRow(r)
	if e != nil {
		t.Fatal(e)
	}
	if json.Unmarshal(b, &old) == nil {
		t.Fatal("known old string discriminator accepted new MCP encoding")
	}
}
func TestStoredAttachmentRejectsBadGrant(t *testing.T) {
	r := fixtureRow(t, "valid-single.json")
	a, _ := MCPAdmissionOf(r)
	r.mcpAdmission = nil
	a.Grant.CountAfter++
	if _, e := WithMCPAdmission(r, a); e == nil {
		t.Fatal("invalid grant attached")
	}
	r = fixtureRow(t, "valid-single.json")
	a, _ = MCPAdmissionOf(r)
	r.mcpAdmission = nil
	next, e := WithMCPAdmission(r, a)
	if e != nil {
		t.Fatal(e)
	}
	a.Grant.Slots[0].ID = "eng_alias"
	if got, _ := MCPAdmissionOf(next); got.Grant.Slots[0].ID == "eng_alias" {
		t.Fatal("constructor alias")
	}
}

func TestStoredLegacyOversizeCompatibility(t *testing.T) {
	r := minimalRow("eng_large_plain", StateIdle, nil)
	r.ModelRequested = strings.Repeat("m", MaxStoredRowBytes+1)
	b, e := EncodeStoredRow(r)
	if e != nil || len(b) <= MaxStoredRowBytes {
		t.Fatal("large plain encode", e)
	}
	got, e := DecodeStoredRow(b)
	if e != nil || got.ModelRequested != r.ModelRequested {
		t.Fatal("plain writer produced unreadable record", e)
	}
	if _, e = DecodeStoredRow(fixtureBytes(t, "oversize-record.json")); e != ErrStorageTooLarge {
		t.Fatal("MCP storage size bound lost", e)
	}
}

func TestStoredSchemaBundleMatchesCanonical(t *testing.T) {
	for name, hash := range pinnedStorageSchemaHashes {
		public, e := os.ReadFile(filepath.Join("..", "..", "..", "schemas", name))
		if e != nil {
			t.Fatal(e)
		}
		embedded, e := storedSchemas.ReadFile("storage_schema/" + name)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(public, embedded) || fmt.Sprintf("%x", sha256.Sum256(embedded)) != hash {
			t.Fatal("unreviewed schema drift", name)
		}
	}
}

func TestStoredMCPFilenameIdentity(t *testing.T) {
	root := t.TempDir()
	original := fixtureRow(t, "valid-single.json")
	if e := Create(root, original); e != nil {
		t.Fatal(e)
	}
	id := original.EngagementID
	if got, e := Load(root, id); e != nil || got.EngagementID != id {
		t.Fatal("positive identity", e)
	}
	b, e := os.ReadFile(rowPath(root, id))
	if e != nil {
		t.Fatal(e)
	}
	alias := "eng_alias_other"
	path := rowPath(root, alias)
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	if e := markOwn(root, alias, original); e != nil {
		t.Fatal(e)
	}
	if got, e := Load(root, alias); e == nil || got != nil {
		t.Error("Load accepted mismatched MCP filename", e)
	}
	called := false
	if got, e := Update(root, alias, func(r *Row) error { called = true; r.Name = "must not write"; return nil }); e == nil || got != nil || called {
		t.Error("Update reached callback or accepted mismatch", e, called)
	}
	for _, next := range []*Row{minimalRow(alias, StateIdle, nil), fixtureRow(t, "valid-single.json")} {
		next.EngagementID = alias
		if e := Save(root, next); e != ErrStorageImmutable {
			t.Error("Save accepted alias replacement", e)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(b, after) {
			t.Fatal("alias bytes changed")
		}
	}
	if e := checkStoredReplacement(root, alias, original); e != ErrStorageImmutable {
		t.Error("replacement accepted old identity mismatch", e)
	}
	if e := checkStoredReplacement(root, id, func() *Row { r := fixtureRow(t, "valid-single.json"); r.EngagementID = alias; return r }()); e != ErrStorageImmutable {
		t.Error("replacement accepted next identity mismatch", e)
	}
	plain := minimalRow("eng_plain_inner", StateIdle, nil)
	raw, _ := EncodeStoredRow(plain)
	if e := os.WriteFile(rowPath(root, "eng_plain_alias"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, err := TrustAll(root); err != nil {
		t.Fatal(err)
	}
	if got, e := Load(root, "eng_plain_alias"); e != nil || got.EngagementID != plain.EngagementID {
		t.Fatal("plain compatibility", e)
	}
	if _, e := Update(root, "eng_plain_alias", func(r *Row) error { r.Name = "legacy"; return nil }); e != nil {
		t.Fatal("plain update compatibility", e)
	}
}
