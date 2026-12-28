package app

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Regression test for #1022: after saving provider/model/image-output changes
// in Providers within the same Settings window, returning to Image Generation
// must refetch both image models and providers (and clear stale entries when
// models are later disabled).
func TestImageGenRefreshesAfterProviderChangesInSameWindow(t *testing.T) {
	var (
		mu    sync.Mutex
		img   = api.ImageModels{Models: []api.ImageModel{}}
		provs = []api.ProvConfig{}
	)
	a, ch := newUnloadedSettingsApp(t, "imageGen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/settings":
			_, _ = w.Write([]byte(`{}`))
		case "/api/image/models":
			mu.Lock()
			resp := img
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/providers":
			mu.Lock()
			resp := provs
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	a.settingsTree = map[string]any{}

	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		st, _ := a.sw.pages["imageGen"].(*igState)
		return st != nil && st.asked && !st.loading && st.data != nil
	})

	st := pageState[igState](&a.sw, "imageGen")
	if len(st.data.Models) != 0 || len(igAddOptions(st.provs, st.data.Models)) != 0 {
		t.Fatalf("initial state not empty: models=%+v provs=%+v", st.data.Models, st.provs)
	}
	noProvText := i18n.T("settings.imageGen.noProvider", "")
	if noProvText != "" && !tt.HasText(noProvText) {
		t.Fatalf("expected initial empty-state alert %q; texts=%v", noProvText, tt.Texts())
	}

	// Switch to Providers in the same Settings window, add/enable a custom
	// provider with one image-output model and one chat model, and notify.
	a.sw.tab = "providers"
	tt.Frame()

	best := "draw-1"
	mu.Lock()
	img = api.ImageModels{
		Models: []api.ImageModel{{Value: "c1:draw-1", Label: "draw-1 · Custom", Provider: "c1"}},
		Best:   &best,
	}
	provs = []api.ProvConfig{
		{ID: "c1", Name: "Custom", Type: "custom", Enabled: true, Models: []string{"draw-1", "chat-1"}},
	}
	mu.Unlock()
	a.provModelsChanged()

	// Return to Image Generation in the same Settings window.
	a.sw.tab = "imageGen"
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return st.asked && !st.loading && st.data != nil && len(st.data.Models) == 1
	})

	if st.data.Models[0].Value != "c1:draw-1" {
		t.Fatalf("models after enable = %+v, want c1:draw-1", st.data.Models)
	}
	if !tt.HasText("Auto · draw-1") {
		t.Fatalf("expected updated model picker text %q; texts=%v", "Auto · draw-1", tt.Texts())
	}
	if noProvText != "" && tt.HasText(noProvText) {
		t.Fatalf("stale empty-state alert %q still shown; texts=%v", noProvText, tt.Texts())
	}
	addOpts := igAddOptions(st.provs, st.data.Models)
	if len(addOpts) != 1 || addOpts[0].value != "c1:chat-1" {
		t.Fatalf("add options after enable = %+v, want [c1:chat-1]", addOpts)
	}

	// Disabling the model in Providers removes the stale entry on return.
	a.sw.tab = "providers"
	tt.Frame()

	mu.Lock()
	img = api.ImageModels{Models: []api.ImageModel{}}
	provs = []api.ProvConfig{
		{ID: "c1", Name: "Custom", Type: "custom", Enabled: true, Models: []string{}},
	}
	mu.Unlock()
	a.provModelsChanged()

	a.sw.tab = "imageGen"
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return st.asked && !st.loading && st.data != nil && len(st.data.Models) == 0 && len(st.provs) == 1 && len(st.provs[0].Models) == 0
	})
	if opts := igAddOptions(st.provs, st.data.Models); len(opts) != 0 {
		t.Fatalf("stale add options remain after disable: %+v", opts)
	}
	if noProvText != "" && !tt.HasText(noProvText) {
		t.Fatalf("expected empty-state alert %q after disable; texts=%v", noProvText, tt.Texts())
	}
}

// An in-flight fetch started before a provider save must not overwrite the
// newer fetch started after invalidation.
func TestImageGenIgnoresStaleInFlightFetchAfterInvalidation(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32

	a, ch := newUnloadedSettingsApp(t, "imageGen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/image/models":
			n := calls.Add(1)
			if n == 1 {
				close(firstStarted)
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return
				}
				_ = json.NewEncoder(w).Encode(api.ImageModels{Models: []api.ImageModel{}})
				return
			}
			_ = json.NewEncoder(w).Encode(api.ImageModels{
				Models: []api.ImageModel{{Value: "c1:draw-1", Label: "draw-1 · Custom", Provider: "c1"}},
			})
		case "/api/providers":
			_, _ = w.Write([]byte(`[]`))
		case "/api/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	t.Cleanup(func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	})
	a.settingsTree = map[string]any{}

	tt := ui.NewTester(a.SettingsView, 980, 740)
	tt.Frame()
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("initial fetch did not start")
	}

	// Provider changes arrive while the first fetch is still in flight.
	a.provModelsChanged()
	st := pageState[igState](&a.sw, "imageGen")
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return st.asked && !st.loading && st.data != nil && len(st.data.Models) == 1
	})

	// Now let the stale first fetch finish and drain its UI update.
	close(releaseFirst)
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		drainSettingsUpdates(ch)
		time.Sleep(5 * time.Millisecond)
	}
	if st.data == nil || len(st.data.Models) != 1 || st.data.Models[0].Value != "c1:draw-1" {
		t.Fatalf("stale fetch overwrote newer data: %+v", st.data)
	}
}

// External provider updates delivered over /ws/providers also invalidate the
// Image Generation cache.
func TestImageGenRefreshesOnProvidersSocketSync(t *testing.T) {
	var (
		mu  sync.Mutex
		img = api.ImageModels{Models: []api.ImageModel{}}
	)
	a, ch := newUnloadedSettingsApp(t, "imageGen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/image/models":
			mu.Lock()
			resp := img
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/providers":
			_, _ = w.Write([]byte(`[]`))
		case "/api/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	a.settingsTree = map[string]any{}

	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		st, _ := a.sw.pages["imageGen"].(*igState)
		return st != nil && st.asked && !st.loading && st.data != nil
	})

	mu.Lock()
	img = api.ImageModels{
		Models: []api.ImageModel{{Value: "p1:img-1", Label: "img-1 · P1", Provider: "p1"}},
	}
	mu.Unlock()
	a.syncProvidersChanged(a.client)

	st := pageState[igState](&a.sw, "imageGen")
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return st.asked && !st.loading && st.data != nil && len(st.data.Models) == 1
	})
	if st.data.Models[0].Value != "p1:img-1" {
		t.Fatalf("models after ws sync = %+v, want p1:img-1", st.data.Models)
	}
}

// igAdd should reload image models once rather than letting provModelsChanged
// immediately invalidate the reload it just started.
func TestImageGenAddDoesNotDoubleFetch(t *testing.T) {
	var (
		mu      sync.Mutex
		added   bool
		fetches atomic.Int32
	)
	a, ch := newUnloadedSettingsApp(t, "imageGen", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/image/models":
			fetches.Add(1)
			mu.Lock()
			isAdded := added
			mu.Unlock()
			var models []api.ImageModel
			if isAdded {
				models = []api.ImageModel{{Value: "p1:m1", Label: "m1 · P1", Provider: "p1"}}
			}
			_ = json.NewEncoder(w).Encode(api.ImageModels{Models: models})
		case "/api/providers":
			_ = json.NewEncoder(w).Encode([]api.ProvConfig{
				{ID: "p1", Name: "P1", Type: "custom", Enabled: true, Models: []string{"m1"}},
			})
		case "/api/providers/p1/models":
			mu.Lock()
			added = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"p1"}`))
		case "/api/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	})
	a.settingsTree = map[string]any{}

	tt := ui.NewTester(a.SettingsView, 980, 740)
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		st, _ := a.sw.pages["imageGen"].(*igState)
		return st != nil && st.asked && !st.loading && len(st.provs) == 1
	})

	st := pageState[igState](&a.sw, "imageGen")
	a.igAdd(st, "p1:m1")
	pumpSettingsFrames(t, tt, ch, 3*time.Second, func() bool {
		return !st.adding && st.asked && !st.loading && st.data != nil && len(st.data.Models) == 1
	})
	// Extra frames must not trigger a third fetch.
	tt.Frame()
	tt.Frame()
	drainSettingsUpdates(ch)
	if got := fetches.Load(); got != 2 {
		t.Fatalf("GET /api/image/models calls = %d, want 2", got)
	}
}
