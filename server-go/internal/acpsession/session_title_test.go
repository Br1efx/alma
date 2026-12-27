package acpsession

import (
	"strings"
	"testing"
)

func TestExtractSessionTitle(t *testing.T) {
	cases := []struct {
		name string
		in   map[string]any
		want string
		ok   bool
	}{
		{"plain", map[string]any{"sessionUpdate": "session_info_update", "title": "Fix ACP titles"}, "Fix ACP titles", true},
		{"quoted", map[string]any{"sessionUpdate": "session_info_update", "title": `  "修复对话标题"  `}, "修复对话标题", true},
		{"cjk quotes", map[string]any{"sessionUpdate": "session_info_update", "title": "「中文标题」"}, "中文标题", true},
		{"inner quotes kept", map[string]any{"sessionUpdate": "session_info_update", "title": `Fix "quoted" bug`}, `Fix "quoted" bug`, true},
		{"wrong kind", map[string]any{"sessionUpdate": "usage_update", "title": "Ignored"}, "", false},
		{"null title", map[string]any{"sessionUpdate": "session_info_update", "title": nil}, "", false},
		{"blank", map[string]any{"sessionUpdate": "session_info_update", "title": "   "}, "", false},
		{"default title", map[string]any{"sessionUpdate": "session_info_update", "title": "New Chat"}, "", false},
		{"too long", map[string]any{"sessionUpdate": "session_info_update", "title": strings.Repeat("a", 101)}, "", false},
	}
	for _, tc := range cases {
		got, ok := ExtractSessionTitle(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestObserveUpdateSessionTitle(t *testing.T) {
	r := newUpdRig(t)
	var got []string
	r.h.OnSessionTitle = func(threadID, title string) {
		got = append(got, threadID+":"+title)
	}
	r.s.AlmaThreadID = r.s.ThreadID
	r.m.sessions[r.s.Key] = r.s

	r.m.observeUpdate(r.s, r.h, jobj(t, `{"sessionId":"s1","update":{"sessionUpdate":"session_info_update","title":"Generated Title"}}`))
	if len(got) != 1 || got[0] != r.s.ThreadID+":Generated Title" {
		t.Fatalf("main session title = %v, want [%s:Generated Title]", got, r.s.ThreadID)
	}

	// A stale/replaced session must not overwrite the thread's title.
	r.m.sessions[r.s.Key] = &Session{}
	r.m.observeUpdate(r.s, r.h, jobj(t, `{"sessionId":"s1","update":{"sessionUpdate":"session_info_update","title":"Stale Title"}}`))
	if len(got) != 1 {
		t.Fatalf("stale session should be ignored, got %v", got)
	}
}
