package turns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/internal/compaction"
)

type streamPartsModel struct {
	streams [][]provider.StreamPart
	calls   int
}

func (m *streamPartsModel) Provider() string                                          { return "fake.stream" }
func (m *streamPartsModel) ModelID() string                                           { return "m1" }
func (m *streamPartsModel) SupportedURLs(context.Context) map[string][]*regexp.Regexp { return nil }
func (m *streamPartsModel) DoGenerate(context.Context, provider.CallOptions) (*provider.GenerateResult, error) {
	panic("not used")
}
func (m *streamPartsModel) DoStream(_ context.Context, _ provider.CallOptions) (*provider.StreamResult, error) {
	parts := m.streams[min(m.calls, len(m.streams)-1)]
	m.calls++
	seq := iter.Seq[provider.StreamPart](func(yield func(provider.StreamPart) bool) {
		for _, p := range parts {
			if !yield(p) {
				return
			}
		}
	})
	return &provider.StreamResult{Stream: seq}, nil
}

func openAICompatTestModel(srv *httptest.Server) provider.LanguageModel {
	return openaicompat.New(openaicompat.Settings{
		Name:    "test-compat",
		BaseURL: srv.URL + "/v1",
		APIKey:  "test-key",
		Fetch:   srv.Client().Do,
	}).ChatModel("test-model")
}

func writePartialSSEDelta(w http.ResponseWriter, delta string) {
	chunk, _ := json.Marshal(delta)
	_, _ = fmt.Fprintf(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", chunk)
}

func writeCompleteSSE(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	writePartialSSEDelta(w, text)
	_, _ = io.WriteString(w, "data: {\"id\":\"cmpl-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func TestGenerateSummaryTextRejectsFailedOpenAICompatStream(t *testing.T) {
	req, ok := compaction.SummarizationRequest("USER:\nShip the release\nASSISTANT:\nWorking on it.", "")
	if !ok {
		t.Fatal("failed to build summarization request")
	}

	t.Run("sse error frame after partial delta", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			writePartialSSEDelta(w, "## Goal\nShip the rel")
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"upstream overloaded\",\"type\":\"server_error\"}}\n\n")
		}))
		defer srv.Close()

		got, err := generateSummaryText(context.Background(), openAICompatTestModel(srv), req)
		if err == nil {
			t.Fatalf("expected error on failed SSE stream, got summary %q", got)
		}
		if got != "" {
			t.Fatalf("expected empty summary on error, got %q", got)
		}
		if !strings.Contains(err.Error(), "upstream overloaded") {
			t.Fatalf("expected provider error detail in %q", err.Error())
		}
	})

	t.Run("truncated http body after partial delta", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Length", "100000")
			w.WriteHeader(http.StatusOK)
			writePartialSSEDelta(w, "## Goal\nShip the rel")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}))
		defer srv.Close()

		got, err := generateSummaryText(context.Background(), openAICompatTestModel(srv), req)
		if err == nil {
			t.Fatalf("expected error on truncated HTTP stream, got summary %q", got)
		}
		if got != "" {
			t.Fatalf("expected empty summary on error, got %q", got)
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected wrapped io.ErrUnexpectedEOF, got %v", err)
		}
	})
}

func TestGenerateSummaryTextRejectsStreamErrorRegardlessOfFinishReason(t *testing.T) {
	req, ok := compaction.SummarizationRequest("USER:\nShip the release", "")
	if !ok {
		t.Fatal("failed to build summarization request")
	}

	t.Run("stream error followed by non-error finish reason", func(t *testing.T) {
		sentinel := errors.New("stream reset mid-body")
		m := &streamPartsModel{streams: [][]provider.StreamPart{{
			{Type: provider.StreamStreamStart},
			{Type: provider.StreamTextStart, ID: "1"},
			{Type: provider.StreamTextDelta, ID: "1", Delta: "## Goal\nShip the rel"},
			{Type: provider.StreamError, Error: sentinel},
			{Type: provider.StreamTextEnd, ID: "1"},
			// Providers such as Google emit FinishOther after a mid-stream error.
			{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishOther}},
		}}}
		got, err := generateSummaryText(context.Background(), m, req)
		if err == nil {
			t.Fatalf("expected error when stream emitted StreamError, got summary %q", got)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected wrapped sentinel error, got %v", err)
		}
	})

	t.Run("finish reason error without error part", func(t *testing.T) {
		m := &summaryModel{replies: []summaryReply{{text: "## Goal\nShip the rel", finish: provider.FinishError}}}
		got, err := generateSummaryText(context.Background(), m, req)
		if err == nil {
			t.Fatalf("expected error when finish reason is error, got summary %q", got)
		}
		if got != "" {
			t.Fatalf("expected empty summary on error, got %q", got)
		}
	})

	t.Run("output-limit retry stream error is not accepted", func(t *testing.T) {
		m := &streamPartsModel{streams: [][]provider.StreamPart{
			{
				{Type: provider.StreamStreamStart},
				{Type: provider.StreamTextStart, ID: "1"},
				{Type: provider.StreamTextDelta, ID: "1", Delta: "## Goal\nCut off at output limit"},
				{Type: provider.StreamTextEnd, ID: "1"},
				{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishLength}},
			},
			{
				{Type: provider.StreamStreamStart},
				{Type: provider.StreamTextStart, ID: "1"},
				{Type: provider.StreamTextDelta, ID: "1", Delta: "## Goal\nPartial retry"},
				{Type: provider.StreamError, Error: errors.New("upstream dropped")},
				{Type: provider.StreamTextEnd, ID: "1"},
				{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishError}},
			},
		}}
		got, err := generateSummaryText(context.Background(), m, req)
		if err == nil {
			t.Fatalf("expected error on failed output-limit retry stream, got %q", got)
		}
		if got != "" {
			t.Fatalf("expected empty summary on error, got %q", got)
		}
	})

	t.Run("gap pass stream error falls back cleanly", func(t *testing.T) {
		transcript := "USER:\nUse port `23017` for e2e tests only\nAlways run e2e before releasing"
		gapReq, ok := compaction.SummarizationRequest(transcript, "")
		if !ok {
			t.Fatal("failed to build gap request")
		}
		note := "## Active work\n- **Original request:** Ship it.\n\n## Constraints\nNone\n\n## Decisions\nNone\n\n## Context\nNone"
		m := &streamPartsModel{streams: [][]provider.StreamPart{
			{
				{Type: provider.StreamStreamStart},
				{Type: provider.StreamTextStart, ID: "1"},
				{Type: provider.StreamTextDelta, ID: "1", Delta: note},
				{Type: provider.StreamTextEnd, ID: "1"},
				{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishStop}},
			},
			{
				{Type: provider.StreamStreamStart},
				{Type: provider.StreamTextStart, ID: "1"},
				{Type: provider.StreamTextDelta, ID: "1", Delta: "1: drop"},
				{Type: provider.StreamError, Error: errors.New("gap stream failed")},
				{Type: provider.StreamTextEnd, ID: "1"},
				{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishError}},
			},
		}}
		got, err := generateSummaryText(context.Background(), m, gapReq)
		if err != nil {
			t.Fatalf("expected gap pass stream error to fall back, got err=%v", err)
		}
		if !strings.Contains(got, "## Active work") {
			t.Fatalf("expected base summary preserved, got %q", got)
		}
	})
}

func makeCompactionTestInput(t *testing.T, turns int) *UICompactInput {
	t.Helper()
	var items []string
	for i := range turns {
		uText := fmt.Sprintf("Turn %d user request: %s", i, strings.Repeat("alpha beta gamma delta ", 60))
		aText := fmt.Sprintf("Turn %d assistant reply: %s", i, strings.Repeat("epsilon zeta eta theta ", 60))
		ub, _ := json.Marshal(uText)
		ab, _ := json.Marshal(aText)
		items = append(items,
			fmt.Sprintf(`{"id":"m%d","role":"user","parts":[{"type":"text","text":%s}]}`, i*2, ub),
			fmt.Sprintf(`{"id":"m%d","role":"assistant","parts":[{"type":"text","text":%s}]}`, i*2+1, ab),
		)
	}
	items = append(items,
		`{"id":"m-keep-u","role":"user","parts":[{"type":"text","text":"Continue the release."}]}`,
		`{"id":"m-keep-a","role":"assistant","parts":[{"type":"text","text":"On it."}]}`,
	)
	return &UICompactInput{
		Messages:     c4Msgs(t, "["+strings.Join(items, ",")+"]"),
		SystemPrompt: "system",
		Target:       12_000,
		KeepTurns:    1,
		LogPrefix:    "[AutoCompact]",
	}
}

func TestPlanUICompactionOnFailedSummaryStream(t *testing.T) {
	t.Run("all attempts fail leaves conversation intact", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			writePartialSSEDelta(w, "## Goal\nShip the rel")
			_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"upstream overloaded\",\"type\":\"server_error\"}}\n\n")
		}))
		defer srv.Close()

		pl, err := planUICompaction(makeCompactionTestInput(t, 6))
		if err != nil {
			t.Fatal(err)
		}
		model := openAICompatTestModel(srv)
		res := pl.run(context.Background(), func(ctx context.Context, req compaction.Request) (string, error) {
			return generateSummaryText(ctx, model, req)
		})
		if res.Success {
			t.Fatalf("expected compaction failure, got success with summary %q and compacted=%v", res.Summary, res.CompactedMessageIDs)
		}
		if len(res.CompactedMessageIDs) != 0 {
			t.Fatalf("expected no compacted message IDs on failure, got %v", res.CompactedMessageIDs)
		}
		if strings.Contains(res.Summary, "Ship the rel") {
			t.Fatalf("partial failed summary leaked into result: %q", res.Summary)
		}
		if !strings.Contains(res.Error, "upstream overloaded") {
			t.Fatalf("expected provider error in result.Error, got %q", res.Error)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("expected 2 requests (initial + 1 retry), got %d", got)
		}
	})

	t.Run("truncated first stream retries and uses clean retry summary", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", "100000")
				w.WriteHeader(http.StatusOK)
				writePartialSSEDelta(w, "## Goal\nShip the rel")
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				return
			}
			writeCompleteSSE(w, "## Conversation Summary\nRecovered cleanly on retry.")
		}))
		defer srv.Close()

		pl, err := planUICompaction(makeCompactionTestInput(t, 6))
		if err != nil {
			t.Fatal(err)
		}
		model := openAICompatTestModel(srv)
		res := pl.run(context.Background(), func(ctx context.Context, req compaction.Request) (string, error) {
			return generateSummaryText(ctx, model, req)
		})
		if !res.Success {
			t.Fatalf("expected retry to succeed, got error %q", res.Error)
		}
		if len(res.CompactedMessageIDs) == 0 {
			t.Fatal("expected compacted message IDs on retry success")
		}
		if strings.Contains(res.Summary, "Ship the rel") {
			t.Fatalf("partial summary from failed first stream leaked: %q", res.Summary)
		}
		if !strings.Contains(res.Summary, "Recovered cleanly on retry.") {
			t.Fatalf("expected retry summary, got %q", res.Summary)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("expected 2 requests, got %d", got)
		}
	})

	t.Run("token-limit SSE error frame triggers progressive shrink beyond one retry", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if calls.Add(1) <= 2 {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				writePartialSSEDelta(w, "## Goal\nPartial")
				_, _ = io.WriteString(w, "data: {\"error\":{\"message\":\"Prompt exceeds maximum context length\",\"type\":\"invalid_request_error\"}}\n\n")
				return
			}
			writeCompleteSSE(w, "## Conversation Summary\nShrunk prompt succeeded.")
		}))
		defer srv.Close()

		pl, err := planUICompaction(makeCompactionTestInput(t, 20))
		if err != nil {
			t.Fatal(err)
		}
		model := openAICompatTestModel(srv)
		res := pl.run(context.Background(), func(ctx context.Context, req compaction.Request) (string, error) {
			return generateSummaryText(ctx, model, req)
		})
		if !res.Success {
			t.Fatalf("expected progressive shrink retry to succeed, got error %q", res.Error)
		}
		if !strings.Contains(res.Summary, "Shrunk prompt succeeded.") {
			t.Fatalf("unexpected summary %q", res.Summary)
		}
		if got := calls.Load(); got != 3 {
			t.Fatalf("expected 3 requests (progressive shrink), got %d", got)
		}
	})
}
