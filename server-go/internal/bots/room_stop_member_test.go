package bots

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Stopping a single member in a concurrent Bot Room must cancel only that
// member's active turn, clear its thinking state and laneWaits slot, and let
// teammates finish and post normally without re-triggering the stopped member.
func TestRoomStopSingleMemberDoesNotInterruptTeammate(t *testing.T) {
	g := newGroupFixture(t)
	doReq := roomRouteCaller(t, g.orch)

	desEntered := make(chan StartBotTurnOpts, 1)
	devEntered := make(chan StartBotTurnOpts, 1)
	desStopped := make(chan struct{}, 1)
	devRelease := make(chan struct{})

	var (
		mu         sync.Mutex
		devStopped bool
	)

	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"each"}`, `{"actionable": false, "reason": "chatter"}`)
		h.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
			switch opts.BotID {
			case g.des.ID:
				if strings.Contains(opts.UserText, "再试一次") {
					return "Designer resumed cleanly.", ""
				}
				desEntered <- opts
				<-stop
				desStopped <- struct{}{}
				return "", "stopped"
			case g.dev.ID:
				devEntered <- opts
				select {
				case <-stop:
					mu.Lock()
					devStopped = true
					mu.Unlock()
					return "", "stopped"
				case <-devRelease:
					return "Developer finished the task.", ""
				}
			default:
				return "(no output)", ""
			}
		}
	})

	g.owner(t, "Designer and Developer, both start working on this.")

	var desOpts, devOpts StartBotTurnOpts
	select {
	case desOpts = <-desEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("designer did not start its turn")
	}
	select {
	case devOpts = <-devEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("developer did not start its turn")
	}

	// Both members are thinking and have active laneWaits slots.
	waitForCondition(t, 2*time.Second, func() bool {
		rt := g.orch.roomRuntime(g.room.ThreadID)
		return slices.Contains(rt.ThinkingBotIDs, g.des.ID) && slices.Contains(rt.ThinkingBotIDs, g.dev.ID)
	})
	g.orch.mu.Lock()
	hasDesWait := g.orch.laneWaits[desOpts.ThreadID] != nil
	hasDevWait := g.orch.laneWaits[devOpts.ThreadID] != nil
	g.orch.mu.Unlock()
	if !hasDesWait || !hasDevWait {
		t.Fatalf("expected active laneWaits for both members, got des=%v dev=%v", hasDesWait, hasDevWait)
	}

	// Stop only Designer via the HTTP route.
	rec := doReq("POST", "/api/rooms/"+g.room.ThreadID+"/members/"+g.des.ID+"/stop", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("POST stop member: %d %s", rec.Code, rec.Body.String())
	}
	var updated BotRoomSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode room summary: %v", err)
	}
	if slices.Contains(updated.Runtime.ThinkingBotIDs, g.des.ID) {
		t.Fatalf("stopped member still in returned thinkingBotIds: %v", updated.Runtime.ThinkingBotIDs)
	}
	if !slices.Contains(updated.Runtime.ThinkingBotIDs, g.dev.ID) {
		t.Fatalf("teammate missing from returned thinkingBotIds: %v", updated.Runtime.ThinkingBotIDs)
	}

	// Designer's lane turn is cancelled and its laneWaits slot is freed.
	select {
	case <-desStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("designer turn was not stopped")
	}
	waitForCondition(t, 2*time.Second, func() bool {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		r := g.orch.rooms[g.room.ThreadID].runners[g.des.ID]
		return g.orch.laneWaits[desOpts.ThreadID] == nil && !r.busy && !r.thinking
	})

	// Developer stays active and the room remains generating.
	g.orch.mu.Lock()
	devStillWaiting := g.orch.laneWaits[devOpts.ThreadID] != nil
	g.orch.mu.Unlock()
	if !devStillWaiting {
		t.Fatal("developer's laneWaits slot was unexpectedly cleared")
	}
	if gen := g.orch.GeneratingRooms(); !slices.Equal(gen, []string{g.room.ThreadID}) {
		t.Fatalf("room should still be generating while developer works, got %v", gen)
	}

	// Release Developer: it must finish and post normally.
	close(devRelease)
	waitForCondition(t, 3*time.Second, func() bool { return len(g.posts()) >= 1 })
	g.settle(t)

	mu.Lock()
	wasDevStopped := devStopped
	mu.Unlock()
	if wasDevStopped {
		t.Fatal("developer was interrupted when only designer was stopped")
	}
	posts := g.posts()
	if len(posts) != 1 || posts[0].botID != g.dev.ID || posts[0].text != "Developer finished the task." {
		t.Fatalf("unexpected posts: %+v", posts)
	}
	if gen := g.orch.GeneratingRooms(); len(gen) != 0 {
		t.Fatalf("room should be idle after developer finished, got %v", gen)
	}

	// Designer can still respond to a later message (its lane was cleanly freed).
	g.owner(t, "@"+g.des.Slug+" 再试一次")
	waitForCondition(t, 3*time.Second, func() bool { return len(g.postsOf(g.des.ID)) == 1 })
	g.settle(t)
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"Designer resumed cleanly."}) {
		t.Fatalf("designer follow-up posts = %q", got)
	}
}

// Stopping the sole thinking member (referenced by slug) clears the room's
// generating state with reason=reset and frees its lane; unknown rooms return 404.
func TestRoomStopSingleMemberBySlugAndWhenAlone(t *testing.T) {
	g := newGroupFixture(t)
	doReq := roomRouteCaller(t, g.orch)

	desEntered := make(chan StartBotTurnOpts, 1)
	desStopped := make(chan struct{}, 1)
	g.set(func(h *fakeHost) {
		h.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": false, "reason": "chatter"}`)
		h.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
			if opts.BotID == g.des.ID {
				desEntered <- opts
				<-stop
				desStopped <- struct{}{}
				return "", "stopped"
			}
			return "(no output)", ""
		}
	})

	g.host.clearEvents()
	g.owner(t, "@"+g.des.Slug+" 慢慢想")
	select {
	case <-desEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("designer did not start")
	}

	rec := doReq("POST", "/api/rooms/"+g.room.ThreadID+"/members/"+g.des.Slug+"/stop", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("POST stop by slug: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case <-desStopped:
	case <-time.After(3 * time.Second):
		t.Fatal("designer was not stopped by slug")
	}
	g.settle(t)
	if gen := g.orch.GeneratingRooms(); len(gen) != 0 {
		t.Fatalf("generating rooms = %v, want empty", gen)
	}
	waitForCondition(t, 2*time.Second, func() bool {
		ev := g.host.roomGenerating(g.room.ThreadID)
		return len(ev) > 0 && ev[len(ev)-1]["isGenerating"] == false && ev[len(ev)-1]["reason"] == "reset"
	})

	// Stopping an already-idle member is a safe no-op returning 200.
	rec = doReq("POST", "/api/rooms/"+g.room.ThreadID+"/members/"+g.des.ID+"/stop", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("idle stop returned %d %s", rec.Code, rec.Body.String())
	}
	// Stopping a member in a missing room returns 404.
	rec = doReq("POST", "/api/rooms/no-such-room/members/"+g.des.ID+"/stop", nil, nil)
	if rec.Code != 404 {
		t.Fatalf("missing room stop returned %d, want 404", rec.Code)
	}
}

// A single-member stop cancels only that member's fired wake / retry timer,
// leaving a teammate's pending wake free to run (postmortem 773).
func TestRoomStopSingleMemberTakesFiredWakeAway(t *testing.T) {
	g := newGroupFixture(t)
	room := g.room.ThreadID
	roomWakeDebounce = time.Hour

	runner := func(botID string) *roomRunner {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		return g.orch.runnerLocked(room, botID)
	}
	busy := func(r *roomRunner) bool {
		g.orch.mu.Lock()
		defer g.orch.mu.Unlock()
		return r.busy || r.timer != nil
	}

	g.orch.wakeRunner(room, g.des.ID)
	g.orch.wakeRunner(room, g.dev.ID)
	rDes, rDev := runner(g.des.ID), runner(g.dev.ID)
	desRanBefore := rDes.ranAt
	devRanBefore := rDev.ranAt

	if !g.orch.StopRoomMember(room, g.des.ID) {
		t.Fatal("StopRoomMember returned false for pending wake")
	}
	g.orch.runRunner(room, g.des.ID)
	if !rDes.ranAt.Equal(desRanBefore) || busy(rDes) {
		t.Fatal("stopped member ran after StopRoomMember")
	}

	// Teammate's wake is untouched and runs normally.
	g.orch.runRunner(room, g.dev.ID)
	if rDev.ranAt.Equal(devRanBefore) {
		t.Fatal("teammate's wake was disrupted by stopping another member")
	}
}
