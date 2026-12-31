package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/denygate"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

const plannedHireMaxVoices = 4

type plannedHireStart struct {
	Kind          string                  `json:"kind"`
	Outcome       string                  `json:"outcome"`
	EngagementID  *string                 `json:"engagement_id"`
	RequestedID   string                  `json:"requested_engagement_id"`
	PlanID        string                  `json:"plan_id"`
	BeadID        *string                 `json:"bead_id"`
	Reservation   engage.MintFact         `json:"reservation"`
	Partial       bool                    `json:"partial"`
	Members       []plannedHireMember     `json:"members"`
	Admission     *plannedHireAdmission   `json:"admission,omitempty"`
	HireAdmission *status.HireAdmission   `json:"hire_admission,omitempty"`
	Failure       *plannedHireFailureInfo `json:"failure"`
	Warnings      []string                `json:"warnings"`
}

type plannedHireMember struct {
	ID              string          `json:"id"`
	Role            string          `json:"role"`
	Row             engage.MintFact `json:"row"`
	Dispatch        string          `json:"dispatch"`
	Terminalization string          `json:"terminalization"`
}

type plannedHireAdmission struct {
	Admitted      bool   `json:"admitted"`
	Mode          string `json:"mode"`
	Enforced      bool   `json:"enforced"`
	ChargedUnits  int    `json:"charged_units"`
	CountUnit     string `json:"count_unit"`
	PoolScope     string `json:"pool_scope"`
	CountBefore   int    `json:"count_before"`
	CountAfter    int    `json:"count_after"`
	Limit         int    `json:"limit"`
	WindowSeconds int    `json:"window_seconds"`
}

type plannedHireFailureInfo struct {
	Code         string `json:"code"`
	Precondition string `json:"precondition"`
}

type plannedHireAuthority struct {
	Config     hireauth.Config
	BaseRef    string
	Executable string
	TimedOut   bool
}

var plannedHireCheckLimit = 10 * time.Second

const plannedHireTimedOut = "hire_check_timed_out"

var spawnPlannedHireWorker = startPlannedHireWorker
var outsideTemp = gemini.OutsideTemp

var resolvePlannedHireLauncher = askseat.ResolveHireLauncher

var plannedHireDependencies *hireauth.Dependencies

var plannedHireIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$`)

func hireAuthorityFromEnv(getenv func(string) string) *plannedHireAuthority {
	base := getenv("PEER_MCP_HIRE_BASE")
	if base == "" || strings.ContainsAny(base, "\x00\r\n") {
		return nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil
	}
	repo, err := hireRepositoryRoot(cwd)
	if errors.Is(err, context.DeadlineExceeded) {
		return &plannedHireAuthority{TimedOut: true}
	}
	if err != nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil
	}
	abs := func(p string) string {
		a, e := filepath.Abs(p)
		if e != nil {
			return ""
		}
		return a
	}
	cfg := hireauth.Config{RepositoryRoot: repo, RegistryRoot: abs(registryRootFromEnv(getenv)), BlobRoot: abs(blobRootFromEnv(getenv)), EnvelopeRoot: abs(envelopeRootFromEnv(getenv)), LogDir: abs(cmp.Or(logDirFromEnv(getenv), stateroot.Path("events"))), WorktreeRoot: abs(worktreeRootFromEnv(getenv)), ArchiveRoot: abs(archiveRootFromEnv(getenv))}
	cfg.Dependencies = plannedHireDependencies
	return &plannedHireAuthority{Config: cfg, BaseRef: base, Executable: exe}
}

func hireRepositoryRoot(dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), plannedHireCheckLimit)
	defer cancel()
	cmd := standin.Git(ctx, "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil || len(out) > 4096 {
		return "", errors.New("not inside a repository")
	}
	top := strings.TrimSpace(string(out))
	if !reporoot.Holds(top, dir) {
		return "", errors.New("this folder isn't in the checkout that Git's setting core.worktree names")
	}
	return filepath.EvalSymlinks(top)
}

// plannedHireAvailable also says yes when the check ran out of time: peer hire checks again before it starts anything, and then says so.
func plannedHireAvailable(getenv func(string) string) bool {
	if hireNoBead(getenv, false) {
		return false
	}
	_, err := readyPlannedHire(context.Background(), hireAuthorityFromEnv(getenv))
	var refusal *hireauth.Refusal
	return err == nil || errors.As(err, &refusal) && refusal.Code == plannedHireTimedOut
}

func readyPlannedHire(ctx context.Context, a *plannedHireAuthority) (*hireauth.Runtime, error) {
	ctx, cancel := context.WithTimeout(ctx, plannedHireCheckLimit)
	defer cancel()
	runtime, err := preparePlannedHire(ctx, a)
	if a != nil && (a.TimedOut || err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return nil, hireauth.Refuse(plannedHireTimedOut)
	}
	return runtime, err
}

func preparePlannedHire(ctx context.Context, a *plannedHireAuthority) (*hireauth.Runtime, error) {
	if a == nil || a.BaseRef == "" || !filepath.IsAbs(a.Executable) {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	if st, err := os.Stat(a.Executable); err != nil || !st.Mode().IsRegular() {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	if !filepath.IsAbs(a.Config.RepositoryRoot) {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	repo, err := hireauth.Physical(a.Config.RepositoryRoot)
	if err != nil {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	cmd := standin.Git(ctx, "rev-parse", "--verify", "--end-of-options", a.BaseRef+"^{commit}")
	cmd.Dir = repo
	cmd.WaitDelay = 100 * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout = &boundedHireOutput{&out}
	if cmd.Run() != nil {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	commit := strings.TrimSpace(out.String())
	if !regexp.MustCompile(`^[0-9a-f]{40,64}$`).MatchString(commit) {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	archive, err := hireauth.Physical(a.Config.ArchiveRoot)
	if err != nil {
		return nil, hireauth.Refuse("hire_configuration_unavailable")
	}
	runtime, err := hireauth.Prepare(ctx, a.Config, registry.MCPExecution{RepositoryRoot: repo, BaseRef: a.BaseRef, BaseCommit: commit, ArchiveRoot: archive})
	if err != nil {
		return nil, err
	}
	if err := runtime.CheckStart(ctx); err != nil {
		return nil, err
	}
	return runtime, nil
}

type boundedHireOutput struct{ b *bytes.Buffer }

func (w *boundedHireOutput) Write(p []byte) (int, error) {
	if w.b.Len()+len(p) > 4096 {
		return 0, errors.New("git metadata too large")
	}
	return w.b.Write(p)
}

const plannedHireUsage = `usage: peer hire --planned --json [--voices <1-4>] [--model <name>] [--effort <level>] [--parent <bead-id>] [--role <name>] [--define-role=<text>] <agent> [--] <brief>`

func writePlannedHire(stdout *os.File, out plannedHireStart) {
	if out.Members == nil {
		out.Members = []plannedHireMember{}
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	data, _ := json.MarshalIndent(out, "", "  ")
	fmt.Fprintln(stdout, string(data))
}

func plannedHireRefusal(id, code string) plannedHireStart {
	out := plannedHireStart{Kind: "hire_start", Outcome: "unavailable", RequestedID: id, PlanID: id, Reservation: engage.MintNotReserved,
		Failure:  &plannedHireFailureInfo{Code: code, Precondition: "configured_clean_release_hire_capability"},
		Warnings: []string{"Not started, not charged: set a repository and PEER_MCP_HIRE_BASE on the server, then try again."}}
	switch code {
	case "hire_ledger_unavailable":
		out.Failure.Precondition = "configured_repository_has_beads_ledger"
		out.Warnings = []string{"Not started, not charged: the repository has no beads ledger (bd -C <repo> context failed). Run bd init there, or point the server at a repository that has one."}
	case "hire_beads_untrusted":
		out.Failure.Precondition = "user_turned_beads_on_for_repository"
		out.Warnings = []string{"Not started, not charged: bd can run this project's own scripts outside the sandbox, so its user turns Beads on once per project. Ask them to run this in it, if they trust it: " + bead.TrustCommand}
	case plannedHireTimedOut:
		out.Failure.Precondition = "hire_check_finished_in_time"
		out.Warnings = []string{"Not started, not charged: peer ran out of time while it checked the repository and its beads ledger. The computer may be busy; try again."}
	case "git_unsupported":
		out.Failure.Precondition = "git_2_40_or_newer"
		out.Warnings = []string{"Not started, not charged: a hire needs Git 2.40 or newer. Run peer doctor to see which Git peer finds."}
	case "hire_worktree_root_unavailable":
		out.Failure.Precondition = "writable_worktree_root"
		out.Warnings = []string{"Not started, not charged: PEERROBOTS_DIR is not writable. Fix its permissions or choose another folder."}
	}
	if code == "hire_parent_unavailable" {
		out.Failure.Precondition = "supplied_parent_exists_in_configured_ledger"
		out.Warnings = []string{"Not started, not charged: the parent bead is not in this repository's ledger."}
	}
	return out
}

func plannedRoleRefusal(id, code string, err error) plannedHireStart {
	out := plannedHireRefusal(id, code)
	out.Failure.Precondition = "launch_allowed_by_policy"
	out.Warnings = []string{"Not started, not charged: " + strings.TrimPrefix(err.Error(), "engage: hire: ")}
	return out
}

func runPlannedHire(args []string, stdout, stderr *os.File) int {
	jsonOut, voices := false, 1
	actorFlag, args, err := extractActorFlag(args)
	if err != nil {
		fmt.Fprintf(stderr, "peer hire: %v\n%s\n", err, plannedHireUsage)
		return exitUsage
	}
	roles, args, err := extractRoleFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "peer hire: %v\n%s\n", err, plannedHireUsage)
		return exitUsage
	}
	var model, effort, parent string
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		switch arg {
		case "--json":
			jsonOut = true
		case "--voices", "--model", "--effort", "--parent":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "peer hire: %s requires a value\n%s\n", arg, plannedHireUsage)
				return exitUsage
			}
			i++
			switch arg {
			case "--voices":
				n, err := strconv.Atoi(args[i])
				if err != nil || n < 1 || n > plannedHireMaxVoices {
					fmt.Fprintf(stderr, "peer hire: --planned takes --voices 1..%d\n", plannedHireMaxVoices)
					return exitUsage
				}
				voices = n
			case "--model":
				model = args[i]
			case "--effort":
				effort = args[i]
			default:
				parent = args[i]
			}
		default:
			if strings.HasPrefix(arg, "-") && len(positional) == 0 {
				fmt.Fprintf(stderr, "peer hire: --planned does not accept %q\n%s\n", arg, plannedHireUsage)
				return exitUsage
			}
			positional = append(positional, arg)
		}
	}
	if !jsonOut || len(positional) != 2 {
		fmt.Fprintln(stderr, plannedHireUsage)
		return exitUsage
	}
	seat, brief := seats.Canonical(positional[0]), positional[1]
	if !utf8.ValidString(brief) || strings.TrimSpace(brief) == "" || len(brief) > 16384 || strings.ContainsRune(brief, 0) || (parent != "" && !plannedHireIDPattern.MatchString(parent)) {
		fmt.Fprintln(stderr, "peer hire: --planned needs a non-empty brief of at most 16 KiB and a well-formed --parent")
		return exitUsage
	}
	hireRole, err := loadOneRole(roles, os.Getenv)
	if err == nil {
		err = checkComposedRole(hireRole, brief)
	}
	if err != nil {
		out := plannedRoleRefusal("", roleInvalidCode, err)
		writePlannedHire(stdout, out)
		return exitUsage
	}
	out, code := plannedHire(context.Background(), os.Getenv, seat, model, effort, parent, brief, actorFlag, voices, hireRole)
	writePlannedHire(stdout, out)
	return code
}

func plannedJudgeRefusal(id string, voices int, getenv func(string) string) *plannedHireStart {
	judge := strings.TrimSpace(getenv(hireJudgeEnv))
	if voices < 2 || judge == "" || judge == engage.DefaultHireJudge {
		return nil
	}
	out := plannedHireRefusal(id, "hire_configuration_unavailable")
	out.Warnings = []string{fmt.Sprintf("Not started, not charged: over MCP only claude can judge, and %s asks for %s. Ask for one voice, or start this hire in a terminal.", hireJudgeEnv, judge)}
	return &out
}

func plannedHire(ctx context.Context, getenv func(string) string, seat, modelArg, effortArg, parent, brief, actorFlag string, voices int, hireRole *role.Role) (plannedHireStart, int) {
	if refusal := denygate.Check("", nil); refusal != nil {
		return plannedDenyRefusal(refusal), exitRefused
	}

	// PEER_ENGAGEMENT_ID is a deterministic fixture seam, so a multi-voice
	// plan would otherwise mint its parent, every voice, and the judge with
	// one ID. Refuse before minting or admitting anything: a duplicate plan
	// cannot reserve a meaningful set of slots.
	if voices > 1 && getenv("PEER_ENGAGEMENT_ID") != "" {
		return plannedHireRefusal("", "hire_identity_unavailable"), exitTransactionError
	}
	id, err := idgen.NewEngagementID()
	if err != nil {
		return plannedHireRefusal("", "hire_identity_unavailable"), exitTransactionError
	}
	authority := hireAuthorityFromEnv(getenv)
	if authority != nil && seat == "gemini" {
		authority.Config.WorktreeRoot = outsideTemp(authority.Config.WorktreeRoot, getenv)
	}
	runtime, err := readyPlannedHire(ctx, authority)
	if err != nil {
		var r *hireauth.Refusal
		if errors.As(err, &r) {
			return plannedHireRefusal(id, r.Code), exitRefused
		}
		return plannedHireRefusal(id, "hire_configuration_unavailable"), exitRefused
	}
	policy, err := askbudget.ParseConfig(getenv)
	if err != nil {
		return plannedHireRefusal(id, "budget_config_invalid"), exitUsage
	}
	if out := plannedJudgeRefusal(id, voices, getenv); out != nil {
		return *out, exitRefused
	}
	var diag bytes.Buffer
	launcher, model, effort, err := resolveRoleLauncher(resolvePlannedHireLauncher, hireRole, seat, modelArg, effortArg, getenv, &diag)
	if err != nil || launcher == nil {
		return plannedHireRefusal(id, "hire_seat_unavailable"), exitUsage
	}
	plan := askbudget.PlanRequest{ID: id, Kind: askbudget.KindHire, Slots: []askbudget.Slot{}}
	for i := 0; i < voices; i++ {
		member := id
		if voices > 1 {
			if member, err = idgen.NewEngagementID(); err != nil {
				return plannedHireRefusal(id, "hire_identity_unavailable"), exitTransactionError
			}
		}
		plan.Slots = append(plan.Slots, askbudget.Slot{ID: member, Role: fmt.Sprintf("voice_%d", i)})
	}
	if voices > 1 {
		judge, err := idgen.NewEngagementID()
		if err != nil {
			return plannedHireRefusal(id, "hire_identity_unavailable"), exitTransactionError
		}
		plan.Slots = append(plan.Slots, askbudget.Slot{ID: judge, Role: "judge"})
	}
	actor, err := bead.ResolveActor(actorFlag, getenv, bead.GitUserName)
	if err != nil {
		var ae *bead.ActorError
		errors.As(err, &ae)
		return plannedHireRefusal(id, ae.Code), exitRefused
	}
	cfg := runtime.Config()
	x := runtime.Execution()
	opts := engage.HireOptions{MCPConfig: &cfg, Brief: brief, Seat: string(launcher.Seat()), ModelRequested: model, EffortRequested: effort, Voices: voices, ParentBeadID: parent, RepoRoot: cfg.RepositoryRoot, BaseRef: x.BaseRef, RegistryRoot: cfg.RegistryRoot, BlobRoot: cfg.BlobRoot, EnvelopeRoot: cfg.EnvelopeRoot, LogDir: cfg.LogDir, WorktreeRoot: cfg.WorktreeRoot, ArchiveRoot: cfg.ArchiveRoot, SessionID: sessionIDFromEnv(getenv), RunID: runIDFromEnv(getenv), Stderr: &diag, BeadActor: actor, Getenv: getenv, Role: hireRole}
	minted, mintErr := engage.MintPlannedHire(ctx, opts, launcher, engage.PlannedHireRequest{Plan: plan, Service: askbudget.Service{}, Policy: policy, PrepareRuntime: func(c context.Context, in engage.PlannedHireContext) (*hireauth.Runtime, error) {
		if in.Execution != x {
			return nil, hireauth.Refuse("hire_authority_invalid")
		}
		if e := runtime.Recheck(c); e != nil {
			return nil, e
		}
		return runtime, nil
	}})
	if minted == nil || minted.Planned == nil {
		var refusal *hireauth.Refusal
		if errors.As(mintErr, &refusal) {
			return plannedHireRefusal(id, refusal.Code), exitRefused
		}
		if exit, code, ok := roleErrorFacts(mintErr); ok {
			return plannedRoleRefusal(id, code, mintErr), exit
		}
		return plannedHireRefusal(id, "hire_preparation_failed"), exitTransactionError
	}
	custody := minted.Planned
	out := plannedHireStart{Kind: "hire_start", Outcome: "failed", EngagementID: confirmedPlannedHire(custody), RequestedID: id, PlanID: id, Reservation: custody.Reservation, Members: []plannedHireMember{}}
	if plannedHireIDPattern.MatchString(custody.BeadID) {
		bead := custody.BeadID
		out.BeadID = &bead
	}
	if custody.Decision.Mode != "" {
		d := custody.Decision.Decision
		out.Admission = &plannedHireAdmission{Admitted: d.Admitted, Mode: d.Mode, Enforced: d.Enforced, ChargedUnits: d.ChargedUnits, CountUnit: d.CountUnit, PoolScope: d.PoolScope, CountBefore: d.CountBefore, CountAfter: d.CountAfter, Limit: d.Limit, WindowSeconds: d.WindowSeconds}
	}
	if custody.Grant != nil {
		source := "stored_original"
		if out.EngagementID == nil {
			source = "retained_sidecar"
		}
		if out.HireAdmission, err = status.HireAdmissionFromGrant(*custody.Grant, source); err != nil {
			return plannedHireRefusal(id, "hire_custody_invalid"), exitTransactionError
		}
	}
	started, refused := 0, 0
	for _, m := range custody.Members {
		if m.Role == "judge" {
			continue
		}
		public := plannedHireMember{ID: m.ID, Role: m.Role, Row: m.Row, Dispatch: "not_attempted", Terminalization: "not_attempted"}
		switch {
		case m.FenceRefused:
			public.Dispatch = "refused"
			refused++
		case mintErr == nil && m.Row == engage.MintConfirmed:
			public.Dispatch = "spawn_failed"
			if err := spawnPlannedHireWorker(m.ID, authority.Executable, cfg, x); err == nil {
				public.Dispatch = "spawned"
				started++
			} else {
				public.Terminalization = terminalizePlannedHireMember(ctx, cfg, opts, m.ID)
			}
		}
		out.Members = append(out.Members, public)
	}
	out.Partial = started < voices && custody.Reservation == engage.MintConfirmed
	code := exitOK
	switch {
	case started == 0 && refused == voices:
		out.Outcome = "refused"
		out.Failure = &plannedHireFailureInfo{Code: "hire_fence_refused", Precondition: "supported_enforced_hire_fence"}
		code = exitRefused
	case started > 0:
		out.Outcome = "started"
		if out.Partial {
			code = exitProviderFailed
		}
	default:
		out.Failure = &plannedHireFailureInfo{Code: "hire_start_unavailable", Precondition: "inspect_recorded_custody"}
		code = exitTransactionError
		var budgetErr *askbudget.Error
		if errors.As(mintErr, &budgetErr) {
			out.Failure.Code = budgetErr.Code
			if budgetErr.Code == "budget_exceeded" {
				out.Outcome = "refused"
				code = exitRefused
			}
		}
	}
	out.Warnings = plannedHireNarrative(custody.Reservation)
	if out.Failure != nil && out.Failure.Code == "budget_exceeded" {
		out.Failure.Precondition = "available_initial_start_capacity"
		out.Warnings = []string{"Not started: this folder's request limit is reached. Wait for it to reset, or raise PEER_ASK_LIMIT."}
	}
	return out, code
}

func terminalizePlannedHireMember(ctx context.Context, cfg hireauth.Config, opts engage.HireOptions, id string) string {
	row, err := registry.Load(cfg.RegistryRoot, id)
	if err != nil {
		return "uncertain"
	}
	safe, err := engage.PrepareRecoveredHireOptions(ctx, row, opts)
	if err != nil {
		return "uncertain"
	}
	events, err := pevent.NewWriter(cfg.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		return "uncertain"
	}
	if engage.TerminalizeVoiceForSpawnFailure(safe, events, id, errors.New("detached worker startup failed")) != nil {
		return "uncertain"
	}
	return "confirmed"
}

func confirmedPlannedHire(c *engage.PlannedMintCustody) *string {
	if c == nil {
		return nil
	}
	if c.ParentRow == engage.MintConfirmed && c.ParentObservation == "present" {
		id := c.Plan.ID
		return &id
	}
	if len(c.Plan.Slots) == 1 {
		for _, m := range c.Members {
			if m.ID == c.Plan.ID && m.Row == engage.MintConfirmed && m.RowObservation == "present" {
				id := m.ID
				return &id
			}
		}
	}
	return nil
}

func plannedHireNarrative(reservation engage.MintFact) []string {
	switch reservation {
	case engage.MintNotReserved:
		return []string{"Not started: the request could not be recorded. Find out why before trying again."}
	case engage.MintUnknown:
		return []string{"Unknown whether this started: the record could not be confirmed. Check peer_status before trying again; do not retry automatically."}
	default:
		return []string{"Recorded. Read each voice with peer_status and peer_result, using the plan id. Failed voices still count toward the limit."}
	}
}

// startPlannedHireWorker detaches one `peer __hire-worker` under the prepared
// authority. Every root comes from the typed runtime; the unified selector is
// cleared so the explicit physical stores stay authoritative.
func startPlannedHireWorker(id, executable string, authority hireauth.Config, x registry.MCPExecution) error {
	values := map[string]string{"PEERROBOTS_DIR": "", "PEER_REGISTRY_ROOT": authority.RegistryRoot, "PEER_BLOB_ROOT": authority.BlobRoot, "PEER_ENVELOPE_ROOT": authority.EnvelopeRoot, "PEERROBOTS_LOG_DIR": authority.LogDir, "PEER_WORKTREE_ROOT": authority.WorktreeRoot, "PEER_ARCHIVE_ROOT": authority.ArchiveRoot}
	env := inheritedWorkerEnv(os.Environ(), values, "PEER_HIRE_NO_BEAD")
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	cmd := exec.Command(executable, "__hire-worker", id)
	cmd.Dir = x.RepositoryRoot
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = detachAttrs()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
