package main

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
)

func TestARefusalSaysWhetherTheAskWasCounted(t *testing.T) {
	for _, tc := range []struct {
		err  askbudget.Error
		id   string
		want string
	}{
		{askbudget.Error{Code: "budget_locked"}, "", "nothing was started or counted, so you can ask again"},
		{askbudget.Error{Code: "budget_locked", Job: "eng_stuck"}, "", "run peer ack eng_stuck"},
		{askbudget.Error{Code: "budget_deadline_exceeded"}, "", "nothing was started or counted, so you can ask again"},
		{askbudget.Error{Code: "budget_deadline_exceeded", Uncertain: true}, "", "before another request"},
		{askbudget.Error{Code: "budget_deadline_exceeded"}, "eng_counted", "before another request"},
		{askbudget.Error{Code: "budget_io_error"}, "", "before another request"},
	} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		reportAskTransaction(out, errout, false, &engage.AskTransactionError{Cause: &tc.err, EngagementID: tc.id})
		if said := readFile(t, errout.Name()); !strings.Contains(said, tc.want) {
			t.Errorf("%+v %s: said %q, want %q", tc.err, tc.id, said, tc.want)
		}
	}
}
