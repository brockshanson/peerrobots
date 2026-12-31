package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

// UbuntuStep is one change. Argv is run as printed; a step without it only records which agy peer runs.
type UbuntuStep struct {
	Why  string
	Argv []string
	// SHA256 is the file the plan read, for a step that copies it to AgyRootCopy.
	SHA256 string
	Input  string
}

// Check reports a copy that is not the file the plan read, because another program can change that file while the question waits.
func (s UbuntuStep) Check(e AppArmorEnv) error {
	if s.Input != "" {
		if got, err := e.readProfile(); err != nil || string(got) != s.Input {
			return errors.New(appArmorProfileFile + " does not hold the text shown above")
		}
	}
	if s.SHA256 == "" || fileSHA256(e.path(agyRootCopy)) == s.SHA256 {
		return nil
	}
	return errors.New(agyRootCopy + " is not the agy this command checked; delete it with sudo rm " + agyRootCopy)
}

func (s UbuntuStep) Command() string {
	words := make([]string, len(s.Argv))
	for i, w := range s.Argv {
		words[i] = ShellArg(w)
	}
	return strings.Join(words, " ")
}

type UbuntuPlan struct {
	Steps []UbuntuStep
	Notes []string
	// Blocked says why peer-setup cannot finish the job here.
	Blocked string
}

// PlanUbuntu lists what a Linux computer needs before peer's seats can start their sandboxes. It changes nothing.
func PlanUbuntu(e AppArmorEnv, peerSetup string) UbuntuPlan {
	var pl UbuntuPlan
	agy := e.Getenv("PEER_AGY_BIN")
	fromEnv := agy != ""
	if !fromEnv {
		agy = e.foundSeat("agy")
	}
	claude := e.foundSeat("claude") != ""
	installed := claude || agy != "" || e.foundSeat("codex") != "" || e.foundSeat("copilot") != ""
	raw, err := os.ReadFile(e.path(restrictSysctl))
	restricted := err == nil && strings.TrimSpace(string(raw)) == "1"
	var missing []string
	if installed {
		missing = e.missingPackages(claude)
	}
	st := AppArmorCheck(e)
	other, noNested := e.otherBwrapProfile(st.BwrapPath)
	nests := noNested && (claude || agy != "" || e.foundSeat("copilot") != "")
	if e.GOOS != "linux" || !restricted && len(missing) == 0 && !st.stale && !nests {
		pl.Notes = []string{"This system does not block the sandboxes, so there is nothing to set up."}
		return pl
	}
	if e.EUID == 0 && !restricted && len(missing) > 0 {
		pl.Blocked = "install " + strings.Join(missing, " and ") + " first"
		if install := e.packageInstall(); install != nil {
			pl.Blocked += ", with: " + strings.Join(append(install, missing...), " ")
		}
		return pl
	}
	if e.EUID == 0 {
		pl.Blocked = "run this as yourself, without sudo; it asks before it uses sudo"
		return pl
	}
	if !installed && !st.stale {
		pl.Notes = []string{"No agent is installed yet. Run this again after you install one."}
		return pl
	}

	if restricted && st.BwrapRefusal != "" {
		pl.Blocked = st.BwrapRefusal
		return pl
	}
	if len(missing) > 0 {
		install := e.packageInstall()
		if install == nil {
			pl.Blocked = "install " + strings.Join(missing, " and ") + " yourself, because this knows no package manager here, then run this again"
			return pl
		}
		why := map[string]string{"bubblewrap": "install bubblewrap, which the agents' sandboxes need", "socat": "install socat, which Claude's sandbox needs",
			"bubblewrap socat": "install bubblewrap, which the agents' sandboxes need, and socat, which Claude's needs too"}
		pl.Steps = append(pl.Steps, UbuntuStep{Why: why[strings.Join(missing, " ")], Argv: append(append([]string{"sudo"}, install...), missing...)})
	}
	group := ""
	if nests {
		if group, err = e.ownGroup(); err != nil {
			pl.Notes = append(pl.Notes, "Gemini, Copilot and Claude hires can't work here for you: they need a copy of bubblewrap that only you can run, and "+err.Error()+". Codex, and asking Claude, do.")
			nests = false
		}
	}
	if noNested && !nests || !restricted {
		agy = ""
	}
	info, statErr := os.Lstat(e.path(seatpaths.BwrapCopy))
	have, copied := fileSHA256(e.path(seatpaths.BwrapCopy)), statErr == nil
	if st.stale {
		if e.loaded("peerrobots-bwrap") {
			pl.Steps = append(pl.Steps, UbuntuStep{Why: "unload peer's earlier permission, because bubblewrap can't start with both that and " + other, Argv: []string{"sudo", "apparmor_parser", "-R", appArmorProfileFile}})
		}
		if agy == "" && !nests {
			pl.Steps = append(pl.Steps, UbuntuStep{Why: "delete that permission", Argv: []string{"sudo", "rm", appArmorProfileFile}})
		}
	} else if other != "" && strings.HasPrefix(st.BwrapStarts, "no") {
		pl.Blocked = "bubblewrap can't start, and " + other + " controls it; load that again with: sudo apparmor_parser -r " + other
		return pl
	}
	allowed, granted, uncovered := []string{}, "", false
	bwrap := st.BwrapPath
	if bwrap == "" {
		bwrap = seatpaths.SystemBwrap
	}
	if other == "" {
		allowed = append(allowed, "bubblewrap")
	} else {
		bwrap = ""
	}
	if nests {
		bwrap, allowed = seatpaths.BwrapCopy, append(allowed, "that copy of bubblewrap")
		if have == "" || have != fileSHA256(e.path(seatpaths.SystemBwrap)) || info.Mode().Perm()&0o007 != 0 {
			why := "copy bubblewrap for Gemini, Copilot and Claude hires, because Ubuntu stops the second sandbox they start inside its own. Only you can run the copy, but so can every program you run, which gives a malicious one more of the kernel to attack"
			if copied && have == "" {
				why += ". This takes the copy from the person on this computer who has it now"
			}
			pl.Steps = append(pl.Steps, UbuntuStep{Why: why, Argv: []string{"sudo", "install", "-D", "-o", "root", "-g", group, "-m", "0750", seatpaths.SystemBwrap, seatpaths.BwrapCopy}})
		}
		if err := e.refuseDestination("bwrap", seatpaths.BwrapCopy); err != nil {
			pl.Blocked = err.Error()
			return pl
		}
		text, _ := e.readProfile()
		uncovered = !strings.Contains(string(text), "\nprofile peerrobots-bwrap "+bwrap+" ") || !e.loaded("peerrobots-bwrap") || have != "" && !e.bwrapStarts(bwrap)
	}
	if agy != "" {
		rootCopy := e.path(agyRootCopy)
		from := agy
		if real, err := filepath.EvalSymlinks(agy); err == nil {
			from = real
		}
		if abs, err := filepath.Abs(from); err == nil {
			from = abs
		}
		if from == rootCopy {
			from = ""
			if p, err := e.LookPath("agy"); err == nil {
				if real, err := filepath.EvalSymlinks(p); err == nil && real != rootCopy {
					from = real
				}
			}
		}
		if from != "" {
			if program, err := driver.AgyProgram(from); err != nil {
				pl.Blocked = fmt.Sprintf("agy at %q starts a program that cannot be used: %v", from, err)
				return pl
			} else {
				from = program
			}
		}
		if strings.ContainsFunc(from, unicode.IsControl) {
			pl.Blocked = fmt.Sprintf("the path of agy holds a character that a terminal would hide: %q", from)
			return pl
		}
		sha := ""
		if from != "" {
			if sha = fileSHA256(from); sha == "" {
				pl.Blocked = fmt.Sprintf("agy cannot be read at %q", from)
				return pl
			}
		}
		if from != "" && sha != fileSHA256(rootCopy) {
			pl.Steps = append(pl.Steps, UbuntuStep{SHA256: sha, Why: "copy agy to a place only root can change, because Ubuntu's permission covers whatever file is there",
				Argv: []string{"sudo", "install", "-D", "-o", "root", "-g", "root", "-m", "0755", from, agyRootCopy}})
		}
		missing, _ := AgyUncovered(e, agyRootCopy, peerSetup)
		uncovered = uncovered || missing
		allowed, granted = append(allowed, "that agy"), agyRootCopy
		if err := e.refuseDestination("agy", agyRootCopy); err != nil {
			pl.Blocked = err.Error()
			return pl
		}
	}
	if other == "" && restricted && st.BwrapStarts != "yes" || uncovered || st.stale && agy != "" {
		text, err := AppArmorProfile(bwrap, granted)
		if err != nil {
			pl.Blocked = err.Error()
			return pl
		}
		pl.Steps = append(pl.Steps,
			UbuntuStep{Why: "write the permission that lets " + strings.Join(allowed, " and ") + " start a sandbox", Argv: []string{"sudo", "tee", appArmorProfileFile}, Input: text},
			UbuntuStep{Why: "load that permission", Argv: []string{"sudo", "apparmor_parser", "-r", appArmorProfileFile}})
	}
	if !nests && have != "" {
		pl.Steps = append(pl.Steps, UbuntuStep{Why: "delete peer's copy of bubblewrap, which nothing needs now", Argv: []string{"sudo", "rm", seatpaths.BwrapCopy}})
	}
	switch {
	case agy == "" || agy == agyRootCopy || agy == e.path(agyRootCopy):
	case fromEnv:
		pl.Notes = append(pl.Notes, "PEER_AGY_BIN names another agy. Unset it, here and in your shell profile, so that Gemini runs "+agyRootCopy+".")
	default:
		pl.Steps = append(pl.Steps, UbuntuStep{Why: "have peer run " + agyRootCopy + " for Gemini"})
	}
	return pl
}

func UndoBwrapGrant(e AppArmorEnv) []UbuntuStep {
	text, err := e.readProfile()
	if err != nil || !strings.Contains(string(text), "\nprofile peerrobots-bwrap ") || strings.Contains(string(text), " "+seatpaths.BwrapCopy+" ") || !strings.HasPrefix(AppArmorCheck(e).BwrapStarts, "no") {
		return nil
	}
	return []UbuntuStep{{Argv: []string{"sudo", "apparmor_parser", "-R", appArmorProfileFile}}, {Argv: []string{"sudo", "rm", appArmorProfileFile}}}
}

func (e AppArmorEnv) bwrapStarts(bwrap string) bool {
	_, err := e.Run(bwrap, "--ro-bind", "/", "/", "--dev", "/dev", "--", "/bin/true")
	return err == nil
}

func (e AppArmorEnv) ownGroup() (string, error) {
	users, err := os.ReadFile(e.path("/etc/passwd"))
	if err != nil {
		return "", err
	}
	groups, err := os.ReadFile(e.path("/etc/group"))
	if err != nil {
		return "", err
	}
	name, gid, shared := "", "", false
	accounts := strings.Split(string(users), "\n")
	for _, line := range accounts {
		if f := strings.Split(line, ":"); len(f) > 3 && f[2] == strconv.Itoa(e.EUID) {
			name, gid = f[0], f[3]
		}
	}
	for _, line := range accounts {
		f := strings.Split(line, ":")
		shared = shared || len(f) > 3 && f[3] == gid && f[2] != strconv.Itoa(e.EUID)
	}
	for _, line := range strings.Split(string(groups), "\n") {
		f := strings.Split(line, ":")
		if len(f) < 4 || f[2] != gid {
			continue
		}
		for _, member := range strings.Split(f[3], ",") {
			shared = shared || member != "" && member != name
		}
		if shared {
			return "", errors.New("your group " + f[0] + " has other people in it")
		}
		return f[0], nil
	}
	return "", errors.New("this computer lists no group of your own")
}

func (e AppArmorEnv) foundSeat(name string) string {
	if p := e.Getenv("PEER_COPILOT_BIN"); name == "copilot" && p != "" {
		if filepath.IsAbs(p) {
			p, _ = e.LookPath(p)
			return p
		}
		return ""
	}
	if p := seatpaths.Saved(name, e.Getenv); p != "" {
		return p
	}
	p, _ := e.LookPath(name)
	return p
}

func (e AppArmorEnv) missingPackages(claude bool) (missing []string) {
	if _, err := e.LookPath("bwrap"); err != nil {
		missing = append(missing, "bubblewrap")
	}
	if _, err := e.LookPath("socat"); claude && err != nil {
		missing = append(missing, "socat")
	}
	return missing
}

var packageInstalls = [][]string{{"apt-get", "install"}, {"dnf", "install"}, {"zypper", "install"}, {"pacman", "-S", "--needed"}, {"apk", "add"}}

func (e AppArmorEnv) packageInstall() []string {
	for _, argv := range packageInstalls {
		if _, err := e.LookPath(argv[0]); err == nil {
			return slices.Clone(argv)
		}
	}
	return nil
}

func ClaudeBlocked(e AppArmorEnv, peerSetup string) (why, fix string) {
	if e.GOOS != "linux" {
		return "", ""
	}
	fix = ShellArg(peerSetup) + " ubuntu"
	if missing := e.missingPackages(true); len(missing) > 0 {
		return "Claude can't start here: its sandbox needs " + strings.Join(missing, " and ") + ". To set it up:", fix
	}
	if blocked, _ := SandboxBlocked(e, peerSetup); blocked {
		return "Claude can't start here: Ubuntu stops its sandbox. To allow it:", fix
	}
	return "", ""
}

func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SaveAgyRootCopy records the root-owned agy as the one peer runs, and keeps every other recorded seat.
func SaveAgyRootCopy(e AppArmorEnv) error {
	if info, err := os.Stat(e.path(agyRootCopy)); err != nil || !info.Mode().IsRegular() {
		return errors.New(agyRootCopy + " is missing")
	}
	file, err := seatpaths.ConfigPath(e.Getenv, nil)
	if err != nil {
		return err
	}
	unlock, err := seatpaths.Lock(file)
	if err != nil {
		return err
	}
	defer unlock()
	paths, err := seatpaths.Read(file)
	if err != nil {
		return err
	}
	paths["agy"] = agyRootCopy
	return seatpaths.Write(file, paths)
}
