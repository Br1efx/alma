package bots

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// "@dev …" is for Developer and nobody asks a model about it; words that may
// mean the rest of the room too, or a name further in, are left to the
// router. With no verdict the named ones are woken, not everyone: a small
// model that timed out used to wake the whole room (#701).
func TestRoomRouting(t *testing.T) {
	g := newGroupFixture(t)
	members := g.orch.memberProfiles(g.ctx, g.room)
	dev, des := []string{g.dev.ID}, []string{g.des.ID, g.dev.ID}
	cases := []struct {
		text  string
		asked bool
		each  []string // the router says "each"
		none  []string // it says nothing it can read
	}{
		{"@developer 你看下这个报错", false, dev, dev},
		{"  @developer, look at this", false, dev, dev},
		{"@designer @developer 你们俩对一下接口", false, des, des},
		{"@developer 有人反馈登录挂了", false, dev, dev},
		{"@developer everything is broken", false, dev, dev},
		{"@developer 这些改动都合进去", false, dev, dev},
		{"@developer 大家觉得呢", true, nil, nil},
		{"@developer 你们看下", true, nil, nil},
		{"@developer what does everyone think?", true, nil, nil},
		{"@developer 和其他人一起过一遍", true, nil, nil},
		{"@developer всем привет", true, nil, nil},
		{"刚才 @developer 说的对吗", true, nil, dev},
		{"看下这个 @developer", true, nil, dev},
		{"大家看下 @developer 的方案", true, nil, nil},
		{"看下这个", false, nil, nil},
		{"@all @developer 看下", false, nil, nil},
		{"@alma @designer @developer 看下", false, nil, nil},
	}
	for _, c := range cases {
		for _, v := range []struct {
			name, raw string
			want      []string
		}{
			{"each", `{"responseMode":"each"}`, c.each},
			{"unreadable", "not json", c.none},
			{"timed out", "", c.none},
		} {
			var calls atomic.Int32
			g.set(func(h *fakeHost) {
				h.smallFn = func(string, string) string { calls.Add(1); return v.raw }
			})
			got := g.orch.routeRoomMessage(g.ctx, g.host, g.room, members, c.text, RoomLine{})
			slices.Sort(got)
			want := slices.Clone(v.want)
			slices.Sort(want)
			if !slices.Equal(got, want) || (got == nil) != (want == nil) {
				t.Errorf("%q, router %s: wakes %v, want %v", c.text, v.name, got, want)
			}
			if asked := calls.Load() > 0; asked != c.asked {
				t.Errorf("%q: router asked = %v, want %v", c.text, asked, c.asked)
			}
		}
	}
}

func TestRoomStopWords(t *testing.T) {
	g := newGroupFixture(t)
	members := g.orch.memberProfiles(g.ctx, g.room)
	for text, want := range map[string]bool{
		"@developer 停": true, "@developer 先停一下": true, "停下！": true, "都别做了": true, "@developer 不用了": true,
		"算了，换个话题": true, "等一下": true, "@developer stop": true, "Please stop.": true, "ok, never mind": true, "wait, not that": true,
		"@developer やめて": true, "@developer 그만": true, "стоп": true,
		"@developer 看下停车场的需求": false, "@developer 不要忘了跑测试": false, "@developer 别忘了 README": false, "你看下": false,
		"stopwatch 组件谁在写": false, "wait for CI, then merge": false, "@developer 不要用旧接口了": false, "@developer 别写了": true, "@developer add a stop button": false, "waiting for CI": false, "先看下日志": false,
	} {
		if got := roomStopRE.MatchString(roomNoMentions(text, members)); got != want {
			t.Errorf("stop word in %q = %v, want %v", text, got, want)
		}
	}
}

// slowTurns makes every bot's turn last until it is stopped or let go. A bot
// asked for a word ("@developer W1") answers its newest one, and says it again
// when its draft was HELD; "停" makes it forget it.
type slowTurns struct {
	release chan struct{} // any bot's turn
	only    map[string]chan struct{}
	stopped atomic.Int32
	mu      sync.Mutex
	word    map[string]string
}

func (g *groupFixture) slow(words ...string) *slowTurns {
	s := &slowTurns{release: make(chan struct{}, 64), word: map[string]string{}, only: map[string]chan struct{}{
		"alma": make(chan struct{}, 1), g.des.Slug: make(chan struct{}, 1), g.dev.Slug: make(chan struct{}, 1),
	}}
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn("", `{"actionable": false}`)
		h.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
			select {
			case <-s.release:
			case <-s.only[g.slugOf(opts.BotID)]:
			case <-stop:
				s.stopped.Add(1)
				return "stale", ""
			}
			slug := g.slugOf(opts.BotID)
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, w := range words {
				if strings.Contains(opts.UserText, "@"+slug+" "+w) {
					s.word[slug] = w
				}
			}
			if strings.Contains(opts.UserText, "@"+slug+" 停") {
				s.word[slug] = ""
			}
			if s.word[slug] == "" {
				return "(no output)", ""
			}
			return slug + " answers " + s.word[slug], ""
		}
	})
	return s
}

func (s *slowTurns) let(n int) {
	for range n {
		s.release <- struct{}{}
	}
}

// "@developer A" then "@designer B": Developer still owes A an answer. It
// used to be stopped by B, which does not wake it, so A was never answered.
func TestRoomWordForAnotherKeepsTheAnswerOwed(t *testing.T) {
	g := newGroupFixture(t)
	s := g.slow("AAA", "BBB")
	g.owner(t, "@developer AAA")
	g.waitTurns(t, 1)
	g.owner(t, "@designer BBB")
	g.waitTurns(t, 2)
	if n := s.stopped.Load(); n != 0 {
		t.Fatalf("%d turn(s) stopped by a word for another bot", n)
	}
	// Developer's draft was written without BBB in view, and goes out as it
	// is: a word for another bot does not hold it.
	s.only[g.dev.Slug] <- struct{}{}
	waitForCondition(t, 2*time.Second, func() bool { return len(g.posts()) == 1 })
	if n := len(g.turnsOf(g.dev.ID)); n != 1 {
		t.Fatalf("developer thought %d times, want once", n)
	}
	s.let(8)
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"developer answers AAA", "designer answers BBB"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// The same while Developer still waits for its slot: its wake is not lost.
func TestRoomWordForAnotherKeepsAWakeWaiting(t *testing.T) {
	g := newGroupFixture(t)
	roomWakeDebounce = 60 * time.Millisecond
	s := g.slow("AAA", "BBB")
	g.owner(t, "@developer AAA")
	g.owner(t, "@designer BBB")
	s.let(8)
	g.settle(t)
	got := postTexts(g.posts())
	slices.Sort(got)
	if want := []string{"designer answers BBB", "developer answers AAA"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// An owner who writes to a slow bot again and again gets answers: a turn that
// has been at work for a while is not begun again, thinks again at most once,
// and the last word is read too.
func TestRoomSlowBotAnswersAnOwnerWhoKeepsWriting(t *testing.T) {
	g := newGroupFixture(t)
	roomRestartWithin = 0
	s := g.slow("W1", "W2", "W3", "W4")
	g.owner(t, "@developer W1")
	g.waitTurns(t, 1)
	g.owner(t, "@developer W2")
	s.let(1) // its draft on W1 is HELD: it reads W2 first
	g.waitTurns(t, 2)
	g.owner(t, "@developer W3")
	s.let(1) // held once already: this one goes out
	waitForCondition(t, 2*time.Second, func() bool { return len(g.posts()) == 1 })
	s.let(1) // and W3 is read next
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"developer answers W2", "developer answers W3"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	if n := s.stopped.Load(); n != 0 {
		t.Fatalf("%d turn(s) stopped", n)
	}
	g.orch.mu.Lock()
	defer g.orch.mu.Unlock()
	for _, r := range g.orch.rooms[g.room.ThreadID].runners {
		if !r.owed.IsZero() || !r.owedNext.IsZero() {
			t.Fatalf("a bot still owes an answer after the room settled: %+v", r.slug)
		}
	}
}

// A second word soon after the first starts the turn over, reading both.
func TestRoomQuickSecondWordStartsOver(t *testing.T) {
	g := newGroupFixture(t)
	s := g.slow("W1", "W2")
	g.owner(t, "@developer W1")
	g.waitTurns(t, 1)
	g.owner(t, "@developer W2")
	turns := func() int { return len(g.turns()) }
	waitForCondition(t, 2*time.Second, func() bool { return turns() == 2 })
	if n := s.stopped.Load(); n != 1 {
		t.Fatalf("%d turn(s) stopped, want 1", n)
	}
	s.let(1)
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"developer answers W2"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// "Stop" does not wait for a turn to end, however long it has been at work,
// and stops nobody it is not said to.
func TestRoomStopWordStopsALongTurn(t *testing.T) {
	g := newGroupFixture(t)
	roomRestartWithin = 0
	s := g.slow("AAA")
	g.owner(t, "@designer AAA, @developer AAA")
	g.waitTurns(t, 2)
	g.owner(t, "@developer 停")
	waitForCondition(t, 2*time.Second, func() bool { return s.stopped.Load() == 1 })
	s.let(8)
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"designer answers AAA"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// A bot that says it stays quiet and then why has still stayed quiet.
func TestRoomQuietWithAReason(t *testing.T) {
	g := newGroupFixture(t)
	g.set(func(h *fakeHost) {
		h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			switch opts.BotID {
			case g.dev.ID:
				return "（无输出）\n这句点名的是 @designer，不是我的活，保持沉默。", ""
			case g.des.ID:
				return "The linter printed (no output), so it passed.", ""
			}
			return "(no output) — not for me", ""
		}
	})
	g.owner(t, "看下 lint 的结果")
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"The linter printed (no output), so it passed."}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
}

// A bot directly @mentioned by the owner is not HELD when an unrelated
// teammate posts while it is working.
func TestRoomDirectedMentionNotHeldByTeammate(t *testing.T) {
	g := newGroupFixture(t)
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false}`)
		h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			if opts.BotID != g.dev.ID {
				return "(no output)", ""
			}
			if strings.Contains(opts.UserText, "HELD") {
				return "(no output)", ""
			}
			g.host.say("des_1", g.des.ID, g.des.Slug, "我这边先同步一下设计稿进度")
			return "报错原因是配置文件里缺少 timeout 字段", ""
		}
	})

	g.owner(t, "@developer 查一下这个报错原因")
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"报错原因是配置文件里缺少 timeout 字段"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	if n := len(g.turnsOf(g.dev.ID)); n != 1 {
		t.Fatalf("developer thought %d times, want 1 (no HELD)", n)
	}
}

// A bot directly replied to (quoted) by the owner is not HELD when an
// unrelated teammate posts while it is preparing its answer.
func TestRoomDirectedQuoteReplyNotHeldByTeammate(t *testing.T) {
	g := newGroupFixture(t)
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false}`)
		h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			if opts.BotID != g.des.ID {
				return "(no output)", ""
			}
			if strings.Contains(opts.UserText, "HELD") {
				return "(no output)", ""
			}
			g.host.say("dev_1", g.dev.ID, g.dev.Slug, "我把单测跑完了")
			return "设成 5 分钟是为了避开下游限流", ""
		}
	})

	g.ownerReply(t, "这个参数为什么是 5 分钟？", quoteOfBot(g.des, "建议缓存设成 5 分钟"))
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"设成 5 分钟是为了避开下游限流"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	if n := len(g.turnsOf(g.des.ID)); n != 1 {
		t.Fatalf("designer thought %d times, want 1 (no HELD)", n)
	}
}

// "@developer AAA" then "@designer BBB": when Designer posts first,
// Developer's direct answer to AAA is still not HELD by Designer's post.
func TestRoomDirectedSequentialMentionsNeitherHeldByOther(t *testing.T) {
	g := newGroupFixture(t)
	s := g.slow("AAA", "BBB")
	g.owner(t, "@developer AAA")
	g.waitTurns(t, 1)
	g.owner(t, "@designer BBB")
	g.waitTurns(t, 2)

	// Designer answers BBB first; Developer finishes AAA afterwards.
	s.only[g.des.Slug] <- struct{}{}
	waitForCondition(t, 2*time.Second, func() bool { return len(g.posts()) == 1 })
	s.only[g.dev.Slug] <- struct{}{}
	g.settle(t)

	if got, want := postTexts(g.posts()), []string{"designer answers BBB", "developer answers AAA"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	if n := len(g.turnsOf(g.dev.ID)); n != 1 {
		t.Fatalf("developer thought %d times, want 1", n)
	}
	if n := len(g.turnsOf(g.des.ID)); n != 1 {
		t.Fatalf("designer thought %d times, want 1", n)
	}
}

// When the owner addresses two members directly, an unaddressed third
// member posting does not hold them, and a HELD caused by the co-addressed
// teammate uses the directed envelope instead of nudging toward silence.
func TestRoomDirectedMultiTargetHeldUsesDirectedEnvelope(t *testing.T) {
	// First: when only an unaddressed third member (Alma) posts, Developer is not HELD.
	t.Run("unaddressed peer does not hold", func(t *testing.T) {
		g := newGroupFixture(t)
		g.set(func(h *fakeHost) {
			h.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false}`)
			h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
				if opts.BotID != g.dev.ID {
					return "(no output)", ""
				}
				g.host.say("alma_1", DefaultBotID, "alma", "路过补充一句")
				return "后端接口确认没问题", ""
			}
		})
		g.owner(t, "@designer @developer 你们俩对一下接口")
		g.settle(t)
		if got, want := postTexts(g.posts()), []string{"后端接口确认没问题"}; !slices.Equal(got, want) {
			t.Fatalf("posts = %q, want %q", got, want)
		}
		if n := len(g.turnsOf(g.dev.ID)); n != 1 {
			t.Fatalf("developer thought %d times, want 1 (unaddressed peer should not hold)", n)
		}
	})

	g := newGroupFixture(t)
	var devCalls atomic.Int32
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false}`)
		h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
			if opts.BotID != g.dev.ID {
				return "(no output)", ""
			}
			switch devCalls.Add(1) {
			case 1:
				// Alma is not addressed, Designer is co-addressed.
				g.host.say("alma_1", DefaultBotID, "alma", "路过补充一句")
				g.host.say("des_1", g.des.ID, g.des.Slug, "前端接口我确认过了")
				return "后端接口草案", ""
			default:
				return "后端接口也已对齐", ""
			}
		}
	})

	g.owner(t, "@designer @developer 你们俩对一下接口")
	g.settle(t)
	if got, want := postTexts(g.posts()), []string{"后端接口也已对齐"}; !slices.Equal(got, want) {
		t.Fatalf("posts = %q, want %q", got, want)
	}
	devTurns := g.turnsOf(g.dev.ID)
	if len(devTurns) != 2 {
		t.Fatalf("developer thought %d times, want 2", len(devTurns))
	}
	follow := devTurns[1]
	for _, want := range []string{
		"[Room] HELD — your reply was NOT posted.",
		"The owner addressed you directly and is still waiting for your answer.",
		"Do not stay silent just because a teammate spoke",
	} {
		if !strings.Contains(follow, want) {
			t.Fatalf("directed HELD lacks %q:\n%s", want, follow)
		}
	}
	for _, bad := range []string{"Usually your draft is now wrong", "let a teammate take it", "Silence is a valid answer"} {
		if strings.Contains(follow, bad) {
			t.Fatalf("directed HELD should not say %q:\n%s", bad, follow)
		}
	}

	esc := roomHeldFreshDirected([]RoomLine{{Kind: "bot", Slug: "designer", Name: "Designer", Text: "update"}}, []string{"1. Designer (@designer): update"}, roomHeldEscalateAt)
	if !strings.Contains(esc, "post your direct answer to the owner now") || strings.Contains(esc, "let a teammate take it") {
		t.Fatalf("directed HELD escalation:\n%s", esc)
	}
}

// Open group messages (and quote replies turned to the whole room) still
// trigger normal HELD when a teammate posts mid-turn.
func TestRoomOpenGroupTaskStillHeldOnTeammatePost(t *testing.T) {
	for _, tc := range []struct {
		name string
		send func(g *groupFixture)
	}{
		{"open message", func(g *groupFixture) { g.owner(t, "大家帮忙看下这个问题") }},
		{"quote to room", func(g *groupFixture) {
			g.ownerReply(t, "你们都看看这个怎么改", quoteOfBot(g.des, "原方案"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGroupFixture(t)
			var devCalls atomic.Int32
			g.set(func(h *fakeHost) {
				h.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false}`)
				h.turnFn = func(opts StartBotTurnOpts, _ <-chan struct{}) (string, string) {
					if opts.BotID != g.dev.ID {
						return "(no output)", ""
					}
					if devCalls.Add(1) == 1 {
						g.host.say("des_1", g.des.ID, g.des.Slug, "我先查第一部分")
						return "我来查第一部分", ""
					}
					return "那我查第二部分", ""
				}
			})

			tc.send(g)
			g.settle(t)
			if got, want := postTexts(g.posts()), []string{"那我查第二部分"}; !slices.Equal(got, want) {
				t.Fatalf("posts = %q, want %q", got, want)
			}
			devTurns := g.turnsOf(g.dev.ID)
			if len(devTurns) != 2 {
				t.Fatalf("developer thought %d times, want 2 (HELD once)", len(devTurns))
			}
			if !strings.HasPrefix(devTurns[1], "[Room] HELD — your reply was NOT posted.") ||
				!strings.Contains(devTurns[1], "Usually your draft is now wrong.") {
				t.Fatalf("open group HELD envelope:\n%s", devTurns[1])
			}
		})
	}
}
