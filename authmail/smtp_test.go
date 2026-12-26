package authmail_test

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.laravel.com/mail"

	"github.com/gratiflow/flint-go/authmail"
)

type smtpStubTransport struct {
	err error
}

func (s smtpStubTransport) Send(context.Context, *mail.Email) error { return s.err }

func TestTransportSenderPreservesRetryErrors(t *testing.T) {
	delivery := authmail.Delivery{
		ID:        "del-1",
		Event:     "admin.invite",
		To:        "admin@example.com",
		Subject:   "Welcome",
		Text:      "Hello",
		ExpiresAt: time.Now().Add(time.Minute),
	}

	sender := authmail.Transport(mail.Addr("noreply@example.com", "Flint"), smtpStubTransport{err: authmail.ErrRetry})
	if err := sender.Send(t.Context(), delivery); !errors.Is(err, authmail.ErrRetry) {
		t.Fatalf("expected ErrRetry, got %v", err)
	}

	timeoutRejection := &mail.RejectedError{Provider: "http", Status: http.StatusRequestTimeout}
	sender = authmail.Transport(mail.Addr("noreply@example.com", "Flint"), smtpStubTransport{err: timeoutRejection})
	if err := sender.Send(t.Context(), delivery); !errors.Is(err, authmail.ErrRetry) {
		t.Fatalf("expected 408 non-permanent rejection to return ErrRetry, got %v", err)
	}

	permRejection := &mail.RejectedError{Provider: "http", Status: http.StatusBadRequest}
	sender = authmail.Transport(mail.Addr("noreply@example.com", "Flint"), smtpStubTransport{err: permRejection})
	err := sender.Send(t.Context(), delivery)
	if err == nil || errors.Is(err, authmail.ErrRetry) || errors.Is(err, authmail.ErrUnknown) {
		t.Fatalf("expected 400 permanent rejection to return permanent error, got %v", err)
	}

	sender = authmail.Transport(mail.Addr("noreply@example.com", "Flint"), smtpStubTransport{err: errors.New("ambiguous eof")})
	if err := sender.Send(t.Context(), delivery); !errors.Is(err, authmail.ErrUnknown) {
		t.Fatalf("expected unknown error to return ErrUnknown, got %v", err)
	}
}

func TestSMTPTransportValidationAndClassification(t *testing.T) {
	if err := authmail.Laravel("smtp").Validate(); err != nil {
		t.Fatalf("expected Laravel(\"smtp\") to validate: %v", err)
	}
	bad := authmail.NewSMTPTransport(authmail.SMTPConfig{Host: "mail.example.com", Encryption: "invalid"})
	if err := bad.Validate(); err == nil {
		t.Fatal("expected invalid MAIL_ENCRYPTION to fail validation")
	}

	good := authmail.NewSMTPTransport(authmail.SMTPConfig{Host: "mail.example.com", Port: 465})
	if got := authmail.EffectiveEncryptionForTest(good); got != "tls" {
		t.Fatalf("expected port 465 default encryption tls, got %q", got)
	}
	starttls := authmail.NewSMTPTransport(authmail.SMTPConfig{Host: "mail.example.com", Port: 587})
	if got := authmail.EffectiveEncryptionForTest(starttls); got != "starttls" {
		t.Fatalf("expected port 587 default encryption starttls, got %q", got)
	}

	// Header CRLF injection must fail permanently before dialing.
	err := good.Send(t.Context(), &mail.Email{
		ID:      "id-1",
		From:    mail.Addr("noreply@example.com"),
		To:      []mail.Address{mail.Addr("admin@example.com")},
		Subject: "Hello\r\nBcc: attacker@evil.test",
		Text:    "Body",
	})
	var rej *mail.RejectedError
	if !errors.As(err, &rej) || !rej.Permanent() {
		t.Fatalf("expected permanent RejectedError for CRLF injection, got %v", err)
	}

	sample := &mail.Email{
		ID:      "id-2",
		From:    mail.Addr("noreply@example.com"),
		To:      []mail.Address{mail.Addr("admin@example.com")},
		Subject: "Hello",
		Text:    "Body",
	}
	plain := authmail.NewSMTPTransport(authmail.SMTPConfig{Host: "mail.example.com", Port: 25, Encryption: "none"})

	// Pre-DATA 451 -> ErrRetry.
	if err := runFakeSMTPPipe(t, plain, sample, "rcpt-451"); !errors.Is(err, authmail.ErrRetry) {
		t.Fatalf("expected pre-DATA 451 to wrap ErrRetry, got %v", err)
	}

	// Pre-DATA 550 -> permanent RejectedError.
	err = runFakeSMTPPipe(t, plain, sample, "rcpt-550")
	if !errors.As(err, &rej) || !rej.Permanent() {
		t.Fatalf("expected pre-DATA 550 to be permanent RejectedError, got %v", err)
	}

	// Post-DATA 450 -> ErrRetry.
	if err := runFakeSMTPPipe(t, plain, sample, "data-450"); !errors.Is(err, authmail.ErrRetry) {
		t.Fatalf("expected post-DATA 450 to return ErrRetry, got %v", err)
	}

	// Post-DATA abrupt EOF -> ErrUnknown.
	if err := runFakeSMTPPipe(t, plain, sample, "data-eof"); !errors.Is(err, authmail.ErrUnknown) {
		t.Fatalf("expected post-DATA EOF to return ErrUnknown, got %v", err)
	}

	// Successful delivery -> nil.
	if err := runFakeSMTPPipe(t, plain, sample, "ok"); err != nil {
		t.Fatalf("expected successful SMTP delivery, got %v", err)
	}
}

func runFakeSMTPPipe(t *testing.T, tr *authmail.SMTPTransport, email *mail.Email, mode string) error {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = serverConn.Close() }()
		serveFakeSMTPConn(serverConn, mode)
	}()
	err := authmail.DeliverOnConnForTest(t.Context(), tr, clientConn, email)
	_ = clientConn.Close()
	<-done
	return err
}

func serveFakeSMTPConn(conn net.Conn, mode string) {
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	writeLine := func(s string) {
		_, _ = rw.WriteString(s + "\r\n")
		_ = rw.Flush()
	}
	writeLine("220 test.local ESMTP")
	for {
		line, readErr := rw.ReadString('\n')
		if readErr != nil {
			return
		}
		if handleFakeSMTPCommand(rw, writeLine, strings.ToUpper(strings.TrimSpace(line)), mode) {
			return
		}
	}
}

func handleFakeSMTPCommand(rw *bufio.ReadWriter, writeLine func(string), upper, mode string) bool {
	switch {
	case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
		writeLine("250-test.local")
		writeLine("250 OK")
		return false
	case strings.HasPrefix(upper, "RCPT TO"):
		return respondFakeSMTPRcpt(writeLine, mode)
	case upper == "DATA":
		respondFakeSMTPData(rw, writeLine, mode)
		return true
	case upper == "QUIT":
		writeLine("221 bye")
		return true
	default:
		writeLine("250 OK")
		return false
	}
}

func respondFakeSMTPRcpt(writeLine func(string), mode string) bool {
	switch mode {
	case "rcpt-451":
		writeLine("451 try later")
		return true
	case "rcpt-550":
		writeLine("550 no such user")
		return true
	default:
		writeLine("250 OK")
		return false
	}
}

func respondFakeSMTPData(rw *bufio.ReadWriter, writeLine func(string), mode string) {
	writeLine("354 go ahead")
	for {
		dataLine, dErr := rw.ReadString('\n')
		if dErr != nil {
			return
		}
		if strings.TrimSpace(dataLine) == "." {
			break
		}
	}
	switch mode {
	case "data-450":
		writeLine("450 busy")
	case "data-eof":
		return
	default:
		writeLine("250 queued")
	}
}
