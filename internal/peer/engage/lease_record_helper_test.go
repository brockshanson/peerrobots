package engage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeTestLeaseRecord(t *testing.T, dir string, l *supervisor.Lease) {
	t.Helper()
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, l.EngagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}
