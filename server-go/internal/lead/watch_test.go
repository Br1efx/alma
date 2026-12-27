package lead

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBusyLeadNeverDropsOwedReport(t *testing.T) {
	t.Run("explicit busy over 10 minutes keeps Owed and never enters failed backoff", func(t *testing.T) {
		r := leadWithDoneChild(t)
		r.f.setLead(true, nil)
		for range 20 {
			r.svc.Sweep(r.ctx)
			r.now.Add(60_000)
		}
		if n := len(r.f.turns()); n != 0 {
			t.Fatalf("told a busy lead %d times", n)
		}
		r.svc.lock()
		l := r.svc.leads["alma:lead1"]
		owed := l != nil && len(l.Children) == 1 && l.Children[0].Owed
		failed := r.svc.failed["alma:lead1"]
		pend := r.svc.pending["alma:lead1"]
		r.svc.mu.Unlock()
		if !owed || pend == nil {
			t.Fatalf("busy lead lost owed/pending report: owed=%v pend=%v", owed, pend)
		}
		if failed != nil {
			t.Fatalf("busy lead recorded in failed backoff: %+v", failed)
		}

		r.f.setLead(false, nil)
		r.svc.Sweep(r.ctx)
		if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "All in.") {
			t.Fatalf("report not delivered after busy lead freed: %+v", ts)
		}
		r.svc.lock()
		owedAfter := r.svc.leads["alma:lead1"].Children[0].Owed
		r.svc.mu.Unlock()
		if owedAfter {
			t.Fatal("Owed still set after report delivered")
		}
	})

	t.Run("transient error while lead thread is running counts as busy, not gaveUp", func(t *testing.T) {
		r := leadWithDoneChild(t)
		r.f.setThread("lead1", "running", strp("working"))
		r.f.setLead(false, errors.New("busy race"))
		for range 20 {
			r.svc.Sweep(r.ctx)
			r.now.Add(60_000)
		}
		if n := len(r.f.turns()); n != 0 {
			t.Fatalf("unexpected turns while running: %d", n)
		}
		r.svc.lock()
		failed := r.svc.failed["alma:lead1"]
		owed := r.svc.leads["alma:lead1"].Children[0].Owed
		r.svc.mu.Unlock()
		if failed != nil {
			t.Fatalf("running lead entered failed backoff: %+v", failed)
		}
		if !owed {
			t.Fatal("Owed was dropped while lead thread was still running")
		}

		r.f.setThread("lead1", "done", strp("finished"))
		r.f.setLead(false, nil)
		r.svc.Sweep(r.ctx)
		if ts := r.f.turns(); len(ts) != 1 || !strings.Contains(ts[0].text, "All in.") {
			t.Fatalf("report lost after running lead became idle: %+v", ts)
		}
	})
}

func TestLeadImmediateWakeOnTurnEnd(t *testing.T) {
	for _, evType := range []string{"generation_completed", "generation_stopped", "generation_error"} {
		t.Run(evType, func(t *testing.T) {
			r := leadWithDoneChild(t)
			r.f.setLead(true, nil)
			r.svc.Sweep(r.ctx)
			if n := len(r.f.turns()); n != 0 {
				t.Fatalf("told a busy lead: %d", n)
			}

			// Even if a stale failure backoff existed within failRetryMs, the
			// lead finishing a turn proves it is idle and must deliver now.
			r.svc.lock()
			r.svc.failed["alma:lead1"] = &failRec{since: r.svc.now(), last: r.svc.now()}
			r.svc.mu.Unlock()

			r.f.setLead(false, nil)
			r.svc.ObserveThreadEvent([]byte(`{"type":"` + evType + `","data":{"threadId":"lead1"}}`))

			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				if ts := r.f.turns(); len(ts) == 1 {
					if !strings.Contains(ts[0].text, "All in.") {
						t.Fatalf("unexpected report text: %q", ts[0].text)
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			t.Fatalf("pending report was not delivered immediately on %s (turns=%+v)", evType, r.f.turns())
		})
	}
}
