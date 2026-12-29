package bots

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// BotRoomActivity is a thinking member's current live tool step in a room
// lane, carrying just enough structured detail for clients to format it the
// same way a bot DM's typing capsule formats its live tool call.
type BotRoomActivity struct {
	Type     string         `json:"type,omitempty"`
	ToolName string         `json:"toolName,omitempty"`
	State    string         `json:"state,omitempty"`
	Input    map[string]any `json:"input,omitempty"`
}

const (
	// roomActivityInputMax bounds each summarized input string sent to room
	// clients so commands/paths stay compact and never flood WebSocket frames.
	roomActivityInputMax = 160
	// roomActivityPathMax keeps longer file paths intact so clients can
	// shorten them to their trailing path segments.
	roomActivityPathMax = 260
)

// roomActivityThrottle coalesces rapid tool/input deltas from a single lane
// runner while still surfacing state transitions promptly.
var roomActivityThrottle = 300 * time.Millisecond

type roomActPart struct {
	index        int
	typ          string
	toolName     string
	state        string
	input        map[string]string // raw bounded input strings (cleaned when emitting)
	firstKey     string            // first short string key for generic/MCP tools
	subagentCall bool
	cleared      bool // non-tool part (e.g. text) that ends tool display
}

var roomSummaryKeys = map[string]int{
	"command":       roomActivityInputMax,
	"description":   roomActivityInputMax,
	"file_path":     roomActivityPathMax,
	"path":          roomActivityPathMax,
	"notebook_path": roomActivityPathMax,
	"pattern":       roomActivityInputMax,
	"query":         roomActivityInputMax,
	"url":           roomActivityInputMax,
	"task_id":       roomActivityInputMax,
	"skill":         roomActivityInputMax,
	"name":          roomActivityInputMax,
}

func isRoomToolType(typ string) bool {
	return typ == "dynamic-tool" || strings.HasPrefix(typ, "tool-")
}

func isRoomActiveToolState(state string) bool {
	switch state {
	case "", "input-streaming", "input-available", "approval-requested", "permission-requested":
		return true
	default:
		return false
	}
}

func cleanActivityLine(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxRunes*4))
	gap := false
	written := 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			if written > 0 {
				gap = true
			}
			continue
		}
		if gap {
			if written >= maxRunes {
				break
			}
			b.WriteByte(' ')
			written++
			gap = false
		}
		if written >= maxRunes {
			break
		}
		b.WriteRune(r)
		written++
	}
	return b.String()
}

func roomActivityEqual(a, b *BotRoomActivity) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.Type != b.Type || a.ToolName != b.ToolName || a.State != b.State {
		return false
	}
	if len(a.Input) != len(b.Input) {
		return false
	}
	for k, va := range a.Input {
		if vb, ok := b.Input[k]; !ok || vb != va {
			return false
		}
	}
	return true
}

func cloneRoomActivity(a *BotRoomActivity) *BotRoomActivity {
	if a == nil {
		return nil
	}
	cp := *a
	if len(a.Input) > 0 {
		cp.Input = make(map[string]any, len(a.Input))
		for k, v := range a.Input {
			cp.Input[k] = v
		}
	}
	return &cp
}

func extractInputSummary(input *jsonx.Object) (map[string]string, string) {
	if input == nil {
		return nil, ""
	}
	// Some MCP tools wrap their arguments in {"args": {...}}.
	if args, ok := jsonx.AsObject(input.Val("args")); ok && args != nil {
		input = args
	}
	var (
		out         map[string]string
		fallbackKey string
		fallbackVal string
	)
	for _, k := range input.Keys() {
		s, ok := input.Val(k).(string)
		if !ok || s == "" {
			continue
		}
		if limit, known := roomSummaryKeys[k]; known {
			rawLimit := limit * 2
			if len([]rune(s)) > rawLimit {
				s = string([]rune(s)[:rawLimit])
			}
			if cleanActivityLine(s, limit) != "" {
				if out == nil {
					out = map[string]string{}
				}
				out[k] = s
			}
			continue
		}
		if fallbackKey == "" && len([]rune(s)) <= roomActivityInputMax*2 {
			if cleanActivityLine(s, roomActivityInputMax) != "" {
				fallbackKey = k
				fallbackVal = s
			}
		}
	}
	if len(out) == 0 && fallbackKey != "" {
		return map[string]string{fallbackKey: fallbackVal}, fallbackKey
	}
	return out, ""
}

func activityFromActPart(p *roomActPart) *BotRoomActivity {
	if p == nil || !isRoomToolType(p.typ) || !isRoomActiveToolState(p.state) {
		return nil
	}
	act := &BotRoomActivity{
		Type:     p.typ,
		ToolName: p.toolName,
		State:    p.state,
	}
	if len(p.input) > 0 {
		act.Input = make(map[string]any, len(p.input))
		for k, v := range p.input {
			limit, known := roomSummaryKeys[k]
			if !known {
				limit = roomActivityInputMax
			}
			if cleaned := cleanActivityLine(v, limit); cleaned != "" {
				act.Input[k] = cleaned
			}
		}
		if len(act.Input) == 0 {
			act.Input = nil
		}
	}
	return act
}

func parseActPart(idx int, part *jsonx.Object) *roomActPart {
	if part == nil {
		return nil
	}
	typ, _ := part.Val("type").(string)
	if typ == "" || typ == "step-start" {
		return nil
	}
	sub := jsonx.Truthy(part.Val("parentToolCallId"))
	if !isRoomToolType(typ) {
		// Any top-level non-tool part (e.g. text/reasoning) hides earlier tools,
		// matching Bot DM's botTypingStep walk from the tail.
		if sub {
			return nil
		}
		return &roomActPart{index: idx, typ: typ, cleared: true}
	}
	toolName, _ := part.Val("toolName").(string)
	state, _ := part.Val("state").(string)
	inObj, _ := jsonx.AsObject(part.Val("input"))
	inMap, firstKey := extractInputSummary(inObj)
	return &roomActPart{
		index:        idx,
		typ:          typ,
		toolName:     toolName,
		state:        state,
		input:        inMap,
		firstKey:     firstKey,
		subagentCall: sub,
	}
}

func deriveLaneActivityLocked(r *roomRunner) *BotRoomActivity {
	if len(r.actParts) == 0 {
		return nil
	}
	maxIdx := -1
	for idx := range r.actParts {
		if idx > maxIdx {
			maxIdx = idx
		}
	}
	for i := maxIdx; i >= 0; i-- {
		p := r.actParts[i]
		if p == nil {
			continue
		}
		if p.subagentCall {
			continue
		}
		if p.cleared {
			return nil
		}
		if isRoomToolType(p.typ) {
			return activityFromActPart(p)
		}
		return nil
	}
	return nil
}

func jsonInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

// observeLaneActivity tracks the active tool step of a room lane from its
// broadcast frames and pushes throttled room_activity updates to clients.
func (o *Orchestrator) observeLaneActivity(typ string, frame *jsonx.Object) {
	data, ok := jsonx.AsObject(frame.Val("data"))
	if !ok || data == nil {
		return
	}
	laneID, _ := data.Val("threadId").(string)
	if laneID == "" {
		return
	}
	var (
		roomID string
		botID  string
		emit   bool
		act    *BotRoomActivity
	)
	o.mu.Lock()
	r := o.laneOwners[laneID]
	if r == nil || !r.thinking {
		o.mu.Unlock()
		return
	}
	prev := r.activity
	changed := false
	switch typ {
	case "message_delta":
		changed = applyActivityDeltasLocked(r, data)
	case "message_added", "message_updated":
		changed = applyActivitySnapshotLocked(r, data)
	}
	if changed {
		next := deriveLaneActivityLocked(r)
		if !roomActivityEqual(prev, next) {
			r.activity = next
			roomID, botID, emit, act = o.scheduleLaneActivityEmitLocked(r)
		}
	}
	o.mu.Unlock()
	if emit {
		o.broadcastRoomActivity(roomID, botID, act)
	}
}

func applyActivityDeltasLocked(r *roomRunner, data *jsonx.Object) bool {
	if msgID, _ := data.Val("messageId").(string); msgID != "" && msgID != r.actMsgID {
		r.actMsgID = msgID
		r.actParts = nil
	}
	deltas, ok := data.Val("deltas").([]any)
	if !ok || len(deltas) == 0 {
		return false
	}
	changed := false
	for _, raw := range deltas {
		d, ok := jsonx.AsObject(raw)
		if !ok || d == nil {
			continue
		}
		dt, _ := d.Val("type").(string)
		switch dt {
		case "part_add":
			part, _ := jsonx.AsObject(d.Val("part"))
			idx, hasIdx := jsonInt(d.Val("partIndex"))
			if !hasIdx {
				idx = len(r.actParts)
			}
			p := parseActPart(idx, part)
			if p == nil {
				continue
			}
			if r.actParts == nil {
				r.actParts = map[int]*roomActPart{}
			}
			r.actParts[idx] = p
			changed = true
		case "tool_input_append":
			idx, hasIdx := jsonInt(d.Val("partIndex"))
			if !hasIdx || r.actParts == nil {
				continue
			}
			p := r.actParts[idx]
			if p == nil || !isRoomToolType(p.typ) {
				continue
			}
			key, _ := d.Val("inputKey").(string)
			chunk, _ := d.Val("text").(string)
			if key == "" || chunk == "" {
				continue
			}
			limit, known := roomSummaryKeys[key]
			if !known {
				if p.firstKey != "" && p.firstKey != key {
					continue
				}
				limit = roomActivityInputMax
				if p.firstKey == "" {
					p.firstKey = key
				}
			}
			if p.input == nil {
				p.input = map[string]string{}
			}
			cur := p.input[key]
			rawLimit := limit * 2
			if len([]rune(cur)) >= rawLimit {
				continue
			}
			merged := cur + chunk
			if rs := []rune(merged); len(rs) > rawLimit {
				merged = string(rs[:rawLimit])
			}
			if merged != cur {
				p.input[key] = merged
				changed = true
			}
		case "part_update":
			idx, hasIdx := jsonInt(d.Val("partIndex"))
			if !hasIdx || r.actParts == nil {
				continue
			}
			p := r.actParts[idx]
			if p == nil || !isRoomToolType(p.typ) {
				continue
			}
			updates, _ := jsonx.AsObject(d.Val("updates"))
			if updates == nil {
				continue
			}
			if st, ok := updates.Val("state").(string); ok && st != p.state {
				p.state = st
				changed = true
			}
			if inObj, ok := jsonx.AsObject(updates.Val("input")); ok && inObj != nil {
				inMap, firstKey := extractInputSummary(inObj)
				p.input = inMap
				p.firstKey = firstKey
				changed = true
			}
		case "tool_output_set":
			idx, hasIdx := jsonInt(d.Val("partIndex"))
			if !hasIdx || r.actParts == nil {
				continue
			}
			p := r.actParts[idx]
			if p == nil || !isRoomToolType(p.typ) {
				continue
			}
			st, _ := d.Val("state").(string)
			if st == "" {
				st = "output-available"
			}
			if p.state != st {
				p.state = st
				changed = true
			}
		case "text_append":
			pt, _ := d.Val("partType").(string)
			txt, _ := d.Val("text").(string)
			if (pt == "text" || pt == "output_text") && txt != "" {
				idx, hasIdx := jsonInt(d.Val("partIndex"))
				if !hasIdx {
					idx = len(r.actParts)
				}
				if p := r.actParts[idx]; p != nil && p.subagentCall {
					continue
				}
				if r.actParts == nil {
					r.actParts = map[int]*roomActPart{}
				}
				r.actParts[idx] = &roomActPart{index: idx, typ: pt, cleared: true}
				changed = true
			}
		}
	}
	return changed
}

func applyActivitySnapshotLocked(r *roomRunner, data *jsonx.Object) bool {
	if jsonx.Truthy(data.Val("parentToolCallId")) {
		return false
	}
	msg, ok := jsonx.AsObject(data.Val("message"))
	if !ok || msg == nil || msg.Val("role") != "assistant" {
		return false
	}
	if msgID, _ := data.Val("id").(string); msgID != "" {
		r.actMsgID = msgID
	}
	parts, _ := msg.Val("parts").([]any)
	nextParts := make(map[int]*roomActPart, len(parts))
	for i, raw := range parts {
		po, ok := jsonx.AsObject(raw)
		if !ok || po == nil {
			continue
		}
		if p := parseActPart(i, po); p != nil {
			nextParts[i] = p
		}
	}
	r.actParts = nextParts
	return true
}

// scheduleLaneActivityEmitLocked decides whether to broadcast now or defer
// into a trailing timer so bursts of input deltas never flood clients.
// o.mu is held.
func (o *Orchestrator) scheduleLaneActivityEmitLocked(r *roomRunner) (roomID, botID string, emit bool, act *BotRoomActivity) {
	if roomActivityEqual(r.activity, r.activitySent) {
		if r.activityTimer != nil {
			r.activityTimer.Stop()
			r.activityTimer = nil
		}
		return "", "", false, nil
	}
	now := time.Now()
	wait := roomActivityThrottle - now.Sub(r.activitySentAt)
	if wait <= 0 || roomActivityThrottle <= 0 {
		if r.activityTimer != nil {
			r.activityTimer.Stop()
			r.activityTimer = nil
		}
		r.activitySent = cloneRoomActivity(r.activity)
		r.activitySentAt = now
		return r.room, r.botID, true, cloneRoomActivity(r.activity)
	}
	if r.activityTimer == nil {
		room, bot := r.room, r.botID
		r.activityTimer = time.AfterFunc(wait, func() {
			o.flushLaneActivity(room, bot, r)
		})
	}
	return "", "", false, nil
}

func (o *Orchestrator) flushLaneActivity(roomID, botID string, target *roomRunner) {
	o.mu.Lock()
	st := o.rooms[roomID]
	if st == nil || st.runners[botID] != target || !target.thinking {
		o.mu.Unlock()
		return
	}
	target.activityTimer = nil
	if roomActivityEqual(target.activity, target.activitySent) {
		o.mu.Unlock()
		return
	}
	target.activitySent = cloneRoomActivity(target.activity)
	target.activitySentAt = time.Now()
	act := cloneRoomActivity(target.activity)
	o.mu.Unlock()
	o.broadcastRoomActivity(roomID, botID, act)
}

// clearLaneActivityLocked stops any pending activity timer and resets all
// tracked tool state for r. Returns true when clients had been shown an
// activity that should now be cleared. o.mu is held.
func (o *Orchestrator) clearLaneActivityLocked(r *roomRunner) bool {
	if r == nil {
		return false
	}
	if r.activityTimer != nil {
		r.activityTimer.Stop()
		r.activityTimer = nil
	}
	hadSent := r.activitySent != nil
	r.actMsgID = ""
	r.actParts = nil
	r.activity = nil
	r.activitySent = nil
	r.activitySentAt = time.Time{}
	return hadSent
}

func (o *Orchestrator) broadcastRoomActivity(roomID, botID string, act *BotRoomActivity) {
	host := o.getHost()
	if host == nil || roomID == "" || botID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data := map[string]any{
		"threadId": roomID,
		"botId":    botID,
		"activity": act,
	}
	host.Broadcast(ctx, "room_activity", data)
}
