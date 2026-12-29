package herdrtranscript

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A pi told to keep its sessions in another folder (`--session-dir`,
// PI_CODING_AGENT_DIR) is read from where it said its file is.
func TestFindPiTranscriptInAFolderOfTheUsersOwn(t *testing.T) {
	home, own := t.TempDir(), t.TempDir()
	file := filepath.Join(own, "2001-09-09T01-46-40-000Z_abc.jsonl")
	notes := filepath.Join(own, "notes.jsonl")
	for _, f := range []string{file, notes} {
		if err := os.WriteFile(f, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := PiSessionsDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for pid, r := range map[int][2]string{7: {"abc", file}, 8: {"other", notes}, 9: {"gone", filepath.Join(own, "x_gone.jsonl")}} {
		body := fmt.Sprintf(`{"v":1,"pid":%d,"sessionId":%q,"sessionFile":%q,"at":1}`, pid, r[0], r[1])
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"abc": file, "other": "", "gone": "", "none": ""} {
		if got := FindPiTranscript("id", id, home); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}

func TestSessionInDoesNotStealExternalWhenNotAlone(t *testing.T) {
	home := t.TempDir()
	cwd := "/work/proj"
	folder := PiFolder{Home: home, Cwd: cwd, Agent: "pi"}
	dir := filepath.Join(home, ".pi", "agent", "sessions", PiSessionDirName(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := float64(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixMilli())
	write := func(id string, at, mtime float64) {
		t.Helper()
		name := time.UnixMilli(int64(at)).UTC().Format("2006-01-02T15-04-05-000Z") + "_" + id + ".jsonl"
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`{"type":"session","id":"`+id+`"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := time.UnixMilli(int64(mtime))
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// Two sessions in the same cwd: an existing pane session and a newer external one.
	write("pane-own", base+1_000, base+5_000)
	write("ext-new", base+20_000, base+25_000)

	// When not alone and both sessions are unclaimed since `since`, SessionIn must not guess.
	if got := folder.SessionIn(base-60_000, map[string]bool{}, false, math.Inf(-1)); got != "" {
		t.Fatalf("two unclaimed sessions with alone=false: got %q, want empty", got)
	}

	// When both sessions are already marked non-owned/claimed and alone=false, SessionIn returns "".
	if got := folder.SessionIn(base-60_000, map[string]bool{"pane-own": true, "ext-new": true}, false, math.Inf(-1)); got != "" {
		t.Fatalf("both sessions excluded with alone=false: got %q, want empty", got)
	}

	// When not alone and an external session falls inside the 60s `since` slack
	// but was both created and last written before this pane's `writtenSince`,
	// SessionIn must not steal it.
	if got := folder.SessionIn(base-60_000, map[string]bool{"pane-own": true}, false, base+30_000); got != "" {
		t.Fatalf("pre-start external session with alone=false: got %q, want empty", got)
	}
}
