package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A board card offers the Herdr coding agents installed where it runs (Discord: jym);
// unknown or none of them lists all of them, and the one chosen stays.
func TestBdBoardKinds(t *testing.T) {
	kinds := func(installed []herdr.AgentKind, cur string) []string {
		var out []string
		for _, k := range bdBoardKinds(installed, cur) {
			out = append(out, string(k.Kind))
		}
		return out
	}
	eq := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}
	all := []string{"claude", "codex", "pi", "omp", "amp", "opencode", "devin", "hermes", "agy", "grok", "codebuddy"}
	eq(kinds(nil, ""), all...)
	eq(kinds([]herdr.AgentKind{}, ""), all...)
	eq(kinds([]herdr.AgentKind{"unknown"}, ""), all...)
	eq(kinds([]herdr.AgentKind{"amp"}, ""), "amp")
	eq(kinds([]herdr.AgentKind{"codex", "amp", "opencode"}, ""), "codex", "amp", "opencode")
	eq(kinds([]herdr.AgentKind{"codex"}, "claude"), "claude", "codex")
	eq(kinds([]herdr.AgentKind{"codex"}, "hermes"), "codex", "hermes")
	eq(kinds([]herdr.AgentKind{"claude", "agy", "grok"}, ""), "claude", "agy", "grok")
}
