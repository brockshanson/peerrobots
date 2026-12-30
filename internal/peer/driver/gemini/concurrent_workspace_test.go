package gemini

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentProjectMarkers(t *testing.T) {
	const count = 3
	workspace := func(dir string) string { return filepath.Join(dir, "work") }
	proctest.Run(t, count, func(dir string) {
		path := filepath.Join(workspace(dir), markerRelDir)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "existing"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		s := &scopedHome{Root: filepath.Join(p.Dir, fmt.Sprint(p.Index)), Workspace: workspace(p.Dir), Mode: fenceWorkspaceWrite}
		if err := s.writeProject(); err != nil {
			t.Fatal(err)
		}
		if err := s.writeAgent(s.Workspace); err != nil {
			t.Fatal(err)
		}
		proj, err := readSoleProject(s.Root)
		if err != nil || proj.ID == "" {
			t.Fatalf("registered project: %v", err)
		}
		marker := filepath.Join(s.Workspace, markerRelDir, proj.ID+".json")
		want, err := os.ReadFile(filepath.Join(s.Root, projectsRelDir, proj.ID+".json"))
		if err != nil || len(want) == 0 {
			t.Fatalf("registered project bytes: %v", err)
		}
		for turn := range count {
			p.Barrier()
			if p.Index >= turn {
				if data, err := fsutil.ReadFile(marker); err != nil || !bytes.Equal(want, data) {
					t.Fatalf("after %d other homes closed: project marker lost: %v", turn, err)
				}
				if data, err := fsutil.ReadFile(s.AgentPath); err != nil || !bytes.Equal(data, agentText(s.Mode, s.AgentID, false)) {
					t.Fatalf("after %d other homes closed: agent missing: %v", turn, err)
				}
			}
			p.Barrier()
			if p.Index == turn {
				s.Close()
			}
		}
	}, func(dir string) {
		path := filepath.Join(workspace(dir), markerRelDir)
		if data, err := os.ReadFile(filepath.Join(path, "existing")); err != nil || string(data) != "keep" {
			t.Fatalf("unrelated marker was changed: %v", err)
		}
		if files, err := os.ReadDir(path); err != nil || len(files) != 1 {
			t.Fatalf("marker directory: %v, %v", files, err)
		}
		if _, err := os.Stat(filepath.Join(workspace(dir), agentsRelDir)); !os.IsNotExist(err) {
			t.Fatalf("agent directory after cleanup: %v", err)
		}
	})
}

func TestConcurrentScratchBoundary(t *testing.T) {
	proctest.Run(t, 4, nil, func(p *proctest.Process) {
		for round := range 24 {
			dir := filepath.Join(p.Dir, fmt.Sprint(round))
			path := filepath.Join(dir, ".git")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if p.Index == 0 && round%2 == 1 {
				if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p.Barrier()
			if err := writeSearchBoundary(dir); err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
			if !isSearchBoundary(dir) {
				t.Fatalf("round %d: lost scratch boundary", round)
			}
		}
	}, nil)
}

func TestConcurrentWorkspaceAgents(t *testing.T) {
	const count = 3
	proctest.Run(t, count, nil, func(p *proctest.Process) {
		for round := range 18 {
			workspace := filepath.Join(p.Dir, fmt.Sprint(round))
			s := &scopedHome{Mode: fenceWorkspaceWrite}
			if err := s.writeAgent(workspace); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			agents, err := os.ReadDir(filepath.Join(workspace, agentsRelDir))
			if err != nil || len(agents) != count {
				t.Fatalf("agent count %d: %v", len(agents), err)
			}
			read := func(final bool) {
				for _, agent := range agents {
					id := agent.Name()
					b, err := fsutil.ReadFile(filepath.Join(workspace, agentsRelDir, id, "agent.md"))
					allowed := bytes.Equal(b, agentText(s.Mode, id, true)) || !final && bytes.Equal(b, agentText(s.Mode, id, false))
					if err != nil || !allowed {
						t.Fatalf("round %d: incomplete agent %s (%d bytes): %v", round, id, len(b), err)
					}
				}
			}
			p.Barrier()
			for i := range count {
				if p.Index == i {
					if err := s.offerWebSearch(true); err != nil {
						t.Fatal(err)
					}
				} else {
					for range 8 {
						read(false)
					}
				}
				p.Barrier()
			}
			read(true)
			p.Barrier()
			s.Close()
		}
	}, nil)
}

func TestConcurrentProjectHandoff(t *testing.T) {
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		s := &scopedHome{Root: filepath.Join(p.Dir, fmt.Sprint(p.Index)), Workspace: p.Dir, Mode: fenceWorkspaceWrite}
		if p.Index == 0 {
			if err := s.writeProject(); err != nil {
				t.Fatal(err)
			}
			p.Barrier()
			p.Barrier()
			s.Close()
			p.Barrier()
			return
		}
		p.Barrier()
		paused := false
		withLinkSeams(t, func(src, dst string) error {
			if !paused {
				paused = true
				p.Barrier()
				p.Barrier()
			}
			return os.Symlink(src, dst)
		}, os.Link)
		if err := s.writeProject(); err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		got, err := os.ReadFile(filepath.Join(s.Workspace, markerRelDir, s.markerName))
		want, readErr := os.ReadFile(filepath.Join(s.Root, projectsRelDir, s.markerName))
		if !paused || err != nil || readErr != nil || !bytes.Equal(want, got) {
			t.Fatalf("successor marker: %v, %v", err, readErr)
		}
	}, nil)
}

func TestConcurrentMarkerCopy(t *testing.T) {
	proctest.Run(t, 2, nil, func(p *proctest.Process) {
		if p.Index == 0 {
			s := &scopedHome{Root: filepath.Join(p.Dir, "private"), Workspace: p.Dir, Mode: fenceWorkspaceWrite}
			withLinkSeams(t, refuse, refuse)
			old := copyFileContent
			defer func() { copyFileContent = old }()
			copyFileContent = func(w io.Writer, r io.Reader) (int64, error) {
				p.Barrier()
				p.Barrier()
				return io.Copy(w, r)
			}
			if err := s.writeProject(); err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.MarkerLink != linkCopy {
				t.Fatal("did not exercise copy fallback")
			}
			p.Barrier()
			p.Barrier()
			return
		}
		dir := filepath.Join(p.Dir, markerRelDir)
		p.Barrier()
		if names, err := filepath.Glob(filepath.Join(dir, "*.json")); err != nil || len(names) != 0 {
			t.Errorf("visible marker before its first byte: %v, %v", names, err)
		}
		p.Barrier()
		p.Barrier()
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("marker directory: %v, %v", entries, err)
		}
		name := entries[0].Name()
		data, err := os.ReadFile(filepath.Join(dir, name))
		want, refErr := os.ReadFile(filepath.Join(p.Dir, "private", projectsRelDir, name))
		if err != nil || refErr != nil || len(data) == 0 || !bytes.Equal(data, want) {
			t.Fatalf("final marker: %v, %v", err, refErr)
		}
		p.Barrier()
	}, nil)
}
