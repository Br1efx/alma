package herdr

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// CodexLaunchFromArgs extracts explicit model and model_reasoning_effort
// overrides from Codex CLI flags (without argv[0]). When repeated, the last
// flag wins, matching Codex's CLI precedence.
func CodexLaunchFromArgs(args []string) AgentCurrent {
	var out AgentCurrent
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if k, v, consume, ok := codexConfigOverride(args, i); ok {
			switch k {
			case "model":
				if v != "" {
					out.Model = v
				}
			case "model_reasoning_effort":
				if v != "" {
					out.Effort = strings.ToLower(v)
				}
			}
			i += consume - 1
			continue
		}
		switch {
		case (a == "-m" || a == "--model") && i+1 < len(args):
			if v := strings.TrimSpace(args[i+1]); v != "" {
				out.Model = v
			}
			i++
		case strings.HasPrefix(a, "-m="):
			if v := strings.TrimSpace(strings.TrimPrefix(a, "-m=")); v != "" {
				out.Model = v
			}
		case strings.HasPrefix(a, "--model="):
			if v := strings.TrimSpace(strings.TrimPrefix(a, "--model=")); v != "" {
				out.Model = v
			}
		}
	}
	return out
}

// CodexLaunchFromArgv extracts explicit model and model_reasoning_effort
// overrides from a Codex process's full argv (including wrappers like
// `node .../codex.js` or `cmd.exe /c codex ...`).
func CodexLaunchFromArgv(argv []string) AgentCurrent {
	if len(argv) == 0 {
		return AgentCurrent{}
	}
	if at := programAt("codex", argv); at >= 0 {
		return CodexLaunchFromArgs(argv[at+1:])
	}
	if !strings.HasPrefix(argv[0], "-") {
		return CodexLaunchFromArgs(argv[1:])
	}
	return CodexLaunchFromArgs(argv)
}

type argvCodexLaunch struct {
	session string
	launch  AgentCurrent
	at      float64
}

func (r *Runtime) argvCodexLaunchOf(paneID string) AgentCurrent {
	if r.PaneProcess == nil || paneID == "" || isCoreID(paneID) {
		return AgentCurrent{}
	}
	session := ""
	if p := r.PaneSession(paneID); p != nil {
		session, _ = routeField(p, "agent_session", "value").(string)
	}
	now := r.nowMs()
	r.holdMu.Lock()
	if e := r.argvCodex[paneID]; e != nil && e.session == session && now-e.at < argvPermTTL {
		launch := e.launch
		r.holdMu.Unlock()
		return launch
	}
	r.holdMu.Unlock()

	var launch AgentCurrent
	if proc, err := r.PaneProcess(paneID); err == nil {
		_, leader := leaderOf(proc)
		argv := stringsIn(routeField(leader, "argv"))
		if at := programAt("codex", argv); at >= 0 {
			launch = CodexLaunchFromArgs(argv[at+1:])
		}
	}
	r.holdMu.Lock()
	if r.argvCodex == nil {
		r.argvCodex = map[string]*argvCodexLaunch{}
	}
	r.argvCodex[paneID] = &argvCodexLaunch{session: session, launch: launch, at: r.nowMs()}
	r.holdMu.Unlock()
	return launch
}

// PaneCodexLaunch returns the explicit model and reasoning effort flags that a
// Codex pane was started with (from sleeping launch args, Herdr Core's
// observed/started argv, or old herdr's pane.process_info).
func (r *Runtime) PaneCodexLaunch(paneID string) AgentCurrent {
	if r == nil || paneID == "" {
		return AgentCurrent{}
	}
	if r.Sleep != nil {
		if e := r.Sleep.Get(paneID); e != nil && e.Val("agent") == "codex" {
			return CodexLaunchFromArgs(strsOf(e.Val("args")))
		}
	}
	if isCoreID(paneID) && r.CoreSource != nil {
		return r.CoreSource.CodexLaunch(paneID)
	}
	return r.argvCodexLaunchOf(paneID)
}

// applyPaneLaunchSettings fills missing Codex effort/model on transcript
// settings from the pane's actual launch flags (e.g. `-c model_reasoning_effort=xhigh`),
// so chat views do not fall back to the global ~/.codex/config.toml default
// when the transcript omits or hasn't yet recorded them. Explicit values in
// the transcript (such as mid-session `/model --reasoning=...` switches) win.
func (s *Service) applyPaneLaunchSettings(paneID, format string, settings *herdrtranscript.Settings) {
	if s == nil || s.Runtime == nil || settings == nil || format != herdrtranscript.Codex || paneID == "" {
		return
	}
	if settings.Effort != nil && settings.Model != nil {
		return
	}
	launch := s.Runtime.PaneCodexLaunch(paneID)
	if settings.Effort == nil && launch.Effort != "" {
		e := launch.Effort
		settings.Effort = &e
	}
	if settings.Model == nil && launch.Model != "" {
		m := launch.Model
		settings.Model = &m
	}
}
