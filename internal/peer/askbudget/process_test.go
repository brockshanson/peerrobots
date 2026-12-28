package askbudget

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBudgetProcessHelper(t *testing.T) {
	if os.Getenv("ASKBUDGET_HELPER") != "1" {
		return
	}
	root := os.Getenv("ASKBUDGET_ROOT")
	s := service(100)
	if ready := os.Getenv("ASKBUDGET_READY"); ready != "" {
		s.beforeCommit = func() {
			os.WriteFile(ready, []byte("held"), 0600)
			end := time.Now().Add(4 * time.Second)
			for {
				if _, e := os.Stat(os.Getenv("ASKBUDGET_RELEASE")); e == nil {
					return
				}
				if time.Now().After(end) {
					panic("release timeout")
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	cap := 1
	if raw := os.Getenv("ASKBUDGET_CAP"); raw != "" {
		cap, _ = strconv.Atoi(raw)
	}
	d, e := s.Admit(context.Background(), root, req(os.Getenv("ASKBUDGET_ID")), policy(cap))
	if e != nil {
		fmt.Print(Code(e))
	} else if d.Admitted {
		fmt.Print("granted")
	}
}
func helper(t *testing.T, root, id, ready, release string) *exec.Cmd {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^TestBudgetProcessHelper$")
	c.Env = append(os.Environ(), "ASKBUDGET_HELPER=1", "ASKBUDGET_ROOT="+root, "ASKBUDGET_ID="+id, "ASKBUDGET_READY="+ready, "ASKBUDGET_RELEASE="+release)
	return c
}
func waitFile(t *testing.T, path string) {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for {
		if _, e := os.Stat(path); e == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("helper did not reach locked commit")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestCrossProcessReservationAndDuplicateExclusion(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(fmt.Sprint(same), func(t *testing.T) {
			root := t.TempDir()
			signal := t.TempDir()
			ready := filepath.Join(signal, "ready")
			release := filepath.Join(signal, "release")
			first := helper(t, root, "eng_first", ready, release)
			if e := first.Start(); e != nil {
				t.Fatal(e)
			}
			defer first.Process.Kill()
			defer os.WriteFile(release, []byte("go"), 0600)
			waitFile(t, ready)
			id := "eng_second"
			want := "budget_exceeded"
			if same {
				id = "eng_first"
				want = "budget_already_admitted"
			}
			second := helper(t, root, id, "", "")
			done := make(chan string, 1)
			go func() { b, e := second.CombinedOutput(); done <- fmt.Sprintf("%s|%v", b, e) }()
			select {
			case out := <-done:
				t.Fatal("second caller escaped held root lock:", out)
			case <-time.After(100 * time.Millisecond):
			}
			if e := os.WriteFile(release, []byte("go"), 0600); e != nil {
				t.Fatal(e)
			}
			if e := first.Wait(); e != nil {
				t.Fatal(e)
			}
			select {
			case out := <-done:
				if !strings.Contains(out, want) {
					t.Fatal(out, want)
				}
			case <-time.After(4 * time.Second):
				second.Process.Kill()
				t.Fatal("contender did not finish")
			}
			r, e := service(100).Lookup(context.Background(), root, "eng_first")
			if e != nil || r == nil {
				t.Fatal(r, e)
			}
		})
	}
}
func TestKilledHolderReleasesKernelLock(t *testing.T) {
	root := t.TempDir()
	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	c := helper(t, root, "eng_killed", ready, filepath.Join(signals, "never"))
	if e := c.Start(); e != nil {
		t.Fatal(e)
	}
	defer c.Process.Kill()
	waitFile(t, ready)
	if e := c.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = c.Wait()
	admit(t, service(100), root, "eng_after", policy(1))
}

func TestConcurrentProcessCapacity(t *testing.T) {
	root := t.TempDir()
	results := make(chan string, 8)
	for i := 0; i < 8; i++ {
		c := helper(t, root, fmt.Sprintf("eng_worker_%d", i), "", "")
		c.Env = append(c.Env, "ASKBUDGET_CAP=3")
		go func() {
			b, e := c.CombinedOutput()
			if e != nil {
				results <- "process_error"
				return
			}
			results <- string(b)
		}()
	}
	granted, denied := 0, 0
	unexpected := []string{}
	for i := 0; i < 8; i++ {
		select {
		case out := <-results:
			if strings.Contains(out, "granted") {
				granted++
			} else if strings.Contains(out, "budget_exceeded") {
				denied++
			} else {
				unexpected = append(unexpected, out)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("process timeout")
		}
	}
	if granted != 3 || denied != 5 || len(unexpected) > 0 {
		t.Fatal(granted, denied, unexpected)
	}
}
