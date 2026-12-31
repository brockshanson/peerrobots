package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// NewerRecordError refuses a change to a record that a later peer saved.
// Writing it back would drop the details this version doesn't know.
type NewerRecordError struct{ Version string }

func (e *NewerRecordError) Error() string {
	return fmt.Sprintf("a newer peer saved this job (record %s). This version can show it but not change it; update peer to change it", e.Version)
}

// RefuseChange returns an error when row came from a later peer or from someone
// else. Load already refuses such a row, so only a caller of a reading loader needs this.
func (r *Row) RefuseChange() error {
	switch {
	case r == nil:
		return nil
	case r.newerVersion != "":
		return &NewerRecordError{r.newerVersion}
	case r.foreign:
		return &ForeignRecordError{r.EngagementID}
	}
	return nil
}

func (r *Row) RefuseForeign() error {
	if r != nil && r.foreign {
		return &ForeignRecordError{r.EngagementID}
	}
	return nil
}

func isNewerVersion(version string) bool {
	minor := func(v string) (string, int, bool) {
		parts := strings.Split(v, ".")
		if len(parts) != 3 {
			return "", 0, false
		}
		n, err := strconv.Atoi(parts[1])
		return parts[0], n, err == nil
	}
	major, theirs, ok := minor(version)
	current, ours, _ := minor(SchemaVersion)
	return ok && major == current && theirs > ours
}

func knownPart(data []byte) ([]byte, string, error) {
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(data, &outer); err != nil {
		return nil, "", err
	}
	inner := outer
	wrapped := bytes.HasPrefix(bytes.TrimSpace(outer["engagement_schema_version"]), []byte("{"))
	if wrapped {
		inner = nil
		if json.Unmarshal(outer["row"], &inner) != nil {
			return data, "", nil
		}
	}
	var version string
	if json.Unmarshal(inner["engagement_schema_version"], &version) != nil || !isNewerVersion(version) {
		return data, "", nil
	}
	raw, err := json.Marshal(inner)
	if err != nil {
		return nil, "", err
	}
	trimmed, err := trimUnknown(raw, reflect.TypeOf(Row{}))
	if err != nil {
		return nil, "", ErrStorageInvalid
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(trimmed, &row) != nil || row == nil {
		return nil, "", ErrStorageInvalid
	}
	for key, value := range inner {
		if custodyKey(key) || (wrapped && (key == "promoted_from" || key == "usage_cumulative")) {
			row[key] = value
		}
	}
	row["engagement_schema_version"] = json.RawMessage(strconv.Quote(SchemaVersion))
	if trimmed, err = json.Marshal(row); err != nil {
		return nil, "", err
	}
	if !wrapped {
		return trimmed, version, nil
	}
	outer["row"] = trimmed
	data, err = json.Marshal(outer)
	return data, version, err
}

func custodyKey(key string) bool {
	for _, reserved := range []string{"ask_plan_grant", "ask_plan_role", "parent_kind", "row", "admission", "encoding"} {
		if strings.EqualFold(key, reserved) {
			return true
		}
	}
	return false
}

func trimUnknown(raw json.RawMessage, typ reflect.Type) (json.RawMessage, error) {
	for typ.Kind() == reflect.Ptr {
		typ = typ.Elem()
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return raw, nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return nil, err
		}
		known := jsonFields(typ)
		for key, value := range fields {
			child, ok := known[key]
			if !ok {
				delete(fields, key)
				continue
			}
			trimmed, err := trimUnknown(value, child)
			if err != nil {
				return nil, err
			}
			fields[key] = trimmed
		}
		return json.Marshal(fields)
	case reflect.Slice, reflect.Array:
		if typ.Elem().Kind() == reflect.Uint8 {
			return raw, nil
		}
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		for i := range items {
			trimmed, err := trimUnknown(items[i], typ.Elem())
			if err != nil {
				return nil, err
			}
			items[i] = trimmed
		}
		return json.Marshal(items)
	}
	return raw, nil
}

func jsonFields(typ reflect.Type) map[string]reflect.Type {
	known := map[string]reflect.Type{}
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if f.PkgPath == "" && tag != "" && tag != "-" {
			known[tag] = f.Type
		}
	}
	return known
}
