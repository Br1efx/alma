package app

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func n1PromoteMsg(t *testing.T, raw string) *api.Message {
	t.Helper()
	var m api.Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

// Claude's thinking summarizes private reasoning; it is never the answer
// (Discord: 琪露诺 — "I'm …" thinking showed as the reply body).
func TestN1PromoteSkipsClaudeThinkingAndCutOffTurns(t *testing.T) {
	plain := `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"answer"}]},"metadata":{}}`
	if got := n1PromoteIndex(n1PromoteMsg(t, plain), false); got != 1 {
		t.Fatalf("plain trailing reasoning: got %d, want 1", got)
	}
	for name, raw := range map[string]string{
		"signed":   `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"I'm checking","providerMetadata":{"anthropic":{"signature":"sig"}}}]},"metadata":{}}`,
		"redacted": `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"x","providerMetadata":{"anthropic":{"redactedData":"enc"}}}]},"metadata":{}}`,
		"refusal":  `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"I'm looking"}]},"metadata":{"turnEndReason":"refusal"}}`,
		"error":    `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"I'm looking"}]},"metadata":{"turnEndReason":"error"}}`,
	} {
		if got := n1PromoteIndex(n1PromoteMsg(t, raw), false); got != -1 {
			t.Errorf("%s: got %d, want -1", name, got)
		}
	}
	gemini := `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"answer","providerMetadata":{"google":{"thoughtSignature":"s"}}}]},"metadata":{"turnEndReason":"STOP"}}`
	if got := n1PromoteIndex(n1PromoteMsg(t, gemini), false); got != 0 {
		t.Fatalf("gemini thought: got %d, want 0", got)
	}
}

// Inserting a posted-whole personal side reply (metadata.personal) while the
// main turn is still generating must never steal n1LiveTailIndex from the
// in-flight assistant bubble, nor leak its streaming English reasoning out of
// msgGroupActivity into msgGroupText.
func TestN1LiveTailSkipsPersonalSideReplyWhileGenerating(t *testing.T) {
	u1 := *n1PromoteMsg(t, `{"id":"u1","message":{"id":"u1","role":"user","parts":[{"type":"text","text":"Do the full audit"}]},"metadata":{}}`)
	a1 := *n1PromoteMsg(t, `{"id":"a1","message":{"id":"a1","role":"assistant","parts":[{"type":"step-start"},{"type":"tool-Read","toolCallId":"tc1","state":"output-available"},{"type":"reasoning","text":"Let me inspect the next module carefully...","state":"streaming"}]},"metadata":{}}`)
	u2 := *n1PromoteMsg(t, `{"id":"u2","message":{"id":"u2","role":"user","parts":[{"type":"text","text":"我好困呀"}]},"metadata":{"steering":true,"personalBusy":true}}`)
	aSide := *n1PromoteMsg(t, `{"id":"aside","message":{"id":"aside","role":"assistant","parts":[{"type":"text","text":"先去眯一会儿吧，这边我继续跑着"}]},"metadata":{"personal":{"type":"message"}}}`)

	msgs := []api.Message{u1, a1, u2, aSide}
	if tail := n1LiveTailIndex(msgs, true); tail != 1 {
		t.Fatalf("n1LiveTailIndex while generating = %d (%s), want 1 (a1)", tail, msgs[tail].ID)
	}
	// Once generation ends, the tail settles onto the last visible message.
	if tail := n1LiveTailIndex(msgs, false); tail != 3 {
		t.Fatalf("n1LiveTailIndex after generating = %d (%s), want 3 (aside)", tail, msgs[tail].ID)
	}

	// Verify msgDerive keeps a1's English reasoning folded in msgGroupActivity
	// (never msgGroupText) while aSide sits below it.
	app := &App{}
	tail := n1LiveTailIndex(msgs, true)
	streaming := tail == 1
	d := app.msgDerive(&msgs[1], streaming)
	for idx, g := range d.groups {
		if g.kind == msgGroupText {
			t.Fatalf("a1 group[%d] promoted reasoning to msgGroupText while personal sideReply was appended", idx)
		}
	}
	if len(d.groups) != 1 || d.groups[0].kind != msgGroupActivity {
		t.Fatalf("a1 groups = %+v, want 1 msgGroupActivity", d.groups)
	}

	// When WORK/SAME clears personalBusy and requeues u2 as a steer after
	// posting aSide, u2 must still show as "queued" until a real continuation
	// assistant bubble a2 arrives (or steeringState becomes "delivered").
	u2Steer := *n1PromoteMsg(t, `{"id":"u2","message":{"id":"u2","role":"user","parts":[{"type":"text","text":"顺便查下天气"}]},"metadata":{"steering":true,"steeringState":"queued","personalBusy":false}}`)
	queuedMsgs := []api.Message{u1, a1, u2Steer, aSide}
	if st := n1SteerDeliveryState(queuedMsgs, 2, true); st != "queued" {
		t.Fatalf("n1SteerDeliveryState across personal sideReply = %q, want \"queued\"", st)
	}
	a2 := *n1PromoteMsg(t, `{"id":"a2","message":{"id":"a2","role":"assistant","parts":[{"type":"text","text":"明天晴"}]},"metadata":{}}`)
	deliveredMsgs := []api.Message{u1, a1, u2Steer, aSide, a2}
	if st := n1SteerDeliveryState(deliveredMsgs, 2, true); st != "delivered" {
		t.Fatalf("n1SteerDeliveryState after continuation bubble = %q, want \"delivered\"", st)
	}
}

// Trailing reasoning that is still streaming, cut off by a mid-turn steer
// (metadata.steered), cancelled, or emitted by an ACP provider
// (agent_thought_chunk / ACP thread model) must never promote to answer prose,
// and a late metadata.steered update must invalidate msgDerive's signature.
func TestN1PromoteRejectsStreamingSteeredAndACPThought(t *testing.T) {
	for name, raw := range map[string]string{
		"part-streaming": `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"Thinking in English...","state":"streaming"}]},"metadata":{}}`,
		"steered":        `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"Half-finished thought before steer","state":"done"}]},"metadata":{"steered":true}}`,
		"cancelled":      `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"Cancelled thought","state":"done"}]},"metadata":{"turnEndReason":"cancelled"}}`,
		"acp-part-meta":  `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"ACP agent_thought_chunk","state":"done","providerMetadata":{"acp":{"thought":true}}}]},"metadata":{}}`,
		"agy-model":      `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"AGY thought","state":"done"}]},"metadata":{"model":"agy:gemini-4-neon"}}`,
		"claude-acp":     `{"id":"a","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"Claude Code thought","state":"done"}]},"metadata":{"model":"claude-code-acp:opus"}}`,
	} {
		if got := n1PromoteIndex(n1PromoteMsg(t, raw), false); got != -1 {
			t.Errorf("%s: n1PromoteIndex = %d, want -1", name, got)
		}
	}

	// Custom ACP provider resolved via App's loaded model catalog & thread model.
	app := &App{
		models:  []api.Model{{ProviderID: "custom-agent", ProviderType: "acp", ID: "m1"}},
		threads: []api.Thread{{ID: "th-acp", Model: "custom-agent:m1"}},
	}
	acpThreadMsg := n1PromoteMsg(t, `{"id":"a","threadId":"th-acp","message":{"id":"a","role":"assistant","parts":[{"type":"reasoning","text":"Custom ACP thought","state":"done"}]},"metadata":{}}`)
	if got := app.n1PromoteIndexOf(acpThreadMsg, false); got != -1 {
		t.Fatalf("custom ACP thread message: n1PromoteIndexOf = %d, want -1", got)
	}

	// Late metadata.steered arrival via message_updated must re-derive groups
	// from promoted text back into folded msgGroupActivity (even on reload /
	// streaming == false).
	plainDone := n1PromoteMsg(t, `{"id":"a-late","message":{"id":"a-late","role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"Cut-off thought","state":"done"}]},"metadata":{}}`)
	dBefore := app.msgDerive(plainDone, false)
	if len(dBefore.groups) != 1 || dBefore.groups[0].kind != msgGroupText {
		t.Fatalf("before steered mark: groups = %+v, want promoted msgGroupText", dBefore.groups)
	}
	steeredDone := n1PromoteMsg(t, `{"id":"a-late","message":{"id":"a-late","role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"Cut-off thought","state":"done"}]},"metadata":{"steered":true}}`)
	dAfter := app.msgDerive(steeredDone, false)
	if len(dAfter.groups) != 1 || dAfter.groups[0].kind != msgGroupActivity {
		t.Fatalf("after steered mark: groups = %+v, want folded msgGroupActivity", dAfter.groups)
	}
}
