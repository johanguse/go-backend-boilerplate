package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Cloudflare Email Service SMTP endpoint: implicit TLS only (no STARTTLS),
// username is the literal "api_token" and the password a Cloudflare API
// token with the "Email Sending: Edit" permission.
// https://developers.cloudflare.com/email-service/api/send-emails/smtp/
const (
	DefaultSMTPHost     = "smtp.mx.cloudflare.net"
	DefaultSMTPPort     = 465
	DefaultSMTPUsername = "api_token"
)

// SMTPConfig configures delivery. An empty Password means "not configured":
// emails are logged instead of sent (local development).
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	// Timeout bounds the whole SMTP session (dial through QUIT).
	Timeout time.Duration
}

// EmailService sends transactional emails through Cloudflare Email Service
// over SMTP (or logs them when SMTP is not configured).
type EmailService struct {
	SMTP        SMTPConfig
	FromEmail   string
	FromName    string
	FrontendURL string

	// dial opens the connection; replaced in tests.
	dial func(ctx context.Context, addr string, cfg *tls.Config) (net.Conn, error)
}

// NewEmailService constructs an EmailService. The sender domain must be
// onboarded to Cloudflare Email Sending.
func NewEmailService(smtpCfg SMTPConfig, fromEmail, fromName, frontendURL string) *EmailService {
	if smtpCfg.Host == "" {
		smtpCfg.Host = DefaultSMTPHost
	}
	if smtpCfg.Port == 0 {
		smtpCfg.Port = DefaultSMTPPort
	}
	if smtpCfg.Username == "" {
		smtpCfg.Username = DefaultSMTPUsername
	}
	if smtpCfg.Timeout == 0 {
		smtpCfg.Timeout = 15 * time.Second
	}
	return &EmailService{
		SMTP:        smtpCfg,
		FromEmail:   fromEmail,
		FromName:    fromName,
		FrontendURL: frontendURL,
		dial:        dialImplicitTLS,
	}
}

// Configured reports whether real delivery is enabled.
func (e *EmailService) Configured() bool { return e.SMTP.Password != "" }

func dialImplicitTLS(ctx context.Context, addr string, cfg *tls.Config) (net.Conn, error) {
	d := &tls.Dialer{Config: cfg}
	return d.DialContext(ctx, "tcp", addr)
}

// Send delivers an HTML email (with a plain-text alternative) or logs a dev
// preview when SMTP is not configured.
func (e *EmailService) Send(ctx context.Context, to, subject, htmlBody string) error {
	if !e.Configured() {
		slog.Info("email.dev_preview", "to", to, "subject", subject, "html_len", len(htmlBody))
		return nil
	}

	from := mail.Address{Name: e.FromName, Address: e.FromEmail}
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return fmt.Errorf("email: invalid recipient %q: %w", to, err)
	}
	msg, err := buildMessage(from, *rcpt, subject, htmlBody, time.Now())
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, e.SMTP.Timeout)
	defer cancel()
	if err := e.deliver(ctx, from.Address, rcpt.Address, msg); err != nil {
		slog.Error("email.send_failed", "to", rcpt.Address, "subject", subject, "error", err)
		return err
	}
	return nil
}

func (e *EmailService) deliver(ctx context.Context, from, to string, msg []byte) error {
	addr := net.JoinHostPort(e.SMTP.Host, strconv.Itoa(e.SMTP.Port))
	conn, err := e.dial(ctx, addr, &tls.Config{ServerName: e.SMTP.Host, MinVersion: tls.VersionTLS12})
	if err != nil {
		return fmt.Errorf("email: connect %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	client, err := smtp.NewClient(conn, e.SMTP.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("email: smtp handshake: %w", err)
	}
	defer func() { _ = client.Close() }()

	auth := smtp.PlainAuth("", e.SMTP.Username, e.SMTP.Password, e.SMTP.Host)
	if err := client.Auth(auth); err != nil {
		return fmt.Errorf("email: smtp auth: %w", err)
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("email: MAIL FROM: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return fmt.Errorf("email: RCPT TO: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("email: DATA: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		_ = w.Close()
		return fmt.Errorf("email: write message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("email: message rejected: %w", err)
	}
	return client.Quit()
}

var errHeaderInjection = errors.New("email: header value contains a line break")

// buildMessage renders an RFC 5322 multipart/alternative message (plain text
// + HTML, quoted-printable). Header values are checked for CR/LF so caller
// input can't inject headers.
func buildMessage(from, to mail.Address, subject, htmlBody string, now time.Time) ([]byte, error) {
	for _, v := range []string{from.Name, from.Address, to.Name, to.Address, subject} {
		if strings.ContainsAny(v, "\r\n") {
			return nil, errHeaderInjection
		}
	}
	boundary := randomToken(12)
	domain := from.Address[strings.LastIndex(from.Address, "@")+1:]

	var b bytes.Buffer
	header := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	header("From", from.String())
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", subject))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", fmt.Sprintf("<%s@%s>", randomToken(16), domain))
	header("MIME-Version", "1.0")
	header("Content-Type", fmt.Sprintf(`multipart/alternative; boundary="%s"`, boundary))
	b.WriteString("\r\n")

	for _, part := range []struct{ contentType, body string }{
		{"text/plain; charset=utf-8", htmlToText(htmlBody)},
		{"text/html; charset=utf-8", htmlBody},
	} {
		fmt.Fprintf(&b, "--%s\r\n", boundary)
		fmt.Fprintf(&b, "Content-Type: %s\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", part.contentType)
		qp := quotedprintable.NewWriter(&b)
		if _, err := qp.Write([]byte(part.body)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
		b.WriteString("\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}

var (
	reLinkTag  = regexp.MustCompile(`(?is)<a\s[^>]*href="([^"]*)"[^>]*>(.*?)</a>`)
	reBreakTag = regexp.MustCompile(`(?i)<(br|/p|/div|/h[1-6]|/li)\s*/?>`)
	reAnyTag   = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`[ \t]+`)
	reBlank    = regexp.MustCompile(`\n{3,}`)
)

// htmlToText produces the plain-text alternative (keeps link targets, which
// matter for verification and reset emails).
func htmlToText(s string) string {
	s = reLinkTag.ReplaceAllString(s, "$2 ($1)")
	s = reBreakTag.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = reSpaces.ReplaceAllString(s, " ")
	s = reBlank.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func randomToken(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// SendVerification sends an account verification link.
func (e *EmailService) SendVerification(ctx context.Context, to, token string) error {
	link := fmt.Sprintf("%s/verify-email?token=%s", e.FrontendURL, token)
	body := fmt.Sprintf(`<p>Welcome! Verify your email by clicking <a href="%s">here</a>.</p>`, link)
	return e.Send(ctx, to, "Verify your email address", body)
}

// SendPasswordReset sends a password reset link.
func (e *EmailService) SendPasswordReset(ctx context.Context, to, token string) error {
	link := fmt.Sprintf("%s/reset-password?token=%s", e.FrontendURL, token)
	body := fmt.Sprintf(`<p>Reset your password by clicking <a href="%s">here</a>. This link expires in 1 hour.</p>`, link)
	return e.Send(ctx, to, "Reset your password", body)
}

// SendOTP sends a 6-digit login code.
func (e *EmailService) SendOTP(ctx context.Context, to, code string) error {
	body := fmt.Sprintf(`<p>Your one-time sign-in code is <strong>%s</strong>. It expires in 10 minutes.</p>`, code)
	return e.Send(ctx, to, "Your sign-in code", body)
}

// SendInvitation sends an organization invite email.
func (e *EmailService) SendInvitation(ctx context.Context, to, orgName, token string) error {
	link := fmt.Sprintf("%s/accept-invitation?token=%s", e.FrontendURL, token)
	body := fmt.Sprintf(`<p>You have been invited to join <strong>%s</strong>. <a href="%s">Accept invitation</a>.</p>`,
		html.EscapeString(orgName), link)
	return e.Send(ctx, to, fmt.Sprintf("You're invited to join %s", orgName), body)
}
