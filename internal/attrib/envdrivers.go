package attrib

import (
	"os/user"
	"strconv"
	"strings"
	"sync"
)

// The tables below hold the drivers that need only the env and the
// names of the ancestors. Rows marked "unverified" come from the docs of
// the tool and were not seen on a live host.

// NewCI returns the CI driver (rank 90). A named CI wins over the
// generic row, which is last.
func NewCI() DriverProfile {
	return newEnvDriver("ci", 90,
		envProfile{
			kind: "github", marker: "GITHUB_ACTIONS", value: "true",
			names: []string{"runner.worker", "runner.listener"},
			ctx: map[string]string{
				"repo": "GITHUB_REPOSITORY", "workflow": "GITHUB_WORKFLOW", "job": "GITHUB_JOB",
				"run_id": "GITHUB_RUN_ID", "attempt": "GITHUB_RUN_ATTEMPT",
				"runner": "RUNNER_NAME", "server": "GITHUB_SERVER_URL",
			},
			derive: func(_ Proc, _ Env, ctx map[string]string) {
				if ctx["server"] != "" && ctx["repo"] != "" && ctx["run_id"] != "" {
					ctx["url"] = ctx["server"] + "/" + ctx["repo"] + "/actions/runs/" + ctx["run_id"]
				}
			},
		},
		envProfile{
			kind: "gitlab", marker: "GITLAB_CI", value: "true", names: []string{"gitlab-runner"},
			ctx: map[string]string{
				"project": "CI_PROJECT_PATH", "pipeline_id": "CI_PIPELINE_ID", "job_id": "CI_JOB_ID",
				"job": "CI_JOB_NAME", "url": "CI_JOB_URL",
			},
		},
		envProfile{
			kind: "buildkite", marker: "BUILDKITE", value: "true", names: []string{"buildkite-agent"},
			ctx: map[string]string{"job": "BUILDKITE_LABEL", "url": "BUILDKITE_BUILD_URL"},
		},
		envProfile{
			kind: "circleci", marker: "CIRCLECI", value: "true",
			ctx: map[string]string{"job": "CIRCLE_JOB", "url": "CIRCLE_BUILD_URL"},
		},
		envProfile{
			kind: "jenkins", marker: "JENKINS_URL", names: []string{"java"},
			ctx: map[string]string{"job": "JOB_NAME", "url": "BUILD_URL"},
		},
		envProfile{kind: "ci", marker: "CI"},
	)
}

// NewConductor returns the driver for the Conductor app (rank 80).
// Unverified: the name and the env keys come from the docs.
func NewConductor() DriverProfile {
	ctx := map[string]string{"workspace": "CONDUCTOR_WORKSPACE_NAME"}
	return newEnvDriver("conductor", 80,
		envProfile{kind: "conductor", names: []string{"conductor"}, ctx: ctx},
		envProfile{kind: "conductor", marker: "CONDUCTOR_WORKSPACE_NAME", ctx: ctx},
	)
}

// NewTrebi returns the driver for a Trebi run (rank 80). The env keys
// come from the Trebi source. They were not seen on a live run.
func NewTrebi() DriverProfile {
	ctx := map[string]string{"run": "TREBI_RUN_ID", "workspace": "TREBI_WORKSPACE", "agent": "TREBI_AGENT"}
	return newEnvDriver("trebi", 80,
		envProfile{kind: "trebi", names: []string{"trebi", "trebid"}, ctx: ctx},
		envProfile{kind: "trebi", marker: "TREBI_RUN_ID", ctx: ctx},
	)
}

// NewJobi returns the driver for a Jobi task (rank 80). The env keys come
// from the Jobi source. Jobi runs agents in tmux, so the env row is the
// usual match. It was not seen on a live run.
func NewJobi() DriverProfile {
	ctx := map[string]string{"task": "JOBI_TASK_ID", "tool": "JOBI_HOOK_TOOL"}
	return newEnvDriver("jobi", 80,
		envProfile{kind: "jobi", names: []string{"jobi"}, ctx: ctx},
		envProfile{kind: "jobi", marker: "JOBI_TASK_ID", ctx: ctx},
	)
}

// NewIDE returns the driver for the terminal of an IDE (rank 70). The
// VS Code names were seen on a live host. The Cursor, Windsurf and
// JetBrains rows are unverified.
func NewIDE() DriverProfile {
	ver := map[string]string{"version": "TERM_PROGRAM_VERSION"}
	return newEnvDriver("ide", 70,
		envProfile{kind: "cursor", names: []string{"cursor", "cursor helper*"}, fixed: map[string]string{"app": "Cursor"}, ctx: ver},
		envProfile{kind: "windsurf", names: []string{"windsurf", "windsurf helper*"}, fixed: map[string]string{"app": "Windsurf"}, ctx: ver},
		envProfile{kind: "vscode", names: []string{"code", "code helper*", "code-insiders"}, fixed: map[string]string{"app": "VS Code"}, ctx: ver},
		envProfile{kind: "cursor", marker: "CURSOR_TRACE_ID", fixed: map[string]string{"app": "Cursor"}, ctx: ver},
		envProfile{kind: "vscode", marker: "TERM_PROGRAM", value: "vscode", fixed: map[string]string{"app": "VS Code"}, ctx: ver},
		envProfile{
			kind: "jetbrains", marker: "TERMINAL_EMULATOR", value: "JetBrains-JediTerm",
			names: []string{"*idea*", "*goland*", "*pycharm*", "*webstorm*", "*rider*", "*clion*", "*phpstorm*", "*rubymine*", "*datagrip*"},
			derive: func(p Proc, _ Env, ctx map[string]string) {
				ctx["app"] = normName(p.Name)
			},
		},
	)
}

// NewSSH returns the driver for an SSH login (rank 60). The layer start
// is the start of the sshd process, the time of the connection.
func NewSSH() DriverProfile { return newSSH(osUserNames{}.lookup) }

func newSSH(lookup func(uid int32) string) DriverProfile {
	return newEnvDriver("ssh", 60, envProfile{
		kind: "ssh", marker: "SSH_CONNECTION", strict: true,
		names: []string{"sshd-session", "sshd", "dropbear"},
		ctx:   map[string]string{"tty": "SSH_TTY"},
		derive: func(p Proc, env Env, ctx map[string]string) {
			// SSH_CONNECTION is "client_ip client_port server_ip server_port".
			if f := strings.Fields(env.Get("SSH_CONNECTION")); len(f) >= 2 {
				ctx["client_ip"], ctx["client_port"] = f[0], f[1]
			}
			if p.UID >= 0 {
				if name := lookup(p.UID); name != "" {
					ctx["user"] = name
				}
			}
		},
	})
}

// osUserNames maps a uid to a user name and keeps the answers.
type osUserNames struct{}

var userNames sync.Map

func (osUserNames) lookup(uid int32) string {
	if v, ok := userNames.Load(uid); ok {
		return v.(string)
	}
	name := ""
	if u, err := user.LookupId(strconv.Itoa(int(uid))); err == nil {
		name = u.Username
	}
	userNames.Store(uid, name)
	return name
}

// NewScheduler returns the driver for a cron or launchd job (rank 30).
// A launchd job has a label in XPC_SERVICE_NAME. "0" means a login session
// and "application.*" means an app that Launch Services started.
func NewScheduler() DriverProfile {
	return newEnvDriver("scheduler", 30,
		envProfile{kind: "cron", names: []string{"cron", "crond"}},
		envProfile{
			kind: "launchd", marker: "XPC_SERVICE_NAME",
			ctx: map[string]string{"label": "XPC_SERVICE_NAME"},
			when: func(env Env) bool {
				return !strings.HasPrefix(env.Get("XPC_SERVICE_NAME"), "application.")
			},
		},
	)
}

// NewTerminalApp returns the driver for a terminal app (rank 10).
func NewTerminalApp() DriverProfile {
	ctx := map[string]string{"version": "TERM_PROGRAM_VERSION", "session_id": "ITERM_SESSION_ID"}
	derive := func(p Proc, env Env, c map[string]string) {
		app := env.Get("TERM_PROGRAM")
		if app == "" || app == "tmux" || app == "screen" {
			app = normName(p.Name)
		}
		c["app"] = app
		if id := env.Get("WT_SESSION"); id != "" {
			c["session_id"] = id
		}
	}
	return newEnvDriver("terminal", 10,
		envProfile{
			kind: "terminal", derive: derive, ctx: ctx, keys: []string{"TERM_PROGRAM", "WT_SESSION"},
			names: []string{
				"iterm2", "terminal", "ghostty", "warp", "stable", "wezterm-gui", "windowsterminal",
				"kitty", "alacritty", "gnome-terminal*", "konsole", "xterm",
			},
		},
		envProfile{
			kind: "terminal", marker: "TERM_PROGRAM", derive: derive, ctx: ctx, keys: []string{"WT_SESSION"},
			// Other drivers own these values.
			when: func(env Env) bool {
				switch env.Get("TERM_PROGRAM") {
				case "vscode", "Orca", "tmux", "screen":
					return false
				}
				return true
			},
		},
	)
}
