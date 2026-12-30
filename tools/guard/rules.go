package main

type rule struct{ Name, Why, Instead string }

var rules = []rule{
	{"gofmt", "an unformatted file makes the next edit to it a noisy diff, and a generated check that reads the source text misses its place", "run gofmt -w on it, from the Go that go.mod names, since releases differ"},
	{"scanner", "bufio.Scanner stops at a 64 KiB line and says so only through Err, so a long line ends the read early", "call Buffer with a stated limit and check Err in the same function"},
	{"private-mode", "peer's state holds prompts and answers, and a 0644 file or 0755 folder lets every local user read them", "use 0o600 for files and 0o700 for folders"},
	{"exec-bound", "a command without a context can hang peer, and without WaitDelay a grandchild that keeps the pipe open does", "use exec.CommandContext and set WaitDelay in the same function"},
	{"raw-git", "Git started by hand can run a job's hooks, filters and fsmonitor, or follow the caller's GIT_ variables", "use the helpers in internal/peer/worktree or seatfile"},
	{"save-row", "registry.Save writes back a row that another process may have changed since it was read", "use registry.Update; Save is only for a row nobody else has seen"},
	{"raw-rename", "os.Rename fails on Windows when a reader holds the target open", "use fsutil.RenameReplace"},
	{"os-literal", "a fixed operating system name passed as a value makes a check answer for the wrong computer", "pass runtime.GOOS, or take the platform as a parameter"},
	{"time-text", "whole-second or text-compared times put events in the wrong order", "format with time.RFC3339Nano and compare time.Time values"},
	{"json-name", "a struct field without a json tag reaches users and schemas under its Go name", "tag every exported field of a type that is written as JSON"},
	{"loose-json", "json.Unmarshal ignores a misspelled argument, and the call then runs with the default", "decode what a client sent with decodeStrict"},
	{"tool-path", "a fixed /bin or /usr/bin path is missing on systems such as NixOS, and a check that needs it fails there", "find the program on PATH, or list the path in fixedTools with the reason"},
	{"path-compare", "comparing spellings of a path misses links, letter case and junctions", "compare with os.SameFile, or resolve both sides first"},
	{"job-file", "a job can replace any file in its folder with a link, a pipe or a folder", "read and write through internal/peer/seatfile"},
	{"ignored-file", "a tracked file that .gitignore also matches drops out of the next add", "fix the ignore rule or stop tracking the file"},
	{"bad-link", "a tracked link that is absolute or leads nowhere works on one computer only", "link to a relative path in the repository"},
	{"nested-module", "go test ./... skips a nested module without saying so", "keep one go.mod at the root"},
	{"built-file", "a compiled program in the tree goes stale and ships", "build it when it is needed"},
	{"missing-file", "a script, workflow or make target that names a file which is not there fails, or quietly does nothing", "add the file or drop the reference"},
	{"shared-tmp", "a fixed name in /tmp can be planted by another user, and a second setup overwrites the first", "use a folder in the user's home, or mktemp"},
	{"missing-test", "a comment that cites a test which does not exist claims evidence nobody has", "name the real test"},
	{"empty-array", "macOS ships bash 3.2, where an empty array under set -u stops the script", `write ${name[@]+"${name[@]}"}`},
	{"text-as-flag", "a request that starts with a dash is read as an option when it follows a flag as its own argument", "join it to the flag with =, or put -- before it"},
	{"private-doc", "a message that names a document the public copy leaves out sends people to a file they do not have", "name a page that ships"},
	{"cli-flag", "a flag that the vendor's own help does not list makes the program refuse to start", "check docs/reference/seat-surfaces, and record the new help there first"},
}
