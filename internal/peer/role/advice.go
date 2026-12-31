package role

import (
	"fmt"
	"slices"
)

func (r *Refusal) Advice() (fix, person string) {
	limit := r.Subject
	switch r.Code {
	case CodeOverPolicy:
		if r.By != nil && r.Policy[limit] != "" && over(limit, r.By.Limits[limit], r.Policy[limit]) {
			return fmt.Sprintf("Use a role with %s: %s, or no role; peer role list shows them.", limit, words(r.Policy[limit])),
				fmt.Sprintf("Allow %s: %s in policy.yaml.", limit, words(r.By.Limits[limit]))
		}
		return "Use a role with read: worktree and secrets: none, or one with web: off and net: none.",
			"Allow both limits that the message names in policy.yaml."
	case CodeModelOverPolicy:
		return fmt.Sprintf("Use one of the %ss that the message lists, with --%s or in the role.", limit, limit), fmt.Sprintf("Add it under %s in policy.yaml.", limit)
	case CodeOverCaller:
		return fmt.Sprintf("Use a role with %s: %s, which is the most you may pass on.", limit, words(r.Caller[limit])),
			"Start this job themselves; your own limits can't be widened from inside this job."
	case CodeCallerNotHeld:
		return "Use an agent listed under runs_on, if there is one.", "Start this job themselves; your own limits can't be widened from inside this job."
	case CodeFolderHidden:
		return "Start the job in another folder.", "List the hidden place under hidden.open in policy.yaml."
	case CodePolicyNotHeld:
		if limit == "hidden" {
			return "Use another agent. Keep the hidden files out of the job's folder and out of the repository's commits.", "Change hidden.also in policy.yaml."
		}
		return "Use an agent listed under runs_on, if there is one.", fmt.Sprintf("Allow %s: %s in policy.yaml.", limit, widest(limit))
	case CodeLimitNotHeld:
		return "Use an agent listed under runs_on, if there is one.", ""
	case CodeNeedUnmet:
		if slices.Contains(needWords, limit) {
			return "Use an agent and command listed under runs_on, or a role that doesn't need " + limit + ".", ""
		}
		return "Use an agent listed under runs_on, if there is one.", ""
	}
	return "", ""
}
