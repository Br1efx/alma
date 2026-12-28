package herdrtranscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexSettingsBeyondTail(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rollout.jsonl")

	// Simulate a long single-turn Codex task whose turn_context sits before the
	// 2 MiB settings tail (e.g. 95 tool-call outputs in one delegated turn).
	var sb strings.Builder
	sb.WriteString(`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"s1","cwd":"/work/repo","cli_version":"0.180.0","git":{"branch":"main"}}}` + "\n")
	sb.WriteString(`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work/repo","model":"gpt-6.3-astra","effort":"xhigh"}}` + "\n")

	pad := strings.Repeat("a", 64*1024)
	for i := 0; i < 45; i++ {
		sb.WriteString(`{"timestamp":"2026-12-27T19:01:00Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"` + pad + `"}}` + "\n")
	}
	sb.WriteString(`{"timestamp":"2026-12-27T19:02:00Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":42000}}}}` + "\n")

	if err := os.WriteFile(file, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	tr := &Transcript{Path: file, Format: Codex}
	st, err := tr.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	if st.Model == nil || *st.Model != "gpt-6.3-astra" {
		t.Fatalf("model = %v, want gpt-6.3-astra", st.Model)
	}
	if st.Effort == nil || *st.Effort != "xhigh" {
		t.Fatalf("effort = %v, want xhigh", st.Effort)
	}
	if st.Cwd == nil || *st.Cwd != "/work/repo" {
		t.Fatalf("cwd = %v, want /work/repo", st.Cwd)
	}
	if st.GitBranch == nil || *st.GitBranch != "main" {
		t.Fatalf("gitBranch = %v, want main", st.GitBranch)
	}
	if st.ContextTokens == nil || *st.ContextTokens != 42000 {
		t.Fatalf("contextTokens = %v, want 42000", st.ContextTokens)
	}
}

func TestCodexSettingsBeyondGiantSingleLineAndCompaction(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rollout-giant.jsonl")

	// A single >2 MiB tool-output line after turn_context, plus a compacted
	// event in the tail (which must keep contextTokens nil while still
	// recovering model/effort from before the giant line).
	var sb strings.Builder
	sb.WriteString(`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"s2","cwd":"/work/repo","git":{"branch":"main"}}}` + "\n")
	sb.WriteString(`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work/other","model":"gpt-6.3-astra","effort":"XHigh"}}` + "\n")
	sb.WriteString(`{"timestamp":"2026-12-27T19:00:02Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":99999}}}}` + "\n")
	sb.WriteString(`{"timestamp":"2026-12-27T19:01:00Z","type":"response_item","payload":{"type":"function_call_output","call_id":"big","output":"` + strings.Repeat("b", 3*1024*1024) + `"}}` + "\n")
	sb.WriteString(`{"timestamp":"2026-12-27T19:02:00Z","type":"compacted","payload":{"message":"summary"}}` + "\n")

	if err := os.WriteFile(file, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	tr := &Transcript{Path: file, Format: Codex}
	st, err := tr.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	if st.Model == nil || *st.Model != "gpt-6.3-astra" {
		t.Fatalf("model = %v, want gpt-6.3-astra", st.Model)
	}
	if st.Effort == nil || *st.Effort != "xhigh" {
		t.Fatalf("effort = %v, want xhigh", st.Effort)
	}
	if st.Cwd == nil || *st.Cwd != "/work/other" {
		t.Fatalf("cwd = %v, want /work/other", st.Cwd)
	}
	if st.GitBranch != nil {
		t.Fatalf("gitBranch = %q, want nil (cwd differs from session_meta)", *st.GitBranch)
	}
	if st.ContextTokens != nil {
		t.Fatalf("contextTokens = %v, want nil after compaction", *st.ContextTokens)
	}
}

func TestCodexSettingsTurnContextCollaborationModeEffort(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "rollout-collab.jsonl")
	data := strings.Join([]string{
		`{"timestamp":"2026-12-27T19:00:00Z","type":"session_meta","payload":{"id":"s3","cwd":"/work/repo"}}`,
		`{"timestamp":"2026-12-27T19:00:01Z","type":"turn_context","payload":{"cwd":"/work/repo","model":"gpt-6.3-astra","collaboration_mode":{"mode":"default","settings":{"model":"gpt-6.3-astra","reasoning_effort":"XHigh"}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := &Transcript{Path: file, Format: Codex}
	st, err := tr.AgentSettings()
	if err != nil {
		t.Fatal(err)
	}
	if st.Effort == nil || *st.Effort != "xhigh" {
		t.Fatalf("effort = %v, want xhigh", st.Effort)
	}
}
