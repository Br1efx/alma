package turns

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type sentBroadcast struct {
	typ  string
	data string
}

type recThreads struct {
	mu   sync.Mutex
	sent []sentBroadcast
}

func (f *recThreads) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	var b []byte
	switch d := data.(type) {
	case json.RawMessage:
		b = d
	case []byte:
		b = d
	default:
		b = jsonx.Marshal(d)
	}
	f.mu.Lock()
	f.sent = append(f.sent, sentBroadcast{typ, string(b)})
	f.mu.Unlock()
	return nil
}

func (f *recThreads) Fence(context.Context) error { return nil }

func (f *recThreads) types() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.sent {
		out = append(out, s.typ)
	}
	return strings.Join(out, ",")
}

type recRearview struct{ calls []string }

func (r *recRearview) Begin(key, root, threadID string) {
	r.calls = append(r.calls, "begin "+key+" "+root+" "+threadID)
}
func (r *recRearview) Visit(key, waypoint, mark string) {
	r.calls = append(r.calls, "visit "+key+" "+waypoint+" "+mark)
}
func (r *recRearview) End(key, mark string) { r.calls = append(r.calls, "end "+key+" "+mark) }

type notified struct{ thread, msg, overview string }

// localFinishTurn is a Node-less turn whose finish is Go's: every call Node
// would answer fails the test (noNodeBridge).
func localFinishTurn(t *testing.T) (*turn, *recThreads, *recRearview, *[]notified, *sql.DB) {
	t.Helper()
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY, message TEXT);`)
	tr := nodeLessTurn(t, db, t.TempDir())
	th := &recThreads{}
	rv := &recRearview{}
	var notes []notified
	tr.r.Threads = th
	tr.r.Rearview = rv
	tr.r.ReplyNotify = func(threadID, messageID, overview string) {
		notes = append(notes, notified{threadID, messageID, overview})
	}
	tr.r.FinishFacts = func(context.Context, *nodebridge.TurnPrepareResponse) *FinishFacts {
		return &FinishFacts{Window: 100000}
	}
	tr.p.ProviderID = "p"
	tr.p.ModelID = "m"
	return tr, th, rv, &notes, db
}

func TestLocalFinishKillSwitch(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	if !tr.localFinish() || !tr.endStateByGo() {
		t.Fatal("on by default for a Node-less turn")
	}
	for _, k := range []string{"ALMA_NODE_GEN_LOCAL_FINISH", "ALMA_NODE_GEN_LOCAL_BRIDGE"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "1")
			if tr.localFinish() {
				t.Fatal("off")
			}
			if _, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{}); !errors.Is(err, ErrNodeLess) {
				t.Fatal(err)
			}
		})
	}
	tr.p.NodeLess = false
	if tr.localFinish() {
		t.Fatal("a turn Node holds")
	}
}

func usageJSON(in float64) json.RawMessage {
	return json.RawMessage(`{"inputTokens":` + jsonx.FormatNumber(in) + `,"outputTokens":100,"totalTokens":` + jsonx.FormatNumber(in+100) +
		`,"outputTokenDetails":{},"inputTokenDetails":{"cacheReadTokens":0}}`)
}

func TestLocalFinishSuccess(t *testing.T) {
	tr, th, rv, notes, _ := localFinishTurn(t)
	ctx := context.Background()
	tr.beginLocalRearview()
	overview := "Did the thing"
	reason := "stop"
	o := &nodebridge.TurnOutcome{MessageStorageID: "th--a", TotalUsage: usageJSON(5000), AlmaNotificationOverview: &overview,
		TurnEndReason: &reason, AllSteps: json.RawMessage(`[{"finishReason":"stop"}]`), AfterTurnByGo: []string{"memory", "skill"}}
	envLocale(t)
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	os.Unsetenv("LC_ALL")
	os.Unsetenv("LC_MESSAGES")
	t.Setenv("LANG", "en_US.UTF-8")
	tr.r.HostZone = func() string { return "Asia/Shanghai" }
	resp, err := (localBridge{tr}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Outcome: o,
		Rearview: []nodebridge.RearviewVisit{{Tool: "mcp__x__y", Mark: rearviewOK}, {Tool: "Bash", Mark: "?"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.EndState != "local:tu" || resp.Aborted || len(resp.GenerationError) > 0 {
		t.Fatalf("%+v", resp)
	}
	if resp.ContextUsage == nil || !strings.Contains(string(resp.ContextUsage.Update), `"totalTokens":5100`) ||
		!strings.Contains(string(resp.ContextUsage.Update), `"usagePercent":5.1`) {
		t.Fatalf("usage %+v", resp.ContextUsage)
	}
	at := resp.AfterTurn
	if at == nil || at.MessageID != "th--a" || strings.Join(at.Steps, ",") != "memory,skill" || at.HostZone != "Asia/Shanghai" ||
		strings.Join(at.TimeSamples, "|") != "4:05:06 AM|3:04:05 PM" {
		t.Fatalf("after turn %+v", at)
	}
	if len(*notes) != 1 || (*notes)[0] != (notified{"th", "th--a", overview}) {
		t.Fatalf("notify %+v", *notes)
	}
	if got := strings.Join(rv.calls, ";"); !strings.HasPrefix(got, "begin turn:th turn th;") || !strings.HasSuffix(got, ";end turn:th "+rearviewOK) ||
		strings.Contains(got, "provider") {
		t.Fatal(got)
	}
	if th.types() != "" {
		t.Fatal("nothing broadcast before the end state:", th.types())
	}
	// The end state: Go writes, Go settles.
	out, err := tr.turnEndState(ctx, nodebridge.TurnEndStateRequest{ID: resp.EndState, Written: true, Settle: &nodebridge.TurnSettle{}})
	if err != nil || out.Settled != "go" || out.FollowUpModel != "" {
		t.Fatal(out, err)
	}
}

func TestLocalFinishProviderMark(t *testing.T) {
	for _, c := range []struct {
		reason *string
		steps  string
		want   string
	}{
		{nil, `[]`, "visit turn:th provider ?;end turn:th ?"},
		{strPtr("error"), `[{"finishReason":"error"}]`, "visit turn:th provider !;end turn:th !"},
		{strPtr("stop"), `[{"finishReason":"stop"}]`, "end turn:th " + rearviewOK},
	} {
		tr, _, rv, _, _ := localFinishTurn(t)
		tr.localProviderMark(&nodebridge.TurnOutcome{TurnEndReason: c.reason, AllSteps: json.RawMessage(c.steps)})
		if got := strings.Join(rv.calls, ";"); got != c.want {
			t.Fatalf("got %q want %q", got, c.want)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestLocalFinishHeartbeatQuiet(t *testing.T) {
	tr, _, _, notes, db := localFinishTurn(t)
	tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Source: "heartbeat", HasSource: true}
	if _, err := db.Exec(`INSERT INTO chat_messages (id, message) VALUES ('th--a', ?)`,
		`{"parts":[{"type":"reasoning","text":"x"},{"type":"text","text":"  all good.\n\nheartbeat_ok "}]}`); err != nil {
		t.Fatal(err)
	}
	resp, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: &nodebridge.TurnOutcome{MessageStorageID: "th--a", TotalUsage: usageJSON(2000)}})
	if err != nil || resp.EndState == "" {
		t.Fatal(resp, err)
	}
	if len(*notes) != 0 {
		t.Fatal("a heartbeat all-clear buzzes nobody")
	}
	// Not an all-clear: the reply is shown.
	if _, err := db.Exec(`UPDATE chat_messages SET message = ? WHERE id = 'th--a'`, `{"parts":[{"type":"text","text":"The build broke"}]}`); err != nil {
		t.Fatal(err)
	}
	if _, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: &nodebridge.TurnOutcome{MessageStorageID: "th--a", TotalUsage: usageJSON(2000)}}); err != nil {
		t.Fatal(err)
	}
	if len(*notes) != 1 {
		t.Fatal(*notes)
	}
}

func TestIsHeartbeatOKText(t *testing.T) {
	for s, want := range map[string]bool{
		"HEARTBEAT_OK":                true,
		"  heartbeat_ok all quiet":    true,
		"nothing new\n\nHEARTBEAT_OK": true,
		"Heartbeat_Ok \t":             true,
		"the HEARTBEAT_OK is here":    false,
		"":                            false,
		"HEARTBEAT":                   false,
		"heartbeat_Kok":               false, // the Kelvin sign: /i without u folds within ASCII
	} {
		if got := isHeartbeatOKText(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

// envLocale reads the locale from the environment on every OS (Windows'
// ICU reads the user's locale).
func envLocale(t *testing.T) {
	prev := icuDefaultLocale
	icuDefaultLocale = envICULocale
	t.Cleanup(func() { icuDefaultLocale = prev })
}

func TestNodeTimeSamples(t *testing.T) {
	envLocale(t)
	// "-": unset; "": set to "" (ICU takes it, as it takes C).
	for _, c := range []struct{ all, msgs, lang, want string }{
		{"-", "-", "-", "4:05:06 AM|3:04:05 PM"},
		{"-", "-", "en_US.UTF-8", "4:05:06 AM|3:04:05 PM"},
		{"C", "-", "-", "4:05:06 AM|3:04:05 PM"},
		{"C", "-", "zh_CN.UTF-8", ""},
		{"", "-", "zh_CN.UTF-8", ""},
		{"-", "", "zh_CN.UTF-8", ""},
		{"-", "zh_CN.UTF-8", "en_US.UTF-8", "04:05:06|15:04:05"},
		{"-", "-", "de_DE.UTF-8", "04:05:06|15:04:05"},
		{"-", "-", "ja_JP.UTF-8", "4:05:06|15:04:05"},
		{"-", "-", "en_SG.UTF-8", "4:05:06 am|3:04:05 pm"},
		{"-", "-", "en-SG", "4:05:06 am|3:04:05 pm"},
		{"-", "-", "en_CA.UTF-8@x", "4:05:06 a.m.|3:04:05 p.m."},
		{"-", "-", "zh_TW.UTF-8", "上午4:05:06|下午3:04:05"},
		{"-", "-", "ko_KR.UTF-8", "오전 4:05:06|오후 3:04:05"},
		{"-", "-", "id_ID.UTF-8", "04.05.06|15.04.05"},
		{"-", "-", "ar_SA.UTF-8", ""},
	} {
		for k, v := range map[string]string{"LC_ALL": c.all, "LC_MESSAGES": c.msgs, "LANG": c.lang} {
			t.Setenv(k, v)
			if v == "-" {
				os.Unsetenv(k)
			}
		}
		if got := strings.Join(nodeTimeSamples(), "|"); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestLocalErrorEnd(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	ctx := context.Background()
	tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: "p:m", Source: "cron", HasSource: true, CronRunID: "r1", HasCronRunID: true}
	resp, err := (localBridge{tr}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Error: &nodebridge.TurnError{Name: "Error", Message: "boom"}})
	if err != nil || resp.EndState != "local:tu" {
		t.Fatal(resp, err)
	}
	v, _ := jsonx.Parse(resp.GenerationError)
	g, _ := jsonx.AsObject(v)
	if g == nil || g.Val("threadId") != "th" || g.Val("source") != "cron" || g.Val("cronRunId") != "r1" || g.Val("model") != "p:m" ||
		g.Val("providerId") != "p" || g.Val("error") != "boom" || g.Val("details") == nil {
		t.Fatal(string(resp.GenerationError))
	}
	if _, has := g.Get("cronAttemptId"); has {
		t.Fatal("absent ids stay absent")
	}
	resp, _ = (localBridge{tr}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Error: &nodebridge.TurnError{Name: "AbortError", Message: "aborted"}})
	if resp.EndState == "" || len(resp.GenerationError) > 0 {
		t.Fatal("an AbortError ends quietly", resp)
	}
	// Another generation holds the thread: nothing over it.
	tr.r.GenEntry = func(string) (string, string, bool) { return genreg.OwnerGo, "other", true }
	resp, _ = (localBridge{tr}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Error: &nodebridge.TurnError{Name: "Error", Message: "boom"}})
	if resp.EndState != "" || len(resp.GenerationError) > 0 {
		t.Fatal("taken over", resp)
	}
}

func TestLocalFinishAborted(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	tr.abort()
	resp, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{})
	if err != nil || !resp.Aborted || resp.EndState != "" {
		t.Fatal("a stop's path ends it", resp, err)
	}
	tr2, _, _, _, _ := localFinishTurn(t)
	if err := (localBridge{tr2}).TurnAbort(context.Background(), nodebridge.TurnAbortRequest{Reason: "max_generation_time"}); err != nil {
		t.Fatal(err)
	}
	tr2.abort()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	resp, err = (localBridge{tr2}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{})
	if err != nil || resp.Aborted || resp.EndState != "local:tu" {
		t.Fatal("the watchdog's end is written here", resp, err)
	}
	if out := buf.String(); !strings.Contains(out, "Generation was aborted for thread: th, skipping post-processing") || strings.Contains(out, "gap:") {
		t.Fatal(out)
	}
}

func TestLocalEndStateFollowUp(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	var dropped []string
	tr.r.SteerDrop = func(id string) { dropped = append(dropped, id) }
	out, err := tr.turnEndState(context.Background(), nodebridge.TurnEndStateRequest{ID: "local:tu", Written: true,
		Settle: &nodebridge.TurnSettle{Steers: []string{"s1"}, FollowUp: true}})
	if err != nil || out.Settled != "go" || out.FollowUpModel != "p:m" || strings.Join(dropped, ",") != "th" {
		t.Fatal(out, err, dropped)
	}
	out, _ = tr.turnEndState(context.Background(), nodebridge.TurnEndStateRequest{ID: "local:tu", Written: true})
	if out.Settled != "node" {
		t.Fatal("no settle: Go releases its claim", out)
	}
}

func TestLocalFinishGenDelete(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	tr.r.EndGen = func(string, string) bool { return true }
	if !tr.genDeleteByGo() {
		t.Fatal("a Node-less turn's generation is Go's to delete")
	}
}

// TestLocalFinishLiveCompaction: a successful Node-less turn with a
// live-only compaction writes it (threadshttp.PersistLiveCompaction) with
// the finish state's history ids and the turn's start; a pre-send
// compaction's survivors replace them; a steered turn hands its earlier
// bubbles over too; no start time writes nothing.
func TestLocalFinishLiveCompaction(t *testing.T) {
	live := json.RawMessage(`{"summary":"S","originalTokens":9000,"compactedTokens":1000,"compactedCount":2,"anchorToolCallId":"c1","keepFromStep":1}`)
	run := func(set func(tr *turn)) []LiveCompactionWrite {
		tr, _, _, _, _ := localFinishTurn(t)
		tr.p.ThreadID = "th"
		tr.p.TurnStartedAtMs = 1767225600000
		tr.p.UIMessagesForCompaction = json.RawMessage(`[{"id":"u1","role":"user"},{"id":"a1","role":"assistant"}]`)
		var got []LiveCompactionWrite
		tr.r.PersistLiveCompaction = func(_ context.Context, w LiveCompactionWrite) bool {
			got = append(got, w)
			return true
		}
		if set != nil {
			set(tr)
		}
		o := &nodebridge.TurnOutcome{MessageStorageID: "th--a", TotalUsage: usageJSON(5000), LiveCompaction: live,
			AllSteps: json.RawMessage(`[{"finishReason":"stop"}]`)}
		if _, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: o}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := run(nil)
	if len(got) != 1 {
		t.Fatalf("writes %d", len(got))
	}
	w := got[0]
	if w.ThreadID != "th" || w.BubbleID != "th--a" || strings.Join(w.HistoryUIIDs, ",") != "u1,a1" || w.TurnStartedAtMs != 1767225600000 ||
		w.Truncated || w.Live.Val("keepFromStep") != float64(1) {
		t.Fatalf("%+v", w)
	}
	if txt := w.Text(3); txt != compactionIndicatorText(3, 9000, 1000, false) {
		t.Fatal(txt)
	}
	if got := run(func(tr *turn) { tr.presendUIIDs = []string{"a1"} }); len(got) != 1 || strings.Join(got[0].HistoryUIIDs, ",") != "a1" {
		t.Fatalf("pre-send survivors: %+v", got)
	}
	if got := run(func(tr *turn) { tr.setBubbleID("th--a0", "a0"); tr.setBubbleID("th--a", "a"); tr.steerFolded = true }); len(got) != 1 ||
		!slices.Equal(got[0].EarlierBubbleIDs, []string{"th--a0"}) || got[0].OnlyIfLast {
		t.Fatalf("steered: %+v", got)
	}
	for name, set := range map[string]func(*turn){
		"no start": func(tr *turn) { tr.p.TurnStartedAtMs = 0 },
	} {
		if got := run(set); len(got) != 0 {
			t.Errorf("%s wrote", name)
		}
	}
}

// A Node-less call that failed before the stream (a 4xx) finalizes its op
// as error, as the shell catch's finalizeOpenOpsForThread did; field
// report: such ops sat 'running' for good (X: @ajia1206).
func TestLocalErrorEndFinalizesOp(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	db := traceTestDB(t)
	tick := traceClock(t)
	ctx := context.Background()
	tr.trace = startTrace(ctx, db, tr.storageID, "th", "p", "m")
	te := &nodebridge.TurnError{Name: "AI_APICallError", Message: "User not found."}
	tr.trace.noteError()
	tr.trace.recordError(ctx, errors.New("User not found."), te)
	tick(250)
	if _, err := (localBridge{tr}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Error: te}); err != nil {
		t.Fatal(err)
	}
	row := opRow(t, db, traceOpID(tr.storageID))
	if row["status"] != "error" || row["turn_end_reason_source"] != "error" || row["error_name"] != "AI_APICallError" ||
		row["ended_at"] == nil || row["duration_ms"] != int64(250) {
		t.Fatal(row)
	}
	// A stop stamped first wins.
	tr2, _, _, _, _ := localFinishTurn(t)
	tr2.trace = startTrace(ctx, db, "th--b", "th", "p", "m")
	tr2.storageID = "th--b"
	finalizeTrace(ctx, db, tr2.trace, "th--b", traceFinal{status: "aborted", fallbackSource: "abort"})
	_, _ = (localBridge{tr2}).TurnFinish(ctx, nodebridge.TurnFinishRequest{Error: te})
	if row := opRow(t, db, traceOpID("th--b")); row["status"] != "aborted" {
		t.Fatal(row)
	}
}

func TestLocalFinishCompletedFallback(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Source: "bot-room", HasSource: true}
	perf, reqAt, last := 0.0, 1000.0, 2250.0
	tr.p.FinalizeWindow = &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &perf, GenerationRequestedAt: &reqAt}
	reason := "stop"
	// finIngredients is nil, TraceByGo is false, and TotalUsage omits token detail sub-objects.
	o := &nodebridge.TurnOutcome{
		MessageStorageID: "th--a",
		TotalUsage:       json.RawMessage(`{"inputTokens":10,"outputTokens":5}`),
		LastStreamAtMs:   &last,
		TurnEndReason:    &reason,
		AllSteps:         json.RawMessage(`[{"finishReason":"stop"}]`),
	}
	resp, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: o})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Completed) == 0 {
		t.Fatal("expected fallback generation_completed payload for Node-less turn")
	}
	v, err := jsonx.Parse(resp.Completed)
	if err != nil {
		t.Fatalf("bad completed JSON %q: %v", string(resp.Completed), err)
	}
	c, ok := jsonx.AsObject(v)
	if !ok || c.Val("threadId") != "th" || c.Val("assistantMessageId") != "th--a" ||
		c.Val("source") != "bot-room" || c.Val("model") != "m" || c.Val("providerId") != "p" ||
		c.Val("durationMs") != float64(1250) || c.Val("turnEndReason") != "stop" {
		t.Fatalf("unexpected fallback completed payload: %s", string(resp.Completed))
	}
}

type rawTypeThreads struct {
	mu          sync.Mutex
	sent        []sentBroadcast
	broadcastFn func(typ string, data any) error
	localSent   []sentBroadcast
}

func (f *rawTypeThreads) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	if f.broadcastFn != nil {
		if err := f.broadcastFn(typ, data); err != nil {
			return err
		}
	}
	// Encode the exact way threads.Service.localBroadcast does so []byte vs json.RawMessage bugs surface.
	frame := jsonx.NewObject()
	frame.Set("type", typ)
	frame.Set("data", data)
	f.mu.Lock()
	f.sent = append(f.sent, sentBroadcast{typ, string(jsonx.Marshal(frame))})
	f.mu.Unlock()
	return nil
}

func (f *rawTypeThreads) BroadcastLocal(typ string, data any) {
	frame := jsonx.NewObject()
	frame.Set("type", typ)
	frame.Set("data", data)
	f.mu.Lock()
	f.localSent = append(f.localSent, sentBroadcast{typ, string(jsonx.Marshal(frame))})
	f.mu.Unlock()
}

func (f *rawTypeThreads) Fence(context.Context) error { return nil }

func TestLocalFinishCapturedErrorBroadcastsJSONObject(t *testing.T) {
	tr, _, _, _, _ := localFinishTurn(t)
	th := &rawTypeThreads{}
	tr.r.Threads = th
	tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Source: "bot-room", HasSource: true}
	o := &nodebridge.TurnOutcome{MessageStorageID: "th--a", TotalUsage: usageJSON(100)}
	captured := &nodebridge.TurnError{Name: "Error", Message: "bad request"}
	resp, err := (localBridge{tr}).TurnFinish(context.Background(), nodebridge.TurnFinishRequest{Outcome: o, CapturedError: captured})
	if err != nil || resp.EndState == "" {
		t.Fatal(resp, err)
	}
	if len(resp.Completed) != 0 {
		t.Fatalf("captured error must not emit generation_completed: %s", string(resp.Completed))
	}
	var gotFrame string
	for _, s := range th.sent {
		if s.typ == "generation_error" {
			gotFrame = s.data
		}
	}
	if gotFrame == "" {
		t.Fatal("missing generation_error broadcast")
	}
	v, err := jsonx.Parse([]byte(gotFrame))
	if err != nil {
		t.Fatal(err)
	}
	top, _ := jsonx.AsObject(v)
	data, ok := jsonx.AsObject(top.Val("data"))
	errText, _ := data.Val("error").(string)
	if !ok || data == nil || data.Val("threadId") != "th" || !strings.Contains(errText, "bad request") {
		t.Fatalf("generation_error data was not a JSON object: %s", gotFrame)
	}
}

func TestWriteEndStateNodeLessFallsBackWhenBridgeDown(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER, updated_at TEXT);`)
	if _, err := db.Exec(`INSERT INTO chat_threads (id, is_generating, updated_at) VALUES ('th', 1, '2026-01-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	tr := nodeLessTurn(t, db, t.TempDir())
	th := &rawTypeThreads{
		broadcastFn: func(string, any) error { return errors.New("upstream down") },
	}
	tr.r.Threads = th
	resp := &nodebridge.TurnFinishResponse{
		OK:        true,
		EndState:  "local:tu",
		Completed: json.RawMessage(`{"threadId":"th","assistantMessageId":"th--a"}`),
	}
	tr.writeEndState(resp)

	var gen int
	if err := db.QueryRow(`SELECT is_generating FROM chat_threads WHERE id = 'th'`).Scan(&gen); err != nil {
		t.Fatal(err)
	}
	if gen != 0 {
		t.Fatalf("is_generating = %d, want 0", gen)
	}
	var gotTypes []string
	for _, s := range th.localSent {
		gotTypes = append(gotTypes, s.typ)
	}
	if strings.Join(gotTypes, ",") != "generation_completed,thread_generating" {
		t.Fatalf("local fallback broadcasts = %v, want generation_completed,thread_generating", gotTypes)
	}
}
