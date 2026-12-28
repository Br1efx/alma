package herdr

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// HerdrCoreSource's statuses (core-source.ts noticeTitles, dropLeftStatus,
// inferStatus): what hc reports of each terminal's agent, set right where
// hc can't know, and found from transcripts where it reports nothing.

// firstScreenAgents are core-source.ts FIRST_SCREEN_AGENTS: agents that
// open on a question (Claude's and Codex's "do you trust this folder?")
// before any turn.
var firstScreenAgents = map[string]bool{"claude": true, "codex": true}

// transcriptRecheckMs is TRANSCRIPT_RECHECK_MS: how long a found Codex
// rollout is trusted before looking for a newer one.
const transcriptRecheckMs = 60_000

// CoreStatusDeps is what CoreStatus reads through.
type CoreStatusDeps struct {
	Home string
	// Windows: hc names the shell as a terminal's foreground program
	// whatever runs in it, so an agent is a process under the shell.
	Windows bool
	Claude  *CoreClaude
	// Sessions gives each terminal's session (sessionOf).
	Sessions *CoreSessions
	// ReadScreen wants a terminal's screen, for whether it waits on the
	// person; answered with ScreenRead.
	ReadScreen func(address string)
	// ReadScreenSeq is an optional race-safe variant of ReadScreen that
	// carries the request generation seq; answered with ScreenReadSeq.
	ReadScreenSeq func(address string, seq uint64)
	// CodexHomes are the folders Codex keeps its sessions in; nil:
	// herdrtranscript.CodexHomes for Home.
	CodexHomes func() []string
	// Now is Date.now(); nil: the clock.
	Now func() float64
}

type statusTurn struct {
	file    string
	mtime   float64
	size    float64
	written float64
	turn    *Turn
	state   string // "" for null
	since   float64
}

type transcriptAt struct {
	file string
	at   float64
}

type codexReviewState struct {
	// scope identifies the current foreground + session + transcript snapshot.
	scope string
	// readScope is the scope when the in-flight screen read was requested.
	readScope string
	// seq increments whenever scope changes or state resets; ScreenReadSeq
	// drops answers whose seq no longer matches.
	seq uint64
	// awaiting: a screen read is in flight for readScope.
	awaiting bool
	// review: the latest fresh screen read showed a live Codex Hooks review.
	review bool
	// checked: a fresh screen read for this scope settled as non-review
	// (bounded: stops polling idle Codex panes).
	checked bool
	// dismissed: review was true and cleared on the same scope without a new
	// turn (downgrade hc's unchanged "done" to "idle", no synthetic completion).
	dismissed bool
	// promptAt: non-zero after NotePrompt until a fresh screen check settles
	// or a new turn arrives.
	promptAt float64
}

// CoreStatus is HerdrCoreSource's status state.
type CoreStatus struct {
	Deps CoreStatusDeps

	mu sync.Mutex
	// turns: the turn each terminal's transcript was last read as.
	turns map[string]*statusTurn
	// transcripts: the transcript file found for each agent:kind:value.
	transcripts map[string]transcriptAt
	// asking: whether a terminal's screen, as last read, waits on the person.
	asking map[string]bool
	// screenOf: the agent whose own way a terminal's screen was last read:
	// "agy" for a dialog of its own (AgyDialogAsks), "hermes" for all it does
	// (HermesScreen), "codex-review" / "codex-first" for Codex Hooks review,
	// none for WaitsOnPerson.
	screenOf map[string]string
	// hermes: what a terminal's Hermes did when its screen last told.
	hermes        map[string]string
	codexReview   map[string]*codexReviewState
	screenReadAt  map[string]float64
	screenAskedAt map[string]float64
	// titles: each terminal's title as last seen.
	titles    map[string]any
	startedAt float64
}

// NewCoreStatus is a CoreStatus reading through deps; Alma began watching
// now.
func NewCoreStatus(deps CoreStatusDeps) *CoreStatus {
	s := &CoreStatus{
		Deps:          deps,
		turns:         map[string]*statusTurn{},
		transcripts:   map[string]transcriptAt{},
		asking:        map[string]bool{},
		screenOf:      map[string]string{},
		hermes:        map[string]string{},
		codexReview:   map[string]*codexReviewState{},
		screenReadAt:  map[string]float64{},
		screenAskedAt: map[string]float64{},
		titles:        map[string]any{},
	}
	s.startedAt = s.now()
	return s
}

func (s *CoreStatus) now() float64 {
	if s.Deps.Now != nil {
		return s.Deps.Now()
	}
	return float64(time.Now().UnixMilli())
}

// NoticeTitles is noticeTitles: on Windows a shell whose title changed has
// started or ended a program, so the process list is asked for again.
func (s *CoreStatus) NoticeTitles(terminals []*jsonx.Object) {
	s.mu.Lock()
	changed := false
	here := map[string]bool{}
	for _, t := range terminals {
		title := t.Val("title")
		if title == nil {
			title = ""
		}
		a := addressOf(t)
		here[a] = true
		if before, had := s.titles[a]; had && TitleProgramChanged(before, title) && IsShellTerminal(t) && liveLocal(t) {
			changed = true
		}
		s.titles[a] = title
	}
	for a := range s.titles {
		if !here[a] {
			delete(s.titles, a)
		}
	}
	s.mu.Unlock()
	if changed && s.Deps.Windows {
		s.Deps.Claude.RefreshProcesses(true)
	}
}

// TitleProgramChanged is titleProgramChanged: whether a terminal's title
// changed in its words, not just a spinner's frame. agy and Claude Code
// turn a spinner in the title several times a second while they work; on
// Windows each turn asked for the process list (a PowerShell over WMI)
// every 750ms, one on top of another, and the computer slowed to a hang
// (X: @soidasoidakenvx).
func TitleProgramChanged(before, after any) bool {
	return titleWords(before) != titleWords(after)
}

// titleWords is a title's letters and digits, each run of anything else
// one space.
func titleWords(v any) string {
	t, _ := v.(string)
	var b strings.Builder
	gap := false
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			gap = false
			b.WriteRune(r)
		} else {
			gap = true
		}
	}
	return b.String()
}

// DropLeftStatus is dropLeftStatus: hc keeps the last status an agent
// reported after the agent exits to its shell (herdrdev/herdr-core#57),
// which would list a bare shell as an agent. A terminal back at the shell
// it started with has no agent: hc says so elsewhere; on Windows, where hc
// names the shell regardless, the process list does. So it does for a shell
// run for a command (`sh -c 'pi "…"; true'`, runsScript), in front all the
// while: its agent was gone from the list with its status (X: @shenggxhz).
func (s *CoreStatus) DropLeftStatus(terminals []*jsonx.Object) {
	ask := false
	for _, t := range terminals {
		if !statusAtShell(t) {
			continue
		}
		if (s.Deps.Windows || runsScript(t)) && liveLocal(t) {
			ask = true
			if s.Deps.Claude.shellKeepsAgent(t) {
				continue
			}
		}
		t.Set("status", nil)
	}
	if ask {
		s.Deps.Claude.RefreshProcesses(false)
	}
}

// statusAtShell: a terminal at the shell it started with, with an agent's
// status.
func statusAtShell(t *jsonx.Object) bool {
	status := objOf(t.Val("status"))
	if status == nil || (!jsonx.Truthy(status.Val("state")) && !jsonx.Truthy(status.Val("app"))) {
		return false
	}
	fg := objOf(t.Val("foreground"))
	var fgPid any
	if fg != nil {
		fgPid = fg.Val("pid")
	}
	return IsShellTerminal(t) && jsonx.Truthy(fgPid) && (!jsonx.Truthy(t.Val("pid")) || fgPid == t.Val("pid"))
}

// shellKeepsAgent: no process list yet, or an agent runs under the
// terminal's shell.
func (c *CoreClaude) shellKeepsAgent(t *jsonx.Object) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.procs.By) == 0 || c.agentUnderShell(t) != nil
}

// NotePrompt marks that a prompt was sent to a Codex terminal so if no new
// turn arrives, InferStatus performs one fresh bounded screen check for a live
// Hooks review prompt.
func (s *CoreStatus) NotePrompt(address string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.codexReview[address]
	if r == nil {
		r = &codexReviewState{seq: 1}
		s.codexReview[address] = r
	}
	r.promptAt = s.now()
	r.checked = false
	r.awaiting = false
	r.readScope = ""
	r.seq++
	delete(s.screenReadAt, address)
}

// ScreenReadFailed clears the awaiting flag if an in-flight readScreen failed.
func (s *CoreStatus) ScreenReadFailed(address string, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.codexReview[address]; r != nil && r.seq == seq {
		r.awaiting = false
	}
}

// ScreenRead is a terminal's screen read for whether it waits on the person.
func (s *CoreStatus) ScreenRead(address, text string) {
	s.screenRead(address, 0, false, text)
}

// ScreenReadSeq applies a screen read only if its generation seq still matches
// the terminal's current Codex scope.
func (s *CoreStatus) ScreenReadSeq(address string, seq uint64, text string) {
	s.screenRead(address, seq, true, text)
}

func (s *CoreStatus) screenRead(address string, seq uint64, checkSeq bool, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.screenOf[address] {
	case "agy":
		s.asking[address] = AgyDialogAsks(text)
	case "hermes":
		if state := HermesScreen(text); state != "" {
			s.hermes[address] = state
		}
	case "codex-review":
		r := s.codexReview[address]
		if r == nil || !r.awaiting || r.readScope != r.scope || (checkSeq && seq != r.seq) {
			return
		}
		r.awaiting = false
		r.promptAt = 0
		if CodexHooksReview(text) {
			r.review = true
			r.checked = false
			r.dismissed = false
		} else {
			if r.review {
				r.dismissed = true
			}
			r.review = false
			r.checked = true
			delete(s.screenAskedAt, address)
		}
	case "codex-first":
		r := s.codexReview[address]
		if r == nil || !r.awaiting || r.readScope != r.scope || (checkSeq && seq != r.seq) {
			return
		}
		r.awaiting = false
		r.promptAt = 0
		if CodexHooksReview(text) {
			r.review = true
			r.checked = false
			r.dismissed = false
			s.asking[address] = true
		} else {
			if r.review {
				r.dismissed = true
				r.checked = true
				delete(s.screenAskedAt, address)
			}
			r.review = false
			s.asking[address] = WaitsOnPerson(text)
		}
	default:
		s.asking[address] = WaitsOnPerson(text)
	}
}

// readScreen is readScreen: a terminal's screen read in the background, at
// most every 2 s, for asking; of: the agent read in its own way (screenOf).
func (s *CoreStatus) readScreen(address, of string) bool {
	return s.readScreenWithSeq(address, of, 0)
}

func (s *CoreStatus) readScreenWithSeq(address, of string, seq uint64) bool {
	now := s.now()
	if s.screenReadAt[address] > now-2_000 {
		return false
	}
	s.screenReadAt[address] = now
	if of != "" {
		s.screenOf[address] = of
	} else {
		delete(s.screenOf, address)
	}
	if s.Deps.ReadScreenSeq != nil {
		s.Deps.ReadScreenSeq(address, seq)
	} else if s.Deps.ReadScreen != nil {
		s.Deps.ReadScreen(address)
	}
	return true
}

func (s *CoreStatus) codexScope(t *jsonx.Object, session *jsonx.Object, file string, mtime, size float64, stOK bool) string {
	c := s.Deps.Claude
	var pid float64
	var prog string
	if s.Deps.Windows && IsShellTerminal(t) {
		c.mu.Lock()
		under := c.agentUnderShell(t)
		c.mu.Unlock()
		if under != nil {
			pid = float64(under.pid)
			prog = under.agent
		}
	}
	if pid == 0 {
		if fg := objOf(t.Val("foreground")); fg != nil {
			if f, ok := numAt(fg, "pid"); ok {
				pid = f
			}
			if name, ok := strAt(fg, "name"); ok && name != "" {
				prog = name
			} else if argv, ok := fg.Val("argv").([]any); ok && len(argv) > 0 {
				prog, _ = argv[0].(string)
			}
		}
	}
	if pid == 0 {
		if f, ok := numAt(t, "pid"); ok {
			pid = f
		}
	}
	sess := ""
	if session != nil {
		k, _ := strAt(session, "kind")
		v, _ := strAt(session, "value")
		sess = k + ":" + v
	}
	tr := ""
	if stOK {
		tr = fmt.Sprintf("%s|%.0f|%.0f", file, mtime, size)
	}
	return fmt.Sprintf("%.0f|%s|%s|%s", pid, prog, sess, tr)
}

func (s *CoreStatus) syncCodexReview(address, scope string) *codexReviewState {
	r := s.codexReview[address]
	if r == nil {
		r = &codexReviewState{scope: scope, seq: 1}
		s.codexReview[address] = r
		return r
	}
	if r.scope == "" && r.promptAt > 0 {
		r.scope = scope
		return r
	}
	if r.scope != scope {
		r.scope = scope
		r.readScope = ""
		r.seq++
		r.awaiting = false
		r.review = false
		r.checked = false
		r.dismissed = false
		r.promptAt = 0
		delete(s.asking, address)
		delete(s.screenReadAt, address)
		delete(s.screenAskedAt, address)
	}
	return r
}

func statFile(file string) (mtime, size float64, ok bool) {
	fi, err := os.Stat(file)
	if err != nil {
		return 0, 0, false
	}
	return mtimeOf(fi), float64(fi.Size()), true
}

func fileExists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

func (s *CoreStatus) codexHomes() []string {
	if s.Deps.CodexHomes != nil {
		return s.Deps.CodexHomes()
	}
	osHome, _ := os.UserHomeDir()
	return herdrtranscript.CodexHomes(s.Deps.Home, osHome, os.Getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
}

// transcriptFile is transcriptFile: the file an agent's session is written
// in, "" for none found.
func (s *CoreStatus) transcriptFile(agent, kind, value, cwd string) string {
	key := agent + ":" + kind + ":" + value
	known, had := s.transcripts[key]
	// A Codex session resumed after an interrupt goes on in a new file;
	// look again now and then so the chat follows it.
	fresh := agent != "codex" || s.now()-known.at < transcriptRecheckMs
	if had && fresh && fileExists(known.file) {
		return known.file
	}
	file := ""
	switch {
	case agent == "claude":
		c := s.Deps.Claude
		c.mu.Lock()
		dirs := c.claudeDirs()
		c.mu.Unlock()
		file = herdrtranscript.FindClaudeTranscript(value, cwd, s.Deps.Home, dirs, c.Deps.EnvDir)
	case agent == "codex":
		file = herdrtranscript.FindCodexTranscript(value, s.codexHomes())
	case herdrtranscript.IsPiAgent(agent):
		file = herdrtranscript.FindPiTranscript(kind, value, s.Deps.Home)
	}
	if file != "" {
		s.transcripts[key] = transcriptAt{file: file, at: s.now()}
	} else if had && fileExists(known.file) {
		return known.file
	}
	return file
}

// statusWith is `{ ...t.status, app, state, kind }`: the status with app
// (unless ""), state and kind (unless "") set.
func statusWith(status *jsonx.Object, app, state, kind string) *jsonx.Object {
	var o *jsonx.Object
	if status != nil {
		o = status.Clone()
	} else {
		o = jsonx.NewObject()
	}
	if app != "" {
		o.Set("app", app)
	}
	o.Set("state", state)
	if kind != "" {
		o.Set("kind", kind)
	}
	return o
}

// InferStatus is inferStatus: status for agents hc reports none for, from
// their transcripts (see core-status.ts): working, done, and blocked when
// a tool waits and the screen asks to allow it. A turn that ended before
// Alma was watching is idle, as one the person has seen.
func (s *CoreStatus) InferStatus(terminals []*jsonx.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	kept := map[string]bool{}
	// waits: the screen read decides; blocked since it first asked.
	waits := func(t *jsonx.Object, address string, status *jsonx.Object, app string) {
		kept[address] = true
		s.readScreen(address, "")
		if !s.asking[address] {
			delete(s.screenAskedAt, address)
			return
		}
		if _, ok := s.screenAskedAt[address]; !ok {
			s.screenAskedAt[address] = now
		}
		t.Set("status", statusWith(status, app, "blocked", ""))
		t.Set("status_ms", s.screenAskedAt[address])
	}
	for _, t := range terminals {
		if !isLiveTerminal(t) {
			continue
		}
		address := addressOf(t)
		// Another machine's transcripts are not on this disk.
		if MachineOf(address) != "" {
			continue
		}
		// A status hc reports stands, except that a Claude Code question
		// still unanswered in the transcript waits on the person: hc
		// has called such a turn done, and the phone never asked.
		status := objOf(t.Val("status"))
		var reported any
		if status != nil {
			reported = status.Val("state")
		}
		c := s.Deps.Claude
		// pi says it is working while a tool waits to be allowed: its
		// approval is a list on screen ("→ Yes / No", no numbers), and
		// that waits on the person.
		if reported == "working" && herdrtranscript.IsPiAgent(c.AgentOf(t)) {
			waits(t, address, status, "")
			continue
		}
		// agy's own dialog after its turn (the quota limit's "Add AI
		// credits / Switch model / Not now") waits on the person, though
		// hc calls the pane done and the transcript ends in their message.
		if (reported == "done" || reported == "error" || reported == "idle") && c.AgentOf(t) == "agy" {
			kept[address] = true
			s.readScreen(address, "agy")
			if !s.asking[address] {
				delete(s.screenAskedAt, address)
				continue
			}
			if _, ok := s.screenAskedAt[address]; !ok {
				s.screenAskedAt[address] = now
			}
			st := statusWith(status, "", "blocked", "ask")
			st.Set("screen", true)
			t.Set("status", st)
			t.Set("status_ms", s.screenAskedAt[address])
			continue
		}
		// Codex can report done/idle while stuck on its Hooks review screen
		// (before any turn, or after a prompt that did not start a turn).
		// Check the screen in a bounded way instead of polling all idle panes.
		if (reported == "done" || reported == "idle") && c.AgentOf(t) == "codex" {
			if s.Deps.Windows && IsShellTerminal(t) {
				c.mu.Lock()
				under := c.agentUnderShell(t)
				c.mu.Unlock()
				if under == nil {
					continue
				}
			}
			session := s.Deps.Sessions.SessionOf(t, "codex")
			file := ""
			if session != nil {
				kind, _ := strAt(session, "kind")
				value, _ := strAt(session, "value")
				file = s.transcriptFile("codex", kind, value, cwdOf(t))
			}
			var mtime, size float64
			stOK := false
			if file != "" {
				mtime, size, stOK = statFile(file)
			}
			scope := s.codexScope(t, session, file, mtime, size, stOK)
			existing := s.codexReview[address]
			eligible := !stOK || (existing != nil && (existing.scope == "" && existing.promptAt > 0 || (existing.scope == scope && (existing.promptAt > 0 || existing.review || existing.dismissed))))
			if !eligible {
				continue
			}
			kept[address] = true
			r := s.syncCodexReview(address, scope)
			if r.review || (!r.checked && !r.awaiting) {
				if s.readScreenWithSeq(address, "codex-review", r.seq) {
					r.awaiting = true
					r.readScope = r.scope
				}
			}
			if r.review {
				if _, ok := s.screenAskedAt[address]; !ok {
					s.screenAskedAt[address] = now
				}
				st := statusWith(status, "codex", "blocked", "review")
				st.Set("screen", true)
				t.Set("status", st)
				t.Set("status_ms", s.screenAskedAt[address])
			} else if r.dismissed && reported == "done" {
				t.Set("status", statusWith(status, "codex", "idle", ""))
				delete(s.screenAskedAt, address)
			} else {
				delete(s.screenAskedAt, address)
			}
			continue
		}
		if jsonx.Truthy(reported) && (reported == "blocked" || c.AgentOf(t) != "claude") {
			continue
		}
		agent := c.AgentOf(t)
		// Hermes reports nothing to hc and keeps no transcript Alma reads:
		// its message box's mark says what it does.
		if agent == "hermes" {
			kept[address] = true
			s.readScreen(address, "hermes")
			state, kindOut := s.hermes[address], ""
			if state == "" {
				continue
			}
			if state == "ask" {
				state, kindOut = "blocked", "ask"
			}
			entry := s.turns[address]
			if entry == nil || entry.file != "" {
				entry = &statusTurn{}
				s.turns[address] = entry
			}
			// Back at its box from a turn Alma saw run: done, until seen.
			if state == "idle" && entry.state != "" && entry.state != "idle" {
				state = "done"
			}
			if state != entry.state {
				entry.state = state
				entry.since = now
			}
			t.Set("status", statusWith(status, agent, state, kindOut))
			t.Set("status_ms", entry.since)
			continue
		}
		var read func([]string) *Turn
		if agent != "" {
			read = TurnReaders[agent]
		}
		var session *jsonx.Object
		if read != nil {
			session = s.Deps.Sessions.SessionOf(t, agent)
		}
		kind, value := "", ""
		file := ""
		if session != nil {
			kind, _ = strAt(session, "kind")
			value, _ = strAt(session, "value")
			file = s.transcriptFile(agent, kind, value, cwdOf(t))
		}
		var mtime, size float64
		stOK := false
		if file != "" {
			mtime, size, stOK = statFile(file)
		}
		if agent != "" && !stOK && firstScreenAgents[agent] {
			// No turn yet: the agent may be on its first screen, asking
			// whether to trust the folder or review hooks. That waits on the
			// person, so Chat offers its choices; a task typed at it would
			// answer it.
			if agent == "codex" {
				kept[address] = true
				scope := s.codexScope(t, session, file, mtime, size, stOK)
				r := s.syncCodexReview(address, scope)
				if s.readScreenWithSeq(address, "codex-first", r.seq) {
					r.awaiting = true
					r.readScope = r.scope
				}
				if r.review {
					if _, ok := s.screenAskedAt[address]; !ok {
						s.screenAskedAt[address] = now
					}
					st := statusWith(status, agent, "blocked", "review")
					st.Set("screen", true)
					t.Set("status", st)
					t.Set("status_ms", s.screenAskedAt[address])
				} else if s.asking[address] {
					if _, ok := s.screenAskedAt[address]; !ok {
						s.screenAskedAt[address] = now
					}
					t.Set("status", statusWith(status, agent, "blocked", ""))
					t.Set("status_ms", s.screenAskedAt[address])
				} else {
					delete(s.screenAskedAt, address)
				}
				continue
			}
			waits(t, address, status, agent)
			continue
		}
		if agent == "" || read == nil || file == "" || !stOK {
			continue
		}
		kept[address] = true
		entry := s.turns[address]
		if entry == nil || entry.file != file || entry.mtime != mtime || entry.size != size {
			// Seen to change since the last look: written about now,
			// whatever the mtime says.
			same := entry != nil && entry.file == file
			written := mtime
			state := ""
			if same {
				written = max(mtime, now)
				state = entry.state
			}
			since := 0.0
			if entry != nil {
				since = entry.since
			}
			entry = &statusTurn{file: file, mtime: mtime, size: size, written: written, turn: read(TailLines(file, 0)), state: state, since: since}
			s.turns[address] = entry
		}
		turn := entry.turn
		if turn == nil {
			continue
		}
		if jsonx.Truthy(reported) {
			if !turn.Asks {
				entry.state = ""
				continue
			}
			if entry.state != "blocked" {
				entry.state = "blocked"
				entry.since = now
			}
			t.Set("status", statusWith(status, "", "blocked", "ask"))
			t.Set("status_ms", entry.since)
			continue
		}
		state := turn.State
		// Claude says in its session file when it is idle. Said after the
		// line the transcript is read as working from, the turn is over
		// however it ended there.
		if state == "working" && !turn.Asks && agent == "claude" && session != nil {
			if idleAt, ok := c.idleAt(t, value); ok && turn.HasAt && idleAt >= turn.At {
				state = "done"
			}
		}
		if state == "done" && entry.written < s.startedAt {
			state = "idle"
		}
		// A tool that hasn't answered for a moment may be waiting to be allowed.
		if turn.Asks {
			state = "blocked"
		} else if state == "working" && turn.ToolPending && now-entry.written > 1_500 {
			s.readScreen(address, "")
			if s.asking[address] {
				state = "blocked"
			}
		} else {
			delete(s.asking, address)
		}
		if state != entry.state {
			entry.state = state
			entry.since = now
		}
		kindOut := ""
		if turn.Asks {
			kindOut = "ask"
		}
		t.Set("status", statusWith(status, agent, state, kindOut))
		t.Set("status_ms", entry.since)
	}
	for a := range s.turns {
		if !kept[a] {
			delete(s.turns, a)
		}
	}
	for a := range s.asking {
		if !kept[a] {
			delete(s.asking, a)
		}
	}
	for a := range s.screenReadAt {
		if !kept[a] {
			delete(s.screenReadAt, a)
		}
	}
	for a := range s.screenOf {
		if !kept[a] {
			delete(s.screenOf, a)
		}
	}
	for a := range s.hermes {
		if !kept[a] || s.screenOf[a] != "hermes" {
			delete(s.hermes, a)
		}
	}
	for a := range s.screenAskedAt {
		if !kept[a] {
			delete(s.screenAskedAt, a)
		}
	}
	for a := range s.codexReview {
		if !kept[a] {
			delete(s.codexReview, a)
		}
	}
}

// idleAt is claudeIdleAt: when the Claude in a terminal last said it was
// idle, in its session file, if it is idle now in sessionID: the
// terminal's own process elsewhere, a Claude under its shell on Windows.
func (c *CoreClaude) idleAt(t *jsonx.Object, sessionID string) (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var pids []int
	if f, ok := numAt(objOf(t.Val("foreground")), "pid"); ok {
		pids = append(pids, int(f))
	}
	if f, ok := numAt(t, "pid"); ok {
		pids = append(pids, int(f))
	}
	for _, u := range c.claudesUnder(t) {
		pids = append(pids, u.pid)
	}
	seen := map[int]bool{}
	for _, pid := range pids {
		if pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		f := c.claudeSession(pid)
		if f == nil || f.ID != sessionID || f.ParkedJobID != "" {
			continue
		}
		if (f.Status == "idle" || f.Status == "shell") && f.HasStatusAt && f.StatusAt != 0 {
			return f.StatusAt, true
		}
		return 0, false
	}
	return 0, false
}
