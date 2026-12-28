package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
)

// LogSinkEnv names the file the TUI's diagnostic log is written to.
//
// The default is DISCARD, not a file, and that choice is worth stating: a
// TUI that silently grows a log file in the user's repo on every run is a
// surprise, and the diagnostics here are for someone actively debugging
// ingestion, not for routine operation. Set PEER_TUI_LOG=/path/to/file to
// turn them on.
const LogSinkEnv = "PEER_TUI_LOG"

func redirectLog() func() {
	path := os.Getenv(LogSinkEnv)
	if path == "" {
		log.SetOutput(io.Discard)
		return func() {}
	}

	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			// A log sink that cannot be created must not take the TUI down
			// with it, and it must not fall back to stderr either — that
			// is the exact corruption this function exists to prevent.
			log.SetOutput(io.Discard)
			return func() {}
		}
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.SetOutput(io.Discard)
		return func() {}
	}

	log.SetOutput(f)
	return func() {
		log.SetOutput(io.Discard)
		_ = f.Close()
	}
}
