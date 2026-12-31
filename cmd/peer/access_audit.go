package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type accessStarter struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

type accessWider struct {
	Setting string `json:"setting"`
	Ran     string `json:"ran"`
	Allowed string `json:"allowed"`
}

type accessJob struct {
	ID        string        `json:"engagement_id"`
	Job       string        `json:"job"`
	Agent     string        `json:"agent"`
	State     string        `json:"state"`
	CreatedAt string        `json:"created_at"`
	StartedBy accessStarter `json:"started_by"`
	Role      string        `json:"role,omitempty"`
	RoleBy    string        `json:"role_by,omitempty"`
	Model     string        `json:"model,omitempty"`
	Effort    string        `json:"effort,omitempty"`
	Recorded  bool          `json:"recorded"`
	Unknown   string        `json:"unknown,omitempty"`
	Settings  role.Limits   `json:"settings,omitempty"`
	HireReads []string      `json:"hire_reads,omitempty"`
	NotHeld   []string      `json:"not_held"`
	Wider     []accessWider `json:"wider,omitempty"`

	couldExceed, cantTell bool
}

type accessAudit struct {
	Kind       string      `json:"kind"`
	WiderThan  string      `json:"wider_than,omitempty"`
	Compared   role.Limits `json:"compared_with,omitempty"`
	Checked    int         `json:"checked"`
	Wider      int         `json:"wider"`
	NotHeld    int         `json:"not_held"`
	NoRecord   int         `json:"not_recorded"`
	Unknown    int         `json:"unknown"`
	Unreadable int         `json:"unreadable"`
	Matched    int         `json:"matched"`
	Jobs       []accessJob `json:"jobs"`
	Note       string      `json:"note"`
}

const accessAuditNote = "started_by is what each job recorded. peer can't tell a person from an agent that uses the same terminal; such jobs say not_recorded."

func startedBy(row *registry.Row) accessStarter {
	if row.CallerEngagementID != "" {
		return accessStarter{Kind: "job", ID: row.CallerEngagementID}
	}
	if fromMCP(row) {
		return accessStarter{Kind: "app"}
	}
	return accessStarter{Kind: "not_recorded"}
}

func auditJob(row *registry.Row, most role.Limits) accessJob {
	if err := row.RefuseChange(); err != nil {
		return accessJob{ID: row.EngagementID, Job: row.Verb, Agent: row.Seat, State: string(row.State), CreatedAt: row.CreatedAt, StartedBy: accessStarter{Kind: "not_recorded"}, NotHeld: []string{}, Unknown: err.Error()}
	}
	job := accessJob{ID: row.EngagementID, Job: row.Verb, Agent: row.Seat, State: string(row.State), CreatedAt: row.CreatedAt, StartedBy: startedBy(row),
		Model: row.ModelRequested, Effort: row.EffortRequested, Recorded: len(row.Grant) > 0, NotHeld: []string{}}
	if row.Role != nil {
		job.Role, job.RoleBy = row.Role.Name, row.Role.DefinedBy
	}
	if !job.Recorded {
		return job
	}
	grant, held := maps.Clone(row.Grant), engage.HeldLimits(row)
	job.HireReads = row.HireReads
	if w := row.Widest; w != nil {
		grant = maps.Clone(w.Grant)
		if len(w.HireReads) > 0 {
			job.HireReads = w.HireReads
		}
		for _, name := range w.NotHeld {
			held[name] = false
		}
	}
	job.Settings = grant
	for _, name := range role.LimitNames() {
		values := role.LimitWords(name)
		widest, ran := values[len(values)-1], grant[name]
		if _, known := held[name]; !known && ran != widest {
			ran, grant[name] = unknownValue, unknownValue
		}
		if ran == unknownValue {
			job.cantTell = job.cantTell || most[name] != widest
			continue
		}
		loose := ran != widest && !held[name]
		if loose {
			job.NotHeld = append(job.NotHeld, name)
		}
		if most[name] == "" {
			continue
		}
		if role.EffectOf(name, most[name], ran) == role.EffectWider {
			job.Wider = append(job.Wider, accessWider{name, ran, most[name]})
		}
		job.couldExceed = job.couldExceed || loose && most[name] != widest
	}
	return job
}

func auditLimits(name string) (role.Limits, error) {
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		return nil, err
	}
	if name == "policy" {
		policy, err := role.LoadPolicy(dir)
		if err == nil && policy == nil {
			err = errors.New("no policy.yaml limits any job, so no job is past it; name a role to compare with")
		}
		return policy, err
	}
	r, err := role.Load(dir, name)
	if err != nil {
		return nil, err
	}
	return r.Limits, nil
}

func runAccessAudit(f accessFlags, words []string, usage func(error) int, stdout, stderr *os.File) int {
	out := accessAudit{Kind: "access_audit", WiderThan: f.wider, Jobs: []accessJob{}, Note: accessAuditNote}
	if f.wider != "" {
		var err error
		if out.Compared, err = auditLimits(f.wider); err != nil {
			return usage(err)
		}
	}
	root := registryRootFromEnv(os.Getenv)
	var ids []string
	if len(words) == 1 {
		id, code, ok := resolveCLIDelegationID(stdout, stderr, accessVerb, root, words[0], f.json)
		if !ok {
			return code
		}
		ids = []string{id}
	} else {
		entries, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return usage(err)
		}
		for _, e := range entries {
			if !e.IsDir() && registry.IsRowFileName(e.Name()) {
				ids = append(ids, strings.TrimSuffix(e.Name(), ".json"))
			}
		}
	}
	for _, id := range ids {
		row, err := registry.LoadForReading(root, id)
		if err != nil {
			if len(words) == 1 {
				return usage(fmt.Errorf("no readable job %s in this project; peer %s audit lists them", id, accessVerb))
			}
			out.Unreadable++
			continue
		}
		if row.FenceBasis == fence.BasisNoInvocation && row.RefuseChange() == nil {
			if len(words) == 1 {
				return usage(fmt.Errorf("%s holds several attempts and ran no agent itself; audit one of %s", id, strings.Join(row.VoiceEngagementIDs, ", ")))
			}
			continue
		}
		job := auditJob(row, out.Compared)
		out.Checked++
		switch {
		case job.Unknown != "":
			out.Unknown++
		case !job.Recorded:
			out.NoRecord++
		case len(job.Wider) > 0:
			out.Wider++
		case job.couldExceed || f.wider == "" && len(job.NotHeld) > 0:
			out.NotHeld++
		case job.cantTell:
			out.Unknown++
		}
		if f.wider == "" || len(job.Wider) > 0 || job.couldExceed || job.cantTell || !job.Recorded {
			out.Jobs = append(out.Jobs, job)
		}
	}
	slices.SortFunc(out.Jobs, func(a, b accessJob) int {
		if (a.Unknown == "") != (b.Unknown == "") {
			return strings.Compare(a.Unknown, b.Unknown)
		}
		if c := strings.Compare(b.CreatedAt, a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	out.Matched = len(out.Jobs)
	if !f.all && len(out.Jobs) > f.limit {
		out.Jobs = out.Jobs[:f.limit]
	}
	if f.json {
		writeAccessJSON(stdout, out)
	} else {
		writeAccessAudit(stdout, out)
	}
	return exitOK
}

func writeAccessAudit(w *os.File, out accessAudit) {
	if out.WiderThan == "" {
		fmt.Fprintf(w, "jobs checked in this project: %d\n", out.Checked)
	} else {
		fmt.Fprintf(w, "compared with %s: %s\n  %d jobs checked\n  %d allowed more\n  %d allowed no more, but nothing enforced it\n  %d too old to tell\n  %d unknown, because the record doesn't say or this peer can't vouch for it\n  %d within it, not listed\n",
			out.WiderThan, out.Compared.Summary(), out.Checked, out.Wider, out.NotHeld, out.NoRecord, out.Unknown, out.Checked-out.Wider-out.NotHeld-out.NoRecord-out.Unknown)
	}
	if out.Unreadable > 0 {
		fmt.Fprintf(w, "%d records couldn't be read and are not counted\n", out.Unreadable)
	}
	for _, j := range out.Jobs {
		title := []string{hintID(w, j.ID), j.Job, j.Agent}
		if j.Role != "" {
			title = append(title, "as "+j.Role)
		}
		fmt.Fprintf(w, "\n%s\n", strings.Join(append(title, j.CreatedAt), "  "))
		by := map[string]string{"job": "job " + j.StartedBy.ID, "app": "an app, over MCP", "not_recorded": "not recorded"}[j.StartedBy.Kind]
		rows := []labelled{{label: "started by", text: by}}
		if j.Unknown != "" {
			writeLabelled(w, labelled{label: "allowed", text: "unknown: " + j.Unknown})
			continue
		}
		if !j.Recorded {
			writeLabelled(w, append(rows, labelled{label: "allowed", text: "not recorded; this job is from an older peer"})...)
			continue
		}
		rows = append(rows, labelled{label: "allowed", text: j.Settings.Summary()})
		if len(j.HireReads) > 0 {
			rows = append(rows, labelled{label: "hire_reads", text: strings.Join(j.HireReads, ", ")})
		}
		if len(j.NotHeld) > 0 {
			rows = append(rows, labelled{label: "not enforced", text: strings.Join(j.NotHeld, ", ")})
		}
		for _, x := range j.Wider {
			rows = append(rows, labelled{label: "allowed more", text: fmt.Sprintf("%s: %s; %s allows %s", x.Setting, x.Ran, out.WiderThan, x.Allowed)})
		}
		writeLabelled(w, rows...)
	}
	if slices.ContainsFunc(out.Jobs, func(j accessJob) bool { return j.StartedBy.Kind == "not_recorded" && j.Unknown == "" }) {
		fmt.Fprintf(w, "\n%s\n", strings.Join(wrapWords(out.Note, pageWidth()), "\n"))
	}
	if out.Matched > len(out.Jobs) {
		fmt.Fprintf(w, "\n%d more; --all shows them\n", out.Matched-len(out.Jobs))
	}
}

func fromMCP(row *registry.Row) bool {
	_, ok := registry.MCPAdmissionOf(row)
	return ok
}
