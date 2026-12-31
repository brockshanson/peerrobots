package main

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
)

var jsonErrorGuardVerbs = map[string]bool{"result": true, "status": true, "nudge": true, "judge": true, "doctor": true, accessVerb: true}

func hasJSONFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "--json" {
			return true
		}
	}
	return false
}

func withJSONErrorGuard(verb string, args []string, stdout, stderr *os.File, fn func([]string, *os.File, *os.File) int) int {
	if !jsonErrorGuardVerbs[verb] || !hasJSONFlag(args) {
		return fn(args, stdout, stderr)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return fn(args, stdout, stderr)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return fn(args, stdout, stderr)
	}
	var wg sync.WaitGroup
	var outBytes int64
	var diag bytes.Buffer
	wg.Add(2)
	go func() {
		defer wg.Done()
		outBytes, _ = io.Copy(stdout, outR)
	}()
	go func() {
		defer wg.Done()
		io.Copy(io.MultiWriter(stderr, &diag), errR)
	}()
	code := fn(args, outW, errW)
	outW.Close()
	errW.Close()
	wg.Wait()
	outR.Close()
	errR.Close()
	if code == exitOK || outBytes > 0 {
		return code
	}
	errCode := "transaction_failed"
	if code == exitUsage {
		errCode = "usage_error"
	}
	writeAskCLIError(stdout, errCode, firstDiagnosticLine(diag.String(), verb), "")
	return code
}

func firstDiagnosticLine(diag, verb string) string {
	scanner := bufio.NewScanner(strings.NewReader(diag))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		return strings.TrimPrefix(line, "peer "+verb+": ")
	}
	return "peer " + verb + " failed without a diagnostic"
}
