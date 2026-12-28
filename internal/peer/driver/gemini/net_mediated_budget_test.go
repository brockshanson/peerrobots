package gemini

import (
	"errors"
	"sync"
	"testing"
)

func TestNetMediatedBudgetsIndependent(t *testing.T) {
	a, b := newNetMediatedLegBudget(), newNetMediatedLegBudget()
	for leg := 1; leg <= netMediatedMaxLegs; leg++ {
		for _, budget := range []*netMediatedLegBudget{a, b} {
			n, err := budget.charge()
			if err != nil || n != leg {
				t.Fatalf("independent leg %d: n=%d err=%v", leg, n, err)
			}
		}
	}
}

func TestNetMediatedBudgetAttemptsAndSublegs(t *testing.T) {
	budget := newNetMediatedLegBudget()
	calls := 0
	invoke := func() error {
		if _, err := budget.charge(); err != nil {
			return err
		}
		calls++
		return errors.New("fake provider failed")
	}
	for _, name := range []string{"subleg", "retry"} {
		t.Run(name, func(t *testing.T) {
			for i := 0; i < 4; i++ {
				if err := invoke(); err == nil {
					t.Fatal("fake error lost")
				}
			}
		})
	}
	if calls != 8 {
		t.Fatalf("attempts=%d", calls)
	}
	if err := invoke(); err == nil || calls != 8 {
		t.Fatalf("ninth invocation escaped: calls=%d error=%v", calls, err)
	}
	if n, err := budget.charge(); err == nil || n != 9 {
		t.Fatalf("exhausted n=%d err=%v", n, err)
	}
}

func TestNetMediatedBudgetsConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		budget := newNetMediatedLegBudget()
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := budget.charge(); err != nil {
					t.Errorf("independent concurrent charge: %v", err)
				}
			}()
		}
	}
	wg.Wait()
}
