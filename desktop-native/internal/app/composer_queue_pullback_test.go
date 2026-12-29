package app

import (
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestQueuePullBackRestoresTextAttachmentsAndReply(t *testing.T) {
	a, ts, _ := queueApp(t)
	id := "t1"
	att1 := &cmpAtt{id: "a1", name: "img.png", mediaType: "image/png", dataURL: "https://example.com/img.png"}
	att2 := &cmpAtt{id: "a2", name: "notes.txt", mediaType: "text/plain", filePath: "/tmp/notes.txt"}
	reply := &n3aReplyTo{MessageID: "m1", ThreadID: id, Role: "assistant", Excerpt: "earlier answer"}

	a.n3aS().pending[id] = reply
	a.n3aReplyTake(id)
	a.cmpEnqueue(id, "check @[Plan](alma://thread/t9)", []*cmpAtt{att1, att2})
	a.cmpEnqueue(id, "stay queued", nil)

	q1 := a.cmp.queue[id][0]
	if !a.cmpQueuePullBack(id, q1.id) {
		t.Fatal("cmpQueuePullBack returned false")
	}

	if got := queuedTexts(a); got != "stay queued" {
		t.Fatalf("queue = %q, want %q", got, "stay queued")
	}
	wantText := "check @[Plan](alma://thread/t9)"
	if a.draft[id] != wantText {
		t.Fatalf("draft = %q, want %q", a.draft[id], wantText)
	}
	segs := cmpRefSegments(a.draft[id], nil, nil)
	if len(segs) != 1 || !segs[0].inline || segs[0].tok.uri != "alma://thread/t9" {
		t.Fatalf("ref segments = %+v, want one inline chip", segs)
	}
	if atts := a.cmp.atts[id]; len(atts) != 2 || atts[0] != att1 || atts[1] != att2 {
		t.Fatalf("atts = %+v, want [att1 att2]", atts)
	}
	if got := a.n3aS().pending[id]; got != reply {
		t.Fatalf("pending reply = %+v, want %+v", got, reply)
	}
	if _, still := a.n3aS().queued[q1.id]; still {
		t.Fatal("queued reply entry was not cleared after pull-back")
	}
	if a.cmp.caret != utf8.RuneCountInString(wantText) || a.cmp.caretKey != id {
		t.Fatalf("caret = (%d, %q), want (%d, %q)", a.cmp.caret, a.cmp.caretKey, utf8.RuneCountInString(wantText), id)
	}
	if !a.n3aS().focus[id] {
		t.Fatal("composer focus was not requested")
	}

	// Ending the active turn must not auto-send the pulled-back message; only the remaining queued row sends.
	delete(a.generating, id)
	a.cmpFlush(id)
	if got := sentTexts(ts); got != "stay queued" {
		t.Fatalf("sent = %q, want %q", got, "stay queued")
	}
}

func TestQueuePullBackMergesWithExistingDraft(t *testing.T) {
	a, _, _ := queueApp(t)
	id := "t1"
	draftAtt := &cmpAtt{id: "a-draft", name: "draft.txt", mediaType: "text/plain", filePath: "/tmp/draft.txt"}
	queuedAtt := &cmpAtt{id: "a-queued", name: "queued.png", mediaType: "image/png", dataURL: "https://example.com/q.png"}
	c1 := &msgCite{MessageID: "m1", ThreadID: id, Role: "assistant", Text: "first quote"}
	c2 := &msgCite{MessageID: "m2", ThreadID: id, Role: "assistant", Text: "second quote"}

	a.draft[id] = "keep this draft  \n"
	a.cmp.atts[id] = []*cmpAtt{draftAtt}
	a.n3aS().pending[id] = &n3aReplyTo{MessageID: "m1", ThreadID: id, Role: "assistant", Excerpt: "first quote", cite: c1, cites: []*msgCite{c1}}

	a.cmpEnqueue(id, "pulled back", []*cmpAtt{queuedAtt})
	q1 := a.cmp.queue[id][0]
	a.n3aS().queued[q1.id] = &n3aReplyTo{MessageID: "m1", ThreadID: id, Role: "assistant", Excerpt: "first quote", cite: c1, cites: []*msgCite{c1, c2}}

	if !a.cmpQueuePullBack(id, q1.id) {
		t.Fatal("cmpQueuePullBack returned false")
	}

	wantDraft := "keep this draft\n\npulled back"
	if a.draft[id] != wantDraft {
		t.Fatalf("draft = %q, want %q", a.draft[id], wantDraft)
	}
	if atts := a.cmp.atts[id]; len(atts) != 2 || atts[0] != draftAtt || atts[1] != queuedAtt {
		t.Fatalf("atts = %+v, want [draftAtt queuedAtt]", atts)
	}
	cites := a.n3aS().pending[id].allCites()
	if len(cites) != 2 || cites[0].Text != "first quote" || cites[1].Text != "second quote" {
		t.Fatalf("merged cites = %+v, want [c1 c2]", cites)
	}
}

func TestQueuePullBackAttachmentOnlyPreservesDraft(t *testing.T) {
	a, _, _ := queueApp(t)
	id := "t1"
	pic := &cmpAtt{id: "pic1", name: "shot.png", mediaType: "image/png", dataURL: "https://example.com/shot.png"}
	a.draft[id] = "existing note"
	a.cmpEnqueue(id, "", []*cmpAtt{pic})
	q1 := a.cmp.queue[id][0]

	if !a.cmpQueuePullBack(id, q1.id) {
		t.Fatal("cmpQueuePullBack returned false")
	}
	if a.draft[id] != "existing note" {
		t.Fatalf("draft = %q, want %q", a.draft[id], "existing note")
	}
	if atts := a.cmp.atts[id]; len(atts) != 1 || atts[0] != pic {
		t.Fatalf("atts = %+v, want [pic]", atts)
	}
}

func TestQueuePullBackButtonClickFocusesComposer(t *testing.T) {
	a, _ := liveApp()
	t.Cleanup(a.Close)
	a.defaultModel = "p:m"
	id := a.current
	a.handleEvent(ev("message_added", mustMsg("m1", "user", "hello", 0)))
	a.generating[id] = true
	a.draft[id] = "existing"
	att := &cmpAtt{id: "att-ui", name: "spec.txt", mediaType: "text/plain", filePath: "/tmp/spec.txt"}
	reply := &n3aReplyTo{MessageID: "m1", ThreadID: id, Role: "user", Excerpt: "hello"}
	a.cmpInit()
	a.cmp.queue[id] = []*cmpQueued{{id: "q1", content: "queued follow-up", atts: []*cmpAtt{att}}}
	a.n3aS().queued["q1"] = reply

	tt := ui.NewTester(a.View, 1100, 760)
	for range 3 {
		tt.Frame()
	}

	if err := tt.Click(i18n.T("chat.queuedMessages.moveToComposer", "Move back to composer")); err != nil {
		t.Fatalf("click moveToComposer: %v", err)
	}
	tt.Frame()
	tt.Frame()

	if len(a.cmp.queue[id]) != 0 {
		t.Fatalf("queue not emptied after click: %+v", a.cmp.queue[id])
	}
	want := "existing\n\nqueued follow-up"
	if a.draft[id] != want {
		t.Fatalf("draft after click = %q, want %q", a.draft[id], want)
	}
	if atts := a.cmp.atts[id]; len(atts) != 1 || atts[0] != att {
		t.Fatalf("atts after click = %+v, want [att]", atts)
	}
	if got := a.n3aS().pending[id]; got != reply {
		t.Fatalf("pending reply after click = %+v, want %+v", got, reply)
	}

	// Typing right after clicking goes straight into the focused main composer at the end.
	tt.Type(" + edit")
	tt.Frame()
	if a.draft[id] != want+" + edit" {
		t.Fatalf("draft after typing = %q, want %q", a.draft[id], want+" + edit")
	}

	// Existing Delete button still removes without touching the draft.
	a.cmp.queue[id] = []*cmpQueued{{id: "q2", content: "drop me"}}
	tt.Frame()
	if err := tt.Click(i18n.T("common.delete", "Delete")); err != nil {
		t.Fatalf("click delete: %v", err)
	}
	tt.Frame()
	if len(a.cmp.queue[id]) != 0 {
		t.Fatalf("queue after delete = %+v, want empty", a.cmp.queue[id])
	}
	if a.draft[id] != want+" + edit" {
		t.Fatalf("delete altered draft to %q", a.draft[id])
	}
}
