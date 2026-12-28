package setup

import (
	"bufio"
	"os"
	"testing"
)

func TestFixturesAreGenuinePlans(t *testing.T) {
	f, err := os.Open("../../../schemas/examples-setup-plan.v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<22)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		n++
		pl, err := LoadPlan(line)
		if err != nil {
			t.Fatalf("fixture %d does not load: %v\nregenerate with: go run ./tools/genplanfixture /home/example > schemas/examples-setup-plan.v1.jsonl", n, err)
		}
		if len(pl.Steps) == 0 {
			t.Errorf("fixture %d (%s) has no steps; it certifies nothing", n, pl.Preset)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("fixture file is empty")
	}
}
