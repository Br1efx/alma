package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestTkTaskStatusInfoReadsCamelAndSnakeTaskID(t *testing.T) {
	snake := tkTaskStatusInfo(json.RawMessage(`{"status":"running","task_id":"t-snake","updatedAt":"2026-12-15T00:00:00Z"}`))
	if snake == nil || snake.taskID != "t-snake" || snake.status != "running" {
		t.Fatalf("snake_case task_id: %+v", snake)
	}
	camel := tkTaskStatusInfo(json.RawMessage(`{"status":"running","taskId":"t-camel","updatedAt":"2026-12-15T00:00:00Z"}`))
	if camel == nil || camel.taskID != "t-camel" || camel.status != "running" {
		t.Fatalf("camelCase taskId: %+v", camel)
	}
}

// A Task call answers fine while the agent it ran failed: the card says so
// (Discord: watsonldac).
func TestTkTaskShownStateReadsTheAgentsFailure(t *testing.T) {
	info := func(s string) *tkTaskStatus { return tkTaskStatusInfo(json.RawMessage(s)) }
	live := func(s string) *tkLive { return &tkLive{task: &api.TkTask{Status: s}} }
	for _, tc := range []struct {
		name, state string
		info        *tkTaskStatus
		live        *tkLive
		want        string
	}{
		{"done", "output-available", info(`{"status":"completed","taskId":"t"}`), nil, "output-available"},
		{"no status", "output-available", info(`{"result":"ok"}`), nil, "output-available"},
		{"failed", "output-available", info(`{"status":"failed","taskId":"t","error":"no model"}`), nil, "output-error"},
		{"failed later", "output-available", info(`{"status":"running","taskId":"t"}`), live("failed"), "output-error"},
		{"resumed since", "output-available", info(`{"status":"failed","taskId":"t"}`), live("completed"), "output-available"},
		{"still running", "input-available", info(`{"status":"failed","taskId":"t"}`), nil, "input-available"},
	} {
		if got := tkTaskShownState(tc.state, tc.info, tc.live); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestTkResumeErrorMessageIncludesServerDetail(t *testing.T) {
	msg := tkResumeErrorMessage(&api.Error{Status: 409, Message: "Thread is currently generating. Stop it before resuming a subagent."})
	if !strings.Contains(msg, "Thread is currently generating. Stop it before resuming a subagent.") {
		t.Fatalf("expected server detail in resume error message, got %q", msg)
	}
	plain := tkResumeErrorMessage(errors.New("connection refused"))
	if !strings.Contains(plain, "connection refused") {
		t.Fatalf("expected underlying error text, got %q", plain)
	}
	if empty := tkResumeErrorMessage(nil); empty == "" {
		t.Fatal("expected non-empty fallback message")
	}
}

func TestTkApplyResumedPartClearsErrorImmediately(t *testing.T) {
	a, ts := liveApp()
	var taskPart api.Part
	if err := json.Unmarshal([]byte(`{"type":"tool-Task","toolCallId":"call-1","state":"output-error","errorText":"Generation stopped","input":{"description":"Inspect"}}`), &taskPart); err != nil {
		t.Fatal(err)
	}
	m := api.Message{
		ID:       "t1--a1",
		ThreadID: "t1",
		Message:  api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{taskPart}},
	}
	ts.data.Messages = []api.Message{m}
	ts.accs[m.ID] = api.NewAccumulator(m)

	a.tkApplyResumedPart("t1", m.ID, "call-1", &api.TkTask{
		ID:        "task-resumed-1",
		Status:    "running",
		UpdatedAt: "2026-12-15T01:00:00.000Z",
	})

	got := ts.data.Messages[0].Message.Parts[0]
	if got.State != "input-available" || got.ErrorText != "" {
		t.Fatalf("expected running part with cleared errorText, got state=%q errorText=%q", got.State, got.ErrorText)
	}
	info := tkTaskStatusInfo(got.Output)
	if info == nil || info.taskID != "task-resumed-1" || info.status != "running" {
		t.Fatalf("expected output with resumed taskId, got %+v raw=%s", info, got.Output)
	}

	// If WebSocket already completed the same resumed run, a late optimistic patch must not regress it.
	var donePart api.Part
	if err := json.Unmarshal([]byte(`{"type":"tool-Task","toolCallId":"call-1","state":"output-available","input":{"description":"Inspect"},"output":{"taskId":"task-resumed-1","status":"completed","result":"all done"}}`), &donePart); err != nil {
		t.Fatal(err)
	}
	a.onMessage(api.Message{
		ID:       m.ID,
		ThreadID: "t1",
		Message:  api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{donePart}},
	}, false)
	a.tkApplyResumedPart("t1", m.ID, "call-1", &api.TkTask{
		ID:     "task-resumed-1",
		Status: "running",
	})
	if st := ts.data.Messages[0].Message.Parts[0].State; st != "output-available" {
		t.Fatalf("optimistic patch regressed completed resumed task: %q", st)
	}
}

func TestTkResumeAgentTaskClientDecodeAndError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/agents/tasks/ok-1/resume":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"task":{"id":"new-1","status":"running","updatedAt":"2026-12-15T01:00:00.000Z"}}`))
		case "/api/agents/tasks/busy-1/resume":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"Task is already running"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := api.NewClient(srv.URL)
	task, err := cl.TkResumeAgentTask(context.Background(), "ok-1")
	if err != nil {
		t.Fatalf("ok resume failed: %v", err)
	}
	if task == nil || task.ID != "new-1" || task.Status != "running" {
		t.Fatalf("unexpected decoded task: %+v", task)
	}

	_, err = cl.TkResumeAgentTask(context.Background(), "busy-1")
	var ae *api.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusConflict || ae.Message != "Task is already running" {
		t.Fatalf("expected 409 api.Error, got %v", err)
	}
}

// GitHub #1271: parent Task(resume) reuses the same taskID after an app-restart
// interruption. tkLivePoll must invalidate the older terminal state once a newer
// run starts (by updatedAt or subagent stream events), clear the stale
// "Process terminated on app restart" error, reflect in-progress / completed /
// failed outcomes of the resumed run, and keep the interrupted error when no
// resume has occurred.
func TestTkLivePollSameTaskIDResumeClearsStaleRestartError(t *testing.T) {
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	oldPoll := tkTaskPoll
	tkTaskPoll = 15 * time.Millisecond
	t.Cleanup(func() { tkTaskPoll = oldPoll })

	var (
		mu       sync.Mutex
		taskResp api.TkTask
		hits     atomic.Int32
	)
	setResp := func(tk api.TkTask) {
		mu.Lock()
		taskResp = tk
		mu.Unlock()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agents/tasks/task-same-1" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		mu.Lock()
		resp := taskResp
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"task": resp})
	}))
	defer srv.Close()

	a, ts := liveApp()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.ctx = ctx
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	// Avoid background subagent HTTP fetches during unit rendering.
	a.msgTools().subLoaded["t1"] = true

	mkPart := func(raw string) api.Part {
		var p api.Part
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	hasText := func(texts []string, want string) bool {
		for _, s := range texts {
			if s == want || strings.Contains(s, want) {
				return true
			}
		}
		return false
	}

	const (
		t0 = "2026-12-29T10:00:00.000Z"
		t1 = "2026-12-29T10:01:00.000Z"
		t2 = "2026-12-29T10:02:00.000Z"
		t3 = "2026-12-29T10:03:00.000Z"
		t4 = "2026-12-29T10:04:00.000Z"
		t5 = "2026-12-29T10:05:00.000Z"
	)

	// Run 1: background task cut off by app restart. Startup cleanup stamped
	// status=failed and result.completedAt=t1 while leaving task.updatedAt=t0.
	setResp(api.TkTask{
		ID:        "task-same-1",
		Status:    "failed",
		UpdatedAt: t0,
		Result: &api.TkTaskResult{
			Success:     false,
			Error:       tkInterruptedTaskText,
			CompletedAt: t1,
		},
	})

	ptRun1 := mkPart(`{"type":"tool-Task","toolCallId":"call-run-1","state":"output-available","input":{"description":"Run 1"},"output":{"taskId":"task-same-1","status":"running","createdAt":"` + t0 + `","updatedAt":"` + t0 + `","message":"Agent started in background. Use TaskOutput to check results."}}`)
	m1 := api.Message{
		ID:        "t1--m1",
		ThreadID:  "t1",
		CreatedAt: t0,
		Message:   api.UIMessage{ID: "m1", Role: "assistant", Parts: []api.Part{ptRun1}},
	}
	ts.data.Messages = []api.Message{m1}
	a.msgTools().taskSet["task:call-run-1"] = true
	a.msgTools().open["task:call-run-1"] = true

	renderMsgs := func(msgs []api.Message) []string {
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).FillWidth().Children(func() {
				for i := range msgs {
					for j := range msgs[i].Message.Parts {
						a.tkTaskBlock(c, theme.Light(), &msgs[i], &msgs[i].Message.Parts[j], "")
					}
				}
			})
		}, 640, 480)
		tt.Frame()
		return tt.Texts()
	}
	waitUntil := func(cond func() bool) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for live poll")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	// 1. Un-resumed task: polls once, shows interrupted error, and keeps it on repeat frames.
	renderMsgs(ts.data.Messages)
	waitUntil(func() bool {
		l := a.tk.live["task-same-1"]
		return l != nil && l.task != nil && !l.polling
	})
	texts := renderMsgs(ts.data.Messages)
	if !hasText(texts, "Error") || !hasText(texts, tkInterruptedTaskText) {
		t.Fatalf("un-resumed interrupted task should show restart error, got %v", texts)
	}
	hitsAfterRun1 := hits.Load()
	// Repeated frames without a resume must not re-poll or lose the error.
	texts = renderMsgs(ts.data.Messages)
	if hits.Load() != hitsAfterRun1 {
		t.Fatalf("un-resumed task re-polled unexpectedly: %d -> %d", hitsAfterRun1, hits.Load())
	}
	if !hasText(texts, tkInterruptedTaskText) {
		t.Fatalf("un-resumed task lost restart error on repeat frame: %v", texts)
	}

	// 2. Parent calls Task(resume) with the SAME taskId in the background (Run 2 in progress).
	setResp(api.TkTask{
		ID:        "task-same-1",
		Status:    "running",
		UpdatedAt: t2,
	})
	ptRun2 := mkPart(`{"type":"tool-Task","toolCallId":"call-run-2","state":"output-available","input":{"description":"Run 2","resume":"task-same-1","run_in_background":true},"output":{"taskId":"task-same-1","status":"running","createdAt":"` + t0 + `","updatedAt":"` + t2 + `","message":"Agent started in background. Use TaskOutput to check results."}}`)
	m2 := api.Message{
		ID:        "t1--m2",
		ThreadID:  "t1",
		CreatedAt: t2,
		Message:   api.UIMessage{ID: "m2", Role: "assistant", Parts: []api.Part{ptRun2}},
	}
	ts.data.Messages = []api.Message{m1, m2}
	a.msgTools().taskSet["task:call-run-2"] = true
	a.msgTools().open["task:call-run-2"] = true

	// The very first frame with Run 2 must immediately clear the stale restart error on Run 2's card.
	texts = renderMsgs([]api.Message{m2})
	if hasText(texts, tkInterruptedTaskText) || hasText(texts, "Error") {
		t.Fatalf("resumed running card still showed stale restart error: %v", texts)
	}
	if !hasText(texts, "Running") {
		t.Fatalf("resumed running card should show Running, got %v", texts)
	}
	waitUntil(func() bool {
		l := a.tk.live["task-same-1"]
		return l != nil && l.task != nil && l.task.Status == "running"
	})
	texts = renderMsgs([]api.Message{m2})
	if hasText(texts, tkInterruptedTaskText) || !hasText(texts, "Running") {
		t.Fatalf("polled running resumed task showed wrong state: %v", texts)
	}

	// 3. Run 2 completes with a fresh answer: card flips to Completed, shows new answer, no old error.
	setResp(api.TkTask{
		ID:        "task-same-1",
		Status:    "completed",
		UpdatedAt: t3,
		Result: &api.TkTaskResult{
			Success:     true,
			Result:      "Fresh resumed answer",
			CompletedAt: t3,
		},
	})
	waitUntil(func() bool {
		l := a.tk.live["task-same-1"]
		return l != nil && l.task != nil && l.task.Status == "completed" && !l.polling
	})
	// Cross-message render of both m1 (old t0) and m2 (resumed t2) must stay stable and clean.
	texts = renderMsgs(ts.data.Messages)
	if hasText(texts, tkInterruptedTaskText) || hasText(texts, "Error") {
		t.Fatalf("completed resumed task still showed stale error across messages: %v", texts)
	}
	if !hasText(texts, "Completed") || !hasText(texts, "Fresh resumed answer") {
		t.Fatalf("completed resumed task missing Completed or new answer: %v", texts)
	}
	if running, failed := a.artSubagentState(&ts.data.Messages[1], &ts.data.Messages[1].Message.Parts[0]); running || failed {
		t.Fatalf("artSubagentState should report completed, got running=%v failed=%v", running, failed)
	}
	hitsAfterRun2 := hits.Load()
	renderMsgs(ts.data.Messages)
	if hits.Load() != hitsAfterRun2 {
		t.Fatalf("cross-message re-render after completion re-polled: %d -> %d", hitsAfterRun2, hits.Load())
	}

	// 4. Run 3 resumes the same taskId again and fails with a NEW error: shows new error, not restart error.
	setResp(api.TkTask{
		ID:        "task-same-1",
		Status:    "failed",
		UpdatedAt: t5,
		Result: &api.TkTaskResult{
			Success:     false,
			Error:       "Model rate limit exceeded",
			CompletedAt: t5,
		},
	})
	ptRun3 := mkPart(`{"type":"tool-Task","toolCallId":"call-run-3","state":"output-available","input":{"description":"Run 3","resume":"task-same-1","run_in_background":true},"output":{"taskId":"task-same-1","status":"running","createdAt":"` + t0 + `","updatedAt":"` + t4 + `","message":"Agent started in background. Use TaskOutput to check results."}}`)
	m3 := api.Message{
		ID:        "t1--m3",
		ThreadID:  "t1",
		CreatedAt: t4,
		Message:   api.UIMessage{ID: "m3", Role: "assistant", Parts: []api.Part{ptRun3}},
	}
	ts.data.Messages = append(ts.data.Messages, m3)
	a.msgTools().taskSet["task:call-run-3"] = true
	a.msgTools().open["task:call-run-3"] = true

	renderMsgs([]api.Message{m3})
	waitUntil(func() bool {
		l := a.tk.live["task-same-1"]
		return l != nil && l.task != nil && l.task.Status == "failed" && l.task.UpdatedAt == t5 && !l.polling
	})
	texts = renderMsgs([]api.Message{m3})
	if !hasText(texts, "Error") || !hasText(texts, "Model rate limit exceeded") {
		t.Fatalf("failed resumed run should show new error, got %v", texts)
	}
	if hasText(texts, tkInterruptedTaskText) {
		t.Fatalf("failed resumed run leaked old restart error: %v", texts)
	}
	if running, failed := a.artSubagentState(&m3, &m3.Message.Parts[0]); running || !failed {
		t.Fatalf("artSubagentState should report failed for Run 3, got running=%v failed=%v", running, failed)
	}
}

func TestTkLivePollSubagentEventsAndStaleRetryAndNotFoundNoLoop(t *testing.T) {
	i18n.SetLanguage("en")
	t.Cleanup(func() { i18n.SetLanguage("en") })

	oldPoll := tkTaskPoll
	tkTaskPoll = 15 * time.Millisecond
	t.Cleanup(func() { tkTaskPoll = oldPoll })

	const (
		t0 = "2026-12-29T11:00:00.000Z"
		t1 = "2026-12-29T11:01:00.000Z"
		t2 = "2026-12-29T11:02:00.000Z"
		t3 = "2026-12-29T11:03:00.000Z"
	)

	var (
		mu          sync.Mutex
		raceCalls   int
		notFoundHit atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agents/tasks/task-ws":
			_ = json.NewEncoder(w).Encode(map[string]any{"task": api.TkTask{
				ID:        "task-ws",
				Status:    "completed",
				UpdatedAt: t3,
				Result:    &api.TkTaskResult{Success: true, Result: "WS resumed answer", CompletedAt: t3},
			}})
		case "/api/agents/tasks/task-race":
			mu.Lock()
			raceCalls++
			n := raceCalls
			mu.Unlock()
			if n == 1 {
				// Simulate first poll racing and seeing pre-resume restart failure (t1 < t2).
				_ = json.NewEncoder(w).Encode(map[string]any{"task": api.TkTask{
					ID:        "task-race",
					Status:    "failed",
					UpdatedAt: t0,
					Result:    &api.TkTaskResult{Success: false, Error: tkInterruptedTaskText, CompletedAt: t1},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"task": api.TkTask{
				ID:        "task-race",
				Status:    "completed",
				UpdatedAt: t3,
				Result:    &api.TkTaskResult{Success: true, Result: "Settled after retry", CompletedAt: t3},
			}})
		case "/api/agents/tasks/task-gone":
			notFoundHit.Add(1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a, _ := liveApp()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.ctx = ctx
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)

	waitUntil := func(cond func() bool) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for !cond() {
			select {
			case fn := <-posted:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for poll")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}

	// 1. Even when a card snapshot omits updatedAt, subagent_message_added for
	// the same taskID invalidates the cached restart error immediately.
	a.tk.live = map[string]*tkLive{
		"task-ws": {
			task: &api.TkTask{
				ID:        "task-ws",
				Status:    "failed",
				UpdatedAt: t0,
				Result:    &api.TkTaskResult{Success: false, Error: tkInterruptedTaskText, CompletedAt: t1},
			},
		},
	}
	a.msgSubOnEvent("subagent_message_added", json.RawMessage(`{"context":{"taskId":"task-ws","threadId":"t1","parentToolCallId":"call-ws-2","subagentMessageId":"subagent-task-ws-1767006120000"},"message":{"id":"subagent-task-ws-1767006120000","role":"assistant","parts":[]}}`))
	if l := a.tk.live["task-ws"]; l != nil && l.task != nil {
		t.Fatalf("subagent_message_added did not clear stale terminal cache: %+v", l.task)
	}
	a.tkLivePoll("task-ws", time.Time{})
	waitUntil(func() bool {
		l := a.tk.live["task-ws"]
		return l != nil && l.task != nil && l.task.Status == "completed" && !l.polling
	})
	if got := a.tk.live["task-ws"].task.Result.Result; got != "WS resumed answer" {
		t.Fatalf("expected refreshed WS result, got %q", got)
	}

	// 2. First poll returning a pre-epoch terminal failure retries instead of latching stale error.
	wantT2 := tkParseTime(t2)
	a.tkLivePoll("task-race", wantT2)
	waitUntil(func() bool {
		l := a.tk.live["task-race"]
		return l != nil && l.task != nil && l.task.Status == "completed" && !l.polling
	})
	if got := a.tk.live["task-race"].task.Result.Result; got != "Settled after retry" {
		t.Fatalf("expected settled result after stale retry, got %q", got)
	}

	// 3. A 404 (not_found, empty UpdatedAt) settles after one poll per newer epoch and never loops.
	a.tkLivePoll("task-gone", tkParseTime(t0))
	waitUntil(func() bool {
		l := a.tk.live["task-gone"]
		return l != nil && l.task != nil && l.task.Status == "not_found" && !l.polling
	})
	a.tkLivePoll("task-gone", tkParseTime(t0))
	a.tkLivePoll("task-gone", tkParseTime(t0))
	if hits := notFoundHit.Load(); hits != 1 {
		t.Fatalf("expected exactly 1 poll for not_found at same epoch, got %d", hits)
	}
	// Newer epoch retries once and settles again without looping.
	a.tkLivePoll("task-gone", tkParseTime(t2))
	waitUntil(func() bool {
		l := a.tk.live["task-gone"]
		return l != nil && l.task != nil && l.task.Status == "not_found" && !l.polling
	})
	a.tkLivePoll("task-gone", tkParseTime(t2))
	if hits := notFoundHit.Load(); hits != 2 {
		t.Fatalf("expected exactly 2 polls across two epochs for not_found, got %d", hits)
	}

	// 4. Terminal TaskOutput snapshot with newer updatedAt clears an older cached live error.
	a.tk.live["task-obs"] = &tkLive{
		epoch: tkParseTime(t0),
		task: &api.TkTask{
			ID:        "task-obs",
			Status:    "failed",
			UpdatedAt: t0,
			Result:    &api.TkTaskResult{Success: false, Error: tkInterruptedTaskText, CompletedAt: t1},
		},
	}
	a.tkObserveTaskStatus("task-obs", tkParseTime(t3))
	if l := a.tk.live["task-obs"]; l == nil || l.task != nil || !l.epoch.Equal(tkParseTime(t3)) {
		t.Fatalf("tkObserveTaskStatus should clear stale task and advance epoch, got %+v", l)
	}
}
