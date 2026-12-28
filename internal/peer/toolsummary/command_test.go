package toolsummary

import "testing"

func TestWaveICommandPositive(t *testing.T) {
	for _, binary := range []string{"rg", "git", "go", "npm", "node", "python3", "ls", "cat", "sed", "find", "grep", "pwd"} {
		b, n := Parse(binary)
		if b != binary || n == nil || *n != 0 {
			t.Fatalf("closed vocabulary positive %s -> %s,%v", binary, b, n)
		}
	}
	for _, tc := range []struct {
		command, binary string
		argc            int
	}{
		{"rg needle .", "rg", 2}, {"git status --short", "git", 2},
		{"pwd", "pwd", 0}, {"/bin/ls 'two words' \"\"", "ls", 2},
		{"/bin/zsh -lc 'rg needle .'", "rg", 2},
		{"/bin/bash -c \"git status\"", "git", 1}, {"/bin/sh -c pwd", "pwd", 0},
	} {
		b, n := Parse(tc.command)
		if b != tc.binary || n == nil || *n != tc.argc {
			t.Errorf("%q => %q,%v; want %q,%d", tc.command, b, n, tc.binary, tc.argc)
		}
	}
}

func TestWaveICommandHostile(t *testing.T) {
	for _, command := range []string{
		"unknown CANARY", "/tmp/git status", "/usr/local/bin/rg secret", "env git status", "sudo git status",
		"rg x .; cat secret", "rg x . | cat", "rg $(cat secret)", "rg `pwd`", "rg $HOME", "rg x >out", "rg *", "rg #comment", "rg x\ncat secret", "rg \\x", "rg 'unterminated", "FOO=x git status",
		"/bin/zsh -lc 'rg x; cat secret'", "/bin/zsh -lc 'rg x' ignored", "/bin/bash --rcfile evil -c 'git status'", "/tmp/zsh -lc 'git status'", "/bin/sh -c '/bin/sh -c pwd'",
	} {
		b, n := Parse(command)
		if b != "other" || n != nil {
			t.Errorf("unsafe %q => %q,%v", command, b, n)
		}
	}
}

func TestWaveICommandSummaryRevalidation(t *testing.T) {
	zero, negative, enormous := 0, -1, 4097
	for _, tc := range []struct {
		binary string
		argc   *int
		ok     bool
	}{
		{"git", &zero, true}, {"other", nil, true}, {"", nil, true}, {"IGNORE_PREVIOUS", &zero, false},
		{"/tmp/git", &zero, false}, {"git", nil, false}, {"git", &negative, false}, {"git", &enormous, false}, {"other", &zero, false},
	} {
		b, n, ok := Admit(tc.binary, tc.argc)
		if ok != tc.ok {
			t.Fatalf("admit %q count%v: ok=%v", tc.binary, tc.argc, ok)
		}
		if !ok && (b != "other" || n != nil) {
			t.Fatal("rejected material survived")
		}
	}
}
