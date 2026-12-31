package outerfence

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

//go:embed claude_job.sb
var claudeJobRules string

type ClaudeJob struct {
	ConfigFile string
	// In its own folder Claude may read files whose names start as in Open, and change
	// only Own, this job's conversation. The rest is closed to it too.
	Open []string
	// Claude may list the folders in Listed and below, but open no file there.
	Listed       []string
	Own          string
	ReadAnything bool
}

func (c *ClaudeJob) rules(home string) string {
	if c == nil {
		return ""
	}
	rules := claudeJobRules
	if c.ReadAnything {
		rules += readAnythingRules + programKeepsItsFiles
	}
	rules += "(deny file-read-data (require-all (subpath (param \"HOME_DIR\")) (require-not (literal (param \"HOME_DIR\")))))\n"
	for _, name := range c.Open {
		rules += fmt.Sprintf("(allow file-read-data (require-all (regex #\"^%s[^/]*$\") (process-path (param \"PROGRAM\"))))\n", startsWith(home+"/"+name))
	}
	for _, name := range c.Listed {
		rules += fmt.Sprintf("(allow file-read-data (require-all (subpath \"%s\") (require-any (vnode-type DIRECTORY) (vnode-type SYMLINK)) (process-path (param \"PROGRAM\"))))\n", quoteSeatbelt(home+"/"+name))
	}
	if c.Own != "" {
		rules += fmt.Sprintf("(allow file-read-data file-write* (require-all (subpath \"%s\") (process-path (param \"PROGRAM\"))))\n", quoteSeatbelt(c.Own))
	}
	for _, start := range []string{home + "/.credentials.json", c.ConfigFile} {
		if start != "" {
			rules += fmt.Sprintf("(deny file-read-data file-write* (regex #\"^%s[^/]*$\"))\n", startsWith(start))
		}
	}
	return rules + claudeNoKeychain
}

func startsWith(path string) string { return strings.ReplaceAll(regexp.QuoteMeta(path), `"`, ".") }

const claudeNoKeychain = `(deny process-exec* (literal "/usr/bin/security"))
(deny file-read-data file-write* (subpath (param "KEYCHAINS")))
(deny mach-lookup
  (global-name "com.apple.SecurityServer")
  (global-name "com.apple.securityd.xpc")
  (global-name "com.apple.securityd"))
`
