package board

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

type botFakeHerdr struct {
	*fakeHerdr
	bots map[string]string
}

func (f *botFakeHerdr) BotThread(botID string) string {
	return f.bots[botID]
}

func TestBoardPolicyThreeLayerInheritance(t *testing.T) {
	global := Defaults{
		FollowMode: FollowPersonal,
		ReportMode: ReportBatch,
		NotifyMode: NotifyBlockedAndBatch,
	}
	r := newRig(t, Options{
		Defaults: func() Defaults { return global },
	})
	bh := &botFakeHerdr{fakeHerdr: r.herdr, bots: map[string]string{"qa": "dm-qa", "pm": "dm-pm"}}
	r.svc.o.Host = func() Host { return bh }

	// 1. Board inherits all global defaults.
	bID := r.board("name", "Alpha", "parallel", 0)
	got, err := r.svc.Get(bID)
	if err != nil {
		t.Fatal(err)
	}
	bv, _ := jsonx.AsObject(got.Val("board"))
	ep, _ := jsonx.AsObject(bv.Val("effectivePolicy"))
	eq(t, str(ep, "followMode"), FollowPersonal)
	eq(t, str(ep, "reportMode"), ReportBatch)
	eq(t, str(ep, "notifyMode"), NotifyBlockedAndBatch)
	eq(t, str(ep, "followSource"), SourceGlobal)
	eq(t, str(ep, "reportSource"), SourceGlobal)
	eq(t, str(ep, "notifySource"), SourceGlobal)
	eq(t, bv.Val("follow"), any(true))

	// 2. Board overrides follow to a specific bot, keeps report & notify inherited.
	bv2, err := r.svc.UpdateBoard(bID, in("followMode", "bot", "followBotId", "qa"))
	if err != nil {
		t.Fatal(err)
	}
	ep2, _ := jsonx.AsObject(bv2.Val("effectivePolicy"))
	eq(t, str(ep2, "followMode"), FollowBot)
	eq(t, str(ep2, "followBotId"), "qa")
	eq(t, str(ep2, "followSource"), SourceBoard)
	eq(t, str(ep2, "reportMode"), ReportBatch)
	eq(t, str(ep2, "reportSource"), SourceGlobal)

	// 3. Card overrides reportMode="silent" and notifyMode="off", inherits followMode="bot:qa".
	c1, startErr := r.add(bID, "title", "Silent card", "column", "doing", "reportMode", "silent", "notifyMode", "off")
	if startErr != "" {
		t.Fatal(startErr)
	}
	cep, _ := jsonx.AsObject(c1.Val("effectivePolicy"))
	eq(t, str(cep, "followMode"), FollowBot)
	eq(t, str(cep, "followBotId"), "qa")
	eq(t, str(cep, "followSource"), SourceBoard)
	eq(t, str(cep, "reportMode"), ReportSilent)
	eq(t, str(cep, "reportSource"), SourceCard)
	eq(t, str(cep, "notifyMode"), NotifyOff)
	eq(t, str(cep, "notifySource"), SourceCard)

	// Starting card routes to bot DM thread "dm-qa" and injects Board policy into prompt & followTask.
	start := r.herdr.last()
	eq(t, str(start, "thread_id"), "dm-qa")
	if !strings.Contains(str(start, "text"), "Board policy: follow=bot:qa (board), report=silent (card), notify=off (card).") {
		t.Fatalf("prompt missing policy: %s", str(start, "text"))
	}
	if !strings.Contains(str(start, "followTask"), "follow=bot:qa (board), report=silent (card), notify=off (card)") {
		t.Fatalf("followTask missing policy: %s", str(start, "followTask"))
	}

	// 4. Card explicit followMode="off" disables following even when started from a thread.
	c2, err := r.svc.AddCard(t.Context(), bID, in("title", "No follow", "column", "doing", "followMode", "off"), From{ThreadID: "main-thread"})
	if err != nil {
		t.Fatal(err)
	}
	_ = c2
	start2 := r.herdr.last()
	if start2.Has("thread_id") {
		t.Fatalf("expected explicit followMode=off to suppress thread_id, got %s", str(start2, "thread_id"))
	}

	// 5. Resetting board followMode back to "inherit" restores global default.
	bv3, err := r.svc.UpdateBoard(bID, in("followMode", "inherit"))
	if err != nil {
		t.Fatal(err)
	}
	ep3, _ := jsonx.AsObject(bv3.Val("effectivePolicy"))
	eq(t, str(ep3, "followMode"), FollowPersonal)
	eq(t, str(ep3, "followSource"), SourceGlobal)
}

func TestBoardPolicyValidationAndLegacyFollow(t *testing.T) {
	r := newRig(t, Options{})
	bID := r.board("name", "V", "parallel", 0)

	_, err := r.svc.UpdateBoard(bID, in("followMode", "bot"))
	wantErr(t, err, "followBotId")

	_, err = r.svc.UpdateBoard(bID, in("reportMode", "weekly"))
	wantErr(t, err, "reportMode")

	_, err = r.svc.UpdateBoard(bID, in("notifyMode", "loud"))
	wantErr(t, err, "notifyMode")

	// Legacy follow=true maps to followMode=personal.
	bv, err := r.svc.UpdateBoard(bID, in("follow", true))
	if err != nil {
		t.Fatal(err)
	}
	ep, _ := jsonx.AsObject(bv.Val("effectivePolicy"))
	eq(t, str(ep, "followMode"), FollowPersonal)
	eq(t, str(ep, "followSource"), SourceBoard)

	// Legacy follow=false maps to followMode=off.
	bv, err = r.svc.UpdateBoard(bID, in("follow", false))
	if err != nil {
		t.Fatal(err)
	}
	ep, _ = jsonx.AsObject(bv.Val("effectivePolicy"))
	eq(t, str(ep, "followMode"), FollowOff)
}

func TestBoardPolicyBatchSettledAndPanePolicies(t *testing.T) {
	r := newRig(t, Options{
		Defaults: func() Defaults {
			return Defaults{FollowMode: FollowPersonal, ReportMode: ReportBatch, NotifyMode: NotifyBlockedAndBatch}
		},
	})
	bID := r.board("name", "Batch", "parallel", 2)
	c1, startErr := r.add(bID, "title", "Card 1")
	if startErr != "" {
		t.Fatal(startErr)
	}
	c2, startErr := r.add(bID, "title", "Card 2")
	if startErr != "" {
		t.Fatal(startErr)
	}
	r.svc.Wait()
	c1v, _ := r.svc.Card(str(c1, "id"))
	c2v, _ := r.svc.Card(str(c2, "id"))
	p1 := str(asObj(c1v.Val("chat")), "paneId")
	p2 := str(asObj(c2v.Val("chat")), "paneId")
	if p1 == "" || p2 == "" {
		t.Fatalf("expected both cards started: p1=%q p2=%q", p1, p2)
	}

	// Both running -> not settled.
	pp1, ok := r.svc.PolicyForPane(p1)
	if !ok || pp1.Batch.Settled || pp1.Batch.Doing != 2 {
		t.Fatalf("expected unsettled batch with 2 doing, got %+v ok=%v", pp1, ok)
	}
	if pp1.Policy.NotifyAllowed(false, pp1.Batch.Settled) {
		t.Fatal("routine done should be blocked under blocked_and_batch while batch is in progress")
	}
	if !pp1.Policy.NotifyAllowed(true, pp1.Batch.Settled) {
		t.Fatal("needsYou should be allowed under blocked_and_batch")
	}

	// Move Card 1 to review -> Card 2 still doing -> still not settled.
	r.update(str(c1, "id"), "column", "review")
	pp1, _ = r.svc.PolicyForPane(p1)
	if pp1.Batch.Settled || pp1.Batch.Doing != 1 {
		t.Fatalf("expected 1 doing, got %+v", pp1.Batch)
	}

	// Move Card 2 to review -> 0 doing, 0 todo -> batch settled!
	r.update(str(c2, "id"), "column", "review")
	pp2, _ := r.svc.PolicyForPane(p2)
	if !pp2.Batch.Settled || pp2.Batch.Doing != 0 || pp2.Batch.Review != 2 {
		t.Fatalf("expected settled batch, got %+v", pp2.Batch)
	}
	if !pp2.Policy.NotifyAllowed(false, pp2.Batch.Settled) {
		t.Fatal("settled batch should allow notification under blocked_and_batch")
	}

	// boardView exposes panePolicies for desktop-native hard gate.
	got, _ := r.svc.Get(bID)
	bv, _ := jsonx.AsObject(got.Val("board"))
	pps, _ := jsonx.AsObject(bv.Val("panePolicies"))
	pe2, _ := jsonx.AsObject(pps.Val(p2))
	eq(t, str(pe2, "notifyMode"), NotifyBlockedAndBatch)
	eq(t, pe2.Val("batchSettled"), any(true))

	// Structured follow-up brief reflects settled state.
	brief := FormatFollowPolicyBrief(pp2, false)
	if !strings.Contains(brief, "[Board follow-up policy]") || !strings.Contains(brief, "settled=true") || !strings.Contains(brief, "SETTLED") {
		t.Fatalf("unexpected brief:\n%s", brief)
	}
}

func TestBoardPolicyPersistenceAndRoute(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "boards.json")
	r := newRig(t, Options{
		File: file,
		Defaults: func() Defaults {
			return Defaults{FollowMode: FollowBot, FollowBotID: "ops", ReportMode: ReportBatch, NotifyMode: NotifyBlockedAndBatch}
		},
	})
	bID := r.board("name", "Persist", "parallel", 0, "followMode", "bot", "followBotId", "qa", "reportMode", "silent", "notifyMode", "off")
	c, _ := r.add(bID, "title", "C", "reportMode", "per_card", "notifyMode", "all")

	// Reload from boards.json
	s2 := New(Options{File: file})
	got, err := s2.CardWithBoard(str(c, "id"))
	if err != nil {
		t.Fatal(err)
	}
	bv, _ := jsonx.AsObject(got.Val("board"))
	cv, _ := jsonx.AsObject(got.Val("card"))
	eq(t, str(bv, "followMode"), FollowBot)
	eq(t, str(bv, "followBotId"), "qa")
	eq(t, str(bv, "reportMode"), ReportSilent)
	eq(t, str(bv, "notifyMode"), NotifyOff)
	eq(t, str(cv, "reportMode"), ReportPerCard)
	eq(t, str(cv, "notifyMode"), NotifyAll)

	// GET /api/boards/policy returns global defaults.
	reg := router.New("")
	r.svc.Register(reg, "")
	req := httptest.NewRequest("GET", "/api/boards/policy", bytes.NewReader(nil))
	rt := reg.Lookup(req)
	if rt == nil {
		t.Fatal("missing /api/boards/policy route")
	}
	rec := httptest.NewRecorder()
	if err := rt.Handler(rec, req, nil, false); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"followBotId":"ops"`) || !strings.Contains(rec.Body.String(), `"reportMode":"batch"`) {
		t.Fatalf("unexpected /api/boards/policy response: %d %s", rec.Code, rec.Body.String())
	}

	// Ensure boards.json exists and stays valid JSON.
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
}

func asObj(v any) *jsonx.Object {
	o, _ := jsonx.AsObject(v)
	return o
}
