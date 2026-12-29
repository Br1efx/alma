package app

import (
	"strings"
	"testing"
)

// TestEmailAutofillFollowsTyping: the hosts follow the address while it is
// typed one key at a time, and a host the user changed stays (Discord:
// Melvin — "user@g" froze the host at imap.g).
func TestEmailAutofillFollowsTyping(t *testing.T) {
	f := chNewEmailForm()
	for _, r := range "user@gmail.com" {
		f.email += string(r)
		f.chEmailFill()
	}
	if f.imapHost != "imap.gmail.com" || f.smtpHost != "smtp.gmail.com" || f.username != "user@gmail.com" {
		t.Fatalf("got imap=%q smtp=%q user=%q", f.imapHost, f.smtpHost, f.username)
	}
	f.imapHost = "imap.custom.net"
	f.email = "user@gmail.co"
	f.chEmailFill()
	if f.imapHost != "imap.custom.net" {
		t.Fatalf("user-set host overwritten: %q", f.imapHost)
	}
	if f.smtpHost != "smtp.gmail.co" {
		t.Fatalf("auto host not following: %q", f.smtpHost)
	}
}

func TestEmailHostInError(t *testing.T) {
	f := chNewEmailForm()
	f.imapHost, f.smtpHost = "imap.g", "smtp.g"
	got := chEmailHostMsg("IMAP: EOF; SMTP: getaddrinfo ENOTFOUND", f)
	if !strings.Contains(got, "IMAP imap.g:993: EOF") || !strings.Contains(got, "SMTP smtp.g:465: getaddrinfo") {
		t.Fatalf("got %q", got)
	}
}

func TestEmailAutofillTrimsWhitespace(t *testing.T) {
	f := chNewEmailForm()
	f.email = "  user@gmail.com  "
	f.chEmailFill()
	if f.imapHost != "imap.gmail.com" || f.smtpHost != "smtp.gmail.com" || f.username != "user@gmail.com" {
		t.Fatalf("got imap=%q smtp=%q user=%q", f.imapHost, f.smtpHost, f.username)
	}

	// Trailing space after '@' leaves hosts empty.
	f = chNewEmailForm()
	f.email = "user@ "
	f.chEmailFill()
	if f.imapHost != "" || f.smtpHost != "" || f.username != "user@" {
		t.Fatalf("got imap=%q smtp=%q user=%q", f.imapHost, f.smtpHost, f.username)
	}
}

func TestEmailPayloadTrimsWhitespacePreservesPassword(t *testing.T) {
	f := chNewEmailForm()
	f.name = "  Work  "
	f.email = "  user@gmail.com  "
	f.imapHost = "  imap.gmail.com  "
	f.imapPort = " 993 "
	f.smtpHost = "  smtp.gmail.com  "
	f.smtpPort = " 465 "
	f.username = "   "
	f.password = "  secret pass  "
	p := f.payload()
	if p["name"] != "Work" || p["email"] != "user@gmail.com" || p["imapHost"] != "imap.gmail.com" ||
		p["smtpHost"] != "smtp.gmail.com" || p["username"] != "user@gmail.com" ||
		p["imapPort"] != 993 || p["smtpPort"] != 465 {
		t.Fatalf("unexpected payload: %#v", p)
	}
	if p["password"] != "  secret pass  " {
		t.Fatalf("password altered: %q", p["password"])
	}

	f.name = "   "
	f.username = "  custom-user  "
	p = f.payload()
	if _, hasName := p["name"]; hasName {
		t.Fatalf("whitespace-only name should be omitted: %#v", p)
	}
	if p["username"] != "custom-user" {
		t.Fatalf("username not trimmed: %q", p["username"])
	}
}
