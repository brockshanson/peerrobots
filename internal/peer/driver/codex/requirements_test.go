package codex

import (
	"context"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const requirementsArgvVerifiedAgainst = "codex-cli 0.175.0"

func TestInvoke_AdminRequirementsRetainedBySeatArgv(t *testing.T) {
	const model = "gpt-5.6-codex"
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	e := &driver.Engagement{EngagementID: "requirements-argv", Turn: 1, ModelRequested: model}

	if _, err := d.Invoke(context.Background(), e, "bounded offline requirements probe"); err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}

	want := []string{
		"exec",
		"--skip-git-repo-check",
		"--strict-config",
		"--ignore-user-config",
		"--model", model,
		"--json",
		"-c", `model_reasoning_effort="xhigh"`,
		"-c", "features.memories=false",
		"-c", "project_doc_max_bytes=0",
		"-c", "project_root_markers=[]",
		"-c", "allow_login_shell=false",
		"-c", "features.shell_snapshot=false",
		"-c", `shell_environment_policy.set.ZDOTDIR="/dev/null"`,
		"-c", `shell_environment_policy.set.SHLVL="1"`,
		"-c", wantCommandVariables(),
		"-c", `default_permissions="peer"`,
		"-c", `permissions.peer={extends=":read-only",filesystem={},network={enabled=false}}`,
		"-c", `web_search="disabled"`,
		"-c", "features.apps=false",
		"-c", "features.image_generation=false",
		"-c", "features.plugins=false",
		"-c", "features.tool_suggest=false",
		"-c", "features.remote_plugin=false",
		"-c", "features.skill_mcp_dependency_install=false",
		"--", "bounded offline requirements probe",
	}
	if want = withHostWindowsSandbox(want); !reflect.DeepEqual(fr.gotArgs, want) {
		t.Fatalf("seat argv drifted from %s; managed requirements need --ignore-user-config and every listed peer override intact\n got: %#v\nwant: %#v", requirementsArgvVerifiedAgainst, fr.gotArgs, want)
	}
}

func TestResume_AdminRequirementsRetainedBySeatArgv(t *testing.T) {
	const (
		threadID = "requirements-recorded-thread"
		model    = "gpt-5.6-codex"
		message  = "bounded offline requirements resume probe"
	)
	workdir := t.TempDir()
	cases := []struct {
		name           string
		workspaceWrite bool
		wantDir        string
		want           []string
	}{
		{
			name:    "read-only",
			wantDir: "",
			want: []string{
				"exec",
				"resume", threadID,
				"--skip-git-repo-check",
				"--strict-config",
				"--ignore-user-config",
				"--model", model,
				"--json",
				"-c", `model_reasoning_effort="xhigh"`,
				"-c", "features.memories=false",
				"-c", "project_doc_max_bytes=0",
				"-c", "project_root_markers=[]",
				"-c", "allow_login_shell=false",
				"-c", "features.shell_snapshot=false",
				"-c", `shell_environment_policy.set.ZDOTDIR="/dev/null"`,
				"-c", `shell_environment_policy.set.SHLVL="1"`,
				"-c", wantCommandVariables(),
				"-c", `default_permissions="peer"`,
				"-c", `permissions.peer={extends=":read-only",filesystem={},network={enabled=false}}`,
				"-c", `web_search="disabled"`,
				"-c", "features.apps=false",
				"-c", "features.image_generation=false",
				"-c", "features.plugins=false",
				"-c", "features.tool_suggest=false",
				"-c", "features.remote_plugin=false",
				"-c", "features.skill_mcp_dependency_install=false",
				"--", message,
			},
		},
		{
			name:           "workspace-write",
			workspaceWrite: true,
			wantDir:        workdir,
			want: []string{
				"exec",
				"resume", threadID,
				"--skip-git-repo-check",
				"--strict-config",
				"--ignore-user-config",
				"--model", model,
				"--json",
				"-c", `model_reasoning_effort="xhigh"`,
				"-c", "features.memories=false",
				"-c", "project_doc_max_bytes=0",
				"-c", "project_root_markers=[]",
				"-c", "allow_login_shell=false",
				"-c", "features.shell_snapshot=false",
				"-c", `shell_environment_policy.set.ZDOTDIR="/dev/null"`,
				"-c", `shell_environment_policy.set.SHLVL="1"`,
				"-c", wantCommandVariables(),
				"-c", `default_permissions="peer"`,
				"-c", `permissions.peer={extends=":workspace",filesystem={":slash_tmp"="read"},network={enabled=false}}`,
				"-c", `web_search="disabled"`,
				"-c", "features.apps=false",
				"-c", "features.image_generation=false",
				"-c", "features.plugins=false",
				"-c", "features.tool_suggest=false",
				"-c", "features.remote_plugin=false",
				"-c", "features.skill_mcp_dependency_install=false",
				"--", message,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{}
			d := New(Config{Runner: fr, WorkspaceWrite: tc.workspaceWrite, BlobRoot: t.TempDir()})
			thread := threadID
			e := &driver.Engagement{
				EngagementID:   "requirements-resume-argv-" + tc.name,
				Turn:           2,
				ModelRequested: model,
				Workdir:        &workdir,
				Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &thread},
			}

			if _, err := d.Resume(context.Background(), e, message); err != nil {
				t.Fatalf("Resume returned error: %v", err)
			}
			if want := withHostWindowsSandbox(tc.want); !reflect.DeepEqual(fr.gotArgs, want) {
				t.Fatalf("resume seat argv drifted from %s; managed requirements and the complete continuation fence must remain intact\n got: %#v\nwant: %#v", requirementsArgvVerifiedAgainst, fr.gotArgs, tc.want)
			}
			if fr.gotDir != tc.wantDir {
				t.Fatalf("resume cwd = %q, want %q for %s posture", fr.gotDir, tc.wantDir, tc.name)
			}
		})
	}
}

func withHostWindowsSandbox(want []string) []string {
	extra := windowsSandboxArgs(runtime.GOOS)
	if extra == nil {
		return want
	}
	for i, a := range want {
		if strings.HasPrefix(a, "permissions.peer=") {
			own := strings.Replace(a, `":slash_tmp"="read"`, "", 1)
			return slices.Concat(want[:i], []string{own}, extra, want[i+1:])
		}
	}
	return want
}

func wantCommandVariables(more ...string) string {
	var names []string
	for _, name := range slices.Concat(secretsAllowlist, envallow.PlatformNames, []string{"ZDOTDIR", "SHLVL"}, more) {
		names = append(names, strconv.Quote(name))
	}
	return "shell_environment_policy.include_only=[" + strings.Join(names, ",") + "]"
}
