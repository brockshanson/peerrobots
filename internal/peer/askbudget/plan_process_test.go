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

func TestPlanProcessHelper(t *testing.T) {
	if os.Getenv("PLANBUDGET_HELPER") != "1" {
		return
	}
	root := os.Getenv("PLANBUDGET_ROOT")
	id := os.Getenv("PLANBUDGET_ID")
	cap, _ := strconv.Atoi(os.Getenv("PLANBUDGET_CAP"))
	s := service(100)
	if ready := os.Getenv("PLANBUDGET_READY"); ready != "" {
		s.beforeCommit = func() {
			if e := os.WriteFile(ready, []byte("held"), 0600); e != nil {
				panic(e)
			}
			end := time.Now().Add(4 * time.Second)
			for {
				if _, e := os.Stat(os.Getenv("PLANBUDGET_RELEASE")); e == nil {
					return
				}
				if time.Now().After(end) {
					panic("release timeout")
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}
	if os.Getenv("PLANBUDGET_KIND") == "ask" {
		d, e := s.Admit(context.Background(), root, req(id), policy(cap))
		if e != nil {
			fmt.Print("CODE:" + Code(e))
		} else {
			fmt.Printf("UNITS:%d", d.ChargedUnits)
		}
		return
	}
	q := plan(id, 2)
	if shared := os.Getenv("PLANBUDGET_SHARED"); shared != "" {
		q.Slots[0].ID = shared
	}
	d, e := s.AdmitPlan(context.Background(), root, q, policy(cap))
	if e != nil {
		fmt.Print("CODE:" + Code(e))
	} else {
		fmt.Printf("UNITS:%d", d.ChargedUnits)
	}
}
func planHelper(root, id, kind string, cap int, shared string) *exec.Cmd {
	c := exec.Command(os.Args[0], "-test.run=^TestPlanProcessHelper$")
	c.Env = append(os.Environ(), "PLANBUDGET_HELPER=1", "PLANBUDGET_ROOT="+root, "PLANBUDGET_ID="+id, "PLANBUDGET_KIND="+kind, "PLANBUDGET_CAP="+strconv.Itoa(cap), "PLANBUDGET_SHARED="+shared)
	return c
}
func TestMixedProcessesConsumeOneAtomicPool(t *testing.T) {
	root := t.TempDir()
	// Establish a real durable batch before racing: otherwise asks can take
	// every slot and the test never observes batch charging at all.
	seed, err := planHelper(root, "eng_seed_plan", "plan", 6, "").CombinedOutput()
	if err != nil || !strings.Contains(string(seed), "UNITS:3") {
		t.Fatalf("known batch positive: %s %v", seed, err)
	}
	results := make(chan string, 10)
	for i := 0; i < 10; i++ {
		kind := "ask"
		if i < 2 {
			kind = "plan"
		}
		c := planHelper(root, fmt.Sprintf("eng_worker_%d", i), kind, 6, "")
		go func() {
			b, e := c.CombinedOutput()
			if e != nil {
				results <- "process_error:" + string(b)
				return
			}
			results <- string(b)
		}()
	}
	units := 3
	for i := 0; i < 10; i++ {
		s := <-results
		if strings.Contains(s, "UNITS:") {
			var n int
			fmt.Sscanf(s, "UNITS:%d", &n)
			units += n
		} else if !strings.Contains(s, "CODE:budget_exceeded") {
			t.Fatal(s)
		}
	}
	st, e := service(100).snapshot(context.Background(), root)
	if e != nil || units != 6 || len(st.Tickets) != 6 {
		t.Fatal("atomic pool overspent or positive grants lost", units, st, e)
	}
	for _, g := range st.Plans {
		if g.ChargedUnits != 3 {
			t.Fatal("partial batch persisted", g)
		}
	}
}
func TestPlanProcessesRejectSamePlanAndSharedSlot(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprint(same), func(t *testing.T) {
			root := t.TempDir()
			alias := filepath.Join(t.TempDir(), "alias")
			requireAskbudgetSymlink(t, root, alias)
			out := make(chan string, 2)
			for i := 0; i < 2; i++ {
				id := "eng_one"
				if !same {
					id = fmt.Sprintf("eng_parent_%d", i)
				}
				path := root
				if i == 1 {
					path = alias
				}
				c := planHelper(path, id, "plan", 24, "eng_shared")
				go func() {
					b, e := c.CombinedOutput()
					if e != nil {
						out <- "process_error"
						return
					}
					out <- string(b)
				}()
			}
			grants, duplicates := 0, 0
			for i := 0; i < 2; i++ {
				s := <-out
				if strings.Contains(s, "UNITS:3") {
					grants++
				} else if strings.Contains(s, "budget_already_admitted") {
					duplicates++
				} else {
					t.Fatal(s)
				}
			}
			st, e := service(100).snapshot(context.Background(), root)
			if e != nil || grants != 1 || duplicates != 1 || len(st.Plans) != 1 || len(st.Tickets) != 3 {
				t.Fatal("duplicate plan/member minted new permit", grants, duplicates, st, e)
			}
		})
	}
}

func TestPlanTransactionHoldsSameKernelLock(t *testing.T) {
	root := t.TempDir()
	signals := t.TempDir()
	ready := filepath.Join(signals, "ready")
	release := filepath.Join(signals, "release")
	first := planHelper(root, "eng_first", "plan", 3, "")
	first.Env = append(first.Env, "PLANBUDGET_READY="+ready, "PLANBUDGET_RELEASE="+release)
	if e := first.Start(); e != nil {
		t.Fatal(e)
	}
	defer first.Process.Kill()
	defer os.WriteFile(release, []byte("go"), 0600)
	waitFile(t, ready)
	second := planHelper(root, "eng_second", "plan", 3, "")
	done := make(chan string, 1)
	go func() { b, e := second.CombinedOutput(); done <- fmt.Sprintf("%s|%v", b, e) }()
	select {
	case out := <-done:
		t.Fatal("batch escaped held kernel lock", out)
	case <-time.After(100 * time.Millisecond):
	}
	os.WriteFile(release, []byte("go"), 0600)
	if e := first.Wait(); e != nil {
		t.Fatal(e)
	}
	select {
	case out := <-done:
		if !strings.Contains(out, "budget_exceeded") {
			t.Fatal(out)
		}
	case <-time.After(5 * time.Second):
		second.Process.Kill()
		t.Fatal("contender timeout")
	}
	st, e := service(100).snapshot(context.Background(), root)
	if e != nil || len(st.Tickets) != 3 || len(st.Plans) != 1 {
		t.Fatal("batch overwrote concurrent reservation", st, e)
	}
}
