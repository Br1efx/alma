package feishubridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractReplyAttachmentsSpacesAndCJK(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	relPdf := "Library/Application Support/alma/workspaces/default/毛毛/数学/报告.pdf"
	absPdf := filepath.Join(home, filepath.FromSlash(relPdf))
	relPng := "Documents/My Charts/图表 1.png"
	absPng := filepath.Join(home, filepath.FromSlash(relPng))
	fakeDir := filepath.Join(home, "fake dir.pdf")

	if err := os.MkdirAll(filepath.Dir(absPdf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(absPng), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPdf, []byte("pdf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absPng, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	wantPdf := home + "/" + relPdf
	wantPng := home + "/" + relPng

	// Unquoted spaced CJK path keeps preceding prose intact.
	files, cleaned := extractReplyAttachments("Here is the file ~/"+relPdf, home)
	if len(files) != 1 || files[0] != wantPdf || cleaned != "Here is the file" {
		t.Fatalf("unquoted: files=%v cleaned=%q", files, cleaned)
	}

	// Quoted/backticked paths remove surrounding delimiters cleanly.
	files, cleaned = extractReplyAttachments("已生成 `~/"+relPdf+"` 和 \"~/"+relPng+"\" 请查收", home)
	if len(files) != 2 || files[0] != wantPdf || files[1] != wantPng || cleaned != "已生成 和 请查收" {
		t.Fatalf("quoted: files=%v cleaned=%q", files, cleaned)
	}

	// Non-existent path and directory with extension stay in text untouched.
	msg := "Missing ~/no/such file.pdf and dir ~/fake dir.pdf stay"
	files, cleaned = extractReplyAttachments(msg, home)
	if len(files) != 0 || cleaned != msg {
		t.Fatalf("missing/dir: files=%v cleaned=%q", files, cleaned)
	}

	// Chinese punctuation boundary around path.
	files, cleaned = extractReplyAttachments("已生成：~/"+relPdf+"。", home)
	if len(files) != 1 || files[0] != wantPdf || cleaned != "已生成：。" {
		t.Fatalf("cjk punct: files=%v cleaned=%q", files, cleaned)
	}

	// Duplicate path is stripped from both places and sent once.
	files, cleaned = extractReplyAttachments("Repeat ~/"+relPdf+" and ~/"+relPdf, home)
	if len(files) != 1 || files[0] != wantPdf || cleaned != "Repeat and" {
		t.Fatalf("repeat: files=%v cleaned=%q", files, cleaned)
	}

	// End-to-end deliver keeps prose and sends the attachment.
	f := &fakeRT{}
	b := newTestBot(t, f)
	g := &gen{channelID: "oc_1", threadID: "t1", accumulatedText: "Here is the file ~/" + relPdf}
	b.gens["t1"] = g
	if attempted, err := b.deliver(g, "t1"); err != nil || !attempted {
		t.Fatalf("deliver: attempted=%v err=%v", attempted, err)
	}
	calls := strings.Join(f.take(), "\n")
	if !strings.Contains(calls, `sendMessageWithOutcome ["oc_1","Here is the file"`) {
		t.Fatalf("expected prose preserved, calls:\n%s", calls)
	}
	if !strings.Contains(calls, `sendFile ["oc_1",`) || !strings.Contains(calls, `报告.pdf`) {
		t.Fatalf("expected sendFile with CJK spaced path, calls:\n%s", calls)
	}
}
