package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/fakecli/bdflags"
)

type config struct {
	Stdout      string     `json:"stdout"`
	Stderr      string     `json:"stderr"`
	StdoutBytes int        `json:"stdout_bytes"`
	StderrBytes int        `json:"stderr_bytes"`
	ExitCode    int        `json:"exit_code"`
	Sleep       bool       `json:"sleep"`
	DrainStdin  bool       `json:"drain_stdin"`
	Record      *record    `json:"record"`
	Responses   []response `json:"responses"`
	PassThrough string     `json:"pass_through"`
}

type record struct {
	Path     string `json:"path"`
	Append   bool   `json:"append"`
	Cwd      bool   `json:"cwd"`
	Args     string `json:"args"`
	ArgIndex *int   `json:"arg_index"`
	Text     string `json:"text"`
	Env      bool   `json:"env"`
}

type response struct {
	Args        []string `json:"args"`
	ExactArgs   bool     `json:"exact_args"`
	ArgIndex    int      `json:"arg_index"`
	ArgEquals   string   `json:"arg_equals"`
	ArgContains string   `json:"arg_contains"`
	Stdout      string   `json:"stdout"`
	Stderr      string   `json:"stderr"`
	StdoutBytes int      `json:"stdout_bytes"`
	StderrBytes int      `json:"stderr_bytes"`
	ExitCode    int      `json:"exit_code"`
	Sleep       bool     `json:"sleep"`
	WritePath   string   `json:"write_path"`
	WriteText   string   `json:"write_text"`
	WriteArg    *int     `json:"write_arg"`
	WriteEnv    string   `json:"write_env"`
	WriteSuffix string   `json:"write_suffix"`
	ProbeEnv    string   `json:"probe_env"`
	ProbeSuffix string   `json:"probe_suffix"`
	IfPresent   string   `json:"if_present"`
	IfAbsent    string   `json:"if_absent"`
}

func main() {
	configPath := os.Args[0] + ".json"
	if executable, err := os.Executable(); err == nil {
		configPath = executable + ".json"
	}
	if override := os.Getenv("PEER_FAKECLI_CONFIG"); override != "" {
		configPath = override
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		os.Exit(90)
	}
	var cfg config
	if json.Unmarshal(raw, &cfg) != nil {
		os.Exit(90)
	}
	args := os.Args[1:]
	if cfg.Record != nil {
		recordExecution(*cfg.Record, args)
	}
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name == "bd" || name == "fake-bd" {
		if err := bdflags.Check(args); err != nil {
			_, _ = io.WriteString(os.Stderr, "Error: "+err.Error()+"\n")
			os.Exit(1)
		}
	}
	if cfg.DrainStdin {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	out, errout, outBytes, errBytes, exit, sleep := cfg.Stdout, cfg.Stderr, cfg.StdoutBytes, cfg.StderrBytes, cfg.ExitCode, cfg.Sleep
	matched := false
	for _, response := range cfg.Responses {
		if matches(response, args) {
			matched = true
			out, errout = response.Stdout, response.Stderr
			outBytes, errBytes, exit, sleep = response.StdoutBytes, response.StderrBytes, response.ExitCode, response.Sleep
			writeResponse(response, args)
			if response.ProbeEnv != "" {
				probe := filepath.Join(os.Getenv(response.ProbeEnv), response.ProbeSuffix)
				if _, err := os.Stat(probe); err == nil {
					out = response.IfPresent
				} else {
					out = response.IfAbsent
				}
			}
			break
		}
	}
	if !matched && cfg.PassThrough != "" {
		cmd := exec.Command(cfg.PassThrough, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				os.Exit(exit.ExitCode())
			}
			os.Exit(91)
		}
		return
	}
	if sleep {
		for {
			time.Sleep(100 * time.Millisecond)
		}
	}
	_, _ = io.WriteString(os.Stdout, out)
	_, _ = io.WriteString(os.Stderr, errout)
	if outBytes > 0 {
		_, _ = os.Stdout.Write(make([]byte, outBytes))
	}
	if errBytes > 0 {
		_, _ = os.Stderr.Write(make([]byte, errBytes))
	}
	if exit != 0 {
		os.Exit(exit)
	}
}

func matches(response response, args []string) bool {
	if response.ArgContains != "" {
		for _, arg := range args {
			if arg == response.ArgContains {
				return true
			}
		}
		return false
	}
	if response.ExactArgs {
		if len(args) != len(response.Args) {
			return false
		}
		for i := range args {
			if args[i] != response.Args[i] {
				return false
			}
		}
		return true
	}
	if len(response.Args) > 0 {
		if len(args) != len(response.Args) {
			return false
		}
		for i := range args {
			if args[i] != response.Args[i] {
				return false
			}
		}
		return true
	}
	return response.ArgIndex >= 0 && response.ArgIndex < len(args) && args[response.ArgIndex] == response.ArgEquals
}

func writeResponse(response response, args []string) {
	path := response.WritePath
	if response.WriteEnv != "" {
		path = filepath.Join(os.Getenv(response.WriteEnv), response.WriteSuffix)
	}
	if path == "" {
		return
	}
	text := response.WriteText
	if response.WriteArg != nil && *response.WriteArg >= 0 && *response.WriteArg < len(args) {
		text = args[*response.WriteArg]
	}
	_ = os.WriteFile(path, []byte(text), 0o600)
}

func recordExecution(cfg record, args []string) {
	var b strings.Builder
	if cfg.Cwd {
		if cwd, err := os.Getwd(); err == nil {
			b.WriteString(cwd)
			b.WriteByte('\n')
		}
	}
	switch cfg.Args {
	case "space":
		b.WriteString(strings.Join(args, " "))
		b.WriteByte('\n')
	case "lines":
		for _, arg := range args {
			b.WriteString(arg)
			b.WriteByte('\n')
		}
	}
	if cfg.ArgIndex != nil && *cfg.ArgIndex >= 0 && *cfg.ArgIndex < len(args) {
		b.WriteString(args[*cfg.ArgIndex])
		b.WriteByte('\n')
	}
	b.WriteString(cfg.Text)
	if cfg.Env {
		for _, entry := range os.Environ() {
			b.WriteString(entry)
			b.WriteByte('\n')
		}
	}
	flags := os.O_WRONLY | os.O_CREATE
	if cfg.Append {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(cfg.Path, flags, 0o600)
	if err != nil {
		return
	}
	_, _ = io.WriteString(file, b.String())
	_ = file.Close()
}
