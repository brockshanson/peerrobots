package main

import "testing"

func TestDetachFlagsGiveWindowsWorkersAHiddenConsole(t *testing.T) {
	for _, breakaway := range []bool{false, true} {
		flags := windowsDetachFlags(breakaway)
		if flags&winDetachedProcess != 0 {
			t.Fatalf("breakaway=%v: worker flags %#x include DETACHED_PROCESS; its console children would each open a window", breakaway, flags)
		}
		if flags&winCreateNoWindow == 0 || flags&winCreateNewProcessGroup == 0 {
			t.Fatalf("breakaway=%v: worker flags %#x, want CREATE_NO_WINDOW and CREATE_NEW_PROCESS_GROUP", breakaway, flags)
		}
		if got := flags&winCreateBreakawayFromJob != 0; got != breakaway {
			t.Fatalf("breakaway=%v: CREATE_BREAKAWAY_FROM_JOB set=%v", breakaway, got)
		}
	}
}
