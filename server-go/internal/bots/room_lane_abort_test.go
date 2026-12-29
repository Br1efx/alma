package bots

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func emitFrame(o *Orchestrator, typ string, data map[string]any) {
	frame, _ := json.Marshal(map[string]any{"type": typ, "data": data})
	o.ObserveThreadEvent(frame)
}

// dropLaneStop marks lane as no longer generating without sending a terminal
// generation_* event (simulating an unexpected abort or killed runner).
func (f *fakeHost) dropLaneStop(lane string) {
	f.mu.Lock()
	if stop, ok := f.laneStops[lane]; ok {
		delete(f.laneStops, lane)
		close(stop)
	}
	f.mu.Unlock()
}

// A non-user abort (e.g. context.Canceled / watchdog) clears generation state
// and broadcasts thread_generating {isGenerating: false} without any
// generation_completed / generation_stopped / generation_error frame. The room
// must release the member's thinking state promptly instead of waiting until
// roomLaneIdle (30m).
func TestRoomLaneAbortOnlyThreadGeneratingFalseReleasesThinking(t *testing.T) {
	g := soloFixture(t)
	roomLaneIdle = 30 * time.Minute
	g.set(func(h *fakeHost) {
		h.turnFn = nil
	})

	g.owner(t, "@"+g.des.Slug+" 帮我查一下")
	g.waitDesigns(t, 1)
	lane := g.host.laneOf(g.room.ThreadID, g.des.ID)
	waitForCondition(t, 2*time.Second, func() bool {
		return slices.Contains(g.thinking(), g.des.ID)
	})
	if got := g.orch.GeneratingRooms(); !slices.Equal(got, []string{g.room.ThreadID}) {
		t.Fatalf("GeneratingRooms = %v, want [%s]", got, g.room.ThreadID)
	}

	g.host.clearEvents()
	g.host.dropLaneStop(lane)
	emitFrame(g.orch, "thread_generating", map[string]any{
		"id":           lane,
		"isGenerating": false,
	})

	g.settle(t)
	if got := g.thinking(); len(got) != 0 {
		t.Fatalf("thinking = %v, want empty", got)
	}
	if room, _ := g.orch.GetRoom(g.ctx, g.room.ThreadID); room == nil || room.Runtime.SpeakingBotID != nil {
		t.Fatalf("SpeakingBotID = %v, want nil", room.Runtime.SpeakingBotID)
	}
	if got := g.orch.GeneratingRooms(); len(got) != 0 {
		t.Fatalf("GeneratingRooms = %v, want empty", got)
	}
	g.orch.mu.Lock()
	_, stillWaiting := g.orch.laneWaits[lane]
	g.orch.mu.Unlock()
	if stillWaiting {
		t.Fatalf("laneWaits[%s] was not cleaned up", lane)
	}
	ev := g.host.roomGenerating(g.room.ThreadID)
	if len(ev) == 0 || ev[len(ev)-1]["isGenerating"] != false {
		t.Fatalf("room thread_generating = %v, want trailing false", ev)
	}
	var lastRoomState []string
	var sawRoomState bool
	g.host.evMu.Lock()
	for _, e := range g.host.events {
		if e.typ != "room_state_changed" {
			continue
		}
		if m, ok := e.data.(map[string]any); ok && m["threadId"] == g.room.ThreadID {
			if ids, ok := m["thinkingBotIds"].([]string); ok {
				lastRoomState = ids
				sawRoomState = true
			}
		}
	}
	g.host.evMu.Unlock()
	if !sawRoomState || len(lastRoomState) != 0 {
		t.Fatalf("room_state_changed thinkingBotIds = %v (seen=%v), want empty", lastRoomState, sawRoomState)
	}

	// Subsequent turn on the same bot must run cleanly.
	g.set(func(h *fakeHost) {
		g.designs(h, replies(h, func(string, int) string { return "恢复正常了" }))
	})
	g.owner(t, "@"+g.des.Slug+" 再试一次")
	g.settle(t)
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"恢复正常了"}) {
		t.Fatalf("posts = %q, want [恢复正常了]", got)
	}
}

// Even if no thread_generating:false frame arrives at all (dropped claim,
// process crash, missed frame), laneEnd notices that the lane is no longer
// generating and releases thinking state after roomLaneGoneGrace.
func TestRoomLaneSilentlyGoneReleasesThinking(t *testing.T) {
	g := soloFixture(t)
	roomLaneIdle = 30 * time.Minute
	g.set(func(h *fakeHost) {
		h.turnFn = nil
	})

	g.owner(t, "@"+g.des.Slug+" 跑一个长任务")
	g.waitDesigns(t, 1)
	lane := g.host.laneOf(g.room.ThreadID, g.des.ID)
	waitForCondition(t, 2*time.Second, func() bool {
		return slices.Contains(g.thinking(), g.des.ID)
	})

	// Drop generation state with zero broadcasts.
	g.host.dropLaneStop(lane)

	g.settle(t)
	if got := g.thinking(); len(got) != 0 {
		t.Fatalf("thinking = %v, want empty", got)
	}
	if got := g.orch.GeneratingRooms(); len(got) != 0 {
		t.Fatalf("GeneratingRooms = %v, want empty", got)
	}
	g.orch.mu.Lock()
	_, stillWaiting := g.orch.laneWaits[lane]
	g.orch.mu.Unlock()
	if stillWaiting {
		t.Fatalf("laneWaits[%s] was not cleaned up", lane)
	}
}

// A reset broadcast (reason: "reset") or a stale thread_generating:false while
// the lane is still actively generating must never abort a healthy running turn
// — even when the turn is quiet for longer than roomLaneGoneGrace (e.g. slow
// model or long tool execution).
func TestRoomLaneResetAndActiveTurnAreNotPrematurelyAborted(t *testing.T) {
	g := soloFixture(t)
	roomLaneIdle = 30 * time.Minute
	g.set(func(h *fakeHost) {
		h.turnFn = nil
	})

	g.owner(t, "@"+g.des.Slug+" 慢慢思考")
	g.waitDesigns(t, 1)
	lane := g.host.laneOf(g.room.ThreadID, g.des.ID)
	waitForCondition(t, 2*time.Second, func() bool {
		return slices.Contains(g.thinking(), g.des.ID)
	})

	// Send both a reset broadcast and a stray non-reset false while the lane
	// is still generating (IsGenerating(lane) == true).
	emitFrame(g.orch, "thread_generating", map[string]any{
		"id":           lane,
		"isGenerating": false,
		"reason":       "reset",
	})
	emitFrame(g.orch, "thread_generating", map[string]any{
		"id":           lane,
		"isGenerating": false,
	})

	// Wait longer than both grace windows; the active turn must remain alive.
	time.Sleep(roomLaneGoneGrace + roomLaneGenOffGrace + 40*time.Millisecond)
	if got := g.thinking(); !slices.Equal(got, []string{g.des.ID}) {
		t.Fatalf("active turn was aborted early; thinking = %v", got)
	}

	if !g.host.finishLane(g.room.ThreadID, g.des.ID, "完成了") {
		t.Fatal("lane was not running when finishing normally")
	}
	g.settle(t)
	if got := g.postsOf(g.des.ID); !slices.Equal(got, []string{"完成了"}) {
		t.Fatalf("posts = %q, want [完成了]", got)
	}
}

// Normal generation_error broadcasts arrive right after thread_generating:false
// (after generation cleanup clears IsGenerating). The grace window must let the
// real generation_error win so rate-limit backoff and error handling still run.
func TestRoomLaneThreadGeneratingFalseBeforeErrorPreservesError(t *testing.T) {
	g := soloFixture(t)
	roomLaneIdle = 30 * time.Minute
	roomLaneGenOffGrace = 150 * time.Millisecond
	roomLaneGoneGrace = 300 * time.Millisecond
	g.set(func(h *fakeHost) {
		h.turnFn = nil
	})
	beforeSpacing := g.orch.pacer.spacing()

	g.owner(t, "@"+g.des.Slug+" 发个请求")
	g.waitDesigns(t, 1)
	lane := g.host.laneOf(g.room.ThreadID, g.des.ID)
	waitForCondition(t, 2*time.Second, func() bool {
		return slices.Contains(g.thinking(), g.des.ID)
	})

	// Mirror endstate.go order: generation cleared, thread_generating:false,
	// then generation_error arrives shortly after.
	g.host.dropLaneStop(lane)
	emitFrame(g.orch, "thread_generating", map[string]any{
		"id":           lane,
		"isGenerating": false,
	})
	time.Sleep(15 * time.Millisecond)
	emitFrame(g.orch, "generation_error", map[string]any{
		"threadId": lane,
		"error":    "429 Too Many Requests",
	})

	g.settle(t)
	if got := g.orch.pacer.spacing(); got <= beforeSpacing {
		t.Fatalf("pacer spacing = %v, want > %v (generation_error was swallowed)", got, beforeSpacing)
	}
	g.orch.mu.Lock()
	cooldown := g.orch.rooms[g.room.ThreadID].runners[g.des.ID].cooldown
	g.orch.mu.Unlock()
	if !cooldown.After(time.Now()) {
		t.Fatalf("rate-limit cooldown was not set (generation_error was swallowed)")
	}
}
