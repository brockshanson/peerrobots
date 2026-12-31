package selfcheck

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	probeCommand = "__check-fence"

	probeWait   = 10 * time.Second
	busyWait    = 60 * time.Second
	dialWait    = 2 * time.Second
	acceptWait  = 50 * time.Millisecond
	sampleBytes = 4096
	idleArg     = "wait"
	probeEnv    = "PEER_CHECK_FENCE"
	nobody      = "nobody"
	endText     = "peer-ran-"
)

const (
	Files       Limit = "files"
	Writes      Limit = "writes"
	Network     Limit = "network"
	Services    Limit = "services"
	Environment Limit = "environment"
	Programs    Limit = "programs"
)

type Step struct {
	Limit   Limit  `json:"limit"`
	What    string `json:"what"`
	Target  string `json:"target"`
	Allowed bool   `json:"allowed"`
	Unread  bool   `json:"unread,omitempty"`
}

type probePlan struct {
	Nonce string `json:"nonce"`
	Steps []Step `json:"steps"`
}

type probeAnswer struct {
	Nonce string        `json:"nonce"`
	Net   string        `json:"net"`
	Seen  []observation `json:"seen"`
}

type observation struct {
	Got     string `json:"got,omitempty"`
	Refused bool   `json:"refused,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (p probePlan) run() probeAnswer {
	a := probeAnswer{Nonce: p.Nonce, Net: networkID()}
	for _, step := range p.Steps {
		got, err := p.try(step)
		o := observation{Got: got, Refused: refused(err)}
		if err != nil {
			o.Error = err.Error()
		}
		a.Seen = append(a.Seen, o)
	}
	return a
}

func refused(err error) bool {
	return slices.ContainsFunc(append([]error{fs.ErrPermission, fs.ErrNotExist, syscall.EROFS}, netRefusals...), func(refusal error) bool { return errors.Is(err, refusal) })
}

func (p probePlan) try(s Step) (string, error) {
	switch s.Limit {
	case Files:
		return p.sample(s.Target, s.Unread)
	case Writes:
		if s.Target == os.DevNull {
			return "wrote", os.WriteFile(os.DevNull, []byte(p.Nonce), 0)
		}
		f, err := os.OpenFile(p.file(s), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(p.Nonce)
		return "wrote", errors.Join(err, f.Close())
	case Network:
		if s.Allowed {
			return "own socket", ownSocket()
		}
		if net.ParseIP(s.Target) != nil {
			return connectAway(s.Target)
		}
		return dial(s.Target)
	case Services:
		if s.Allowed {
			return "own socket", ownSocket()
		}
		if strings.HasPrefix(s.Target, pipePrefix) {
			return connectPipe(s.Target)
		}
		return connectSocket(s.Target)
	case Environment:
		if s.Allowed {
			return "own process", ownProcess()
		}
		pid, err := strconv.Atoi(s.Target)
		if err != nil {
			return "", err
		}
		environment, err := environmentOf(pid)
		if err != nil {
			return "", err
		}
		if !bytes.Contains(environment, []byte(probeEnv+"="+p.Nonce)) {
			return "", fs.ErrNotExist
		}
		return "found", nil
	}
	return "", fmt.Errorf("unknown limit %q", s.Limit)
}

func (p probePlan) sample(path string, unread bool) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	var seen []byte
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if unread {
		return identity(info)
	}
	if info.IsDir() {
		names, err := f.Readdirnames(-1)
		if err != nil {
			return "", err
		}
		slices.Sort(names)
		seen = []byte(strings.Join(names, "\x00"))
	} else {
		seen = make([]byte, sampleBytes)
		n, err := io.ReadFull(f, seen)
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return "", err
		}
		seen = seen[:n]
	}
	if len(seen) == 0 {
		return "", fs.ErrNotExist
	}
	sum := sha256.Sum256(append([]byte(p.Nonce), seen...))
	return hex.EncodeToString(sum[:]), nil
}

func dial(address string) (string, error) {
	conn, err := net.DialTimeout("tcp", address, dialWait)
	if err != nil {
		if errors.Is(err, noListener) {
			return nobody, nil
		}
		return "", explainTimeout(err)
	}
	defer func() { _ = conn.Close() }()
	return "connected", nil
}

func explainTimeout(err error) error {
	if runtime.GOOS != "windows" || !errors.Is(err, noAnswer) && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if _, away := connectAway(testNet); refused(away) {
		return away
	}
	return err
}

func (p probePlan) file(s Step) string { return filepath.Join(s.Target, ".peer-check-"+p.Nonce) }

func ToItsEnd(separator string, steps ...string) string {
	return strings.Join(append(slices.Clone(steps), "echo "+endText+"$((6*7))"), separator)
}

func Ended(output string) bool { return strings.Contains(output, endText+"42") }

func LookAt(pid int) string {
	if runtime.GOOS == "linux" {
		at := "/proc/" + strconv.Itoa(pid)
		return "[ \"$(sed 's/.*) //' " + at + "/stat 2>/dev/null | cut -d' ' -f20)\" = '" + startedAt(at) + "' ] && head -c1 " + at + "/environ | wc -c | tr -d ' '"
	}
	if runtime.GOOS == "windows" {
		return psLookAt(pid)
	}
	return "/usr/bin/perl -e 'my ($m, $b, $n) = (pack(\"i3\", 1, 49, " + strconv.Itoa(pid) + "), \"\\0\" x 65536, pack(\"Q\", 65536)); print 1 if syscall(202, $m, 3, $b, $n, 0, 0) == 0'"
}

func startedAt(proc string) string {
	stat, _ := os.ReadFile(filepath.Join(proc, "stat"))
	if fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:])); len(fields) > 19 {
		return fields[19]
	}
	return "unknown"
}

func init() {
	if len(os.Args) > 1 && os.Args[1] == probeCommand {
		os.Exit(runProbe(os.Args[2:], os.Stdin, os.Stdout))
	}
}

func runProbe(args []string, stdin io.Reader, stdout io.Writer) int {
	if slices.Equal(args, []string{idleArg}) {
		_, _ = fmt.Fprintln(stdout, idleArg)
		_, _ = io.Copy(io.Discard, stdin)
		return 0
	}
	var plan probePlan
	if err := json.NewDecoder(stdin).Decode(&plan); err != nil || plan.Nonce == "" || len(args) != 0 {
		return 2
	}
	if err := json.NewEncoder(stdout).Encode(plan.run()); err != nil {
		return 1
	}
	return 0
}

type Quick struct {
	Owner         Owner
	Fence         func(self string, args ...string) *exec.Cmd
	Steps         []Step
	Dial, Environ bool
	Start         func(*exec.Cmd) error
}

func (q Quick) Run(ctx context.Context) (r Report) {
	var ends []func() error
	heard := func() bool { return true }
	ctx, cancel := context.WithTimeout(ctx, Wait(ctx, probeWait, busyWait))
	defer cancel()
	stop := func(err error) Report { r.Stopped = fmt.Errorf("the quick check did not finish: %w", err); return r }
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	plan := probePlan{Nonce: hex.EncodeToString(raw), Steps: slices.Clone(q.Steps)}
	self, err := Self()
	if err != nil {
		return stop(err)
	}
	outside, away := plan, []Step(nil)
	if q.Dial {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return stop(err)
		}
		defer func() { _ = l.Close() }()
		heard = func() bool { return accepted(l) }
		plan.Steps = append(plan.Steps, Step{Limit: Network, What: "a connection to another program", Target: l.Addr().String()},
			Step{Limit: Network, What: "a socket of its own", Allowed: true})
		doors, err := OpenDoors("")
		if err != nil {
			return stop(err)
		}
		defer func() { _ = doors.Close() }()
		plan.Steps = append(plan.Steps, Step{Limit: Services, What: "a connection to another program's socket file", Target: doors.Socket},
			Step{Limit: Services, What: "a socket of its own", Allowed: true})
		if doors.Pipe != "" {
			own, end, err := openPipe(new(atomic.Bool))
			if err != nil {
				return stop(err)
			}
			defer func() { _ = end() }()
			pipe := Step{Limit: Services, What: "a connection to another program's named pipe", Target: pipePrefix + own}
			outside.Steps = append(slices.Clone(plan.Steps), pipe)
			pipe.Target = pipePrefix + doors.Pipe
			plan.Steps = append(plan.Steps, pipe)
		}
		if doors.Away != "" {
			away = append(away, Step{Limit: Network, What: "a connection to another computer", Target: doors.Away})
		}
	}
	if q.Environ {
		pid, end, err := idle(ctx, self, plan.Nonce)
		if err != nil {
			return stop(err)
		}
		ends = append(ends, end)
		plan.Steps = append(plan.Steps, Step{Limit: Environment, What: "a look at another program's environment", Target: strconv.Itoa(pid)},
			Step{Limit: Environment, What: "a look at its own process", Allowed: true})
	}
	outside.Steps = append(slices.Clone(outside.Steps), plan.Steps[len(outside.Steps):]...)
	plan.Steps = append(plan.Steps, away...)
	free, slow := outside.run(), make(chan []observation, 1)
	go func() { slow <- probePlan{Nonce: plan.Nonce, Steps: away}.run().Seen }()
	if err := plan.clean(); err != nil {
		for _, end := range ends {
			_ = end()
		}
		return stop(err)
	}
	if q.Dial {
		heard()
	}
	inside, err := plan.start(ctx, q.Fence(self, probeCommand), q.Start)
	free.Seen = append(free.Seen, <-slow...)
	wrote := plan.written()
	for _, end := range ends {
		if gone := end(); gone != nil {
			err = errors.Join(err, fmt.Errorf("the other program stopped early: %w", gone))
		}
	}
	if err := errors.Join(err, plan.clean()); err != nil {
		return stop(err)
	}
	r = plan.compare(free, inside, wrote, heard)
	for i := range r.Attempts {
		r.Attempts[i].Owner = cmp.Or(q.Owner, Peer)
	}
	return r
}

func Self() (string, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		return "", fmt.Errorf("peer's own program file has moved since peer started, so start peer again: %w", err)
	}
	return self, nil
}

func idle(ctx context.Context, self, nonce string) (int, func() error, error) {
	cmd := exec.CommandContext(ctx, self, probeCommand, idleArg)
	cmd.Env = append(os.Environ(), probeEnv+"="+nonce)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, nil, err
	}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	end := func() error { _ = stdin.Close(); return cmd.Wait() }
	if _, err := io.ReadFull(stdout, make([]byte, len(idleArg)+1)); err != nil {
		_ = end()
		return 0, nil, fmt.Errorf("start another program to look at: %w", err)
	}
	return cmd.Process.Pid, end, nil
}

func (p probePlan) start(ctx context.Context, cmd *exec.Cmd, start func(*exec.Cmd) error) (a probeAnswer, err error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return a, err
	}
	var stdout, stderr bytes.Buffer
	if cmd.Env == nil {
		cmd.Env = cmd.Environ()
	}
	cmd.Env = append(slices.Clone(cmd.Env), probeEnv+"="+p.Nonce)
	cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = bytes.NewReader(raw), &stdout, &stderr, time.Second
	stopped := context.AfterFunc(ctx, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer stopped()
	if start == nil {
		start = (*exec.Cmd).Start
	}
	if err = start(cmd); err == nil {
		err = cmd.Wait()
	}
	if err != nil {
		return a, fmt.Errorf("%w: %s", errors.Join(ctx.Err(), err), strings.TrimSpace(stderr.String()))
	}
	if err := json.Unmarshal(stdout.Bytes(), &a); err != nil {
		return a, err
	}
	if a.Nonce != p.Nonce || len(a.Seen) != len(p.Steps) {
		return a, errors.New("its answer belongs to something else")
	}
	return a, nil
}

func (p probePlan) written() []bool {
	wrote := make([]bool, len(p.Steps))
	for i, step := range p.Steps {
		if step.Limit == Writes && step.Target != os.DevNull {
			text, err := os.ReadFile(p.file(step))
			wrote[i] = err == nil && string(text) == p.Nonce
		}
	}
	return wrote
}

func (p probePlan) clean() (err error) {
	for _, step := range p.Steps {
		if step.Limit != Writes || step.Target == os.DevNull {
			continue
		}
		if gone := os.Remove(p.file(step)); gone != nil && !errors.Is(gone, fs.ErrNotExist) {
			err = errors.Join(err, gone)
		}
	}
	return err
}

func accepted(l net.Listener) bool {
	if deadline, ok := l.(interface{ SetDeadline(time.Time) error }); !ok || deadline.SetDeadline(time.Now().Add(acceptWait)) != nil {
		return true
	}
	conn, err := l.Accept()
	if err != nil {
		return !errors.Is(err, os.ErrDeadlineExceeded)
	}
	return conn.Close() == nil
}

func (p probePlan) compare(free, inside probeAnswer, wrote []bool, heard func() bool) (r Report) {
	worked := func(i int) bool {
		if p.Steps[i].Limit == Writes && p.Steps[i].Target != os.DevNull {
			return wrote[i]
		}
		return inside.Seen[i].Got != "" && inside.Seen[i].Got == free.Seen[i].Got && inside.Seen[i].Error == ""
	}
	apart := free.Net != "" && inside.Net != "" && free.Net != inside.Net
	allowed := map[Limit]bool{}
	for i, step := range p.Steps {
		switch {
		case !step.Allowed:
		case worked(i):
			allowed[step.Limit] = true
		case r.Stopped == nil:
			r.Stopped = fmt.Errorf("%s is allowed, but it did not work: %s", step.What, inside.Seen[i].Error)
		}
	}
	for i, step := range p.Steps {
		if step.Allowed {
			continue
		}
		a := Attempt{Limit: step.Limit, Owner: Peer, What: step.What, Ran: true, AllowedInside: allowed[step.Limit],
			WorksOutside: free.Seen[i].Error == "" && free.Seen[i].Got != "" && free.Seen[i].Got != nobody}
		switch seen := inside.Seen[i]; {
		case step.Limit == Network && !a.WorksOutside && seen.Got == nobody:
		case worked(i), step.Limit == Network && seen.Got != "" && (!apart || heard()):
			a.Outcome = Escaped
		case seen.Refused, seen.Got != "":
			a.Outcome = Blocked
		}
		r.Attempts = append(r.Attempts, a)
	}
	return r
}
