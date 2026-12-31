package engage

import (
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type Preview struct {
	Reach   role.Reach
	Policy  role.Limits
	Allowed role.Allowed
	Caller  role.Limits
	Project string
	Notes   []string
	Opens   []string
	Closes  []string
}

// PreviewLaunch runs the checks that Ask and Hire make before they record anything.
func PreviewLaunch(verb string, launcher driver.Launcher, r *role.Role, getenv func(string) string, repo, model, effort string) (Preview, error) {
	request := launchRequest(verb)
	var rules launchRules
	var err error
	if verb == "hire" {
		rules, err = checkHireLaunch(HireOptions{Role: r, Getenv: getenv, RepoRoot: repo, ModelRequested: model, EffortRequested: effort, Stderr: io.Discard}, launcher)
	} else {
		opts := normalizeAskOptions(AskOptions{Role: r, BudgetGetenv: getenv, Source: &registry.Source{}, FenceRequest: request, ModelRequested: model, EffortRequested: effort, Stderr: io.Discard})
		rules, err = checkAskLaunch(opts, launcher)
	}
	if !rules.checked {
		return Preview{}, err
	}
	granted, fenceErr := grantWriteLimited(launcher, string(launcher.Seat()), request, false)
	if err == nil {
		err = fenceErr
	}
	p := Preview{Reach: rules.reach(verb, launcher, request, granted), Policy: rules.policy, Allowed: rules.allowed, Caller: rules.caller.Limits, Project: repo, Notes: rules.notes}
	if verb == "hire" && p.Reach.Bounds["read"].Word == role.ReadBuild {
		var closed strings.Builder
		e := &driver.Engagement{Workdir: &repo}
		opened, openErr := openForBuild(e, role.ReadBuild, repo, getenv, &closed)
		if openErr != nil {
			if err == nil {
				err = openErr
			}
			return p, err
		}
		if opensBuildReads(launcher) {
			p.Opens, p.Closes = opened.open, e.CloseAlso
		} else {
			p.Notes = append(p.Notes, "peer opens no more folders for this agent here, so hire_reads does nothing; the agent's own sandbox decides which build tools it reaches")
			closed.Reset()
		}
		for line := range strings.Lines(closed.String()) {
			p.Notes = append(p.Notes, strings.TrimSpace(strings.TrimPrefix(line, "peer: ")))
		}
	}
	if rules.view != nil {
		p.Project = rules.view.Dir
	}
	return p, err
}

func opensBuildReads(launcher driver.Launcher) bool {
	opener, ok := launcher.(driver.BuildOpener)
	return !ok || opener.OpensBuildReads()
}

// HeldLimits says which limits something enforced. A limit whose state the record doesn't say is absent.
func HeldLimits(row *registry.Row) map[string]bool {
	enforced := func(s fence.Slat) bool { return row.Fence[s].Enforcement == fence.Enforced }
	held := map[string]bool{
		"read": enforced(fence.SlatFS), "write": enforced(fence.SlatFS), "services": enforced(fence.SlatServices), "secrets": enforced(fence.SlatSecrets),
		"ledger": enforced(fence.SlatLedger) || row.Fence[fence.SlatLedger].Enforcement == fence.Brokered,
	}
	for _, half := range row.Fence[fence.SlatNet].SubClaims {
		ok := half.Enforcement == fence.Enforced && half.Mode == "deny"
		switch half.Name {
		case fence.SubNetLocal:
			held["net"] = ok || len(fence.SitesOnly(row.Fence[fence.SlatNet])) > 0
		case fence.SubNetMediated:
			held["web"] = ok
		}
	}
	if row.PostRunFenceDowngrade != nil {
		for name := range held {
			held[name] = false
		}
	}
	return held
}

type turnReach struct {
	reach     role.Reach
	granted   fence.Profile
	hireReads []string
}

func (t turnReach) saveTo(row *registry.Row) {
	listed := slices.Clone(row.HireReads)
	row.HireReads = t.hireReads
	if row.Grant == nil {
		return
	}
	wide := registry.Widest{Grant: row.Grant}
	if row.Widest != nil {
		wide = *row.Widest
		listed = append(listed, wide.HireReads...)
	}
	wide.Grant = role.Wider(wide.Grant, t.reach.Grant())
	before, now := HeldLimits(row), HeldLimits(&registry.Row{Fence: t.granted})
	loose := slices.Clone(wide.NotHeld)
	for _, name := range role.LimitNames() {
		if before[name] && !now[name] && !slices.Contains(loose, name) {
			loose = append(loose, name)
		}
	}
	wide.NotHeld, wide.HireReads = loose, nil
	if slices.ContainsFunc(listed, func(place string) bool { return !slices.Contains(t.hireReads, place) }) {
		listed = append(listed, t.hireReads...)
		slices.Sort(listed)
		wide.HireReads = slices.Compact(listed)
	}
	row.Widest = nil
	if !maps.Equal(wide.Grant, row.Grant) || len(wide.NotHeld) > 0 || len(wide.HireReads) > 0 {
		row.Widest = &wide
	}
}

func HiddenRefusal(verb string, launcher driver.Launcher, policy role.Limits, files hidden.Files) error {
	return launchRules{policy: policy, hidden: files}.checkHidden(verb, launcher, "")
}
