package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestContextImageLimitDefaultAndReset(t *testing.T) {
	if v, ok := settingsDefaults[contextImageLimitPath]; !ok || v != 0.0 {
		t.Fatalf("settingsDefaults[%q] = %#v (ok=%v), want 0.0", contextImageLimitPath, v, ok)
	}
	if got := contextImageLimitVal(nil); got != 0 {
		t.Fatalf("nil -> %d, want 0", got)
	}
	if got := contextImageLimitVal("unlimited"); got != 0 {
		t.Fatalf("unlimited -> %d, want 0", got)
	}
	if got := contextImageLimitVal(float64(5)); got != 5 {
		t.Fatalf("5.0 -> %d, want 5", got)
	}
}

func TestCVContextImageLimitOverrideAndInherit(t *testing.T) {
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/threads/t1/context-images":
			lastBody = nil
			_ = json.NewDecoder(r.Body).Decode(&lastBody)
			var threadLim *int
			eff := 3
			src := "bot"
			if v, ok := lastBody["limit"].(float64); ok {
				n := int(v)
				threadLim = &n
				eff = n
				src = "thread"
			}
			botLim := 3
			_ = json.NewEncoder(w).Encode(api.ContextImages{
				Images: []api.ContextImage{
					{Key: "img-1", Excluded: eff > 0 && eff < 2, ExcludedBy: "limit"},
					{Key: "img-2", Excluded: false},
				},
				Limit: &api.ContextImageLimit{
					Effective: eff,
					Source:    src,
					Thread:    threadLim,
					Bot:       &botLim,
					BotID:     "b1",
					BotName:   "Designer",
					Global:    5,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/threads/t1/context-usage":
			_ = json.NewEncoder(w).Encode(api.ContextUsage{UsagePercent: 30, TotalTokens: 60000, ContextWindow: 200000})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	updates := make(chan func(), 16)
	botLim := 3
	a := &App{
		ctx:          context.Background(),
		client:       api.NewClient(srv.URL),
		post:         func(fn func()) { updates <- fn },
		current:      "t1",
		defaultModel: "openai:gpt-5",
		ctxUsage:     map[string]*api.ContextUsage{"t1": {UsagePercent: 40, TotalTokens: 80000, ContextWindow: 200000}},
	}
	a.cv.imgsThread = "t1"
	a.cv.imgs = &api.ContextImages{
		Images: []api.ContextImage{
			{Key: "img-1", Excluded: false},
			{Key: "img-2", Excluded: false},
		},
		Limit: &api.ContextImageLimit{
			Effective: 3,
			Source:    "bot",
			Bot:       &botLim,
			BotID:     "b1",
			BotName:   "Designer",
			Global:    5,
		},
	}

	// Override thread to 1.
	lim1 := 1
	a.cvImgsSetLimit(&lim1)
	if a.cv.imgs.Limit.Thread == nil || *a.cv.imgs.Limit.Thread != 1 || !a.cv.imgs.Images[0].Excluded {
		t.Fatalf("expected optimistic limit=1 to auto-exclude img-1: %+v", a.cv.imgs)
	}
	drain := func(cond func() bool) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for !cond() {
			select {
			case fn := <-updates:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for update")
			}
		}
	}
	drain(func() bool { return lastBody != nil && a.ctxUsage["t1"].TotalTokens == 60000 })
	if lastBody["limit"] != float64(1) {
		t.Fatalf("expected PUT limit=1, got %#v", lastBody)
	}

	// Reset thread override back to inherit (nil).
	lastBody = nil
	a.cvImgsSetLimit(nil)
	if a.cv.imgs.Limit.Thread != nil || a.cv.imgs.Limit.Source != "bot" || a.cv.imgs.Limit.Effective != 3 {
		t.Fatalf("expected optimistic inherit bot(3), got %+v", a.cv.imgs.Limit)
	}
	drain(func() bool { return lastBody != nil && a.cv.imgs.Limit.Thread == nil && !a.cv.imgs.Images[0].Excluded })
	if v, exists := lastBody["limit"]; !exists || v != nil {
		t.Fatalf("expected PUT limit=null, got %#v", lastBody)
	}
}

func TestCVGaugeImageLimitRowFitsCard(t *testing.T) {
	a := New()
	a.current = "t1"
	a.cv.gaugeOpen = true
	a.cv.imgsThread = "t1"
	botLim := 3
	a.cv.imgs = &api.ContextImages{
		Images: []api.ContextImage{
			{Key: "img-1", Excluded: true, ExcludedBy: "limit"},
			{Key: "img-2"},
		},
		Limit: &api.ContextImageLimit{
			Effective: 3,
			Source:    "bot",
			Bot:       &botLim,
			BotID:     "b1",
			BotName:   "Designer",
			Global:    0,
		},
	}
	const pad = 11.375
	tt := ui.NewTester(func(c *ui.Context) {
		p := a.palette(c)
		ui.Column(c).Width(cvGaugeW).FillHeight().Background(p.Popover).Children(func() {
			a.cvGaugeImages(c, p)
		})
	}, cvGaugeW, 240)
	for range 5 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	for _, label := range []string{"Default (3)", "1", "3", "5", "7", "Unlimited"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing chip %q", label)
		}
		if r.X+r.W > cvGaugeW-pad+1 {
			t.Fatalf("chip %q overflows popover: right=%.1f max=%.1f", label, r.X+r.W, cvGaugeW-pad)
		}
	}
}

func TestBotProfileContextImageLimitEdit(t *testing.T) {
	lim5 := 5
	b := &api.BotProfile{ID: "b1", Name: "Designer", ContextImageLimit: &lim5}
	ed := botEditOf(b)
	if ed.ctxImgLimit != "5" {
		t.Fatalf("botEditOf ctxImgLimit = %q, want 5", ed.ctxImgLimit)
	}
	lim0 := 0
	b0 := &api.BotProfile{ID: "b2", Name: "Vision", ContextImageLimit: &lim0}
	if got := botEditOf(b0).ctxImgLimit; got != "0" {
		t.Fatalf("botEditOf unlimited = %q, want 0", got)
	}
	bNil := &api.BotProfile{ID: "b3", Name: "Default"}
	if got := botEditOf(bNil).ctxImgLimit; got != "" {
		t.Fatalf("botEditOf inherit = %q, want empty", got)
	}
}
