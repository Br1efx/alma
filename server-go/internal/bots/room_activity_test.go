package bots

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func (h *fakeHost) roomActivities(roomID string) []map[string]any {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	var out []map[string]any
	for _, e := range h.events {
		if e.typ != "room_activity" {
			continue
		}
		if m, ok := e.data.(map[string]any); ok && m["threadId"] == roomID {
			out = append(out, m)
		}
	}
	return out
}

func emitRawEvent(o *Orchestrator, typ string, data map[string]any) {
	b, _ := json.Marshal(map[string]any{"type": typ, "data": data})
	o.ObserveThreadEvent(b)
}

func TestRoomActivityRelayedAndCleared(t *testing.T) {
	g := newGroupFixture(t)
	prevThrottle := roomActivityThrottle
	roomActivityThrottle = 0
	t.Cleanup(func() { roomActivityThrottle = prevThrottle })

	release := make(chan struct{})
	laneCh := make(chan string, 1)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": true, "reason": "owner asked"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case laneCh <- opts.ThreadID:
		default:
		}
		select {
		case <-release:
		case <-stop:
		}
		return "all done", ""
	}
	g.host.mu.Unlock()
	g.host.clearEvents()

	g.owner(t, "@"+g.dev.Slug+" check repo status")
	var lane string
	select {
	case lane = <-laneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("dev lane turn did not start")
	}

	// Non-lane thread events must not produce room_activity.
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  "unrelated-thread",
		"messageId": "m-other",
		"deltas": []any{
			map[string]any{"type": "part_add", "partIndex": 0, "part": map[string]any{"type": "tool-Bash", "state": "input-available", "input": map[string]any{"command": "whoami"}}},
		},
	})
	if got := g.host.roomActivities(g.room.ThreadID); len(got) != 0 {
		t.Fatalf("unrelated thread leaked room_activity: %v", got)
	}

	// Streaming tool-Bash with chunk boundary whitespace ("git " + "status").
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "part_add", "partIndex": 0, "part": map[string]any{"type": "tool-Bash", "state": "input-streaming", "input": map[string]any{"command": "git "}}},
		},
	})
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "tool_input_append", "partIndex": 0, "inputKey": "command", "text": "status"},
		},
	})

	rt := g.orch.roomRuntime(g.room.ThreadID)
	act, ok := rt.ThinkingActivities[g.dev.ID]
	if !ok {
		t.Fatalf("expected ThinkingActivities for dev, got %+v", rt.ThinkingActivities)
	}
	if act.Type != "tool-Bash" || act.Input["command"] != "git status" {
		t.Fatalf("unexpected activity: %+v", act)
	}

	// Tool finishes → activity clears.
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "tool_output_set", "partIndex": 0, "state": "output-available"},
		},
	})
	if rt = g.orch.roomRuntime(g.room.ThreadID); len(rt.ThinkingActivities) != 0 {
		t.Fatalf("expected activity cleared after tool_output_set, got %+v", rt.ThinkingActivities)
	}

	// Another tool starts, then assistant starts writing text → activity clears.
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "part_add", "partIndex": 1, "part": map[string]any{"type": "tool-Read", "state": "input-available", "input": map[string]any{"file_path": "/a/b/c/main.go"}}},
		},
	})
	if act = g.orch.roomRuntime(g.room.ThreadID).ThinkingActivities[g.dev.ID]; act.Type != "tool-Read" || act.Input["file_path"] != "/a/b/c/main.go" {
		t.Fatalf("unexpected Read activity: %+v", act)
	}
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "text_append", "partIndex": 2, "partType": "text", "text": "Here is"},
		},
	})
	if len(g.orch.roomRuntime(g.room.ThreadID).ThinkingActivities) != 0 {
		t.Fatalf("expected activity cleared when writing text")
	}

	// Snapshot message_updated sets activity again, then turn completion clears it.
	emitRawEvent(g.orch, "message_updated", map[string]any{
		"threadId": lane,
		"id":       "m2",
		"message": map[string]any{
			"role": "assistant",
			"parts": []any{
				map[string]any{"type": "reasoning", "text": "checking"},
				map[string]any{"type": "tool-Grep", "state": "input-available", "input": map[string]any{"pattern": "room_activity"}},
				map[string]any{"type": "step-start"},
			},
		},
	})
	if act = g.orch.roomRuntime(g.room.ThreadID).ThinkingActivities[g.dev.ID]; act.Type != "tool-Grep" || act.Input["pattern"] != "room_activity" {
		t.Fatalf("unexpected snapshot activity: %+v", act)
	}

	close(release)
	g.settle(t)
	if len(g.orch.roomRuntime(g.room.ThreadID).ThinkingActivities) != 0 {
		t.Fatalf("expected ThinkingActivities empty after turn end")
	}
	evs := g.host.roomActivities(g.room.ThreadID)
	if len(evs) == 0 {
		t.Fatal("expected room_activity broadcasts")
	}
	last := evs[len(evs)-1]
	if last["activity"] != (*BotRoomActivity)(nil) {
		t.Fatalf("expected final room_activity event to clear (nil), got %#v", last["activity"])
	}
}

func TestRoomActivityThrottleCoalescesBursts(t *testing.T) {
	g := newGroupFixture(t)
	prevThrottle := roomActivityThrottle
	roomActivityThrottle = 40 * time.Millisecond
	t.Cleanup(func() { roomActivityThrottle = prevThrottle })

	release := make(chan struct{})
	laneCh := make(chan string, 1)
	g.host.mu.Lock()
	g.host.smallFn = gateFn(`{"responseMode":"me"}`, `{"actionable": true, "reason": "owner asked"}`)
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		select {
		case laneCh <- opts.ThreadID:
		default:
		}
		select {
		case <-release:
		case <-stop:
		}
		return "done", ""
	}
	g.host.mu.Unlock()
	g.host.clearEvents()

	g.owner(t, "@"+g.dev.Slug+" run checks")
	var lane string
	select {
	case lane = <-laneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("dev lane turn did not start")
	}

	// First event goes out immediately.
	emitRawEvent(g.orch, "message_delta", map[string]any{
		"threadId":  lane,
		"messageId": "m1",
		"deltas": []any{
			map[string]any{"type": "part_add", "partIndex": 0, "part": map[string]any{"type": "tool-Bash", "state": "input-streaming", "input": map[string]any{"command": "go"}}},
		},
	})
	// Rapid burst should coalesce into a single trailing broadcast.
	for _, chunk := range []string{" test", " ./...", " -race", " -count=1"} {
		emitRawEvent(g.orch, "message_delta", map[string]any{
			"threadId":  lane,
			"messageId": "m1",
			"deltas": []any{
				map[string]any{"type": "tool_input_append", "partIndex": 0, "inputKey": "command", "text": chunk},
			},
		})
	}
	if n := len(g.host.roomActivities(g.room.ThreadID)); n != 1 {
		t.Fatalf("expected immediate first event only during throttle window, got %d", n)
	}

	waitForCondition(t, time.Second, func() bool {
		return len(g.host.roomActivities(g.room.ThreadID)) >= 2
	})
	evs := g.host.roomActivities(g.room.ThreadID)
	if len(evs) != 2 {
		t.Fatalf("expected burst coalesced into 2 total events, got %d", len(evs))
	}
	act, _ := evs[1]["activity"].(*BotRoomActivity)
	if act == nil || act.Input["command"] != "go test ./... -race -count=1" {
		t.Fatalf("expected trailing coalesced command, got %+v", act)
	}

	close(release)
	g.settle(t)
}

func TestRoomActivityInputBoundedAndSingleLine(t *testing.T) {
	longCmd := strings.Repeat("a", roomActivityInputMax+80)
	o := NewOrchestrator(nil)
	r := &roomRunner{room: "r1", botID: "b1", thinking: true}
	o.laneOwners["lane1"] = r
	o.rooms["r1"] = &roomLaneState{runners: map[string]*roomRunner{"b1": r}}

	emitRawEvent(o, "message_delta", map[string]any{
		"threadId":  "lane1",
		"messageId": "m1",
		"deltas": []any{
			map[string]any{
				"type":      "part_add",
				"partIndex": 0,
				"part": map[string]any{
					"type":  "tool-Bash",
					"state": "input-available",
					"input": map[string]any{
						"command": "echo   hi\n\t" + longCmd,
						"extra":   "ignored-noise",
					},
				},
			},
		},
	})
	act := o.roomRuntime("r1").ThinkingActivities["b1"]
	cmd, _ := act.Input["command"].(string)
	if strings.ContainsAny(cmd, "\n\t") || strings.Contains(cmd, "  ") {
		t.Fatalf("command not normalized to single line: %q", cmd)
	}
	if len([]rune(cmd)) != roomActivityInputMax {
		t.Fatalf("command rune length = %d, want %d", len([]rune(cmd)), roomActivityInputMax)
	}
	if _, hasExtra := act.Input["extra"]; hasExtra {
		t.Fatalf("unexpected non-summary input key retained: %+v", act.Input)
	}
}
