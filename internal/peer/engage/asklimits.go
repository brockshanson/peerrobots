package engage

import (
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

// AskLimits reports what an ask without a role starts with: the read limit, or
// "" for none, and the limits the seat grants under it.
func AskLimits(getenv func(string) string, launcher driver.Launcher) (string, fence.Profile, error) {
	rules, err := loadLaunchRules(getenv, nil)
	if err != nil {
		rules = launchRules{}
	}
	request := DefaultAskRequest()
	rules.startInOwnFence(launcher)
	rules.startWithProject(launcher, request)
	rules.apply("ask", launcher)
	granted, err := launcher.Fence(request)
	if err != nil {
		return "", nil, err
	}
	limit := rules.readLimit("ask")
	if own, ok := launcher.(interface{ ReadsOnlyOwnFolder() bool }); limit == "" && rules.policy["read"] != "anything" && ok && own.ReadsOnlyOwnFolder() {
		limit = role.ReadWorktree
	}
	if granted[fence.SlatFS].Enforcement != fence.Enforced || limit != "" && !limitReads("ask", launcher, limit) {
		limit = ""
	}
	return limit, granted, nil
}

func HireReads(getenv func(string) string, launcher driver.Launcher) string {
	rules, err := loadLaunchRules(getenv, nil)
	if err != nil {
		rules = launchRules{}
	}
	rules.startInOwnFence(launcher)
	rules.startWithBuild(launcher, defaultHireRequest())
	return rules.readLimit("hire")
}
