package memories

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func memObj(id, content, source string, score float64) *jsonx.Object {
	meta := jsonx.NewObject()
	meta.Set("source", source)
	o := jsonx.NewObject()
	o.Set("id", id)
	o.Set("content", content)
	o.Set("metadata", meta)
	o.Set("score", score)
	return o
}

func TestDedupeRetrievedMemories(t *testing.T) {
	items := []any{
		memObj("auto-1", "User switches options manually", "auto", 0.92),
		memObj("manual-1", "  user switches   options manually ", "manual", 0.85),
		memObj("other-1", "User uses Windows", "auto", 0.70),
	}
	got := dedupeRetrievedMemories(items, 2, nil, recallDedupThreshold)
	ids := []string{}
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want := []string{"manual-1", "other-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("got %v, want %v", ids, want)
	}

	simItems := []any{
		memObj("auto-1", "用户会自己切换选项，没有默认设置", "auto", 0.91),
		memObj("manual-1", "我会自己切换选项，没有固定默认值", "manual", 0.86),
		memObj("distinct-1", "用户使用 Windows 电脑", "auto", 0.65),
	}
	embeds := map[string][]float32{
		"auto-1":     {0.9, 0.4, 0},
		"manual-1":   {0.89, 0.45, 0},
		"distinct-1": {0, 0, 1},
	}
	got = dedupeRetrievedMemories(simItems, 2, embeds, recallDedupThreshold)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"manual-1", "distinct-1"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("semantic dedupe got %v, want %v", ids, want)
	}

	bothManual := []any{
		memObj("manual-1", "Rule A for tool foo", "manual", 0.92),
		memObj("manual-2", "Rule B for tool foo", "manual", 0.89),
	}
	bothManualEmbeds := map[string][]float32{
		"manual-1": {1, 0},
		"manual-2": {0.99, 0.1},
	}
	got = dedupeRetrievedMemories(bothManual, 5, bothManualEmbeds, recallDedupThreshold)
	ids = ids[:0]
	for _, it := range got {
		ids = append(ids, it.(*jsonx.Object).Val("id").(string))
	}
	want = []string{"manual-1", "manual-2"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("distinct manual entries should both stay: got %v, want %v", ids, want)
	}
}

func TestMemoryPromptsIssue405(t *testing.T) {
	if !strings.Contains(memorySummarizationPrompt, "alma memory add") {
		t.Fatal("memorySummarizationPrompt should mention alma memory add")
	}
	if !strings.Contains(memorySummarizationPrompt, "Copy exact identifiers") {
		t.Fatal("memorySummarizationPrompt should instruct copying exact identifiers verbatim")
	}
	if !strings.Contains(dedupTail, "[manual]") {
		t.Fatal("dedupTail should explain [manual] priority")
	}
	if !strings.Contains(dedupTail, "preserve exact identifiers") {
		t.Fatal("dedupTail should instruct preserving exact identifiers")
	}
}
