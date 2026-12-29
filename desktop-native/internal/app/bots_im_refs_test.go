package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func botIMRefTester(t *testing.T, a *App, ts *threadState, dark bool, h int) *ui.Tester {
	t.Helper()
	p := theme.Light()
	if dark {
		p = theme.Dark()
	}
	tt := ui.NewTester(func(c *ui.Context) {
		col := ui.Column(c).Grow(1).Background(p.Background)
		col.Children(func() {
			a.botIMChat(c, p, ts)
		})
		a.srcOverlays(c, p)
	}, 760, h)
	tt.SetScale(2)
	tt.SetDark(dark)
	return tt
}

func TestBotIMUnwrapInlineRefs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain ref",
			in:   "see @[Plan](alma://thread/t9)",
			want: "see [Plan](alma://thread/t9)",
		},
		{
			name: "multiple refs and plain mention",
			in:   "@Alma check @[Plan](alma://thread/t9) and @[Note](alma://thread/t1/message/m2)",
			want: "@Alma check [Plan](alma://thread/t9) and [Note](alma://thread/t1/message/m2)",
		},
		{
			name: "preserves inline code",
			in:   "literal `@[Plan](alma://thread/t9)` and real @[Doc](alma://file/ws/a.md)",
			want: "literal `@[Plan](alma://thread/t9)` and real [Doc](alma://file/ws/a.md)",
		},
		{
			name: "preserves double backtick code",
			in:   "``@[Plan](alma://thread/t9)``",
			want: "``@[Plan](alma://thread/t9)``",
		},
		{
			name: "preserves fenced code block",
			in:   "before @[A](alma://thread/t1)\n```\n@[B](alma://thread/t2)\n```\nafter @[C](alma://thread/t3)",
			want: "before [A](alma://thread/t1)\n```\n@[B](alma://thread/t2)\n```\nafter [C](alma://thread/t3)",
		},
		{
			name: "invalid ref untouched",
			in:   "@[Bad](alma://notakind/x) and [Web](https://example.com)",
			want: "@[Bad](alma://notakind/x) and [Web](https://example.com)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := botIMUnwrapInlineRefs(tc.in); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMzTagAlmaSkipsCode(t *testing.T) {
	a := &App{}
	in := "see [Plan](alma://thread/t1) and `@[Lit](alma://thread/t2)`\n```\n[Fence](alma://thread/t3)\n```\nafter [End](alma://thread/t4)"
	got := a.mzTagAlma(in, "im.b1")
	if !strings.Contains(got, "mz-occ:im.b1.1.") || !strings.Contains(got, "alma://thread/t1") {
		t.Errorf("expected t1 tagged: %q", got)
	}
	if strings.Contains(got, "mz-occ:im.b1") && !strings.Contains(got, "`@[Lit](alma://thread/t2)`") {
		t.Errorf("inline code was tagged: %q", got)
	}
	if !strings.Contains(got, "[Fence](alma://thread/t3)") {
		t.Errorf("fenced code was tagged: %q", got)
	}
	if !strings.Contains(got, "mz-occ:im.b1.2.") || !strings.Contains(got, "alma://thread/t4") {
		t.Errorf("expected t4 tagged as #2: %q", got)
	}
}

func TestBotIMCopySelected(t *testing.T) {
	chipCopy := map[uint64][]string{
		1: {"@Plan", "@README.md"},
	}
	parts := []ui.SelectedText{
		{ID: 1, Text: "see \uFFFC and \uFFFC please", Start: 0, End: len([]rune("see \uFFFC and \uFFFC please"))},
		{ID: 2, Text: "plain line", Start: 0, End: 10},
	}
	if got := botIMCopySelected(parts, chipCopy); got != "see @Plan and @README.md please\nplain line" {
		t.Fatalf("full copy got %q", got)
	}
	// Starting after the first chip must map to the second chip label.
	partial := []ui.SelectedText{
		{ID: 1, Text: "see \uFFFC and \uFFFC please", Start: 6, End: len([]rune("see \uFFFC and \uFFFC please"))},
	}
	if got := botIMCopySelected(partial, chipCopy); got != "and @README.md please" {
		t.Fatalf("partial copy got %q", got)
	}
}

func TestBotIMInlineRefChipsRoomAndDM(t *testing.T) {
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	makeApp := func(room bool) (*App, *threadState) {
		a := New()
		a.botsEnsureMaps()
		a.draft = map[string]string{}
		const th = "th_ref_test"
		if room {
			a.bots.rooms = []api.BotRoom{{
				ThreadID: th,
				Title:    "Ref Room",
				Mode:     "group",
				Members: []api.BotRoomMember{
					{BotID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", Role: "member", Enabled: true},
				},
			}}
		} else {
			dm := th
			a.bots.bots = []api.BotProfile{{
				ID: "designer", Slug: "designer", Name: "Designer", Color: "#c084fc", DmThreadID: &dm, Enabled: true,
			}}
		}
		t.Cleanup(a.Close)
		ts := a.state(th)
		userMsg := "@Alma 看看 @[README.md](alma://file/ws/README.md) 和 @[Plan](alma://thread/t9)\n第二行"
		botPlain := "@Designer 参考 @[Plan](alma://thread/t9) 以及 @[Plan](alma://thread/t9)"
		botMd := "**重点** @[Design](alma://thread/t1/message/m2) 和 `@[Literal](alma://thread/t3)`"
		ts.data = &api.ThreadWithMessages{
			Thread: api.Thread{ID: th, Title: "Ref Test"},
			Messages: []api.Message{
				botIMMsgAt(t, "u1", "user", base, map[string]any{"type": "text", "text": userMsg}),
				botMeta(botIMMsgAt(t, "b1", "assistant", base.Add(10*time.Second), map[string]any{"type": "text", "text": botPlain}),
					botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
				botMeta(botIMMsgAt(t, "b2", "assistant", base.Add(20*time.Second), map[string]any{"type": "text", "text": botMd}),
					botAuthorMeta("designer", "designer", "Designer", "#c084fc")),
			},
		}
		a.current = th
		return a, ts
	}

	for _, mode := range []struct {
		name string
		room bool
		dark bool
	}{
		{"room-light", true, false},
		{"dm-dark", false, true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			a, ts := makeApp(mode.room)
			tt := botIMRefTester(t, a, ts, mode.dark, 640)
			botIMPump(tt)

			texts := tt.Texts()
			joined := strings.Join(texts, "\n")

			// Raw @[label](alma://...) outside code must never be dumped as text.
			for _, raw := range []string{
				"@[README.md](alma://file/ws/README.md)",
				"@[Plan](alma://thread/t9)",
				"@[Design](alma://thread/t1/message/m2)",
			} {
				if strings.Contains(joined, raw) {
					t.Errorf("raw ref %q leaked into texts: %q", raw, texts)
				}
			}
			// Inline code literal must stay intact.
			if !strings.Contains(joined, "@[Literal](alma://thread/t3)") {
				t.Errorf("inline code ref literal missing from texts: %q", texts)
			}
			// Surrounding @mentions and multiline user text remain visible.
			if !strings.Contains(joined, "@Alma") {
				t.Errorf("@Alma mention missing: %q", texts)
			}
			if !strings.Contains(joined, "第二行") {
				t.Errorf("second line missing: %q", texts)
			}
			if !strings.Contains(joined, "@Designer") {
				t.Errorf("@Designer mention missing: %q", texts)
			}
			// No stray "@" right before the markdown chip text.
			if strings.Contains(joined, "@重点") {
				t.Errorf("unexpected stray @ in %q", texts)
			}

			rects := a.srcS().rects
			var userPlanKey, botPlanKey1, botPlanKey2, mdMsgKey string
			for k, r := range rects {
				if r.W <= 0 || r.H <= 0 {
					continue
				}
				switch {
				case strings.HasPrefix(k, "im:u1.") && strings.Contains(k, "alma://thread/t9"):
					userPlanKey = k
				case strings.HasPrefix(k, "im:b1.") && strings.Contains(k, "alma://thread/t9"):
					if botPlanKey1 == "" {
						botPlanKey1 = k
					} else {
						botPlanKey2 = k
					}
				case strings.Contains(k, "im.b2.") && strings.Contains(k, "alma://thread/t1/message/m2"):
					mdMsgKey = k
				}
			}
			if userPlanKey == "" {
				t.Fatalf("user bubble chip anchor missing; rects=%v", rects)
			}
			if botPlanKey1 == "" || botPlanKey2 == "" || botPlanKey1 == botPlanKey2 {
				t.Fatalf("expected two distinct chip anchors for duplicate URI in b1; rects=%v", rects)
			}
			if mdMsgKey == "" {
				t.Fatalf("markdown bubble chip anchor for alma://thread/t1/message/m2 missing; rects=%v", rects)
			}

			// Clicking the user bubble thread chip navigates to t9.
			hr := rects[userPlanKey]
			a.current = ts.id
			a.srcS().jump = nil
			tt.ClickAt(hr.X+hr.W/2, hr.Y+hr.H/2)
			tt.Frame()
			if a.current != "t9" {
				t.Errorf("clicking user bubble chip navigated to %q, want t9 (hr=%+v)", a.current, hr)
			}

			// Hovering a chip opens the native reference HoverCard.
			a.current = ts.id
			a.srcS().jump = nil
			tt.Move(hr.X+hr.W/2, hr.Y+hr.H/2)
			tt.Frame()
			tt.Advance(srcCardOpenDelay + 50*time.Millisecond)
			tt.Frame()
			if !a.srcS().ref.open || a.srcS().ref.uri != "alma://thread/t9" {
				t.Errorf("hover card did not open for user chip: open=%v uri=%q dest=%q",
					a.srcS().ref.open, a.srcS().ref.uri, a.srcS().ref.dest)
			}

			// Clicking the markdown message chip jumps to thread t1, message m2.
			mr := rects[mdMsgKey]
			tt.ClickAt(mr.X+mr.W/2, mr.Y+mr.H/2)
			tt.Frame()
			if j := a.srcS().jump; j == nil || j.thread != "t1" || j.msg != "m2" {
				t.Errorf("clicking markdown message chip jump=%+v, want t1/m2", j)
			}

			// Hover toolbar Copy preserves raw markdown ref syntax for round-trip pasting.
			a.current = ts.id
			tt.Frame()
			if r, ok := tt.Find("第二行"); ok {
				tt.Move(r.X+r.W/2, r.Y+r.H/2)
				botIMPump(tt)
				copyLabel := i18n.T("chat.messageMenu.copy", "Copy")
				if err := tt.Click(copyLabel); err != nil {
					t.Fatalf("Copy button missing: %v", err)
				}
				want := "@Alma 看看 @[README.md](alma://file/ws/README.md) 和 @[Plan](alma://thread/t9)\n第二行"
				if got := tt.Clipboard(); got != want {
					t.Errorf("Copy wrote %q, want %q", got, want)
				}
			}
		})
	}
}
