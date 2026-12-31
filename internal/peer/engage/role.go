package engage

import (
	"errors"
	"fmt"
	"io"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type launchRules struct {
	role      *role.Role
	policy    role.Limits
	allowed   role.Allowed
	caller    role.Caller
	hidden    hidden.Files
	checked   bool
	limit     string
	fence     string
	workdir   string
	view      *project.View
	named     *project.Place
	notes     []string
	hireReads []string
}

func (r launchRules) empty() bool { return r.role == nil && r.policy == nil && r.caller.Limits == nil }

func (r launchRules) states(limit, word string) bool {
	return r.role != nil && r.role.Limits[limit] == word || r.policy[limit] == word || r.caller.Limits[limit] == word
}

func (r launchRules) readLimit(verb string) string {
	switch {
	case r.limit != "":
		return r.limit
	case r.states("read", role.ReadWorktree), r.states("read", role.ReadProject) && verb == "hire":
		return role.ReadWorktree
	case r.states("read", role.ReadProject):
		return role.ReadProject
	}
	return ""
}

const ownFence = "own_fence"

func (r *launchRules) startInOwnFence(launcher driver.Launcher) {
	if fencer, ok := launcher.(driver.OwnFencer); ok && fencer.UseOwnFence() {
		r.fence = ownFence
	}
}

func (r launchRules) secretsLimit() string {
	switch {
	case r.states("secrets", "none"):
		return "none"
	case r.policy["secrets"] == "anything":
		return ""
	}
	return r.fence
}

func (r launchRules) secretsLimitFor(row *registry.Row) string {
	if row.SecretsLimit == "none" {
		return "none"
	}
	r.fence = row.SecretsLimit
	return r.secretsLimit()
}

func (r launchRules) apply(verb string, launcher driver.Launcher) {
	_ = setLimits(verb, launcher, r.readLimit(verb), r.secretsLimit(), r.role.SearchesWeb(), r.role.Sites())
}

func setLimits(verb string, launcher driver.Launcher, read, secrets string, web bool, sites []string) error {
	if resetter, ok := launcher.(driver.LimitResetter); ok {
		resetter.ResetLimits()
	}
	if limiter, ok := launcher.(driver.SecretsLimiter); ok && secrets == "none" {
		limiter.LimitSecrets()
	}
	if fencer, ok := launcher.(driver.OwnFencer); ok && secrets == ownFence {
		fencer.UseOwnFence()
	}
	var failed error
	if read != "" && !limitReads(verb, launcher, read) {
		failed = fmt.Errorf("%s cannot limit reads to the %s, as this %s requires", launcher.Seat(), read, verb)
	}
	if web {
		lendSearch(launcher)
	}
	if web && !searchWeb(launcher) && failed == nil {
		failed = fmt.Errorf("%s cannot search the web here, as this %s requires", launcher.Seat(), verb)
	}
	if err := openSites(launcher, sites); err != nil && failed == nil {
		failed = fmt.Errorf("%s cannot open named sites, as this %s requires: %w", launcher.Seat(), verb, err)
	}
	if err := savedSecrets(launcher); err != nil && secrets == "none" && failed == nil {
		failed = fmt.Errorf("%s cannot keep other programs' secrets out, as this %s requires: %w", launcher.Seat(), verb, err)
	}
	return failed
}

func savedSecrets(launcher driver.Launcher) error {
	if reporter, ok := launcher.(driver.ReachReporter); ok && !reporter.LaunchReach().RunsCommands {
		return nil
	}
	return procwall.CheckSaved()
}

func openSites(launcher driver.Launcher, sites []string) error {
	if len(sites) == 0 {
		return nil
	}
	if opener, ok := launcher.(driver.SiteOpener); ok {
		return opener.OpenSites(sites)
	}
	if reporter, ok := launcher.(driver.ReachReporter); ok && !reporter.LaunchReach().RunsCommands {
		return errors.New("it runs no commands, so nothing would use them")
	}
	return errors.New("peer cannot hold its commands to a list of sites")
}

func (r *launchRules) follow(row *registry.Row) {
	limit := r.readLimit(row.Verb)
	switch {
	case limit == role.ReadWorktree:
	case row.ReadLimit == role.ReadBuild && r.policy["read"] == "anything":
	case row.ReadLimit != "":
		limit = row.ReadLimit
	case limit != "" && row.Project == nil:
		limit = role.ReadWorktree
	}
	r.limit = limit
}

func (r launchRules) addTo(row *registry.Row, launcher driver.Launcher) {
	secrets := r.secretsLimitFor(row)
	if r.limit != row.ReadLimit || secrets != row.SecretsLimit {
		_ = setLimits(row.Verb, launcher, r.limit, secrets, row.WebSearch, row.NetSites)
	}
}

func searchWeb(launcher driver.Launcher) bool {
	searcher, ok := launcher.(driver.WebSearcher)
	return ok && searcher.SearchWeb()
}

func applyRow(row *registry.Row, launcher driver.Launcher) error {
	return setLimits(row.Verb, launcher, row.ReadLimit, row.SecretsLimit, row.WebSearch, row.NetSites)
}

func limitReads(verb string, launcher driver.Launcher, word string) bool {
	if verb == "hire" {
		if keeper, ok := launcher.(driver.BuildReader); ok && word == role.ReadBuild {
			return keeper.KeepsJobReads()
		}
		limiter, ok := launcher.(driver.JobReadLimiter)
		return ok && limiter.LimitJobReads()
	}
	if word == role.ReadProject {
		reader, ok := launcher.(driver.ProjectReader)
		return ok && reader.ReadProject()
	}
	limiter, ok := launcher.(driver.ReadLimiter)
	return ok && limiter.LimitReads()
}

func warnStrayPolicy(getenv func(string) string, stderr io.Writer) {
	if dir, err := role.Dir(getenv); err == nil && stderr != nil {
		if warning := role.StrayPolicy(dir); warning != "" {
			fmt.Fprintf(stderr, "peer: %s\n", warning)
		}
	}
}

func loadLaunchRules(getenv func(string) string, r *role.Role) (launchRules, error) {
	dir, err := role.Dir(getenv)
	if err != nil {
		return launchRules{}, err
	}
	policy, err := role.LoadPolicy(dir)
	if err != nil {
		return launchRules{}, err
	}
	allowed, err := role.LoadAllowed(dir)
	if err != nil {
		return launchRules{}, err
	}
	hireReads, err := role.LoadHireReads(dir)
	if err != nil {
		return launchRules{}, err
	}
	caller, err := role.CallerFrom(getenv)
	if err != nil {
		return launchRules{}, err
	}
	if caller.Limits == nil && r != nil && r.ByCaller {
		caller.Limits = role.UnstatedLimits()
	}
	files, err := hidden.From(getenv).Get()
	if err != nil {
		return launchRules{}, err
	}
	return launchRules{role: r, policy: policy, allowed: allowed, caller: caller, hidden: files, hireReads: hireReads, checked: true}, nil
}

func (r launchRules) checkModel(verb, seat, model, effort string) error {
	if refusal := r.allowed.Check(r.role, verb, seat, model, effort); refusal != nil {
		return refusal
	}
	return nil
}

func (r launchRules) checkHireModels(opts HireOptions, launcher driver.Launcher) error {
	if err := r.checkModel("hire", string(launcher.Seat()), opts.ModelRequested, opts.EffortRequested); err != nil || opts.Voices < 2 {
		return err
	}
	judge := HireJudge{Seat: DefaultHireJudge}
	if opts.JudgeChoice != nil {
		judge = *opts.JudgeChoice
	}
	if judge.Seat != DefaultHireJudge {
		return nil
	}
	if judge.Model == "" {
		judge.Model = gate.DefaultJudgeModel
	}
	if refusal := r.allowed.Check(nil, "hire", judge.Seat, judge.Model, ""); refusal != nil {
		refusal.Reason += "; it would judge the attempts, so ask for one attempt, or choose a judge with --judge"
		return refusal
	}
	return nil
}

func (r launchRules) checkJobFolder(row *registry.Row, launcher driver.Launcher) error {
	dir := ""
	if row.Workdir != nil {
		dir = *row.Workdir
	}
	if err := r.checkHidden(row.Verb, launcher, dir); err != nil || dir == "" || row.Verb != "hire" && !ownsScratch(row) {
		return err
	}
	if place := r.hidden.NamedIn(dir); place != "" {
		return &role.Refusal{Code: role.CodePolicyNotHeld, Seat: row.Seat, Verb: row.Verb, Subject: "hidden", Policy: r.policy,
			Reason: "policy.yaml hides " + place + ", which is inside this job's own folder, and not every agent can keep a file hidden where it may write; keep that file somewhere else"}
	}
	path, err := r.hidden.Patterns.In(dir)
	if err == nil && path == "" {
		return nil
	}
	reason := "policy.yaml hides " + path + " by a pattern, and it is inside this job's own folder, where not every agent can keep a file hidden; move or delete that file"
	if err != nil {
		reason = "policy.yaml hides files by a pattern, and peer could not look for them in this job's own folder: " + err.Error()
	}
	return &role.Refusal{Code: role.CodePolicyNotHeld, Seat: row.Seat, Verb: row.Verb, Subject: "hidden", Policy: r.policy, Reason: reason}
}

func (r launchRules) checkCommitted(seat, repo, commit string) error {
	named, patterns := r.hidden.Named(), r.hidden.Patterns
	if len(named) == 0 && len(patterns) == 0 {
		return nil
	}
	var commits []string
	if commit != "" {
		commits = []string{commit}
	}
	git := project.GitOf(repo)
	path, err := project.Committed(git, named, commits...)
	if err == nil && path == "" {
		path, err = project.CommittedMatch(git, patterns, commits...)
	}
	reason := ""
	switch {
	case err != nil:
		reason = "policy.yaml hides more files, and a hire can read every commit of this repository: " + err.Error()
	case path != "":
		reason = "policy.yaml hides " + path + ", but this repository's Git history, or that of one it borrows from, holds it, and a hire can read every commit; to hire here, take that entry out of hidden.also"
	default:
		return nil
	}
	return &role.Refusal{Code: role.CodePolicyNotHeld, Seat: seat, Verb: "hire", Subject: "hidden", Policy: r.policy, Reason: reason}
}

func (r launchRules) checkHidden(verb string, launcher driver.Launcher, dir string) error {
	refuse := func(code, reason string) error {
		return &role.Refusal{Code: code, Seat: string(launcher.Seat()), Verb: verb, Subject: "hidden", Reason: reason, Policy: r.policy}
	}
	if place := r.hidden.Holds(dir); place != "" {
		return refuse(role.CodeFolderHidden, "the job's folder is inside "+place+", which peer hides from every peer; to allow it, list that path under hidden.open in policy.yaml")
	}
	if coverer, ok := launcher.(hidden.Coverer); ok && coverer.HidesWithMounts() {
		if c, in := r.hidden.CoverOver(dir); in {
			return refuse(role.CodeFolderHidden, "the job's folder is inside "+c.Folder+", which peer hides from this agent because "+c.SignIn+" is there; use another folder, or to let agents read that file, list it under hidden.open in policy.yaml")
		}
	}
	if len(r.hidden.Also) == 0 {
		return nil
	}
	if hider, ok := launcher.(hidden.Hider); !ok || !hider.HidesFiles() {
		return refuse(role.CodePolicyNotHeld, "policy.yaml lists more files to hide, and nothing tested keeps this agent from reading them here")
	}
	if granted, _ := launcher.Fence(launchRequest(verb)); granted[fence.SlatFS].Enforcement != fence.Enforced {
		return refuse(role.CodePolicyNotHeld, "policy.yaml lists more files to hide, and this agent's sandbox was not tested on the installed version")
	}
	if names := r.hidden.Patterns.Names(); len(names) > 0 {
		if limit := r.readLimit(verb); limit == "" || !limitReads(verb, launcher, limit) {
			return refuse(role.CodePolicyNotHeld, fmt.Sprintf("policy.yaml hides %s in the project, and this %s can read files anywhere, where peer does not look for them; add read: project to policy.yaml, or start the pattern with a folder, such as ~/work/**/%s", names[0].Text, verb, names[0].Text))
		}
	}
	return nil
}

func launchRequest(verb string) fence.Request {
	if verb == "hire" {
		return defaultHireRequest()
	}
	return DefaultAskRequest()
}

func (r launchRules) check(verb string, launcher driver.Launcher, request fence.Request, granted fence.Profile) error {
	if r.empty() {
		return nil
	}
	if refusal := role.CheckFor(r.role, r.policy, r.caller.Limits, r.reach(verb, launcher, request, granted)); refusal != nil {
		return refusal
	}
	return nil
}

// LaunchReach reports what one launch under r and policy can touch, without a model call.
func LaunchReach(verb string, launcher driver.Launcher, r *role.Role, policy, caller role.Limits) role.Reach {
	request := launchRequest(verb)
	rules := launchRules{role: r, policy: policy, caller: role.Caller{Limits: caller}}
	rules.startInOwnFence(launcher)
	if verb == "ask" {
		rules.startWithProject(launcher, request)
	} else {
		rules.startWithBuild(launcher, request)
	}
	rules.apply(verb, launcher)
	granted, _ := launcher.Fence(request)
	return rules.reach(verb, launcher, request, granted)
}

func (r launchRules) reach(verb string, launcher driver.Launcher, request fence.Request, granted fence.Profile) role.Reach {
	reach := reachOf(verb, launcher, request, granted, r.readLimit(verb))
	if err := openSites(launcher, r.role.Sites()); err != nil {
		reach.NoSites = err.Error()
	}
	if err := savedSecrets(launcher); err != nil {
		reach.NoSecrets = err.Error()
	}
	return reach
}

func (r launchRules) grant(verb string, launcher driver.Launcher, request fence.Request, granted fence.Profile) role.Limits {
	return reachOf(verb, launcher, request, granted, r.readLimit(verb)).Grant()
}

// The policy may have tightened since this run was admitted, so the narrower limits win.
func callerForTurn(row *registry.Row, launcher driver.Launcher, granted fence.Profile, read string) role.Caller {
	current := reachOf(row.Verb, launcher, row.FenceRequest, granted, read).Grant()
	return role.Caller{ID: row.EngagementID, Limits: role.Narrower(row.Grant, current)}
}

func reachOfTurn(row *registry.Row, launcher driver.Launcher, granted fence.Profile, read string, reads *buildReads) turnReach {
	t := turnReach{reach: reachOf(row.Verb, launcher, row.FenceRequest, granted, read), granted: granted}
	if reads != nil && opensBuildReads(launcher) {
		t.hireReads = reads.listed
	}
	return t
}

// CheckAsk refuses an ask that its role or the operator's policy does not
// allow, for a caller that does other work before the ask is recorded.
func CheckAsk(opts AskOptions, launcher driver.Launcher) error {
	_, err := checkAskLaunch(normalizeAskOptions(opts), launcher)
	return err
}

func reachOf(verb string, launcher driver.Launcher, request fence.Request, granted fence.Profile, readLimit string) role.Reach {
	reach := role.Reach{Seat: string(launcher.Seat()), Verb: verb, Bounds: map[string]role.Bound{
		"read": {Word: "anything", Held: true},
	}}
	if advisor, ok := launcher.(driver.LimitAdvisor); ok {
		reach.Advice = advisor.LimitAdvice()
	}
	enforced := func(s fence.Slat) bool { return granted[s].Enforcement == fence.Enforced }
	if readLimit != "" && enforced(fence.SlatFS) && limitReads(verb, launcher, readLimit) {
		reach.Bounds["read"] = role.Bound{Word: readLimit, Held: true}
	}
	closed := func(mode string) string {
		if mode == "deny" {
			return "none"
		}
		return "anything"
	}

	write := role.Bound{Word: "anything"}
	if reporter, ok := launcher.(driver.ReachReporter); ok && request[fence.SlatFS] == "worktree" {
		can := reporter.LaunchReach()
		reach.Commands, reach.OpensNoFiles = can.RunsCommands, can.OpensNoFiles
		write.Held = enforced(fence.SlatFS)
		switch {
		case !can.WritesWorkdir:
			write.Word = "none"
		case verb == "hire":
			write.Word = "worktree"
		default:
			write.Word = "scratch"
		}
	}
	reach.Bounds["write"] = write
	reach.Bounds["services"] = role.Bound{Word: closed(request[fence.SlatServices]), Held: enforced(fence.SlatServices)}
	reach.Bounds["secrets"] = role.Bound{Word: closed(request[fence.SlatSecrets]), Held: enforced(fence.SlatSecrets)}
	ledger := granted[fence.SlatLedger].Enforcement
	reach.Bounds["ledger"] = role.Bound{Word: request[fence.SlatLedger], Held: ledger == fence.Enforced || ledger == fence.Brokered}
	for _, half := range granted[fence.SlatNet].SubClaims {
		held := half.Enforcement == fence.Enforced && half.Mode == "deny" && request[fence.SlatNet] == "deny"
		switch half.Name {
		case fence.SubNetLocal:
			reach.Bounds["net"] = role.Bound{Word: closed(request[fence.SlatNet]), Held: held}
			if reach.Sites = fence.SitesOnly(granted[fence.SlatNet]); len(reach.Sites) > 0 {
				reach.Bounds["net"] = role.Bound{Word: role.SitesWord(reach.Sites), Held: true}
			}
		case fence.SubNetMediated:
			word := "off"
			if !held && (half.Mode != "deny" || request[fence.SlatNet] != "deny") {
				word = "on"
			}
			reach.Bounds["web"] = role.Bound{Word: word, Held: held}
			reach.Searches = fence.SearchOnly(granted[fence.SlatNet])
		}
	}
	return reach
}

func checkAskLaunch(opts AskOptions, launcher driver.Launcher) (launchRules, error) {
	warnStrayPolicy(budgetEnv(opts), opts.Stderr)
	rules, err := loadLaunchRules(budgetEnv(opts), opts.Role)
	if err != nil {
		return rules, err
	}
	if err := rules.checkModel("ask", string(launcher.Seat()), opts.ModelRequested, opts.EffortRequested); err != nil {
		return rules, err
	}
	rules.startInOwnFence(launcher)
	rules.workdir = opts.Workdir
	rules.startWithProject(launcher, opts.FenceRequest)
	if rules.readLimit("ask") == role.ReadProject {
		rules.openProject(opts, launcher)
	} else if rules.readLimit("ask") == "" {
		rules.nameProject(opts, launcher)
	}
	rules.apply("ask", launcher)
	if err := rules.checkHidden("ask", launcher, opts.Workdir); err != nil || rules.empty() {
		return rules, err
	}
	granted, _ := launcher.Fence(opts.FenceRequest)
	if err := rules.check("ask", launcher, opts.FenceRequest, granted); err != nil {
		return rules, err
	}
	if can := launchReach(launcher); can.OpensNoFiles {
		if reason := attachmentRefusal(opts.Request, opts.Attachments, can.TextInPrompt); reason != "" {
			return rules, &role.Refusal{Code: role.CodeNeedUnmet, Role: opts.Role.Name, Seat: string(launcher.Seat()), Verb: "ask", Subject: "attachments",
				Reason: reason, By: opts.Role, Policy: rules.policy}
		}
	}
	return rules, nil
}

func launchReach(launcher driver.Launcher) driver.LaunchReach {
	if reporter, ok := launcher.(driver.ReachReporter); ok {
		return reporter.LaunchReach()
	}
	return driver.LaunchReach{}
}

func checkHireLaunch(opts HireOptions, launcher driver.Launcher) (launchRules, error) {
	if opts.rules.checked {
		return opts.rules, nil
	}
	warnStrayPolicy(opts.Getenv, opts.Stderr)
	rules, err := loadLaunchRules(opts.Getenv, opts.Role)
	if err != nil {
		return rules, err
	}
	if err := rules.checkHireModels(opts, launcher); err != nil {
		return rules, err
	}
	request := defaultHireRequest()
	if !opts.Unfenced {
		rules.startInOwnFence(launcher)
		rules.startWithBuild(launcher, request)
	}
	rules.apply("hire", launcher)
	if err := rules.checkHidden("hire", launcher, opts.RepoRoot); err != nil {
		return rules, err
	}
	if err := rules.checkCommitted(string(launcher.Seat()), opts.RepoRoot, opts.BaseRef); err != nil {
		return rules, err
	}
	if err := rules.checkBorrowed(string(launcher.Seat()), opts.RepoRoot, opts.Getenv); err != nil {
		return rules, err
	}
	if opts.Stderr != nil {
		rules.tellNotes(string(launcher.Seat()), opts.Stderr)
	}
	if rules.empty() {
		return rules, nil
	}
	if opts.Unfenced {
		request[fence.SlatFS] = "live"
	}
	granted, _ := launcher.Fence(request)
	return rules, rules.check("hire", launcher, request, granted)
}

// recheckLaunch holds a background worker to its role and the policy again: the seat's program can have changed since the job was accepted.
func recheckLaunch(getenv func(string) string, row *registry.Row, launcher driver.Launcher, repo string) (fence.Profile, error) {
	recorded, err := recordedRole(row)
	if err != nil {
		return nil, err
	}
	rules, err := loadLaunchRules(getenv, recorded)
	if err != nil {
		return nil, err
	}
	if err := rules.checkModel(row.Verb, row.Seat, row.ModelRequested, row.EffortRequested); err != nil {
		return nil, err
	}
	rules.follow(row)
	row.ReadLimit = rules.limit
	row.SecretsLimit = rules.secretsLimitFor(row)
	_ = applyRow(row, launcher)
	if err := rules.checkJobFolder(row, launcher); err != nil {
		return nil, err
	}
	if row.Verb == "hire" {
		if err := rules.checkCommitted(row.Seat, repo, row.BaseCommit); err != nil {
			return nil, err
		}
		if err := rules.checkBorrowed(row.Seat, repo, getenv); err != nil {
			return nil, err
		}
	}
	granted, err := grantWriteLimited(launcher, row.Seat, row.FenceRequest, true)
	if err != nil {
		return granted, err
	}
	localLedgerGrant(row, granted)
	if err := rules.check(row.Verb, launcher, row.FenceRequest, granted); err != nil {
		return granted, err
	}
	if fs := granted[fence.SlatFS]; fs.Enforcement == fence.Honor && row.Fence[fence.SlatFS].Enforcement != fence.Honor && !runsUntested(launcher) {
		return granted, UnenforcedFenceError{Seat: row.Seat, Detail: fs.Detail}
	}
	row.Fence, row.FenceBasis = granted, fence.BasisApplied
	return granted, nil
}

func roleRecord(r *role.Role) *registry.RoleRecord {
	if r == nil {
		return nil
	}
	record := &registry.RoleRecord{Name: r.Name, SHA256: r.SHA256, Text: r.Text}
	if r.ByCaller {
		record.DefinedBy = "caller"
	}
	return record
}

func recordedRole(row *registry.Row) (*role.Role, error) {
	if row.Role == nil {
		return nil, nil
	}
	r, err := role.Parse([]byte(row.Role.Text))
	if err != nil {
		return nil, fmt.Errorf("recorded role %q: %w", row.Role.Name, err)
	}
	if r.Name != row.Role.Name || r.SHA256 != row.Role.SHA256 {
		return nil, fmt.Errorf("recorded role %q does not match its hash", row.Role.Name)
	}
	r.ByCaller = row.Role.DefinedBy == "caller"
	return r, nil
}

func withRoleEvent(data map[string]interface{}, r *role.Role) map[string]interface{} {
	if r != nil {
		data["role"] = map[string]interface{}{"name": r.Name, "sha256": r.SHA256}
	}
	return data
}
