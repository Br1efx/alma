package email

import (
	"fmt"
	"testing"

	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestTestAccountTrimsWhitespace(t *testing.T) {
	h := newMailHarness(t, true)
	body := fmt.Sprintf(`{"imapHost":"  127.0.0.1 \u00a0","imapPort":%d,"imapSecure":false,"smtpHost":" 127.0.0.1 ","smtpPort":%d,"smtpSecure":false,"username":" %s ","password":%q}`,
		h.mock.imapPort, h.mock.smtpPort, mockUser, mockPass)
	if got := marshal(routetest.Want(t, h.reg, "POST", "/api/email/accounts/test", body, 200)); got != `{"imap":true,"smtp":true}` {
		t.Fatalf("trimmed test failed: %s", got)
	}

	// Whitespace-only username falls back to saved username when accountId is provided.
	h.addAccount(t, "em_trim", false, "  pw  ")
	body = fmt.Sprintf(`{"accountId":"em_trim","imapHost":" 127.0.0.1 ","imapPort":%d,"imapSecure":false,"smtpHost":" 127.0.0.1 ","smtpPort":%d,"smtpSecure":false,"username":"   "}`,
		h.mock.imapPort, h.mock.smtpPort)
	if got := marshal(routetest.Want(t, h.reg, "POST", "/api/email/accounts/test", body, 200)); got == `{"imap":true,"smtp":true}` {
		t.Fatalf("expected auth failure with mismatched saved password, got %s", got)
	}

	// Password with leading/trailing spaces is preserved as-is.
	body = fmt.Sprintf(`{"imapHost":"127.0.0.1","imapPort":%d,"imapSecure":false,"smtpHost":"127.0.0.1","smtpPort":%d,"smtpSecure":false,"username":%q,"password":" %s "}`,
		h.mock.imapPort, h.mock.smtpPort, mockUser, mockPass)
	if got := marshal(routetest.Want(t, h.reg, "POST", "/api/email/accounts/test", body, 200)); got == `{"imap":true,"smtp":true}` {
		t.Fatalf("expected padded password not to be trimmed, got %s", got)
	}

	// Saved account with padded password still authenticates when tested with whitespace-only username.
	h.addAccount(t, "em_saved", false, mockPass)
	body = fmt.Sprintf(`{"accountId":"em_saved","imapHost":" 127.0.0.1 ","imapPort":%d,"imapSecure":false,"smtpHost":" 127.0.0.1 ","smtpPort":%d,"smtpSecure":false,"username":"   "}`,
		h.mock.imapPort, h.mock.smtpPort)
	if got := marshal(routetest.Want(t, h.reg, "POST", "/api/email/accounts/test", body, 200)); got != `{"imap":true,"smtp":true}` {
		t.Fatalf("saved account test failed: %s", got)
	}
}
