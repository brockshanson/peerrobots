// Package jsoncheck holds what peer prints against the published schemas.
package jsoncheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type object = map[string]any

// Schemas are the schema documents of one folder, by their $id.
type Schemas map[string]object

var known = map[string]bool{
	"$schema": true, "$id": true, "$comment": true, "$defs": true, "title": true, "description": true, "examples": true, "default": true, "x-equivalence": true,
	"$ref": true, "type": true, "const": true, "enum": true, "properties": true, "required": true, "additionalProperties": true, "unevaluatedProperties": true,
	"items": true, "minItems": true, "maxItems": true, "uniqueItems": true, "minLength": true, "maxLength": true, "minimum": true, "maximum": true,
	"exclusiveMinimum": true, "pattern": true, "format": true, "allOf": true, "anyOf": true, "oneOf": true, "not": true, "if": true, "then": true, "else": true,
}

func Decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return v, nil
}

func Load(dir string) (Schemas, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no schemas in %s: %v", dir, err)
	}
	all := Schemas{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		v, err := Decode(raw)
		doc, ok := v.(object)
		if err != nil || !ok {
			return nil, fmt.Errorf("%s: %v", file, err)
		}
		id, _ := doc["$id"].(string)
		all[id] = doc
	}
	return all, nil
}

// Check names the first place where raw breaks the schema whose $id ends in name.
func (all Schemas) Check(name string, raw []byte) error {
	v, err := Decode(raw)
	if err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	for id, doc := range all {
		if strings.HasSuffix(id, "/"+name) {
			_, err := all.check(doc, v, id, "$")
			return err
		}
	}
	return fmt.Errorf("no schema %s", name)
}

func CheckTool(outputSchema any, reply any) error {
	schema, _ := outputSchema.(object)
	defs, _ := schema["$defs"].(object)
	own := Schemas{"tool": schema}
	for _, def := range defs {
		if doc, ok := def.(object); ok {
			if id, ok := doc["$id"].(string); ok {
				own[id] = doc
			}
		}
	}
	_, err := own.check(schema, reply, "tool", "$")
	return err
}

func (all Schemas) follow(ref, doc string) (object, string, error) {
	base, path, _ := strings.Cut(ref, "#")
	if base == "" {
		base = doc
	}
	at := any(all[base])
	for _, key := range strings.Split(strings.Trim(path, "/"), "/") {
		if key != "" {
			parent, _ := at.(object)
			at = parent[strings.ReplaceAll(strings.ReplaceAll(key, "~1", "/"), "~0", "~")]
		}
	}
	target, ok := at.(object)
	if !ok || target == nil {
		return nil, "", fmt.Errorf("schema reference %s leads nowhere", ref)
	}
	return target, base, nil
}

func typeOf(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case []any:
		return "array"
	case object:
		return "object"
	case json.Number:
		if n, ok := new(big.Rat).SetString(v.String()); ok && n.IsInt() {
			return "integer"
		}
	}
	return "number"
}

func number(v any) *big.Rat {
	n, ok := v.(json.Number)
	if !ok {
		return nil
	}
	r, _ := new(big.Rat).SetString(n.String())
	return r
}

func same(a, b any) bool {
	if x, y := number(a), number(b); x != nil && y != nil {
		return x.Cmp(y) == 0
	}
	return reflect.DeepEqual(a, b)
}

func list(v any) []any { out, _ := v.([]any); return out }

func (all Schemas) check(s object, v any, doc, at string) (map[string]bool, error) {
	seen := map[string]bool{}
	fail := func(format string, args ...any) (map[string]bool, error) {
		return nil, fmt.Errorf("%s: %s", at, fmt.Sprintf(format, args...))
	}
	sub := func(schema any) error {
		m, ok := schema.(object)
		if !ok {
			return fmt.Errorf("%s: %v is not a schema", at, schema)
		}
		keys, err := all.check(m, v, doc, at)
		for key := range keys {
			seen[key] = true
		}
		return err
	}
	for key := range s {
		if !known[key] {
			return fail("the schema uses %q, which this check does not know", key)
		}
	}
	if ref, ok := s["$ref"].(string); ok {
		target, base, err := all.follow(ref, doc)
		if err != nil {
			return nil, err
		}
		keys, err := all.check(target, v, base, at)
		if err != nil {
			return nil, err
		}
		for key := range keys {
			seen[key] = true
		}
	}
	if want, ok := s["type"]; ok {
		got, names := typeOf(v), list(want)
		if names == nil {
			names = []any{want}
		}
		fits := false
		for _, name := range names {
			fits = fits || name == got || name == "number" && got == "integer"
		}
		if !fits {
			return fail("is %s, not %v", got, want)
		}
	}
	if want, ok := s["const"]; ok && !same(v, want) {
		return fail("is %v, not %v", v, want)
	}
	if want, ok := s["enum"]; ok {
		fits := false
		for _, one := range list(want) {
			fits = fits || same(v, one)
		}
		if !fits {
			return fail("%v is not in %v", v, want)
		}
	}
	for _, one := range list(s["allOf"]) {
		if err := sub(one); err != nil {
			return nil, err
		}
	}
	for _, kind := range []string{"anyOf", "oneOf"} {
		if _, ok := s[kind]; !ok {
			continue
		}
		fits, why := 0, []string{}
		for _, one := range list(s[kind]) {
			if err := sub(one); err != nil {
				why = append(why, err.Error())
			} else {
				fits++
			}
		}
		if fits == 0 || kind == "oneOf" && fits > 1 {
			return fail("fits %d of the %s forms: %s", fits, kind, strings.Join(why, "; "))
		}
	}
	if no, ok := s["not"].(object); ok {
		if _, err := all.check(no, v, doc, at); err == nil {
			return fail("has a form that the schema rules out")
		}
	}
	if test, ok := s["if"]; ok {
		branch := "then"
		if sub(test) != nil {
			branch = "else"
		}
		if next, ok := s[branch]; ok {
			if err := sub(next); err != nil {
				return nil, err
			}
		}
	}
	switch v := v.(type) {
	case object:
		for _, name := range list(s["required"]) {
			if _, ok := v[name.(string)]; !ok {
				return fail("lacks %v", name)
			}
		}
		props, _ := s["properties"].(object)
		for _, rule := range []string{"properties", "additionalProperties", "unevaluatedProperties"} {
			extra, ok := s[rule]
			if !ok {
				continue
			}
			for name, item := range v {
				schema, listed := props[name]
				if rule != "properties" {
					if listed || rule == "unevaluatedProperties" && seen[name] {
						continue
					}
					if extra == false {
						return fail("has %q, which the schema does not list", name)
					}
					schema = extra
				} else if !listed {
					continue
				}
				if m, ok := schema.(object); ok {
					if _, err := all.check(m, item, doc, at+"."+name); err != nil {
						return nil, err
					}
				}
				seen[name] = true
			}
		}
	case []any:
		if n := number(s["minItems"]); n != nil && n.Cmp(big.NewRat(int64(len(v)), 1)) > 0 {
			return fail("has only %d items", len(v))
		}
		if n := number(s["maxItems"]); n != nil && n.Cmp(big.NewRat(int64(len(v)), 1)) < 0 {
			return fail("has %d items", len(v))
		}
		for i, item := range v {
			if m, ok := s["items"].(object); ok {
				if _, err := all.check(m, item, doc, fmt.Sprintf("%s[%d]", at, i)); err != nil {
					return nil, err
				}
			}
			if s["uniqueItems"] == true {
				for _, other := range v[:i] {
					if same(item, other) {
						return fail("has %v twice", item)
					}
				}
			}
		}
	case string:
		size := big.NewRat(int64(utf8.RuneCountInString(v)), 1)
		if n := number(s["minLength"]); n != nil && n.Cmp(size) > 0 {
			return fail("%q is too short", v)
		}
		if n := number(s["maxLength"]); n != nil && n.Cmp(size) < 0 {
			return fail("is %s characters long", size.RatString())
		}
		if pattern, ok := s["pattern"].(string); ok {
			re, err := regexp.Compile(pattern)
			if err != nil {
				return fail("cannot read the pattern %s: %v", pattern, err)
			}
			if !re.MatchString(v) {
				return fail("%q does not match %s", v, pattern)
			}
		}
		if s["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339Nano, v); err != nil {
				return fail("%q is not a time", v)
			}
		}
	case json.Number:
		n := number(v)
		if low := number(s["minimum"]); low != nil && n.Cmp(low) < 0 {
			return fail("%s is below %s", v, low.RatString())
		}
		if high := number(s["maximum"]); high != nil && n.Cmp(high) > 0 {
			return fail("%s is above %s", v, high.RatString())
		}
		if low := number(s["exclusiveMinimum"]); low != nil && n.Cmp(low) <= 0 {
			return fail("%s is not above %s", v, low.RatString())
		}
	}
	return seen, nil
}
