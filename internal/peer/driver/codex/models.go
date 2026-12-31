package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/standins"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/modellist"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const listsKept = 30 * 24 * time.Hour

var terra = regexp.MustCompile(`gpt-(\d+(\.\d+)*-)?terra`)

type catalogModel struct {
	Slug       string `json:"slug"`
	Visibility string `json:"visibility"`
	Priority   int    `json:"priority"`
	Minimal    string `json:"minimal_client_version"`
}

func readCatalog(text string) []catalogModel {
	var c struct {
		Models []catalogModel `json:"models"`
	}
	if json.Unmarshal([]byte(text), &c) != nil {
		return nil
	}
	return c.Models
}

func (d *Driver) modelSource(program, run string, env []string) modellist.Source {
	return modellist.Source{
		Dir: outerfence.ResultsDir(d.cfg.Getenv, homeFromEnv(env)), Agent: "codex", Account: d.cfg.CodexHome, Program: program,
		Fetch: func(ctx context.Context) (string, bool, error) {
			list := func(args ...string) (string, error) {
				cmd := winshim.CommandContext(ctx, run, append([]string{"debug", "models"}, args...)...)
				cmd.Env, cmd.Dir, cmd.WaitDelay = env, envallow.ProbeDir(cmd.Path), time.Second
				out, err := cmd.Output()
				if err == nil && len(readCatalog(string(out))) == 0 {
					err = errors.New("codex listed no models")
				}
				return string(out), err
			}
			text, err := list()
			if err != nil {
				return "", false, err
			}
			builtIn, err := list("--bundled")
			return text, err != nil || text != builtIn, nil
		},
	}
}

// gpt-5.5 works through command tools of an older kind, which peer refuses.
const unsupportedModel = "gpt-5.5"

func offered(models []catalogModel, installed string) (names []string) {
	models = slices.Clone(models)
	slices.SortStableFunc(models, func(a, b catalogModel) int { return a.Priority - b.Priority })
	for _, m := range models {
		tooNew := installed != "" && m.Minimal != "" && modellist.CompareVersions(m.Minimal, installed) > 0
		if m.Visibility == "list" && !tooNew && m.Slug != unsupportedModel {
			names = append(names, m.Slug)
		}
	}
	return names
}

// PickModel is the model for a job whose user named none: the newest Terra that Codex offers, else Codex's own first choice.
func (d *Driver) PickModel(ctx context.Context) (model, note string) {
	if _, real := d.cfg.Runner.(ExecRunner); !real || standins.Only {
		return DefaultModel, ""
	}
	native, err := driver.ResolveCodexSeatExecutable(d.Command("codex", d.cfg.Getenv), d.cfg.Runner)
	if err != nil {
		return DefaultModel, ""
	}
	source := d.modelSource(native.Path, native.Path, d.spawnEnv(d.cfg.Environ()))
	list := readCatalog(source.Text(ctx))
	if len(list) == 0 {
		return DefaultModel, ""
	}
	return choose(offered(list, versionNumber.FindString(detectCodexVersionAt(native.Path))), source.Refused())
}

var versionNumber = regexp.MustCompile(`\d+(\.\d+)+`)

func choose(names, refused []string) (model, note string) {
	names = slices.DeleteFunc(slices.Clone(names), func(m string) bool { return slices.Contains(refused, m) })
	if model := modellist.Newest(names, terra); model != "" {
		return model, ""
	}
	if len(names) == 0 {
		return DefaultModel, ""
	}
	return names[0], "Codex offers no Terra model that peer can use, so peer uses Codex's first choice, " + names[0] + ". It may use up your allowance faster. To choose another: --model or PEER_MODEL_CODEX."
}

func knownToolsOnly(text string) []byte {
	var list map[string]any
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if decoder.Decode(&list) != nil {
		return nil
	}
	models, _ := list["models"].([]any)
	if len(models) == 0 {
		return nil
	}
	for _, m := range models {
		if m, ok := m.(map[string]any); ok {
			m["experimental_supported_tools"] = []string{}
		}
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(map[string]any{"models": models}) != nil {
		return nil
	}
	return out.Bytes()
}

func (d *Driver) addModelList(ctx context.Context, plan *launchPlan) {
	source := d.modelSource(plan.source, plan.program, plan.env)
	listed := func(text string) bool {
		return slices.ContainsFunc(readCatalog(text), func(m catalogModel) bool { return m.Slug == plan.model })
	}
	text := source.Text(ctx)
	if text != "" && !listed(text) {
		text = source.Again(ctx)
	}
	if text == "" {
		return
	}
	plan.models, plan.refuse = knownToolsOnly(text), source.Refuse
	if !listed(text) {
		plan.offered = offered(readCatalog(text), "")
	}
}

func (p *launchPlan) useModelList(dir string) error {
	if len(p.models) == 0 || dir == "" {
		return nil
	}
	sum := sha256.Sum256(p.models)
	path := filepath.Join(dir, fmt.Sprintf("codex-list-%x.json", sum[:12]))
	if had, err := os.ReadFile(path); err != nil || !bytes.Equal(had, p.models) {
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(path, p.models, 0o600)); err != nil {
			return fmt.Errorf("save Codex's model list: %w", err)
		}
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	old, _ := filepath.Glob(filepath.Join(dir, "codex-list-*.json"))
	for _, name := range old {
		if info, err := os.Stat(name); err == nil && now.Sub(info.ModTime()) > listsKept {
			_ = os.Remove(name)
		}
	}
	arg := []string{"-c", fmt.Sprintf("model_catalog_json=%q", path)}
	p.off = append(slices.Clone(p.off), arg...)
	p.args = append(arg, p.args...)
	return nil
}
