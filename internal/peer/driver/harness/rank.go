package harness

import "github.com/peerrobots/peerrobots/internal/peer/fence"

var slatRankTable = map[fence.Slat]map[string]int{
	fence.SlatFS:       {"readonly": 0, "worktree": 1, "live": 2},
	fence.SlatLedger:   {"none": 0, "read": 1, "write": 2},
	fence.SlatNet:      {"deny": 0, "allow": 1},
	fence.SlatServices: {"deny": 0, "allow": 1},
	fence.SlatSecrets:  {"deny": 0, "inherit": 1},
}

func slatRank(slat fence.Slat, mode string) int {
	if r, ok := slatRankTable[slat][mode]; ok {
		return r
	}
	return -1
}
