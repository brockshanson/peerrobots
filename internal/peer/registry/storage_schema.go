package registry

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed storage_schema/*.json
var storedSchemas embed.FS
var pinnedStorageSchemaHashes = map[string]string{
	"engagement.v1.json":       "f4de4f34c8ca2bd53ba25294b0f327a4366395ad9a0a322006eb1a906bcd2b04",
	"envelope.v1.json":         "4324592cae437420078813c679f69cc232b197b18ff879a582bb1ca9df2c0dfd",
	"fence-request.v1.json":    "f848ddc76020798bd254ee5d43a9b471958faa1681c12779bfbf2684a3fd86bb",
	"fence.v1.json":            "ad23292ca6014cbcc6f7a7e355ba2fd5d6361461c4d4af96e19b34444e95c227",
	"mcp-admitted-row.v1.json": "57b9abd37508820ad6dcc3c273f5cb39e108f191f01e8ccfc17f838a64f1fd50",
	"ask-plan-grant.v1.json":   "7d0afacb3a6541e435d063d29112793fd128ad7e7e6cd216690e132e5989a1de",
}
var storageDocuments = loadStorageDocuments()

func loadStorageDocuments() map[string]map[string]interface{} {
	out := map[string]map[string]interface{}{}
	names, err := storedSchemas.ReadDir("storage_schema")
	if err != nil || len(names) != len(pinnedStorageSchemaHashes) {
		panic("missing pinned storage schema")
	}
	for _, n := range names {
		data, e := storedSchemas.ReadFile("storage_schema/" + n.Name())
		if e != nil {
			panic(e)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != pinnedStorageSchemaHashes[n.Name()] {
			panic("unreviewed storage schema hash")
		}
		var s map[string]interface{}
		d := json.NewDecoder(bytes.NewReader(data))
		d.UseNumber()
		if d.Decode(&s) != nil {
			panic("invalid stored schema")
		}
		id, _ := s["$id"].(string)
		out[id] = s
	}
	for id, schema := range out {
		if checkStorageVocabulary(schema, out, id) != nil {
			panic("unsupported pinned storage schema vocabulary")
		}
	}
	return out
}
func validateStorageSchema(data []byte) error {
	var value interface{}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&value) != nil {
		return ErrStorageInvalid
	}
	_, e := checkStoredSchema(storageDocuments["https://peerrobots/schemas/mcp-admitted-row.v1.json"], value, "https://peerrobots/schemas/mcp-admitted-row.v1.json", 0)
	return e
}
func schemaError() (map[string]bool, error) { return nil, ErrStorageInvalid }
func mergeKeys(a, b map[string]bool) {
	for k := range b {
		a[k] = true
	}
}
func jsonEqual(a, b interface{}) bool {
	if x, ok := a.(json.Number); ok {
		if y, ok := b.(json.Number); ok {
			u, e := x.Float64()
			v, f := y.Float64()
			return e == nil && f == nil && u == v
		}
	}
	return reflect.DeepEqual(a, b)
}
func checkStoredSchema(s map[string]interface{}, v interface{}, doc string, depth int) (map[string]bool, error) {
	if s == nil || depth > 128 {
		return schemaError()
	}
	evaluated := map[string]bool{}
	if ref, ok := s["$ref"].(string); ok {
		parts := strings.SplitN(ref, "#", 2)
		base := doc
		if parts[0] != "" {
			base = parts[0]
		}
		target := interface{}(storageDocuments[base])
		if len(parts) == 2 && parts[1] != "" {
			for _, k := range strings.Split(strings.TrimPrefix(parts[1], "/"), "/") {
				m, ok := target.(map[string]interface{})
				if !ok {
					return schemaError()
				}
				target = m[strings.ReplaceAll(strings.ReplaceAll(k, "~1", "/"), "~0", "~")]
			}
		}
		m, ok := target.(map[string]interface{})
		if !ok {
			return schemaError()
		}
		keys, e := checkStoredSchema(m, v, base, depth+1)
		if e != nil {
			return schemaError()
		}
		mergeKeys(evaluated, keys)
	}
	if t, ok := s["type"]; ok {
		types := []interface{}{t}
		if a, ok := t.([]interface{}); ok {
			types = a
		}
		valid := false
		for _, typ := range types {
			switch typ {
			case "object":
				_, validType := v.(map[string]interface{})
				valid = valid || validType
			case "array":
				_, validType := v.([]interface{})
				valid = valid || validType
			case "string":
				_, validType := v.(string)
				valid = valid || validType
			case "null":
				valid = valid || v == nil
			case "boolean":
				_, validType := v.(bool)
				valid = valid || validType
			case "integer":
				n, ok := v.(json.Number)
				if ok {
					_, e := n.Int64()
					valid = valid || e == nil
				}
			case "number":
				_, ok := v.(json.Number)
				valid = valid || ok
			default:
				return schemaError()
			}
		}
		if !valid {
			return schemaError()
		}
	}
	if c, ok := s["const"]; ok && !jsonEqual(v, c) {
		return schemaError()
	}
	if a, ok := s["enum"].([]interface{}); ok {
		valid := false
		for _, c := range a {
			valid = valid || jsonEqual(v, c)
		}
		if !valid {
			return schemaError()
		}
	}
	for _, op := range []string{"allOf", "anyOf"} {
		if branches, ok := s[op].([]interface{}); ok {
			valid := 0
			keys := map[string]bool{}
			for _, branch := range branches {
				m, ok := branch.(map[string]interface{})
				if !ok {
					return schemaError()
				}
				k, e := checkStoredSchema(m, v, doc, depth+1)
				if e == nil {
					valid++
					mergeKeys(keys, k)
				} else if op == "allOf" {
					return schemaError()
				}
			}
			if valid == 0 {
				return schemaError()
			}
			mergeKeys(evaluated, keys)
		}
	}
	if branches, ok := s["oneOf"].([]interface{}); ok {
		valid := 0
		keys := map[string]bool{}
		for _, branch := range branches {
			k, e := checkStoredSchema(branch.(map[string]interface{}), v, doc, depth+1)
			if e == nil {
				valid++
				mergeKeys(keys, k)
			}
		}
		if valid != 1 {
			return schemaError()
		}
		mergeKeys(evaluated, keys)
	}
	if n, ok := s["not"].(map[string]interface{}); ok {
		if _, e := checkStoredSchema(n, v, doc, depth+1); e == nil {
			return schemaError()
		}
	}
	if test, ok := s["if"].(map[string]interface{}); ok {
		keys, e := checkStoredSchema(test, v, doc, depth+1)
		which := "else"
		if e == nil {
			which = "then"
			mergeKeys(evaluated, keys)
		}
		if branch, ok := s[which].(map[string]interface{}); ok {
			k, e := checkStoredSchema(branch, v, doc, depth+1)
			if e != nil {
				return schemaError()
			}
			mergeKeys(evaluated, k)
		}
	}
	if m, ok := v.(map[string]interface{}); ok {
		if required, ok := s["required"].([]interface{}); ok {
			for _, name := range required {
				if _, ok := m[name.(string)]; !ok {
					return schemaError()
				}
			}
		}
		props, _ := s["properties"].(map[string]interface{})
		for name, value := range m {
			if sub, ok := props[name].(map[string]interface{}); ok {
				if _, e := checkStoredSchema(sub, value, doc, depth+1); e != nil {
					return schemaError()
				}
				evaluated[name] = true
			} else if extra, ok := s["additionalProperties"]; ok {
				if allowed, ok := extra.(bool); ok && !allowed {
					return schemaError()
				}
				if sub, ok := extra.(map[string]interface{}); ok {
					if _, e := checkStoredSchema(sub, value, doc, depth+1); e != nil {
						return schemaError()
					}
				}
				evaluated[name] = true
			}
		}
		if allowed, ok := s["unevaluatedProperties"].(bool); ok && !allowed {
			for name := range m {
				if !evaluated[name] {
					return schemaError()
				}
			}
		}
	}
	if a, ok := v.([]interface{}); ok {
		if n, ok := s["minItems"].(json.Number); ok {
			limit, _ := strconv.Atoi(string(n))
			if len(a) < limit {
				return schemaError()
			}
		}
		if n, ok := s["maxItems"].(json.Number); ok {
			limit, _ := strconv.Atoi(string(n))
			if len(a) > limit {
				return schemaError()
			}
		}
		if sub, ok := s["items"].(map[string]interface{}); ok {
			for _, item := range a {
				if _, e := checkStoredSchema(sub, item, doc, depth+1); e != nil {
					return schemaError()
				}
			}
		}
		if unique, _ := s["uniqueItems"].(bool); unique {
			seen := map[string]bool{}
			for _, item := range a {
				b, _ := json.Marshal(item)
				if seen[string(b)] {
					return schemaError()
				}
				seen[string(b)] = true
			}
		}
	}
	if str, ok := v.(string); ok {
		if n, ok := s["minLength"].(json.Number); ok {
			limit, _ := strconv.Atoi(string(n))
			if utf8.RuneCountInString(str) < limit {
				return schemaError()
			}
		}
		if n, ok := s["maxLength"].(json.Number); ok {
			limit, _ := strconv.Atoi(string(n))
			if utf8.RuneCountInString(str) > limit {
				return schemaError()
			}
		}
		if pat, ok := s["pattern"].(string); ok {
			pat = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`).ReplaceAllString(pat, `\x{$1}`)
			r, e := regexp.Compile(pat)
			if e != nil {
				return nil, fmt.Errorf("invalid pinned storage pattern")
			}
			if !r.MatchString(str) {
				return schemaError()
			}
		}
		if format, ok := s["format"].(string); ok {
			if format != "date-time" {
				return schemaError()
			}
			if !storedDateTime(str) {
				return schemaError()
			}
		}
	}
	if num, ok := v.(json.Number); ok {
		n, e := num.Float64()
		if e != nil {
			return schemaError()
		}
		if lim, ok := s["minimum"].(json.Number); ok {
			l, _ := lim.Float64()
			if n < l {
				return schemaError()
			}
		}
		if lim, ok := s["maximum"].(json.Number); ok {
			l, _ := lim.Float64()
			if n > l {
				return schemaError()
			}
		}
	}
	return evaluated, nil
}

// The bundle is closed: unsupported vocabulary and references fail at startup,
// even when a particular record would not traverse that schema branch.
func checkStorageVocabulary(s map[string]interface{}, docs map[string]map[string]interface{}, doc string) error {
	allowed := map[string]bool{}
	for _, k := range []string{"$schema", "$id", "$comment", "title", "description", "examples", "default", "$ref", "$defs", "type", "enum", "const", "allOf", "anyOf", "oneOf", "not", "if", "then", "else", "properties", "required", "additionalProperties", "unevaluatedProperties", "items", "minItems", "maxItems", "uniqueItems", "minLength", "maxLength", "minimum", "maximum", "pattern", "format"} {
		allowed[k] = true
	}
	for key, value := range s {
		if !allowed[key] {
			return ErrStorageUnsupported
		}
		switch key {
		case "$ref":
			ref, ok := value.(string)
			if !ok {
				return ErrStorageUnsupported
			}
			parts := strings.SplitN(ref, "#", 2)
			base := parts[0]
			if base == "" {
				base = doc
			}
			target, ok := docs[base]
			if !ok {
				return ErrStorageUnsupported
			}
			var node interface{} = target
			if len(parts) == 2 && parts[1] != "" {
				for _, k := range strings.Split(strings.TrimPrefix(parts[1], "/"), "/") {
					m, ok := node.(map[string]interface{})
					if !ok {
						return ErrStorageUnsupported
					}
					node = m[k]
					if node == nil {
						return ErrStorageUnsupported
					}
				}
			}
		case "properties", "$defs":
			m, ok := value.(map[string]interface{})
			if !ok {
				return ErrStorageUnsupported
			}
			for _, sub := range m {
				n, ok := sub.(map[string]interface{})
				if !ok {
					return ErrStorageUnsupported
				}
				if checkStorageVocabulary(n, docs, doc) != nil {
					return ErrStorageUnsupported
				}
			}
		case "allOf", "anyOf", "oneOf":
			a, ok := value.([]interface{})
			if !ok {
				return ErrStorageUnsupported
			}
			for _, sub := range a {
				n, ok := sub.(map[string]interface{})
				if !ok {
					return ErrStorageUnsupported
				}
				if checkStorageVocabulary(n, docs, doc) != nil {
					return ErrStorageUnsupported
				}
			}
		case "not", "if", "then", "else", "items":
			n, ok := value.(map[string]interface{})
			if !ok {
				return ErrStorageUnsupported
			}
			if checkStorageVocabulary(n, docs, doc) != nil {
				return ErrStorageUnsupported
			}
		case "additionalProperties", "unevaluatedProperties":
			if _, ok := value.(bool); !ok {
				return ErrStorageUnsupported
			}
		case "format":
			if value != "date-time" {
				return ErrStorageUnsupported
			}
		}
	}
	return nil
}

// Pinned date-time vocabulary includes offsets, case-insensitive T/Z and the
// leap-second boundary. Admission/created_at apply their stricter canonical
// whole-second roundtrip separately in the domain binding validator.
func storedDateTime(s string) bool {
	m := regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})[Tt\s](\d{2}):(\d{2}):(\d{2})(?:\.\d+)?([Zz]|([+-])(\d{2}):?(\d{2}))$`).FindStringSubmatch(s)
	if m == nil {
		return false
	}
	if _, e := time.Parse("2006-01-02", m[1]); e != nil {
		return false
	}
	integer := func(s string) int { n, _ := strconv.Atoi(s); return n }
	h, n, sec := integer(m[2]), integer(m[3]), integer(m[4])
	th, tm := integer(m[7]), integer(m[8])
	if th > 23 || tm > 59 {
		return false
	}
	if h <= 23 && n <= 59 && sec < 60 {
		return true
	}
	sign := 1
	if m[6] == "-" {
		sign = -1
	}
	minute := n - tm*sign
	hour := h - th*sign
	if minute < 0 {
		hour--
	}
	return (hour == 23 || hour == -1) && (minute == 59 || minute == -1) && sec < 61
}
