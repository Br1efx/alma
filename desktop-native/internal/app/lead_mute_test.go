package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// Mirrors server-go/internal/server/lead_mute_test.go: lead-main leads
// kid2 (Alma) and the herdr pane p-mid, which leads p-grand in turn;
// kid1 is a child only by its metadata.leadParentId.
func leadMuteApp(t *testing.T) *App {
	t.Helper()
	a := &App{
		unread:       map[string]bool{},
		generating:   map[string]bool{},
		settingsTree: map[string]any{},
		threads: []api.Thread{
			{ID: "lead-main", Title: "Lead Main"},
			{ID: "kid1", Title: "Subtask 1", Metadata: json.RawMessage(`{"leadParentId":"lead-main"}`)},
			{ID: "kid2", Title: "Subtask 2"},
			{ID: "solo", Title: "Solo"},
		},
		threadsReady: true,
	}
	h := a.leadHub()
	h.all["alma:lead-main"] = api.LeadSummary{Ref: "alma:lead-main", Children: []string{"alma:kid2", "herdr:p-mid", "alma:lead-main"}}
	h.all["herdr:p-mid"] = api.LeadSummary{Ref: "herdr:p-mid"}
	h.refs["herdr:p-mid"] = &leadRef{ref: "herdr:p-mid", links: &api.LeadLinks{Children: []api.LeadChild{{Ref: "herdr:p-grand", Archived: true}}}}
	h.allVer++
	return a
}

func TestLeadChildNotificationMute(t *testing.T) {
	a := leadMuteApp(t)
	local := herdr.LocalHostID
	check := func(step string, got, want bool) {
		t.Helper()
		if got != want {
			t.Errorf("%s: muted = %v, want %v", step, got, want)
		}
	}
	// Unset: children's finished rounds are muted, the lead is not.
	check("lead finished", a.leadMutesThread("lead-main", false), false)
	check("solo finished", a.leadMutesThread("solo", false), false)
	check("metadata child finished", a.leadMutesThread("kid1", false), true)
	check("lead hub child finished", a.leadMutesThread("kid2", false), true)
	check("herdr child finished", a.leadMutesHerdr(local, "p-mid", false), true)
	check("herdr grandchild finished", a.leadMutesHerdr(local, "p-grand", false), true)
	check("other herdr pane", a.leadMutesHerdr(local, "p-other", false), false)
	// A child that needs the user still notifies.
	check("child approval", a.leadMutesThread("kid2", true), false)
	check("herdr grandchild blocked", a.leadMutesHerdr(local, "p-grand", true), false)

	// Needs-you off: those are muted too; the lead's still go out.
	a.settingsTree = map[string]any{"ui": map[string]any{"notifyLeadChildNeedsYou": false}}
	check("child approval, needs-you off", a.leadMutesThread("kid2", true), true)
	check("herdr grandchild blocked, needs-you off", a.leadMutesHerdr(local, "p-grand", true), true)
	check("lead approval, needs-you off", a.leadMutesThread("lead-main", true), false)

	// Off: every child notifies again.
	a.settingsTree = map[string]any{"ui": map[string]any{"muteLeadChildNotifications": false, "notifyLeadChildNeedsYou": false}}
	check("child finished, off", a.leadMutesThread("kid1", false), false)
	check("herdr grandchild finished, off", a.leadMutesHerdr(local, "p-grand", false), false)
}

func TestLeadChildNotifyMutedMatrix(t *testing.T) {
	for _, c := range []struct{ mute, keep, child, needsYou, want bool }{
		{true, true, false, false, false},
		{true, true, true, false, true},
		{true, true, true, true, false},
		{true, false, true, true, true},
		{false, false, true, false, false},
	} {
		if got := leadChildNotifyMuted(c.mute, c.keep, c.child, c.needsYou); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
	if settingsDefaults[leadMutePath] != true || settingsDefaults[leadNeedsYouPath] != true {
		t.Fatal("both Lead child notification settings default on")
	}
}

func TestManagedHerdrAndBackgroundNotifyMuted(t *testing.T) {
	local := herdr.LocalHostID
	a := leadMuteApp(t)
	a.bd = bdHosts{
		by: map[string]*bdState{
			local: {
				host: local,
				boards: []bdBoard{
					{ID: "b-follow", Name: "Followed", Follow: true},
					{ID: "b-plain", Name: "Plain", Follow: false},
				},
				cards: []bdCard{
					{ID: "c-follow", BoardID: "b-follow", Chat: &bdChat{PaneID: "p-board-follow"}},
					{ID: "c-plain", BoardID: "b-plain", Chat: &bdChat{PaneID: "p-board-plain"}},
				},
			},
		},
	}

	check := func(step string, got, want bool) {
		t.Helper()
		if got != want {
			t.Errorf("%s: muted = %v, want %v", step, got, want)
		}
	}
	check("followed board card done", a.leadMutesHerdr(local, "p-board-follow", false), true)
	check("followed board card needsYou", a.leadMutesHerdr(local, "p-board-follow", true), false)
	check("unfollowed board card done", a.leadMutesHerdr(local, "p-board-plain", false), false)

	// Server-backed hdsAlert probe: followed board card (not yet loaded in a.bd)
	// and TaskWatches followed pane (from /api/herdr/workspaces) are muted before
	// reaching the alert dedupe gate; plain panes still reach the gate.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/boards/by-pane/p-remote-board":
			_, _ = w.Write([]byte(`{"card":{"id":"c1","boardId":"b1","chat":{"paneId":"p-remote-board"}},"board":{"id":"b1","name":"Auto","follow":true}}`))
		case "/api/boards/by-pane/p-watched", "/api/boards/by-pane/p-unmanaged":
			_, _ = w.Write([]byte(`{"card":null,"board":null}`))
		case "/api/herdr/workspaces":
			_, _ = w.Write([]byte(`{"workspaces":[{"workspace_id":"w1","label":"app","chats":[{"pane_id":"p-watched","followed":true},{"pane_id":"p-unmanaged"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	live := New()
	live.settingsTree = map[string]any{
		"general": map[string]any{"herdrEnabled": true, "herdrNotifications": true},
	}
	live.hds.reg = herdr.NewRegistry(srv.URL, nil, nil)
	doneCh := make(chan struct{}, 16)
	live.post = func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	alBoard := herdr.Alert{Key: "local:p-remote-board:done", HostID: local, PaneID: "p-remote-board", Title: "agy", Body: "Done", Path: "/agents/local/p-remote-board"}
	alWatch := herdr.Alert{Key: "local:p-watched:done", HostID: local, PaneID: "p-watched", Title: "agy", Body: "Done", Path: "/agents/local/p-watched"}
	alPlain := herdr.Alert{Key: "local:p-unmanaged:done", HostID: local, PaneID: "p-unmanaged", Title: "agy", Body: "Done", Path: "/agents/local/p-unmanaged"}

	live.hdsAlert(alBoard)
	live.hdsAlert(alWatch)
	live.hdsAlert(alPlain)

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !live.hds.gate.Allow(alPlain, "") {
			break
		}
		select {
		case <-doneCh:
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Give board/watch probes a brief window to finish too.
	time.Sleep(30 * time.Millisecond)
	if !live.hds.gate.Allow(alBoard, "") {
		t.Fatal("followed board card alert reached desktop gate")
	}
	if !live.hds.gate.Allow(alWatch, "") {
		t.Fatal("TaskWatches followed pane alert reached desktop gate")
	}
	if live.hds.gate.Allow(alPlain, "") {
		t.Fatal("unmanaged pane alert did not reach desktop gate")
	}

	// Desktop reply notifications (qwNtOnEvent) suppress personalRun & isCron
	// threads even when muteLeadChildNotifications is off, while keeping main
	// personal thread notifications active.
	bgApp := &App{
		unread:       map[string]bool{},
		generating:   map[string]bool{},
		settingsTree: map[string]any{"ui": map[string]any{"muteLeadChildNotifications": false}},
		threads: []api.Thread{
			{ID: "main-chat", Title: "Alma"},
			{ID: "bg-run", Title: "herdr · app", Metadata: json.RawMessage(`{"personalRun":{"runId":"r1","kind":"dispatch","herdrFollowUp":true}}`)},
			{ID: "cron-run", Title: "⏰ Cron: Check in", Metadata: json.RawMessage(`{"isCron":true}`)},
		},
		threadsReady: true,
	}
	bgApp.sb.pers.id = "main-chat"
	owner := qwNt.owner
	qwNt.owner = nil
	for _, id := range []string{"main-chat", "bg-run", "cron-run"} {
		qwNtDropHeld(id)
	}
	defer func() {
		qwNt.owner = owner
		for _, id := range []string{"main-chat", "bg-run", "cron-run"} {
			qwNtDropHeld(id)
		}
	}()

	fire := func(id string) {
		bgApp.qwNtOnEvent(api.Event{
			Type: "generation_completed",
			Data: json.RawMessage(`{"threadId":"` + id + `","assistantMessageId":"m1"}`),
		})
	}
	fire("bg-run")
	fire("cron-run")
	fire("main-chat")
	if qwNtHeld["bg-run"] != nil {
		t.Fatal("personalRun thread should not schedule a desktop reply notification")
	}
	if qwNtHeld["cron-run"] != nil {
		t.Fatal("isCron thread should not schedule a desktop reply notification")
	}
	if qwNtHeld["main-chat"] == nil {
		t.Fatal("main personal thread should still schedule a desktop reply notification")
	}
}
