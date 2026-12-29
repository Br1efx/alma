package turns

import (
	"context"
	"testing"

	"github.com/yetone/alma/server-go/ai/provider"
)

// WuSix's reply: a few words, then a DSML call with no invoke that the
// stream ended inside. It used to show as text, run nothing and end the turn.
func TestDSMLBrokenCallIsDroppedAndFlagged(t *testing.T) {
	leak := "查完就给结论。\n\n<｜｜DSML｜｜ calls>\n<｜DSML｜ parameter name=\"command\" string=\"true\""
	for _, n := range []int{1, 3, 7, 1000} {
		src := func(yield func(provider.StreamPart) bool) {
			parts := []provider.StreamPart{{Type: provider.StreamTextStart, ID: "t"}}
			for _, d := range chunked(leak, n) {
				parts = append(parts, provider.StreamPart{Type: provider.StreamTextDelta, ID: "t", Delta: d})
			}
			parts = append(parts, provider.StreamPart{Type: provider.StreamTextEnd, ID: "t"},
				provider.StreamPart{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishStop}})
			for _, p := range parts {
				if !yield(p) {
					return
				}
			}
		}
		_, flag := withDSMLBroken(context.Background())
		var out []provider.StreamPart
		for p := range dsmlStreamResolved(src, nil, true, nil, flag) {
			out = append(out, p)
		}
		text, calls, _ := summarize(out)
		if text != "查完就给结论。\n\n" || len(calls) != 0 {
			t.Fatalf("chunk %d: text %q, %d calls", n, text, len(calls))
		}
		if !flag.Load() {
			t.Fatalf("chunk %d: broken call not flagged", n)
		}
	}
}

// #794: a closed malformed DSML block (missing opening invoke tag and missing
// DSML prefix on the first parameter) must be dropped and flagged for retry,
// not rendered as plain text that silently ends the turn.
func TestDSMLClosedMalformedCallIsDroppedAndFlagged(t *testing.T) {
	known := dsmlToolNames([]provider.Tool{{Name: "Bash"}})
	cases := []struct {
		name   string
		prefix string
		block  string
	}{
		{
			name:   "missing invoke opener and first parameter DSML prefix",
			prefix: "先查一下配置。\n\n",
			block: "<|DSML| calls>\n" +
				"<parameter name=\"command\" string=\"true\">find ~/Library/Containers/com.loon.Loon -maxdepth 7 -name \"*.conf\"</|DSML| parameter>\n" +
				"<|DSML| parameter name=\"description\" string=\"true\">定位 Loon 配置文件</|DSML| parameter>\n" +
				"</|DSML| invoke>\n" +
				"</|DSML| calls>",
		},
		{
			name:   "spaced ascii bars missing invoke opener",
			prefix: "",
			block: "< | DSML | calls>\n" +
				"<parameter name=\"command\" string=\"true\">ls</parameter>\n" +
				"</ | DSML | invoke>\n" +
				"</ | DSML | calls>",
		},
		{
			name:   "missing both invoke opener and closer",
			prefix: "",
			block: "<|DSML| calls>\n" +
				"<parameter name=\"command\" string=\"true\">ls</parameter>\n" +
				"</|DSML| calls>",
		},
		{
			name:   "invoke tag missing name attribute",
			prefix: "",
			block: "<|DSML| calls>\n" +
				"<|DSML| invoke>\n" +
				"<|DSML| parameter name=\"command\" string=\"true\">ls</|DSML| parameter>\n" +
				"</|DSML| invoke>\n" +
				"</|DSML| calls>",
		},
		{
			name:   "missing invoke closer inside calls",
			prefix: "",
			block: "<|DSML| calls>\n" +
				"<|DSML| invoke name=\"Bash\">\n" +
				"<|DSML| parameter name=\"command\" string=\"true\">ls</|DSML| parameter>\n" +
				"</|DSML| calls>",
		},
		{
			name:   "missing calls and invoke opener",
			prefix: "检查中。\n",
			block: "<|DSML| parameter name=\"command\" string=\"true\">ls</|DSML| parameter>\n" +
				"</|DSML| invoke>\n" +
				"</|DSML| calls>",
		},
		{
			name:   "unclosed calls with plain parameter tag",
			prefix: "查一下。\n",
			block:  "<|DSML| calls>\n<parameter name=\"command\" string=\"true\">ls</parameter>",
		},
	}
	for _, tc := range cases {
		for _, n := range []int{1, 3, 7, 1000} {
			payload := tc.prefix + tc.block
			src := func(yield func(provider.StreamPart) bool) {
				parts := []provider.StreamPart{{Type: provider.StreamTextStart, ID: "t"}}
				for _, d := range chunked(payload, n) {
					parts = append(parts, provider.StreamPart{Type: provider.StreamTextDelta, ID: "t", Delta: d})
				}
				parts = append(parts, provider.StreamPart{Type: provider.StreamTextEnd, ID: "t"},
					provider.StreamPart{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishStop}})
				for _, p := range parts {
					if !yield(p) {
						return
					}
				}
			}
			_, flag := withDSMLBroken(context.Background())
			var out []provider.StreamPart
			for p := range dsmlStreamResolved(src, known, true, nil, flag) {
				out = append(out, p)
			}
			text, calls, _ := summarize(out)
			if text != tc.prefix || len(calls) != 0 {
				t.Fatalf("%s/%d: text %q (want %q), %d calls", tc.name, n, text, tc.prefix, len(calls))
			}
			if !flag.Load() {
				t.Fatalf("%s/%d: malformed DSML block not flagged", tc.name, n)
			}
		}
	}
}

// A whole call still runs and sets no flag; prose (including quoted examples
// naming an unknown tool or empty placeholder tags) stays as it was.
func TestDSMLBrokenFlagOnlyForBrokenCalls(t *testing.T) {
	known := dsmlToolNames([]provider.Tool{{Name: "Bash"}})
	quotedUnknown := "模型输出了：\n<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"...\">\n<｜DSML｜ parameter name=\"command\">...</｜DSML｜ parameter>\n</｜DSML｜ invoke>\n</｜DSML｜ calls>\n就这样。"
	for _, s := range []string{
		dsmlTwoCalls,
		"plain <b>text</b> here",
		quotedUnknown,
		"Models emit <|DSML| calls>...</|DSML| calls> when leaking.",
		"<|DSML| calls></|DSML| calls>",
		"A <|DSML| parameter> tag holds an argument.",
	} {
		src := func(yield func(provider.StreamPart) bool) {
			for _, p := range []provider.StreamPart{{Type: provider.StreamTextStart, ID: "t"}, {Type: provider.StreamTextDelta, ID: "t", Delta: s}, {Type: provider.StreamTextEnd, ID: "t"}} {
				if !yield(p) {
					return
				}
			}
		}
		_, flag := withDSMLBroken(context.Background())
		var out []provider.StreamPart
		for p := range dsmlStreamResolved(src, known, true, nil, flag) {
			out = append(out, p)
		}
		if flag.Load() {
			t.Fatalf("%q flagged", s)
		}
		if s != dsmlTwoCalls {
			text, calls, _ := summarize(out)
			if text != s || len(calls) != 0 {
				t.Fatalf("%q changed: text=%q calls=%d", s, text, len(calls))
			}
		}
	}
	if dsmlBrokenFlag(context.Background()) != nil {
		t.Fatal("flag without withDSMLBroken")
	}

	// Non-streaming generate path also drops malformed DSML and flags it,
	// while leaving quoted unknown-tool examples untouched.
	_, flag := withDSMLBroken(context.Background())
	malformed := "查一下。\n<|DSML| calls>\n<parameter name=\"command\" string=\"true\">ls</|DSML| parameter>\n</|DSML| invoke>\n</|DSML| calls>"
	res := dsmlGenerateWithBroken(&provider.GenerateResult{
		Content:      []provider.Content{{Type: provider.ContentText, Text: malformed}},
		FinishReason: provider.FinishReason{Unified: provider.FinishStop},
	}, known, true, nil, flag)
	if !flag.Load() || len(res.Content) != 1 || res.Content[0].Text != "查一下。" {
		t.Fatalf("generate malformed: flag=%v res=%+v", flag.Load(), res)
	}
	flag.Store(false)
	res = dsmlGenerateWithBroken(&provider.GenerateResult{
		Content:      []provider.Content{{Type: provider.ContentText, Text: quotedUnknown}},
		FinishReason: provider.FinishReason{Unified: provider.FinishStop},
	}, known, true, nil, flag)
	if flag.Load() || len(res.Content) != 1 || res.Content[0].Text != quotedUnknown {
		t.Fatalf("generate quoted: flag=%v res=%+v", flag.Load(), res)
	}
}

func TestStripBrokenLeakTail(t *testing.T) {
	malformedClosed := "<|DSML| calls>\n<parameter name=\"command\" string=\"true\">ls</|DSML| parameter>\n</|DSML| invoke>\n</|DSML| calls>"
	quotedUnknown := "模型输出了：\n<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"...\">\n<｜DSML｜ parameter name=\"command\">...</｜DSML｜ parameter>\n</｜DSML｜ invoke>\n</｜DSML｜ calls>\n就这样。"
	for in, want := range map[string]string{
		"查完就给结论。\n\n<｜｜DSML｜｜ calls>\n<｜DSML｜ parameter name=\"command\" string=\"true\"": "查完就给结论。",
		"查完就给结论。\n\n" + malformedClosed:                                                 "查完就给结论。",
		malformedClosed:                                                                 malformedClosed,
		quotedUnknown:                                                                   quotedUnknown,
		"ok " + dsmlTwoCalls + " then <｜DSML｜ calls>\n<｜DSML｜ invoke name=\"Bash\"":       "ok " + dsmlTwoCalls + " then",
		"<｜DSML｜ calls> but no invoke at all":                                             "<｜DSML｜ calls> but no invoke at all",
		"<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"Bash\"":                                    "<｜DSML｜ calls>\n<｜DSML｜ invoke name=\"Bash\"",
		"plain text": "plain text",
	} {
		if got := stripBrokenLeakTail(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
