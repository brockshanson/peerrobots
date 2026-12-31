package engage

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const electionChildEnv = "PEER_TEST_ELECTION_CHILD"

func TestMain(m *testing.M) {
	procwall.CheckSaved = func() error { return nil }
	workerStartGrace = 100 * time.Millisecond
	maybeRunReapWorker()
	if os.Getenv(electionChildEnv) == "1" {
		os.Exit(runElectionChild())
	}
	os.Exit(m.Run())
}

type electionChildResult struct {
	Self    string `json:"self"`
	Claimed bool   `json:"claimed"`
	Reason  string `json:"reason,omitempty"`
}

func runElectionChild() int {
	root := os.Getenv("PEER_TEST_ELECTION_ROOT")
	parentID := os.Getenv("PEER_TEST_ELECTION_PARENT")
	self := os.Getenv("PEER_TEST_ELECTION_SELF")
	resultPath := os.Getenv("PEER_TEST_ELECTION_RESULT")
	if root == "" || parentID == "" || self == "" || resultPath == "" {
		fmt.Fprintln(os.Stderr, "election child: missing required env vars")
		return 1
	}
	_, err := claimElection(root, parentID, self)
	res := electionChildResult{Self: self, Claimed: err == nil}
	if err != nil {
		res.Reason = err.Error()
	}
	data, merr := json.Marshal(res)
	if merr != nil {
		fmt.Fprintln(os.Stderr, "election child: marshal result:", merr)
		return 1
	}
	tmp := resultPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "election child: write result:", err)
		return 1
	}
	if err := os.Rename(tmp, resultPath); err != nil {
		fmt.Fprintln(os.Stderr, "election child: rename result:", err)
		return 1
	}
	return 0
}

func runElectionTrial(t *testing.T, bin string, registryRoot, blobRoot string, n int) (claims int, results []electionChildResult) {
	t.Helper()
	opts := HireOptions{RegistryRoot: registryRoot, BlobRoot: blobRoot}
	parentID := mintTestParent(t, opts, "bead-election-trial", n)
	voiceIDs := make([]string, n)
	for i := range voiceIDs {
		state := registry.StateIdle
		if i%3 == 2 {
			state = registry.StateError
		}
		voiceIDs[i] = mintTerminalVoice(t, opts, parentID, state)
	}
	setVoiceIDs(t, registryRoot, parentID, voiceIDs)

	trialDir := t.TempDir()
	cmds := make([]*exec.Cmd, n)
	resultPaths := make([]string, n)
	for i, self := range voiceIDs {
		resultPaths[i] = filepath.Join(trialDir, fmt.Sprintf("result-%d.json", i))
		cmd := exec.Command(bin, "-test.run=^$")
		cmd.Env = append(os.Environ(),
			electionChildEnv+"=1",
			"PEER_TEST_ELECTION_ROOT="+registryRoot,
			"PEER_TEST_ELECTION_PARENT="+parentID,
			"PEER_TEST_ELECTION_SELF="+self,
			"PEER_TEST_ELECTION_RESULT="+resultPaths[i],
		)
		cmd.SysProcAttr = electionChildAttrs()
		cmds[i] = cmd
	}
	var wg sync.WaitGroup
	startErrs := make([]error, n)
	for i, cmd := range cmds {
		wg.Add(1)
		go func(i int, cmd *exec.Cmd) {
			defer wg.Done()
			startErrs[i] = cmd.Run()
		}(i, cmd)
	}
	wg.Wait()
	for i, err := range startErrs {
		if err != nil {
			t.Fatalf("election child %d (self=%s) failed: %v", i, voiceIDs[i], err)
		}
	}

	results = make([]electionChildResult, n)
	deadline := time.Now().Add(5 * time.Second)
	for i, path := range resultPaths {
		for {
			data, err := os.ReadFile(path)
			if err == nil {
				if jerr := json.Unmarshal(data, &results[i]); jerr != nil {
					t.Fatalf("election trial: result %d unreadable: %v", i, jerr)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("election trial: result %d (%s) never appeared", i, path)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if results[i].Claimed {
			claims++
		}
	}
	return claims, results
}

func TestElection_CrossProcess_ExactlyOneClaims(t *testing.T) {
	if os.Getenv("PEER_TEST_GIT_PRESENT") == "0" {
		t.Skip("PEER_TEST_GIT_PRESENT=0: each trial mints its parent at the checkout's HEAD")
	}
	if testing.Short() {
		t.Skip("cross-process election trials spawn 320 real OS processes; skipped under -short")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("test binary: %v", err)
	}
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	blobRoot := filepath.Join(root, "blobs")

	const trials = 40
	const siblings = 8
	claimCounts := make(map[int]int)
	for trial := 0; trial < trials; trial++ {
		claims, results := runElectionTrial(t, bin, registryRoot, blobRoot, siblings)
		claimCounts[claims]++
		if claims != 1 {
			t.Fatalf("trial %d: expected exactly 1 claimant among %d siblings, got %d; results=%+v", trial, siblings, claims, results)
		}
	}
	t.Logf("sample0131 item 1 MEASURED: %d trials x %d siblings, n_claims distribution=%v", trials, siblings, claimCounts)
}
