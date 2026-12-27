package personal

import (
	"strings"
	"testing"
)

// Discord: xsw — a message asking for what the turn in progress already does is SAME.
func TestParseSideReplySame(t *testing.T) {
	r, ok := ParseSideReply("SAME\n在提了")
	if !ok || !r.Same || r.Work || r.Reply != "在提了" {
		t.Fatalf("SAME: %+v %v", r, ok)
	}
	r, ok = ParseSideReply("WORK\n我看下")
	if !ok || r.Same || !r.Work {
		t.Fatalf("WORK: %+v %v", r, ok)
	}
	if sys, _ := SideReplyPrompt("提个 issue。", ""); !strings.Contains(sys, "CHAT, WORK or SAME") {
		t.Fatal("prompt names SAME")
	}
	// Discord: Chicring — stopping or redirecting the turn goes to that turn, not a new run.
	if sys, _ := SideReplyPrompt("停一下", ""); !strings.Contains(sys, "stops what you are doing right now") || !strings.Contains(sys, "third and fourth") {
		t.Fatal("prompt sends corrections and stops to the turn in progress")
	}
	// yetone/alma#424 — small model only sees a recent snippet and has no tools;
	// unverifiable history/status questions must return WORK instead of guessing under CHAT.
	sys, _ := SideReplyPrompt("为啥你没提醒我？", "")
	for _, want := range []string{
		"not the full history",
		"no tools to check records",
		"earlier history, records or status",
		"admit fault without evidence",
		"first line MUST be WORK, never CHAT",
	} {
		if !strings.Contains(sys, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}
