package turnprep

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/contextimages"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// TestG184ComposeHistoryExclusions: the history Go converts carries an
// image the user took out of the context as the tool's words and a note,
// as convertTurnHistory's withoutExcludedContextImages does; the turn's
// own messages are left as they were.
func TestG184ComposeHistoryExclusions(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_HISTORY_IN_RUNNER": "1",
		"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER": "1", "ALMA_GO_TURN_CONTEXTS": "1", "ALMA_GO_TURN_PROMPT_CACHE": "1"}
	read := historyPart("tool-Read")
	read.Set("state", "output-available")
	out := jsonx.NewObject()
	out.Set("content", "Image: a.png")
	out.Set("image_base64", "iVBORw0KGgoAAAANSUhEUg")
	read.Set("output", out)
	msgs := []any{historyMsg(historyPart("text"), read)}
	q := &Request{Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}, Tail: &nodebridge.TurnSystemTail{},
		Messages: msgs, Tools: []string{"Read"}, GalleryDir: "/d/gallery_cache"}
	vision := false
	compose := func() string {
		c := newComposed("tools", "providerOptionsInGo", "turnContexts", "promptCacheInGo", "turnVisionInput")
		c.P.PromptCacheInGo, c.P.TurnVisionInput = true, &vision
		composeHistory(q, c)
		if !c.Owned["historyInGo"] {
			t.Fatalf("not composed: %q", c.Not["historyInGo"])
		}
		return string(c.P.HistoryInGo)
	}
	if w := compose(); !strings.Contains(w, `"image_base64":"iVBORw0KGgoAAAANSUhEUg"`) {
		t.Fatalf("nothing excluded: %s", w)
	}
	q.ImageExclusions = map[string]bool{"h:25dbf046ba2cd1b5": true}
	w := compose()
	if strings.Contains(w, "image_base64") || !strings.Contains(w, `"output":"Image: a.png\n`+contextimages.RemovedNote+`"`) {
		t.Fatalf("excluded: %s", w)
	}
	if _, ok := read.Val("output").(*jsonx.Object); !ok {
		t.Fatal("the turn's messages changed")
	}
}

func TestComposeHistoryImageLimitAndManualOverrides(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_HISTORY_IN_RUNNER": "1",
		"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER": "1", "ALMA_GO_TURN_CONTEXTS": "1", "ALMA_GO_TURN_PROMPT_CACHE": "1"}
	mkRead := func(name, b64 string) *jsonx.Object {
		p := historyPart("tool-Read")
		p.Set("state", "output-available")
		out := jsonx.NewObject()
		out.Set("content", "Image: "+name)
		out.Set("image_base64", b64)
		p.Set("output", out)
		return p
	}
	b1 := "AAAAAAAAAAAAAAAA111111"
	b2 := "BBBBBBBBBBBBBBBB222222"
	b3 := "CCCCCCCCCCCCCCCC333333"
	msgs := []any{
		historyMsg(mkRead("1.png", b1)),
		historyMsg(mkRead("2.png", b2)),
		historyMsg(mkRead("3.png", b3)),
	}
	q := &Request{
		Native:     &NativeInputs{Getenv: func(k string) string { return env[k] }},
		Tail:       &nodebridge.TurnSystemTail{},
		Messages:   msgs,
		Tools:      []string{"Read"},
		GalleryDir: "/d/gallery_cache",
		ImageLimit: 1,
	}
	vision := false
	compose := func() string {
		c := newComposed("tools", "providerOptionsInGo", "turnContexts", "promptCacheInGo", "turnVisionInput")
		c.P.PromptCacheInGo, c.P.TurnVisionInput = true, &vision
		composeHistory(q, c)
		if !c.Owned["historyInGo"] {
			t.Fatalf("not composed: %q", c.Not["historyInGo"])
		}
		return string(c.P.HistoryInGo)
	}
	// Limit 1: only newest image (b3) stays; b1 and b2 are replaced with RemovedNote.
	w := compose()
	if strings.Contains(w, b1) || strings.Contains(w, b2) || !strings.Contains(w, b3) {
		t.Fatalf("limit 1 mismatch: %s", w)
	}
	// Manual inclusion of b1 brings b1 back alongside b3 while b2 stays auto-excluded.
	imgs := contextimages.List([]contextimages.Message{
		{ID: "m1", Role: "assistant", Parts: msgs[0].(*jsonx.Object).Val("parts").([]any)},
		{ID: "m2", Role: "assistant", Parts: msgs[1].(*jsonx.Object).Val("parts").([]any)},
		{ID: "m3", Role: "assistant", Parts: msgs[2].(*jsonx.Object).Val("parts").([]any)},
	})
	q.ImageInclusions = map[string]bool{imgs[0].Key: true}
	q.ImageExclusions = map[string]bool{imgs[2].Key: true}
	w = compose()
	if !strings.Contains(w, b1) || strings.Contains(w, b2) || strings.Contains(w, b3) {
		t.Fatalf("limit + manual coop mismatch: %s", w)
	}
}
