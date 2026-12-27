package email

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQuirkyIMAP is a minimal IMAP server whose UIDNEXT, UIDs, and command
// errors can be controlled to reproduce real-world server quirks such as QQ
// Mail reporting a UIDNEXT smaller than the actual highest UID in INBOX.
type fakeQuirkyIMAP struct {
	t *testing.T

	mu             sync.Mutex
	uidValidity    uint32
	selectUIDNext  uint32 // 0 omits [UIDNEXT ...] from SELECT
	statusUIDNext  uint32 // 0 omits UIDNEXT from STATUS
	messages       []quirkyMsg
	rejectSeqFetch bool
	rejectUIDProbe bool
	dropOnSeqFetch bool
	bodyFetches    []uint32
}

type quirkyMsg struct {
	uid  uint32
	body string
}

func newFakeQuirkyIMAP(t *testing.T, uidValidity, selectUIDNext, statusUIDNext uint32, msgs []quirkyMsg) (*fakeQuirkyIMAP, int) {
	t.Helper()
	s := &fakeQuirkyIMAP{
		t:             t,
		uidValidity:   uidValidity,
		selectUIDNext: selectUIDNext,
		statusUIDNext: statusUIDNext,
		messages:      append([]quirkyMsg(nil), msgs...),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serveConn(conn)
		}
	}()
	return s, ln.Addr().(*net.TCPAddr).Port
}

func (s *fakeQuirkyIMAP) addMessage(uid uint32, raw string) {
	s.mu.Lock()
	s.messages = append(s.messages, quirkyMsg{
		uid:  uid,
		body: strings.ReplaceAll(strings.ReplaceAll(raw, "\r\n", "\n"), "\n", "\r\n"),
	})
	s.mu.Unlock()
}

func (s *fakeQuirkyIMAP) fetchedBodies() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint32(nil), s.bodyFetches...)
}

func (s *fakeQuirkyIMAP) serveConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
	scan := bufio.NewScanner(conn)
	for scan.Scan() {
		line := scan.Text()
		tag, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		up := strings.ToUpper(rest)
		switch {
		case up == "CAPABILITY":
			fmt.Fprint(conn, "* CAPABILITY IMAP4rev1\r\n")
			fmt.Fprintf(conn, "%s OK CAPABILITY completed\r\n", tag)
		case strings.HasPrefix(up, "LOGIN "):
			fmt.Fprintf(conn, "%s OK LOGIN completed\r\n", tag)
		case strings.HasPrefix(up, "SELECT "):
			s.mu.Lock()
			n := len(s.messages)
			uv := s.uidValidity
			un := s.selectUIDNext
			s.mu.Unlock()
			fmt.Fprintf(conn, "* %d EXISTS\r\n", n)
			fmt.Fprintf(conn, "* OK [UIDVALIDITY %d]\r\n", uv)
			if un > 0 {
				fmt.Fprintf(conn, "* OK [UIDNEXT %d]\r\n", un)
			}
			fmt.Fprintf(conn, "%s OK [READ-WRITE] SELECT completed\r\n", tag)
		case strings.HasPrefix(up, "STATUS "):
			s.mu.Lock()
			un := s.statusUIDNext
			s.mu.Unlock()
			if un > 0 {
				fmt.Fprintf(conn, "* STATUS INBOX (UIDNEXT %d)\r\n", un)
			} else {
				fmt.Fprint(conn, "* STATUS INBOX ()\r\n")
			}
			fmt.Fprintf(conn, "%s OK STATUS completed\r\n", tag)
		case strings.HasPrefix(up, "FETCH "):
			s.handleSeqFetch(conn, tag, rest[len("FETCH "):])
		case strings.HasPrefix(up, "UID FETCH "):
			s.handleUIDFetch(conn, tag, rest[len("UID FETCH "):])
		case up == "LOGOUT":
			fmt.Fprint(conn, "* BYE logging out\r\n")
			fmt.Fprintf(conn, "%s OK LOGOUT completed\r\n", tag)
			return
		default:
			fmt.Fprintf(conn, "%s BAD unsupported %s\r\n", tag, rest)
		}
	}
}

func (s *fakeQuirkyIMAP) handleSeqFetch(conn net.Conn, tag, args string) {
	s.mu.Lock()
	drop := s.dropOnSeqFetch
	reject := s.rejectSeqFetch
	msgs := append([]quirkyMsg(nil), s.messages...)
	s.mu.Unlock()

	if drop {
		conn.Close()
		return
	}
	if reject {
		fmt.Fprintf(conn, "%s NO sequence fetch disabled\r\n", tag)
		return
	}
	seqStr, _, _ := strings.Cut(args, " ")
	var idx int
	if seqStr == "*" {
		idx = len(msgs)
	} else {
		n, err := strconv.Atoi(seqStr)
		if err != nil {
			fmt.Fprintf(conn, "%s BAD bad seq %s\r\n", tag, seqStr)
			return
		}
		idx = n
	}
	if idx >= 1 && idx <= len(msgs) {
		fmt.Fprintf(conn, "* %d FETCH (UID %d)\r\n", idx, msgs[idx-1].uid)
	}
	fmt.Fprintf(conn, "%s OK FETCH completed\r\n", tag)
}

func (s *fakeQuirkyIMAP) handleUIDFetch(conn net.Conn, tag, args string) {
	rangeStr, items, _ := strings.Cut(args, " ")
	wantBody := strings.Contains(strings.ToUpper(items), "BODY")

	s.mu.Lock()
	rejectProbe := s.rejectUIDProbe
	msgs := append([]quirkyMsg(nil), s.messages...)
	s.mu.Unlock()

	if !wantBody && rejectProbe {
		fmt.Fprintf(conn, "%s NO no matching messages\r\n", tag)
		return
	}
	startStr, _, _ := strings.Cut(rangeStr, ":")
	start, err := strconv.ParseUint(startStr, 10, 32)
	if err != nil {
		fmt.Fprintf(conn, "%s BAD bad uid range %s\r\n", tag, rangeStr)
		return
	}
	// Match all messages with UID >= start; if none match and mailbox is
	// non-empty, echo the highest-UID message per RFC 3501 N:* semantics.
	var matched []int
	maxIdx := -1
	for i, m := range msgs {
		if maxIdx == -1 || m.uid > msgs[maxIdx].uid {
			maxIdx = i
		}
		if uint64(m.uid) >= start {
			matched = append(matched, i)
		}
	}
	if len(matched) == 0 && maxIdx >= 0 {
		matched = []int{maxIdx}
	}
	for _, i := range matched {
		m := msgs[i]
		if wantBody {
			s.mu.Lock()
			s.bodyFetches = append(s.bodyFetches, m.uid)
			s.mu.Unlock()
			fmt.Fprintf(conn, "* %d FETCH (UID %d BODY[] {%d}\r\n%s)\r\n", i+1, m.uid, len(m.body), m.body)
		} else {
			fmt.Fprintf(conn, "* %d FETCH (UID %d)\r\n", i+1, m.uid)
		}
	}
	fmt.Fprintf(conn, "%s OK UID FETCH completed\r\n", tag)
}

func TestFirstSyncDoesNotFloodWhenUIDNextIsTooSmall(t *testing.T) {
	// Reproduce QQ Mail's quirk: INBOX holds historical messages up to UID
	// 5000, but both SELECT and STATUS report UIDNEXT = 150 (smaller than
	// existing UIDs).
	srv, port := newFakeQuirkyIMAP(t, 42, 150, 150, []quirkyMsg{
		{uid: 100, body: "From: old1@x\r\nSubject: old1\r\nMessage-ID: <old1@x>\r\n\r\nold1\r\n"},
		{uid: 250, body: "From: old2@x\r\nSubject: old2\r\nMessage-ID: <old2@x>\r\n\r\nold2\r\n"},
		{uid: 5000, body: "From: old3@x\r\nSubject: old3\r\nMessage-ID: <old3@x>\r\n\r\nold3\r\n"},
	})
	h := newMailHarness(t, false)
	exec(t, h.db, `INSERT INTO email_accounts (id, name, email, imap_host, imap_port, imap_secure, smtp_host, smtp_port, smtp_secure, username, password, enabled, notify, created_at, updated_at) VALUES ('em_qq', 'QQ', 'u@qq.com', '127.0.0.1', ?, 0, '127.0.0.1', ?, 0, ?, ?, 0, 1, '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`,
		port, h.mock.smtpPort, mockUser, mockPass)

	// 1. First sync: must seed last_uid = 5000 (not 149) and download 0 bodies.
	if n, err := h.mgr.CheckNow(context.Background(), "em_qq"); err != nil || n != 0 {
		t.Fatalf("first check: n=%d err=%v", n, err)
	}
	if got := h.count(t, `SELECT last_uid FROM email_accounts WHERE id = 'em_qq'`); got != 5000 {
		t.Fatalf("last_uid after first sync = %d, want 5000", got)
	}
	if got := len(srv.fetchedBodies()); got != 0 {
		t.Fatalf("first sync downloaded %d message bodies, want 0", got)
	}

	// 2. Second sync with no new mail: must ingest 0 historical messages.
	if n, err := h.mgr.CheckNow(context.Background(), "em_qq"); err != nil || n != 0 {
		t.Fatalf("second check: n=%d err=%v", n, err)
	}
	if got := h.count(t, `SELECT COUNT(*) FROM inbox_items WHERE account_id = 'em_qq'`); got != 0 {
		t.Fatalf("historical items ingested = %d, want 0", got)
	}

	// 3. A genuinely new email arrives (UID 5001): only UID 5001 is ingested.
	srv.addMessage(5001, "From: new@x\nSubject: fresh\nMessage-ID: <new@x>\n\nfresh body\n")
	if n, err := h.mgr.CheckNow(context.Background(), "em_qq"); err != nil || n != 1 {
		t.Fatalf("third check: n=%d err=%v", n, err)
	}
	if got := h.count(t, `SELECT last_uid FROM email_accounts WHERE id = 'em_qq'`); got != 5001 {
		t.Fatalf("last_uid after new mail = %d, want 5001", got)
	}
	if got := h.count(t, `SELECT COUNT(*) FROM inbox_items WHERE account_id = 'em_qq' AND message_id = '<new@x>'`); got != 1 {
		t.Fatalf("new mail rows = %d, want 1", got)
	}

	// 4. UIDVALIDITY rebuild with a too-small UIDNEXT also skips existing mail.
	srv.mu.Lock()
	srv.uidValidity = 99
	srv.selectUIDNext = 200
	srv.statusUIDNext = 200
	srv.messages = []quirkyMsg{
		{uid: 300, body: "From: rebuilt@x\r\nSubject: rebuilt\r\nMessage-ID: <rebuilt@x>\r\n\r\nrebuilt\r\n"},
		{uid: 8888, body: "From: rebuilt2@x\r\nSubject: rebuilt2\r\nMessage-ID: <rebuilt2@x>\r\n\r\nrebuilt2\r\n"},
	}
	srv.mu.Unlock()
	if n, err := h.mgr.CheckNow(context.Background(), "em_qq"); err != nil || n != 0 {
		t.Fatalf("uidvalidity reset check: n=%d err=%v", n, err)
	}
	if got := h.count(t, `SELECT last_uid FROM email_accounts WHERE id = 'em_qq'`); got != 8888 {
		t.Fatalf("last_uid after uidvalidity reset = %d, want 8888", got)
	}
	if n, err := h.mgr.CheckNow(context.Background(), "em_qq"); err != nil || n != 0 {
		t.Fatalf("post-reset check: n=%d err=%v", n, err)
	}
	if got := h.count(t, `SELECT COUNT(*) FROM inbox_items WHERE account_id = 'em_qq'`); got != 1 {
		t.Fatalf("total items after reset = %d, want 1 (no historical flood)", got)
	}
}

func TestHighWaterUIDEdgeCases(t *testing.T) {
	openAndMeasure := func(t *testing.T, srv *fakeQuirkyIMAP, port int) (uint32, error) {
		t.Helper()
		ic, merr := imapOpen(context.Background(), imapConfig{
			Host: "127.0.0.1", Port: port, Secure: false, User: mockUser, Pass: mockPass,
		})
		if merr != nil {
			t.Fatalf("imapOpen: %v", merr)
		}
		defer ic.close()
		if _, merr := ic.selectInbox(); merr != nil {
			t.Fatalf("selectInbox: %v", merr)
		}
		return ic.highWaterUID()
	}

	t.Run("select omits uidnext and status returns 1", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 0, 1, []quirkyMsg{{uid: 10}, {uid: 9200}})
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 9200 {
			t.Fatalf("got (%d, %v), want (9200, nil)", got, err)
		}
	})

	t.Run("out of order uids caught by uid probe", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 150, 150, []quirkyMsg{{uid: 9999}, {uid: 100}, {uid: 200}})
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 9999 {
			t.Fatalf("got (%d, %v), want (9999, nil)", got, err)
		}
	})

	t.Run("seq fetch rejected falls back to uid probe", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 150, 150, []quirkyMsg{{uid: 100}, {uid: 7777}})
		srv.rejectSeqFetch = true
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 7777 {
			t.Fatalf("got (%d, %v), want (7777, nil)", got, err)
		}
	})

	t.Run("uid probe NO ignored when seq fetch succeeded", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 150, 150, []quirkyMsg{{uid: 100}, {uid: 6543}})
		srv.rejectUIDProbe = true
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 6543 {
			t.Fatalf("got (%d, %v), want (6543, nil)", got, err)
		}
	})

	t.Run("deleted tail keeps higher uidnext minus one", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 12, 12, []quirkyMsg{{uid: 1}, {uid: 2}})
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 11 {
			t.Fatalf("got (%d, %v), want (11, nil)", got, err)
		}
	})

	t.Run("empty mailbox uses select or status uidnext", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 0, 50, nil)
		got, err := openAndMeasure(t, srv, port)
		if err != nil || got != 49 {
			t.Fatalf("got (%d, %v), want (49, nil)", got, err)
		}
	})

	t.Run("transport error during seq fetch aborts instead of persisting small uidnext", func(t *testing.T) {
		srv, port := newFakeQuirkyIMAP(t, 1, 150, 150, []quirkyMsg{{uid: 100}, {uid: 5000}})
		srv.dropOnSeqFetch = true
		if got, err := openAndMeasure(t, srv, port); err == nil {
			t.Fatalf("expected error on dropped connection, got cursor %d", got)
		}
	})
}
