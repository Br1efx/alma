package app

import (
	"slices"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestBdNotifyMutedModes(t *testing.T) {
	cases := []struct {
		mode         string
		needsYou     bool
		batchSettled bool
		wantMuted    bool
	}{
		{bdNotifyAll, false, false, false},
		{bdNotifyAll, true, false, false},
		{bdNotifyBlockedAndBatch, false, false, true},
		{bdNotifyBlockedAndBatch, true, false, false},
		{bdNotifyBlockedAndBatch, false, true, false},
		{bdNotifyOff, false, false, true},
		{bdNotifyOff, true, true, true},
	}
	for _, tc := range cases {
		if got := bdNotifyMuted(tc.mode, tc.needsYou, tc.batchSettled); got != tc.wantMuted {
			t.Errorf("bdNotifyMuted(%q, needsYou=%v, settled=%v) = %v, want %v",
				tc.mode, tc.needsYou, tc.batchSettled, got, tc.wantMuted)
		}
	}
}

func TestBdMutesHerdrUsesPanePoliciesAcrossBoards(t *testing.T) {
	a := &App{}
	st := &bdState{
		host: herdr.LocalHostID,
		boards: []bdBoard{
			{
				ID:   "b_bg",
				Name: "Background Board",
				PanePolicies: map[string]bdPanePolicy{
					"w1:p1": {CardID: "c1", NotifyMode: bdNotifyBlockedAndBatch, BatchSettled: false},
					"w1:p2": {CardID: "c2", NotifyMode: bdNotifyBlockedAndBatch, BatchSettled: true},
					"w1:p3": {CardID: "c3", NotifyMode: bdNotifyOff, BatchSettled: true},
					"w1:p4": {CardID: "c4", NotifyMode: bdNotifyAll, BatchSettled: false},
				},
			},
		},
	}
	a.bd.by = map[string]*bdState{herdr.LocalHostID: st}

	// Unsettled batch under blocked_and_batch: routine done muted, blocked allowed.
	if !a.bdMutesHerdr(herdr.LocalHostID, "w1:p1", false) {
		t.Fatal("expected unsettled routine alert muted")
	}
	if a.bdMutesHerdr(herdr.LocalHostID, "w1:p1", true) {
		t.Fatal("expected needsYou alert allowed under blocked_and_batch")
	}
	// Settled batch under blocked_and_batch: done allowed.
	if a.bdMutesHerdr(herdr.LocalHostID, "w1:p2", false) {
		t.Fatal("expected settled batch alert allowed")
	}
	// notifyMode=off: always muted.
	if !a.bdMutesHerdr(herdr.LocalHostID, "w1:p3", true) {
		t.Fatal("expected notifyMode=off to mute even needsYou")
	}
	// notifyMode=all: never muted.
	if a.bdMutesHerdr(herdr.LocalHostID, "w1:p4", false) {
		t.Fatal("expected notifyMode=all to allow alert")
	}
	// Non-board pane: not muted.
	if a.bdMutesHerdr(herdr.LocalHostID, "w9:p9", false) {
		t.Fatal("expected non-board pane not muted")
	}
}

func TestBdBoardBodyAndCardEditsPolicyFields(t *testing.T) {
	f := &bdForm{
		place:       "alma",
		followMode:  bdFollowBot,
		followBotID: "qa-bot",
		reportMode:  bdReportBatch,
		notifyMode:  bdNotifyBlockedAndBatch,
	}
	createBody := bdBoardBody(f, "Sprint", true, false)
	if createBody["followMode"] != bdFollowBot || createBody["followBotId"] != "qa-bot" ||
		createBody["reportMode"] != bdReportBatch || createBody["notifyMode"] != bdNotifyBlockedAndBatch {
		t.Fatalf("unexpected create body: %#v", createBody)
	}
	if _, hasLegacy := createBody["follow"]; hasLegacy {
		t.Fatalf("expected create body to use decoupled followMode rather than legacy bool follow: %#v", createBody)
	}

	// Clearing back to global default sends empty strings on PATCH.
	f.followMode, f.followBotID, f.reportMode, f.notifyMode = "", "stale", "", ""
	patchBody := bdBoardBody(f, "Sprint", false, false)
	if patchBody["followMode"] != "" || patchBody["followBotId"] != "" || patchBody["reportMode"] != "" || patchBody["notifyMode"] != "" {
		t.Fatalf("expected empty strings when resetting to inherit, got %#v", patchBody)
	}

	// Card edits only send changed policy overrides.
	cd := &bdCard{Title: "Card", FollowMode: "", ReportMode: bdReportBatch, NotifyMode: ""}
	st := &bdState{detForm: bdForm{name: "Card", followMode: bdFollowOff, reportMode: bdReportBatch, notifyMode: bdNotifyOff}}
	edits := st.cardEdits(cd)
	if edits["followMode"] != bdFollowOff || edits["notifyMode"] != bdNotifyOff {
		t.Fatalf("unexpected card edits: %#v", edits)
	}
	if _, ok := edits["reportMode"]; ok {
		t.Fatalf("unchanged reportMode should not be in card edits: %#v", edits)
	}
}

func TestBdGlobalPolicyDefaultsAndResetPaths(t *testing.T) {
	if settingsDefaults[bdDefaultFollowModePath] != bdFollowOff ||
		settingsDefaults[bdDefaultFollowBotIDPath] != "" ||
		settingsDefaults[bdDefaultReportModePath] != bdReportPerCard ||
		settingsDefaults[bdDefaultNotifyModePath] != bdNotifyAll {
		t.Fatalf("unexpected global board policy defaults: %#v", map[string]any{
			"follow": settingsDefaults[bdDefaultFollowModePath],
			"bot":    settingsDefaults[bdDefaultFollowBotIDPath],
			"report": settingsDefaults[bdDefaultReportModePath],
			"notify": settingsDefaults[bdDefaultNotifyModePath],
		})
	}
	gen := settingsResetPaths["general"]
	for _, p := range []string{bdDefaultFollowModePath, bdDefaultFollowBotIDPath, bdDefaultReportModePath, bdDefaultNotifyModePath} {
		if !slices.Contains(gen, p) {
			t.Fatalf("settingsResetPaths[general] missing %q", p)
		}
	}
}
