package gemini

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/modellist"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

var (
	families = []*regexp.Regexp{regexp.MustCompile(`gemini-(\d+(\.\d+)*-)?hydrogen-medium`), regexp.MustCompile(`gemini-(\d+(\.\d+)*-)?helium-medium`)}
	slug     = regexp.MustCompile(`^[a-z][a-z0-9.]*(-[a-z0-9.]+)+$`)
	medium   = regexp.MustCompile(`gemini-(\d+(\.\d+)*-)?[a-z]+-medium`)
)

func ListedModels(text string) (names []string) {
	for line := range strings.Lines(text) {
		if words := strings.Fields(line); len(words) > 0 && slug.MatchString(words[0]) {
			names = append(names, words[0])
		}
	}
	return names
}

// ChooseModel is the model for a job whose user named none: the newest of peer's usual family in agy's list, else the first Gemini it lists at the same effort.
func ChooseModel(names []string) (model, note string) {
	for _, family := range families {
		if model := modellist.Newest(names, family); model != "" {
			return model, ""
		}
	}
	for _, name := range names {
		if medium.FindString(name) == name {
			return name, "agy no longer offers Gemini Hydrogen or Helium, so peer uses " + name + ". It may use up your allowance faster. To choose another: --model or PEER_MODEL_GEMINI."
		}
	}
	return DefaultModel, ""
}

func (d *Driver) PickModel(ctx context.Context) (model, note string) {
	if _, real := d.cfg.Runner.(ExecRunner); !real || standins.Only {
		return DefaultModel, ""
	}
	agy, err := resolveAgy(d.cfg.Getenv)
	if err != nil || !agy.resolved() {
		return DefaultModel, ""
	}
	source := modellist.Source{
		Dir: outerfence.ResultsDir(d.cfg.Getenv, ""), Agent: "gemini", Program: agy.Path,
		Fetch: func(ctx context.Context) (string, bool, error) {
			cmd := winshim.CommandContext(ctx, agy.Path, "models")
			env := envallow.VersionProbe(d.cfg.Environ())
			for _, kv := range d.cfg.Environ() {
				if name, _, _ := strings.Cut(kv, "="); slices.Contains([]string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE"}, strings.ToUpper(name)) {
					env = append(env, kv)
				}
			}
			cmd.Env, cmd.Dir, cmd.WaitDelay = append(env, "AGY_CLI_DISABLE_AUTO_UPDATE=1"), envallow.ProbeDir(cmd.Path), time.Second
			out, err := cmd.Output()
			if err == nil && len(ListedModels(string(out))) == 0 {
				err = errors.New("agy listed no models")
			}
			return string(out), true, err
		},
	}
	return ChooseModel(ListedModels(source.Text(ctx)))
}
