package outerfence

import _ "embed"

//go:embed copilot_job.sb
var copilotJobRules string

const programKeepsItsFiles = `(deny file-read-data
  (require-all
    (require-any (subpath (param "HOME_DIR")) (subpath (param "KEYCHAINS")))
    (require-not (process-path (param "PROGRAM")))))
`

type CopilotJob struct {
	ReadAnything bool
}

func (c *CopilotJob) rules() string {
	switch {
	case c == nil:
		return ""
	case c.ReadAnything:
		return copilotJobRules + readAnythingRules + programKeepsItsFiles
	}
	return copilotJobRules
}
