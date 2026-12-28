package event

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestSchemaVersionMatchesSchemaFile(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(SchemaVersion) {
		t.Fatalf("SchemaVersion %q is not MAJOR.MINOR.PATCH", SchemaVersion)
	}

	path := filepath.Join("..", "..", "..", "schemas", "event.v2.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var schema struct {
		Properties struct {
			SchemaVersion struct {
				Examples []string `json:"examples"`
			} `json:"schema_version"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	examples := schema.Properties.SchemaVersion.Examples
	for _, e := range examples {
		if e == SchemaVersion {
			return
		}
	}
	t.Errorf("SchemaVersion %q is not among event.v2.json's advertised versions %v",
		SchemaVersion, examples)
}
