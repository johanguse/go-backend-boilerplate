package services

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSMTP is a minimal SMTP server that records the session.
type fakeSMTP struct {
	mu       sync.Mutex
	auth     string
	mailFrom string
	rcptTo   string
	data     string
	rejectAt string // command prefix to answer with 550
}

func (f *fakeSMTP) serve(t *testing.T, conn net.Conn) {
	t.Helper()
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	reply := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	reply("220 localhost ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(cmd)
		if f.rejectAt != "" && strings.HasPrefix(upper, f.rejectAt) {
			reply("550 5.7.1 rejected")
			continue
		}
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			reply("250-localhost")
			reply("250 AUTH PLAIN LOGIN")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			f.mu.Lock()
			f.auth = strings.TrimSpace(cmd[len("AUTH PLAIN"):])
			f.mu.Unlock()
			reply("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			f.mu.Lock()
			f.mailFrom = cmd
			f.mu.Unlock()
			reply("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			f.mu.Lock()
			f.rcptTo = cmd
			f.mu.Unlock()
			reply("250 OK")
		case upper == "DATA":
			reply("354 End data with <CR><LF>.<CR><LF>")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.data = b.String()
			f.mu.Unlock()
			reply("250 OK queued")
		case upper == "QUIT":
			reply("221 Bye")
			return
		default:
			reply("250 OK")
		}
	}
}

// newTestService wires the service to an in-memory fake server. PlainAuth
// only allows unencrypted connections to "localhost", which the fake uses.
func newTestService(t *testing.T, f *fakeSMTP) *EmailService {
	t.Helper()
	svc := NewEmailService(SMTPConfig{Host: "localhost", Port: 465, Password: "cf-token"},
		"noreply@example.com", "Acme", "https://app.example.com")
	svc.dial = func(_ context.Context, addr string, cfg *tls.Config) (net.Conn, error) {
		if addr != "localhost:465" || cfg.ServerName != "localhost" {
			t.Errorf("unexpected dial %s (server name %q)", addr, cfg.ServerName)
		}
		client, server := net.Pipe()
		go f.serve(t, server)
		return client, nil
	}
	return svc
}

func TestSendDeliversOverSMTP(t *testing.T) {
	f := &fakeSMTP{}
	svc := newTestService(t, f)

	err := svc.Send(t.Context(), "Jane <jane@example.com>", "Olá — welcome",
		`<p>Verify <a href="https://app.example.com/verify?token=abc">here</a>.</p>`)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	decoded, _ := base64.StdEncoding.DecodeString(f.auth)
	if got := string(decoded); got != "\x00api_token\x00cf-token" {
		t.Fatalf("AUTH PLAIN credentials = %q", got)
	}
	if !strings.Contains(f.mailFrom, "<noreply@example.com>") {
		t.Errorf("MAIL FROM = %q", f.mailFrom)
	}
	if !strings.Contains(f.rcptTo, "<jane@example.com>") {
		t.Errorf("RCPT TO = %q", f.rcptTo)
	}

	msg, err := mail.ReadMessage(strings.NewReader(f.data))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}
	if got := msg.Header.Get("From"); got != `"Acme" <noreply@example.com>` {
		t.Errorf("From = %q", got)
	}
	subject, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if subject != "Olá — welcome" {
		t.Errorf("Subject = %q", subject)
	}
	if msg.Header.Get("Message-ID") == "" || msg.Header.Get("Date") == "" {
		t.Error("missing Message-ID or Date header")
	}

	// Both alternatives present; the text part keeps the link target.
	_, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("next part: %v", err)
		}
		body, _ := io.ReadAll(p)
		types = append(types, p.Header.Get("Content-Type"))
		if strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") &&
			!strings.Contains(string(body), "here (https://app.example.com/verify?token=abc)") {
			t.Errorf("plain text part = %q", body)
		}
	}
	if len(types) != 2 {
		t.Fatalf("parts = %v", types)
	}
}

func TestSendReportsServerRejection(t *testing.T) {
	f := &fakeSMTP{rejectAt: "RCPT TO:"}
	svc := newTestService(t, f)
	err := svc.Send(t.Context(), "jane@example.com", "Hi", "<p>Hi</p>")
	if err == nil || !strings.Contains(err.Error(), "RCPT TO") {
		t.Fatalf("expected RCPT TO error, got %v", err)
	}
}

func TestSendLogsWhenNotConfigured(t *testing.T) {
	svc := NewEmailService(SMTPConfig{}, "noreply@example.com", "", "https://app.example.com")
	svc.dial = func(context.Context, string, *tls.Config) (net.Conn, error) {
		t.Fatal("must not connect without SMTP credentials")
		return nil, nil
	}
	if err := svc.Send(t.Context(), "jane@example.com", "Hi", "<p>Hi</p>"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if svc.SMTP.Host != DefaultSMTPHost || svc.SMTP.Port != DefaultSMTPPort || svc.SMTP.Username != DefaultSMTPUsername {
		t.Errorf("defaults not applied: %+v", svc.SMTP)
	}
}

func TestSendRejectsHeaderInjectionAndBadRecipients(t *testing.T) {
	svc := newTestService(t, &fakeSMTP{})
	if err := svc.Send(t.Context(), "jane@example.com", "Hi\r\nBcc: x@evil.test", "<p>x</p>"); !errors.Is(err, errHeaderInjection) {
		t.Fatalf("expected header injection error, got %v", err)
	}
	if err := svc.Send(t.Context(), "not-an-email", "Hi", "<p>x</p>"); err == nil {
		t.Fatal("expected invalid recipient error")
	}
}

func TestInvitationEscapesOrganizationName(t *testing.T) {
	f := &fakeSMTP{}
	svc := newTestService(t, f)
	if err := svc.SendInvitation(t.Context(), "jane@example.com", `<script>x</script>`, "tok"); err != nil {
		t.Fatalf("SendInvitation: %v", err)
	}
	// The subject is plain text; the HTML body must carry the escaped name.
	if strings.Contains(f.data, "<strong><script>") || !strings.Contains(f.data, "&lt;script&gt;") {
		t.Error("organization name was not HTML-escaped in the body")
	}
}

func TestSendRespectsTimeout(t *testing.T) {
	svc := NewEmailService(SMTPConfig{Host: "localhost", Password: "x", Timeout: 50 * time.Millisecond},
		"noreply@example.com", "", "")
	svc.dial = func(context.Context, string, *tls.Config) (net.Conn, error) {
		client, server := net.Pipe()
		go func() { time.Sleep(time.Second); _ = server.Close() }() // never greets
		return client, nil
	}
	start := time.Now()
	if err := svc.Send(t.Context(), "jane@example.com", "Hi", "<p>Hi</p>"); err == nil {
		t.Fatal("expected timeout error")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("timeout not enforced (%s)", time.Since(start))
	}
}
