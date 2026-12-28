package server

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/internal/board"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/settings"
)

type testBoardHost struct {
	panes map[string]*board.Pane
	seq   int
}

func (h *testBoardHost) Online() bool                     { return true }
func (h *testBoardHost) EnsureOnline()                    {}
func (h *testBoardHost) Panes() map[string]*board.Pane    { return h.panes }
func (h *testBoardHost) Join(func(board.HubEvent)) func() { return func() {} }
func (h *testBoardHost) LastReply(string) (string, error) { return "", nil }
func (h *testBoardHost) MainThread() string               { return "main" }
func (h *testBoardHost) Archive(string) error             { return nil }
func (h *testBoardHost) Start(*jsonx.Object, string) (board.Started, error) {
	h.seq++
	id := "w1:p" + string(rune('0'+h.seq))
	if h.panes == nil {
		h.panes = map[string]*board.Pane{}
	}
	h.panes[id] = &board.Pane{PaneID: id, WorkspaceID: "w1", Workspace: "ws", Agent: "claude", AgentStatus: "working"}
	return board.Started{PaneID: id, WorkspaceID: "w1", Workspace: "ws", Agent: "claude"}, nil
}

func TestBoardNotifyModeHardGatesPhonePush(t *testing.T) {
	schema := g37bSchema + `
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, updated_at TEXT);
ALTER TABLE chat_threads ADD COLUMN metadata TEXT;
`
	s, _, sent := pushServerWith(t, schema)
	s.Settings = &settings.Service{DB: s.DB}
	s.Push.Mute = s.leadChildPushMuted
	ctx := context.Background()
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")

	bh := &testBoardHost{}
	bs := board.New(board.Options{
		Host: func() board.Host { return bh },
	})
	s.boards = bs

	in := func(kv ...any) *jsonx.Object {
		o := jsonx.NewObject()
		for i := 0; i+1 < len(kv); i += 2 {
			o.Set(kv[i].(string), kv[i+1])
		}
		return o
	}
	bObj, err := bs.CreateBoard(in("name", "Sprint", "workspace", "ws", "parallel", float64(0), "notifyMode", "blocked_and_batch"))
	if err != nil {
		t.Fatal(err)
	}
	bID, _ := bObj.Val("id").(string)

	// Start 2 cards so batch is NOT settled.
	c1Res, err := bs.AddCard(ctx, bID, in("title", "C1", "column", "doing"), board.From{})
	if err != nil {
		t.Fatal(err)
	}
	c2Res, err := bs.AddCard(ctx, bID, in("title", "C2", "column", "doing", "notifyMode", "off"), board.From{})
	if err != nil {
		t.Fatal(err)
	}
	c1, _ := jsonx.AsObject(c1Res.Val("card"))
	c2, _ := jsonx.AsObject(c2Res.Val("card"))
	p1, _ := jsonx.AsObject(c1.Val("chat"))
	p2, _ := jsonx.AsObject(c2.Val("chat"))
	pane1, _ := p1.Val("paneId").(string)
	pane2, _ := p2.Val("paneId").(string)

	pushAgent := func(pane, actions string) {
		t.Helper()
		c := mobilepush.Content{ThreadID: "herdr:" + pane, Title: pane, Body: "body", Kind: "agent"}
		if actions != "" {
			c.Category = "herdr." + actions
		}
		if _, err := s.Push.Notify(ctx, c); err != nil {
			t.Fatal(err)
		}
	}

	// Card 1 (notifyMode=blocked_and_batch, batch unsettled):
	//   - routine "done" is muted
	//   - "blocked" is allowed
	pushAgent(pane1, "done")
	if len(*sent) != 0 {
		t.Fatalf("expected routine done muted while batch in progress, got %v", *sent)
	}
	pushAgent(pane1, "blocked")
	if len(*sent) != 1 {
		t.Fatalf("expected blocked push allowed under blocked_and_batch, got %v", *sent)
	}
	*sent = nil

	// Card 2 (card override notifyMode=off):
	//   - both "done" and "blocked" are muted
	pushAgent(pane2, "done")
	pushAgent(pane2, "blocked")
	if len(*sent) != 0 {
		t.Fatalf("expected notifyMode=off to mute both done and blocked, got %v", *sent)
	}

	// Settle batch: move both cards to review -> Card 1's done push now allowed!
	if _, err := bs.UpdateCard(c1.Val("id").(string), in("column", "review"), board.From{}); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.UpdateCard(c2.Val("id").(string), in("column", "review"), board.From{}); err != nil {
		t.Fatal(err)
	}
	pushAgent(pane1, "done")
	if len(*sent) != 1 {
		t.Fatalf("expected settled batch to allow done push under blocked_and_batch, got %v", *sent)
	}
}

func TestBoardDefaultsChanged(t *testing.T) {
	parse := func(raw string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	if boardDefaultsChanged(parse(`{"general":{}}`), parse(`{"general":{"boardFollowMode":"off","boardReportMode":"per_card","boardNotifyMode":"all"}}`)) {
		t.Fatal("equivalent default values should not report change")
	}
	if !boardDefaultsChanged(parse(`{"general":{}}`), parse(`{"general":{"boardReportMode":"batch"}}`)) {
		t.Fatal("changing boardReportMode should report change")
	}
	if !boardDefaultsChanged(parse(`{"general":{"boardFollowMode":"bot","boardFollowBotId":"a"}}`), parse(`{"general":{"boardFollowMode":"bot","boardFollowBotId":"b"}}`)) {
		t.Fatal("changing boardFollowBotId should report change")
	}
}
