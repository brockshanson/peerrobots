// Package procjob gives a spawned process tree one handle to kill it by.
// On unix a process group already does that, so most of
// this package is a no-op there; on windows, which has no process groups,
// the tree is a Job Object.
package procjob

import "strings"

// EngagementJobName is the job a detached worker joins so another process
// (`peer hire kill`) can terminate the worker and every process under it by
// engagement id alone. "Local\" scopes it to the logon session.
func EngagementJobName(engagementID string) string {
	return `Local\peer-` + strings.ReplaceAll(engagementID, `\`, "_")
}
