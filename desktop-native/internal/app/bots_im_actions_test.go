package app

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// botIMDMFixture is a bot DM holding msgs.
func botIMDMFixture(t *testing.T, msgs ...api.Message) (*App, *threadState) {
	t.Helper()
	dm := "th_bot_dm_acts"
	a := New()
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{{ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc",
		DmThreadID: &dm, Enabled: true}}
	t.Cleanup(a.Close)
	ts := a.state(dm)
	ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: dm, Title: "Designer"}, Messages: msgs}
	return a, ts
}

// TestBotIMTrailingBlankLines: a reply ending in "\n\n" — as DeepSeek's do —
// draws its bubble as tall as the same words without them. Before, the
// bubble kept two blank lines under the text (yetone 2026-12-22).
func TestBotIMTrailingBlankLines(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 25, 0, 0, time.UTC)
	height := func(text string) float64 {
		a, ts := botIMDMFixture(t,
			botIMMsgAt(t, "b1", "assistant", at, map[string]any{"type": "text", "text": text}),
			botIMMsgAt(t, "b2", "assistant", at.Add(time.Hour), map[string]any{"type": "text", "text": "next"}),
		)
		tt := botIMTester(t, a, ts, true, false, 420)
		botIMPump(tt)
		for _, s := range tt.Texts() {
			if s != strings.TrimSpace(s) {
				t.Errorf("a bubble draws %q with its blank lines", s)
			}
		}
		ls := a.botIMListState(ts.id)
		return ls.RowOffset(1) - ls.RowOffset(0)
	}
	for _, words := range []string{"我是 Designer，平时帮你梳理流程 😪", "Hey! **can't** sleep?"} {
		plain, padded := height(words), height(words+"\n\n")
		if plain <= 0 || padded != plain {
			t.Errorf("%q: row %.1f tall with the trailing blank lines, %.1f without", words, padded, plain)
		}
	}
}

// TestBotIMBubbleActions: a bubble answers the pointer — on hover its
// toolbar offers Reply and Copy, a right click offers the same, Reply puts
// the message in the composer's reply strip, and a reply shows the message
// it answers at its top.
func TestBotIMBubbleActions(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 25, 0, 0, time.UTC)
	words := "Hey! It's past 1am — can't sleep?"
	for _, dark := range []bool{false, true} {
		reply := botIMMsgAt(t, "u1", "user", at.Add(time.Minute), map[string]any{"type": "text", "text": "keep going"})
		rt, _ := json.Marshal(map[string]any{"messageId": "b1", "threadId": "th_bot_dm_acts", "role": "assistant", "excerpt": "Hey! It's past 1am"})
		reply.Metadata = api.Meta{Extra: map[string]json.RawMessage{"replyTo": rt}}
		a, ts := botIMDMFixture(t,
			botIMMsgAt(t, "b1", "assistant", at, map[string]any{"type": "text", "text": words + "\n\n"}),
			reply,
		)
		tt := botIMTester(t, a, ts, dark, false, 420)
		botIMPump(tt)

		// The reply carries its quote: who wrote the original and its words.
		if !tt.HasText("Designer") || !tt.HasText("Hey! It's past 1am") {
			t.Errorf("dark=%v: the reply's quote is missing: %q", dark, tt.Texts())
		}

		r, ok := tt.Find(words)
		if !ok {
			t.Fatalf("dark=%v: bubble %q missing: %q", dark, words, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		botIMPump(tt)
		botIMShot(t, tt, map[bool]string{false: "bot-im-actions-light.png", true: "bot-im-actions-dark.png"}[dark])

		copyLabel := i18n.T("chat.messageMenu.copy", "Copy")
		if err := tt.Click(copyLabel); err != nil {
			t.Fatalf("dark=%v: no Copy beside the bubble: %v", dark, err)
		}
		botIMPump(tt)
		if got := tt.Clipboard(); got != words {
			t.Errorf("dark=%v: Copy wrote %q, want %q", dark, got, words)
		}

		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		botIMPump(tt)
		if err := tt.Click(i18n.T("chat.reply.action", "Reply")); err != nil {
			t.Fatalf("dark=%v: no Reply beside the bubble: %v", dark, err)
		}
		botIMPump(tt)
		if p := a.n3aS().pending[ts.id]; p == nil || p.MessageID != "b1" {
			t.Errorf("dark=%v: Reply left the composer's reply at %+v, want b1", dark, p)
		}
		delete(a.n3aS().pending, ts.id)

		// The right click: Reply and Copy.
		tt.SetClipboard("")
		if err := tt.RightClick(words); err != nil {
			t.Fatal(err)
		}
		menu := strings.Join(tt.Menu(), "|")
		if !strings.Contains(menu, i18n.T("chat.reply.action", "Reply")) || !strings.Contains(menu, copyLabel) {
			t.Fatalf("dark=%v: right-click menu %q", dark, menu)
		}
		if err := tt.ChooseMenuItem(copyLabel); err != nil {
			t.Fatal(err)
		}
		botIMPump(tt)
		if got := tt.Clipboard(); got != words {
			t.Errorf("dark=%v: the menu's Copy wrote %q, want %q", dark, got, words)
		}
		if err := tt.RightClick(words); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem(i18n.T("chat.reply.action", "Reply")); err != nil {
			t.Fatal(err)
		}
		botIMPump(tt)
		if p := a.n3aS().pending[ts.id]; p == nil || p.MessageID != "b1" {
			t.Errorf("dark=%v: the menu's Reply left %+v, want b1", dark, p)
		}
	}
}

// TestBotIMMoreMenu: a bubble's More opens the chat list's own menu — copy
// as Markdown or plain text, branch, delete — and, on a bot's reply in its
// DM, Regenerate; the toolbar stays while the menu is open (Discord:
// Taichi94, whose bot chats offered only Reply and Copy).
func TestBotIMMoreMenu(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 25, 0, 0, time.UTC)
	words, mine := "Three layouts, the second one reads best.", "which layout reads best?"
	regen := a1RegenLabel(false)
	branch := i18n.T("chat.messageMenu.createBranch", "Create Branch")
	dedupe := i18n.T("chat.dedupeReplies.menu", "Remove duplicate replies")
	open := func(a *App, ts *threadState, tt *ui.Tester, id, text string) {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("bubble %q missing: %q", text, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		botIMPump(tt)
		// Every row keeps its (unseen) toolbar: the More beside this bubble.
		more, off := ui.Rect{}, float32(math.MaxFloat32)
		for _, b := range tt.FindAll(i18n.T("chat.messageMenu.more", "More")) {
			if d := float32(math.Abs(float64(b.Y + b.H/2 - r.Y - r.H/2))); d < off {
				more, off = b, d
			}
		}
		if more.W == 0 {
			t.Fatalf("no More beside %q", text)
		}
		tt.ClickAt(more.X+more.W/2, more.Y+more.H/2)
		botIMPump(tt)
		if a.msgMenu != id {
			t.Fatalf("More opened %q's menu, want %q", a.msgMenu, id)
		}
	}
	for _, dark := range []bool{false, true} {
		a, ts := botIMDMFixture(t,
			botIMMsgAt(t, "u1", "user", at, map[string]any{"type": "text", "text": mine}),
			botIMMsgAt(t, "b1", "assistant", at.Add(time.Minute), map[string]any{"type": "text", "text": words}),
		)
		a.models = []api.Model{{ID: "m", ProviderID: "p", Name: "m"}}
		a.defaultModel = "p:m"
		tt := botIMTester(t, a, ts, dark, false, 640)
		botIMPump(tt)

		open(a, ts, tt, "b1", words)
		// The pointer leaves for the menu: it stays, and its toolbar too.
		tt.Move(2, 2)
		botIMPump(tt)
		for _, want := range []string{
			i18n.T("chat.messageMenu.copyAsMarkdown", "Copy as Markdown"),
			i18n.T("chat.messageMenu.copyAsPlainText", "Copy as Plain Text"),
			branch, regen, dedupe,
		} {
			if !tt.HasText(want) {
				t.Errorf("dark=%v: the menu lacks %q: %q", dark, want, tt.Texts())
			}
		}
		botIMShot(t, tt, map[bool]string{false: "bot-im-more-light.png", true: "bot-im-more-dark.png"}[dark])
		a.msgMenu = ""
		botIMPump(tt)

		// Your own message: the same menu without Regenerate.
		open(a, ts, tt, "u1", mine)
		if !tt.HasText(branch) || tt.HasText(regen) {
			t.Errorf("dark=%v: your message's menu: %q", dark, tt.Texts())
		}
		a.msgMenu = ""
		botIMPump(tt)
	}

	// A room: whoever takes the floor answers next, and two replies to one
	// message are two bots' answers.
	a, ts := botIMDMFixture(t,
		botIMMsgAt(t, "u1", "user", at, map[string]any{"type": "text", "text": mine}),
		botIMMsgAt(t, "b1", "assistant", at.Add(time.Minute), map[string]any{"type": "text", "text": words}),
	)
	a.models = []api.Model{{ID: "m", ProviderID: "p", Name: "m"}}
	a.defaultModel = "p:m"
	a.bots.bots[0].DmThreadID = nil
	a.bots.rooms = []api.BotRoom{{ThreadID: ts.id, Title: "Design"}}
	tt := botIMTester(t, a, ts, false, false, 640)
	botIMPump(tt)
	open(a, ts, tt, "b1", words)
	if !tt.HasText(branch) || tt.HasText(regen) || tt.HasText(dedupe) {
		t.Errorf("a room's menu: %q", tt.Texts())
	}
}

// TestBotRoomAvatarContextMenu: right-clicking a real bot member's avatar in a
// bot room opens the native context menu with @mention, Open 1:1 DM, and Edit
// bot…, while non-head rows, unknown/deleted bots, and user messages do not
// get the avatar menu.
func TestBotRoomAvatarContextMenu(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	var dmCalled atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/bots/designer/dm":
			dmCalled.Add(1)
			_, _ = w.Write([]byte(`{"threadId":"th_designer_dm"}`))
		case r.URL.Path == "/api/threads":
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/api/bots":
			_, _ = w.Write([]byte(`{"bots":[],"proposals":[]}`))
		case r.URL.Path == "/api/bots/rooms":
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)

	const roomID = "th_room_avatar_menu"
	a := New()
	t.Cleanup(a.Close)
	updates := make(chan func(), 32)
	a.post = func(fn func()) {
		select {
		case updates <- fn:
		default:
		}
	}
	a.client = api.NewClient(srv.URL)
	a.current = roomID
	a.models = []api.Model{{ID: "m", ProviderID: "p", Name: "m"}}
	a.defaultModel = "p:m"
	a.botsEnsureMaps()
	a.bots.loaded = true
	a.bots.bots = []api.BotProfile{
		{ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Enabled: true},
		{ID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Enabled: true, IsDefault: true},
		{ID: "retired", Slug: "retired", Name: "Retired", Color: "#60a5fa", Enabled: true},
	}
	a.bots.rooms = []api.BotRoom{{
		ThreadID: roomID,
		Title:    "Design Room",
		Mode:     "group",
		Members: []api.BotRoomMember{
			{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Role: "member", Enabled: true},
			{BotID: "alma", Slug: "alma", Name: "Alma", Color: "#d97757", Role: "member", Enabled: true},
		},
	}}

	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	ts := a.state(roomID)
	ts.data = &api.ThreadWithMessages{
		Thread: api.Thread{ID: roomID, Title: "Design Room"},
		Messages: []api.Message{
			botMeta(botIMMsgAt(t, "b1", "assistant", at,
				map[string]any{"type": "text", "text": "first bubble from designer"}),
				botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
			botMeta(botIMMsgAt(t, "b2", "assistant", at.Add(20*time.Second),
				map[string]any{"type": "text", "text": "second bubble from designer"}),
				botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
			botMeta(botIMMsgAt(t, "b3", "assistant", at.Add(time.Minute),
				map[string]any{"type": "text", "text": "note from alma"}),
				botAuthorMeta("alma", "alma", "Alma", "#d97757")),
			botMeta(botIMMsgAt(t, "b4", "assistant", at.Add(2*time.Minute),
				map[string]any{"type": "text", "text": "note from former member"}),
				botAuthorMeta("retired", "retired", "Retired", "#60a5fa")),
			botMeta(botIMMsgAt(t, "b5", "assistant", at.Add(3*time.Minute),
				map[string]any{"type": "text", "text": "note from deleted bot"}),
				botAuthorMeta("ghost", "ghost", "Ghost", "#999999")),
			botIMMsgAt(t, "u1", "user", at.Add(4*time.Minute),
				map[string]any{"type": "text", "text": "owner message"}),
		},
	}

	p := theme.Light()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botIMChat(c, p, ts)
			ui.Column(c).Shrink(0).Padding(0, 12, 12, 12).Children(func() {
				a.composer(c, p, false)
			})
		})
	}, 760, 720)
	botIMPump(tt)

	// Right-click a sender's 24×24 avatar standing directly left of its name.
	rightClickAvatar := func(name string) {
		t.Helper()
		nr, ok := tt.Find(name)
		if !ok {
			t.Fatalf("sender name %q missing: %q", name, tt.Texts())
		}
		tt.RightClickAt(nr.X-botIMAvatarGap-botIMAvatar/2, nr.Y+botIMAvatar/2)
		tt.Frame()
	}

	mentionDesigner := i18n.T("bots.room.mention", "Mention @{{slug}}", "slug", "designer")
	mentionAlma := i18n.T("bots.room.mention", "Mention @{{slug}}", "slug", "alma")
	openDM := i18n.T("settings.bots.openDM", "Open 1:1 DM")
	editBot := i18n.T("settings.bots.editBotMenu", "Edit bot…")

	// 1. Real enabled room member shows all 3 items.
	rightClickAvatar("Designer")
	wantMenu := []string{mentionDesigner, openDM, editBot}
	if got := tt.Menu(); !slices.Equal(got, wantMenu) {
		t.Fatalf("Designer avatar menu = %q, want %q", got, wantMenu)
	}

	// 2. Mention inserts "@designer " into the room composer and focuses it.
	if err := tt.ChooseMenuItem(mentionDesigner); err != nil {
		t.Fatal(err)
	}
	botIMPump(tt)
	if got := a.draft[roomID]; got != "@designer " {
		t.Errorf("after Mention @designer, draft = %q, want %q", got, "@designer ")
	}
	if !a.f6.inCmp {
		t.Errorf("expected composer to be focused after Mention @designer")
	}

	// 3. Mentioning a second bot preserves the first @mention instead of swallowing it.
	rightClickAvatar("Alma")
	if err := tt.ChooseMenuItem(mentionAlma); err != nil {
		t.Fatal(err)
	}
	botIMPump(tt)
	if got := a.draft[roomID]; got != "@designer @alma " {
		t.Errorf("after Mention @alma, draft = %q, want %q", got, "@designer @alma ")
	}

	// 4. Edit bot… opens Settings → Bots on that bot.
	rightClickAvatar("Designer")
	if err := tt.ChooseMenuItem(editBot); err != nil {
		t.Fatal(err)
	}
	botIMPump(tt)
	st, _ := a.sw.pages["bots"].(*botsSettingsState)
	if !a.settingsOpen || a.sw.tab != "bots" || st == nil || st.selectedBotID != "designer" {
		t.Errorf("Edit bot… state: open=%v tab=%q selected=%v", a.settingsOpen, a.sw.tab, st)
	}
	a.settingsOpen = false

	// 5. Former room member (still in a.bots.bots) omits Mention but keeps DM & Edit.
	rightClickAvatar("Retired")
	if got, want := tt.Menu(), []string{openDM, editBot}; !slices.Equal(got, want) {
		t.Errorf("Retired avatar menu = %q, want %q", got, want)
	}
	tt.CloseMenu()

	// 6. Unknown/deleted bot gets no avatar context menu.
	rightClickAvatar("Ghost")
	if got := tt.Menu(); len(got) != 0 {
		t.Errorf("Ghost (deleted bot) avatar menu = %q, want none", got)
	}
	tt.CloseMenu()

	// 7. Non-head bubble's empty avatar spacer column gets no menu.
	b2, ok := tt.Find("second bubble from designer")
	if !ok {
		t.Fatalf("second bubble missing")
	}
	tt.RightClickAt(b2.X-botIMAvatarGap-botIMAvatar/2, b2.Y+b2.H/2)
	tt.Frame()
	if got := tt.Menu(); len(got) != 0 {
		t.Errorf("non-head spacer menu = %q, want none", got)
	}
	tt.CloseMenu()

	// 8. Owner's own message keeps bubble menu, not avatar menu.
	if err := tt.RightClick("owner message"); err != nil {
		t.Fatal(err)
	}
	if menu := strings.Join(tt.Menu(), "|"); strings.Contains(menu, openDM) || strings.Contains(menu, editBot) {
		t.Errorf("owner message menu leaked bot avatar items: %q", menu)
	}
	tt.CloseMenu()

	// 9. Open 1:1 DM calls POST /api/bots/designer/dm and navigates to the DM thread.
	rightClickAvatar("Designer")
	if err := tt.ChooseMenuItem(openDM); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for a.current != "th_designer_dm" {
		select {
		case fn := <-updates:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for Open 1:1 DM navigation; current=%q dmCalled=%d", a.current, dmCalled.Load())
		}
	}
	if dmCalled.Load() != 1 {
		t.Errorf("OpenBotDM calls = %d, want 1", dmCalled.Load())
	}
}

func TestBotIMAvatarTargetForGuards(t *testing.T) {
	dmID := "th_dm"
	roomID := "th_room"
	a := New()
	t.Cleanup(a.Close)
	a.botsEnsureMaps()
	a.bots.bots = []api.BotProfile{
		{ID: "designer", Slug: "designer", Name: "Designer", DmThreadID: &dmID, Enabled: true},
		{ID: "former", Slug: "former", Name: "Former", Enabled: true},
	}
	a.bots.rooms = []api.BotRoom{{
		ThreadID: roomID,
		Members: []api.BotRoomMember{
			{BotID: "designer", Slug: "designer", Name: "Designer", Enabled: true},
			{BotID: "off", Slug: "off", Name: "Off", Enabled: false},
		},
	}}

	cases := []struct {
		name       string
		threadID   string
		sender     botIMSender
		wantOK     bool
		wantID     string
		wantSlug   string
		wantMenton bool
	}{
		{"owner self", roomID, botIMSender{key: "self", self: true}, false, "", "", false},
		{"bot DM thread", dmID, botIMSender{key: "bot:designer", botID: "designer", slug: "designer"}, false, "", "", false},
		{"non-room thread", "th_plain", botIMSender{key: "bot:designer", botID: "designer", slug: "designer"}, false, "", "", false},
		{"missing author", roomID, botIMSender{key: "bot"}, false, "", "", false},
		{"deleted bot", roomID, botIMSender{key: "bot:ghost", botID: "ghost", slug: "ghost"}, false, "", "", false},
		{"enabled member by ID", roomID, botIMSender{key: "bot:designer", botID: "designer", slug: "designer"}, true, "designer", "designer", true},
		{"enabled member by slug", roomID, botIMSender{key: "bot:designer", slug: "DESIGNER"}, true, "designer", "designer", true},
		{"disabled member", roomID, botIMSender{key: "bot:off", botID: "off", slug: "off"}, true, "off", "off", false},
		{"former member in roster", roomID, botIMSender{key: "bot:former", botID: "former", slug: "former"}, true, "former", "former", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := a.botIMAvatarTargetFor(tc.threadID, tc.sender)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (%+v)", ok, tc.wantOK, got)
			}
			if ok && (got.botID != tc.wantID || got.slug != tc.wantSlug || got.canMention != tc.wantMenton) {
				t.Fatalf("got = %+v, want {botID:%q slug:%q canMention:%v}", got, tc.wantID, tc.wantSlug, tc.wantMenton)
			}
		})
	}
}

func TestCmpRefInsertBotExternal(t *testing.T) {
	a := New()
	t.Cleanup(a.Close)
	const key = "th_room"

	// Empty draft.
	a.cmpRefInsertBotExternal(key, "designer", true)
	if a.draft[key] != "@designer " || a.cmp.caret != 10 || a.cmp.caretKey != key || a.cmp.refFocus == nil || *a.cmp.refFocus != key {
		t.Fatalf("empty: draft=%q caret=%d key=%q focus=%v", a.draft[key], a.cmp.caret, a.cmp.caretKey, a.cmp.refFocus)
	}

	// Appending after an existing @mention does not swallow it.
	a.cmpRefInsertBotExternal(key, "alma", true)
	if a.draft[key] != "@designer @alma " || a.cmp.caret != 16 {
		t.Fatalf("second mention: draft=%q caret=%d", a.draft[key], a.cmp.caret)
	}

	// Appending after CJK text without trailing space inserts a separating space.
	a.draft[key] = "看看这张图"
	a.cmpRefInsertBotExternal(key, "designer", true)
	if a.draft[key] != "看看这张图 @designer " {
		t.Fatalf("cjk append: draft=%q", a.draft[key])
	}

	// Inserting at focused caret in the middle of text.
	a.draft[key] = "hello world"
	s := a.cmpRefS()
	s.key, s.focused, s.caret = key, true, 5
	a.cmpRefInsertBotExternal(key, "designer", true)
	if a.draft[key] != "hello @designer world" || a.cmp.caret != 16 {
		t.Fatalf("mid-text: draft=%q caret=%d", a.draft[key], a.cmp.caret)
	}
}
