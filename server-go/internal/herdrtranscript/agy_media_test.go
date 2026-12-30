package herdrtranscript

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func pbVarint(n uint64) []byte {
	var out []byte
	for n >= 0x80 {
		out = append(out, byte(n&0x7f)|0x80)
		n >>= 7
	}
	return append(out, byte(n))
}

func pbTagBytes(field uint64, body []byte) []byte {
	out := pbVarint(field*8 + 2)
	out = append(out, pbVarint(uint64(len(body)))...)
	return append(out, body...)
}

func pbTagVarint(field, val uint64) []byte {
	out := pbVarint(field * 8)
	return append(out, pbVarint(val)...)
}

func TestAgyUserMediaPureImageMixedAndText(t *testing.T) {
	dir := t.TempDir()
	img1 := filepath.Join(dir, "uploaded_media_1.png")
	img2 := filepath.Join(dir, "uploaded_media_2.jpg")
	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	jpgBytes := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0x49, 0x46}
	if err := os.WriteFile(img1, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img2, jpgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	fileURI2 := "file:///" + strings.TrimPrefix(filepath.ToSlash(img2), "/")

	transcriptPath := filepath.Join(dir, "transcript.jsonl")
	lines := []string{
		agyTestLine(t, map[string]any{
			"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-20T10:00:00Z",
			"content":    "<USER_REQUEST>\nhello text\n</USER_REQUEST>",
		}),
		agyTestLine(t, map[string]any{
			"step_index": 1, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-20T10:00:01Z", "content": "first reply",
		}),
		// Pure image with omitted content
		agyTestLine(t, map[string]any{
			"step_index": 2, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-20T10:00:02Z",
			"media":      []any{map[string]any{"mime_type": "image/png", "uri": img1}},
		}),
		agyTestLine(t, map[string]any{
			"step_index": 3, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-20T10:00:03Z", "content": "second reply",
		}),
		// Pure image with empty <USER_REQUEST> and file:// URI
		agyTestLine(t, map[string]any{
			"step_index": 4, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-20T10:00:04Z",
			"content":    "<USER_REQUEST>\n\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnow\n</ADDITIONAL_METADATA>",
			"media":      []any{map[string]any{"mime_type": "image/jpeg", "uri": fileURI2}},
		}),
		agyTestLine(t, map[string]any{
			"step_index": 5, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-20T10:00:05Z", "content": "third reply",
		}),
		// Image + text
		agyTestLine(t, map[string]any{
			"step_index": 6, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-20T10:00:06Z",
			"content":    "<USER_REQUEST>\nexplain this\n</USER_REQUEST>",
			"media":      []any{map[string]any{"mime_type": "image/png", "uri": img1}},
		}),
		agyTestLine(t, map[string]any{
			"step_index": 7, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-20T10:00:07Z", "content": "fourth reply",
		}),
		// Pure image whose backing file is missing falls back to placeholder text
		agyTestLine(t, map[string]any{
			"step_index": 8, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
			"created_at": "2026-12-20T10:00:08Z",
			"content":    "<USER_REQUEST>\n\n</USER_REQUEST>",
			"media":      []any{map[string]any{"mime_type": "image/png", "uri": filepath.Join(dir, "gone.png")}},
		}),
		agyTestLine(t, map[string]any{
			"step_index": 9, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": "2026-12-20T10:00:09Z", "content": "fifth reply",
		}),
	}
	if err := os.WriteFile(transcriptPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	imgStore := NewImageStore(filepath.Join(dir, "img"))
	tr := Transcript{Path: transcriptPath, Format: Agy, Images: imgStore}
	page, err := tr.ReadBefore(-1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 10 {
		t.Fatalf("got %d items, want 10: %s", len(page.Items), jsonx.MarshalString(ItemsJS(page.Items)))
	}
	// Pure text
	if page.Items[0].Kind != "user" || page.Items[0].Text != "hello text" || len(page.Items[0].Images) != 0 {
		t.Fatalf("item 0 (pure text) = %+v", page.Items[0])
	}
	// Pure image (omitted content)
	if page.Items[2].Kind != "user" || page.Items[2].Text != "" || len(page.Items[2].Images) != 1 {
		t.Fatalf("item 2 (pure image) = %+v", page.Items[2])
	}
	if page.Items[2].Images[0].MediaType != "image/png" || !strings.HasPrefix(page.Items[2].Images[0].URL, ImagePrefix) {
		t.Fatalf("item 2 image = %+v", page.Items[2].Images[0])
	}
	// Pure image (empty <USER_REQUEST> + file:// URI)
	if page.Items[4].Kind != "user" || page.Items[4].Text != "" || len(page.Items[4].Images) != 1 || page.Items[4].Images[0].MediaType != "image/jpeg" {
		t.Fatalf("item 4 (pure image file URI) = %+v", page.Items[4])
	}
	// Image + text
	if page.Items[6].Kind != "user" || page.Items[6].Text != "explain this" || len(page.Items[6].Images) != 1 {
		t.Fatalf("item 6 (image+text) = %+v", page.Items[6])
	}
	// Missing file fallback placeholder
	if page.Items[8].Kind != "user" || page.Items[8].Text != "[Image #1]" || len(page.Items[8].Images) != 0 {
		t.Fatalf("item 8 (missing image fallback) = %+v", page.Items[8])
	}
}

func TestAgyHistoryStepAndHeadWithMedia(t *testing.T) {
	root := t.TempDir()
	imgPath := filepath.Join(root, "shot.png")
	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	tsMsg := pbTagBytes(5, pbTagBytes(1, pbTagVarint(1, 1795600940)))
	mediaMsg := append(pbTagBytes(1, []byte("image/png")), pbTagBytes(5, []byte(imgPath))...)
	pureImagePayload := append(append(pbTagVarint(1, 14), tsMsg...), pbTagBytes(19, pbTagBytes(9, mediaMsg))...)
	mixedInput := append(pbTagBytes(2, []byte("看看这张图")), pbTagBytes(9, mediaMsg)...)
	mixedPayload := append(append(pbTagVarint(1, 14), tsMsg...), pbTagBytes(19, mixedInput)...)
	planPayload := append(append(pbTagVarint(1, 15), tsMsg...), pbTagBytes(20, pbTagBytes(1, []byte("saw image")))...)

	pureStep, err := AgyHistoryStep(0, 14, pureImagePayload)
	if err != nil || pureStep == nil {
		t.Fatalf("AgyHistoryStep pure image = %v, %v", pureStep, err)
	}
	if got := jsonx.MarshalString(pureStep); !strings.Contains(got, `"type":"USER_INPUT"`) || !strings.Contains(got, `"media":[{"mime_type":"image/png"`) {
		t.Fatalf("pureStep json = %s", got)
	}

	id := "90e506e6-e938-4f1b-8050-0726303d29ce"
	if err := os.MkdirAll(filepath.Join(root, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, "conversations", id+".db")
	db, err := sql.Open("sqlite3", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), "CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, step_payload BLOB)"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		idx, typ int
		payload  []byte
	}{
		{0, 14, pureImagePayload},
		{1, 15, planPayload},
		{2, 14, mixedPayload},
		{3, 15, planPayload},
	} {
		if _, err := db.ExecContext(context.Background(), "INSERT INTO steps (idx, step_type, status, step_payload) VALUES (?, ?, 3, ?)", r.idx, r.typ, r.payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	logsDir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(logsDir, "transcript.jsonl")
	line4 := agyTestLine(t, map[string]any{
		"step_index": 4, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
		"created_at": "2026-11-25T10:03:20Z",
		"content":    "<USER_REQUEST>\n纯文字\n</USER_REQUEST>",
	})
	if err := os.WriteFile(transcriptPath, []byte(line4+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tr := Transcript{Path: transcriptPath, Format: Agy, Images: NewImageStore(filepath.Join(root, "img"))}
	page, err := tr.ReadBefore(-1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 5 {
		t.Fatalf("got %d items, want 5", len(page.Items))
	}
	if page.Items[0].Kind != "user" || page.Items[0].Text != "" || len(page.Items[0].Images) != 1 {
		t.Fatalf("item 0 (head pure image) = %+v", page.Items[0])
	}
	if page.Items[2].Kind != "user" || page.Items[2].Text != "看看这张图" || len(page.Items[2].Images) != 1 {
		t.Fatalf("item 2 (head mixed) = %+v", page.Items[2])
	}
	if page.Items[4].Kind != "user" || page.Items[4].Text != "纯文字" || len(page.Items[4].Images) != 0 {
		t.Fatalf("item 4 (pure text) = %+v", page.Items[4])
	}
}
