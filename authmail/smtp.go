package authmail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/mail"
)

const (
	smtpProviderName   = "smtp"
	smtpEncTLS         = "tls"
	smtpEncSSL         = "ssl"
	smtpEncStartTLS    = "starttls"
	smtpEncNone        = "none"
	defaultSMTPPort    = 587
	implicitTLSPort    = 465
	defaultSMTPTimeout = 15 * time.Second
)

// SMTPConfig configures the built-in SMTP transport for Flint auth mail and
// Laravel mailers.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	// Encryption selects the transport security mode:
	//   - "tls" or "ssl": implicit TLS (default when Port == 465)
	//   - "starttls": required STARTTLS upgrade (default when Port != 465)
	//   - "none": plaintext SMTP (for local development servers such as Mailpit)
	Encryption string
	Timeout    time.Duration
	TLSConfig  *tls.Config
	HelloHost  string
}

// SMTPFromEnv reads standard Laravel SMTP environment variables
// (MAIL_HOST, MAIL_PORT, MAIL_USERNAME, MAIL_PASSWORD, MAIL_ENCRYPTION).
func SMTPFromEnv(getenv func(string) string) SMTPConfig {
	if getenv == nil {
		getenv = os.Getenv
	}
	port := 0
	if raw := strings.TrimSpace(getenv("MAIL_PORT")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			port = parsed
		}
	}
	return SMTPConfig{
		Host:       strings.TrimSpace(getenv("MAIL_HOST")),
		Port:       port,
		Username:   getenv("MAIL_USERNAME"),
		Password:   getenv("MAIL_PASSWORD"),
		Encryption: strings.ToLower(strings.TrimSpace(getenv("MAIL_ENCRYPTION"))),
	}
}

var (
	smtpEnvMu sync.RWMutex
	smtpEnvs  = map[*config.Config]SMTPConfig{}
)

// BindSMTPEnv records SMTP environment settings loaded from Laravel's registrar
// so authmail.Laravel("smtp") can resolve them without leaking across apps.
func BindSMTPEnv(app *config.Config, cfg SMTPConfig) {
	if app == nil {
		return
	}
	smtpEnvMu.Lock()
	smtpEnvs[app] = cfg
	smtpEnvMu.Unlock()
}

func resolveSMTPEnv(app *config.Config) SMTPConfig {
	smtpEnvMu.RLock()
	cfg, ok := smtpEnvs[app]
	smtpEnvMu.RUnlock()
	if ok && cfg.Host != "" {
		return cfg
	}
	return SMTPFromEnv(os.Getenv)
}

// SMTP adapts an SMTPConfig into an authmail.Sender that binds MAIL_FROM_ADDRESS
// and MAIL_FROM_NAME from the application's Laravel configuration.
func SMTP(cfg SMTPConfig) Sender {
	return FromConfig(NewSMTPTransport(cfg))
}

// SMTPTransport implements go.laravel.com/mail.Transport over SMTP with implicit
// TLS, required STARTTLS, or explicit plaintext (Encryption: "none").
type SMTPTransport struct {
	cfg SMTPConfig
}

var _ mail.Transport = (*SMTPTransport)(nil)

// NewSMTPTransport creates a reusable SMTP mail.Transport.
func NewSMTPTransport(cfg SMTPConfig) *SMTPTransport {
	copied := cfg
	copied.Host = strings.TrimSpace(cfg.Host)
	copied.Encryption = strings.ToLower(strings.TrimSpace(cfg.Encryption))
	copied.HelloHost = strings.TrimSpace(cfg.HelloHost)
	if cfg.TLSConfig != nil {
		copied.TLSConfig = cfg.TLSConfig.Clone()
	}
	return &SMTPTransport{cfg: copied}
}

// Validate checks that the SMTP configuration is structurally valid.
func (t *SMTPTransport) Validate() error {
	if t == nil {
		return errors.New("flint: SMTP transport is required")
	}
	if t.cfg.Host == "" || strings.ContainsAny(t.cfg.Host, "\r\n ") {
		return errors.New("flint: MAIL_HOST is required for SMTP transport")
	}
	port := t.effectivePort()
	if port <= 0 || port > 65535 {
		return errors.New("flint: MAIL_PORT must be between 1 and 65535")
	}
	if t.cfg.Timeout < 0 {
		return errors.New("flint: SMTP timeout must not be negative")
	}
	switch t.cfg.Encryption {
	case "", smtpEncTLS, smtpEncSSL, smtpEncStartTLS, smtpEncNone:
		return nil
	default:
		return errors.New("flint: MAIL_ENCRYPTION must be tls, ssl, starttls, or none")
	}
}

func (t *SMTPTransport) effectivePort() int {
	if t.cfg.Port != 0 {
		return t.cfg.Port
	}
	if t.cfg.Encryption == smtpEncTLS || t.cfg.Encryption == smtpEncSSL {
		return implicitTLSPort
	}
	return defaultSMTPPort
}

func (t *SMTPTransport) effectiveEncryption() string {
	if t.cfg.Encryption != "" {
		return t.cfg.Encryption
	}
	if t.effectivePort() == implicitTLSPort {
		return smtpEncTLS
	}
	return smtpEncStartTLS
}

func (t *SMTPTransport) effectiveTimeout() time.Duration {
	if t.cfg.Timeout > 0 {
		return t.cfg.Timeout
	}
	return defaultSMTPTimeout
}

func (t *SMTPTransport) tlsConfig() *tls.Config {
	var base *tls.Config
	if t.cfg.TLSConfig != nil {
		base = t.cfg.TLSConfig.Clone()
	} else {
		base = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if base.ServerName == "" {
		base.ServerName = t.cfg.Host
	}
	if base.MinVersion == 0 {
		base.MinVersion = tls.VersionTLS12
	}
	return base
}

// Send delivers email over SMTP, classifying pre-DATA network/4xx failures as
// retryable (ErrRetry), 5xx rejections as permanent (*mail.RejectedError), and
// post-DATA write/close ambiguity as ErrUnknown.
func (t *SMTPTransport) Send(ctx context.Context, email *mail.Email) error {
	if err := t.Validate(); err != nil {
		return &mail.RejectedError{Provider: smtpProviderName, Status: http.StatusBadRequest, Err: err}
	}
	if err := validateSMTPEmail(email); err != nil {
		return &mail.RejectedError{Provider: smtpProviderName, Status: http.StatusBadRequest, Err: err}
	}
	raw, err := email.MIME(ctx)
	if err != nil {
		return &mail.RejectedError{Provider: smtpProviderName, Status: http.StatusBadRequest, Err: err}
	}

	client, conn, err := t.dialClient(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = client.Close()
		_ = conn.Close()
	}()

	return t.deliverClient(client, email, raw)
}

func (t *SMTPTransport) deliverClient(client *smtp.Client, email *mail.Email, raw []byte) error {
	if err := t.negotiateClient(client); err != nil {
		return err
	}
	if err := client.Mail(email.From.Email); err != nil {
		return classifyPreDataSMTPError(err)
	}
	for _, list := range [][]mail.Address{email.To, email.CC, email.BCC} {
		for _, recipient := range list {
			if err := client.Rcpt(recipient.Email); err != nil {
				return classifyPreDataSMTPError(err)
			}
		}
	}
	wc, err := client.Data()
	if err != nil {
		return classifyPreDataSMTPError(err)
	}
	if _, err := wc.Write(raw); err != nil {
		_ = wc.Close()
		return classifyPostDataSMTPError(err)
	}
	if err := wc.Close(); err != nil {
		return classifyPostDataSMTPError(err)
	}
	_ = client.Quit()
	return nil
}

func (t *SMTPTransport) dialClient(ctx context.Context) (*smtp.Client, net.Conn, error) {
	deadline := time.Now().Add(t.effectiveTimeout())
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	addr := net.JoinHostPort(t.cfg.Host, strconv.Itoa(t.effectivePort()))
	enc := t.effectiveEncryption()

	var (
		conn net.Conn
		err  error
	)
	dialer := &net.Dialer{Timeout: t.effectiveTimeout()}
	if enc == smtpEncTLS || enc == smtpEncSSL {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: t.tlsConfig()}
		conn, err = tlsDialer.DialContext(dialCtx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: smtp dial failed", ErrRetry)
	}
	_ = conn.SetDeadline(deadline)

	client, err := smtp.NewClient(conn, t.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, nil, classifyPreDataSMTPError(err)
	}
	return client, conn, nil
}

func (t *SMTPTransport) negotiateClient(client *smtp.Client) error {
	if t.cfg.HelloHost != "" {
		if err := client.Hello(t.cfg.HelloHost); err != nil {
			return classifyPreDataSMTPError(err)
		}
	}
	if t.effectiveEncryption() == smtpEncStartTLS {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return fmt.Errorf("%w: smtp server does not advertise STARTTLS", ErrRetry)
		}
		if err := client.StartTLS(t.tlsConfig()); err != nil {
			return classifyPreDataSMTPError(err)
		}
	}
	if t.cfg.Username != "" {
		auth := smtp.PlainAuth("", t.cfg.Username, t.cfg.Password, t.cfg.Host)
		if err := client.Auth(auth); err != nil {
			return classifyPreDataSMTPError(err)
		}
	}
	return nil
}

func validateSMTPEmail(email *mail.Email) error {
	if email == nil {
		return errors.New("email is required")
	}
	if hasCRLF(email.From.Email) || hasCRLF(email.From.Name) || !bareEmail(email.From.Email) {
		return errors.New("invalid sender address")
	}
	if hasCRLF(email.Subject) || hasCRLF(email.ID) {
		return errors.New("invalid email header")
	}
	for _, list := range [][]mail.Address{email.To, email.CC, email.BCC, email.ReplyTo} {
		for _, addr := range list {
			if hasCRLF(addr.Email) || hasCRLF(addr.Name) || !bareEmail(addr.Email) {
				return errors.New("invalid recipient address")
			}
		}
	}
	if len(email.To)+len(email.CC)+len(email.BCC) == 0 {
		return errors.New("at least one recipient is required")
	}
	for k, v := range email.Headers {
		if hasCRLF(k) || hasCRLF(v) {
			return errors.New("invalid custom email header")
		}
	}
	return nil
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func classifyPreDataSMTPError(err error) error {
	if tp, ok := errors.AsType[*textproto.Error](err); ok {
		if tp.Code >= 500 && tp.Code < 600 {
			return &mail.RejectedError{
				Provider: smtpProviderName,
				Status:   http.StatusBadRequest,
				Err:      fmt.Errorf("smtp permanent rejection (%d)", tp.Code),
			}
		}
		if tp.Code >= 400 && tp.Code < 500 {
			return fmt.Errorf("%w: smtp temporary failure (%d)", ErrRetry, tp.Code)
		}
	}
	return fmt.Errorf("%w: smtp transport error", ErrRetry)
}

func classifyPostDataSMTPError(err error) error {
	if tp, ok := errors.AsType[*textproto.Error](err); ok {
		if tp.Code >= 500 && tp.Code < 600 {
			return &mail.RejectedError{
				Provider: smtpProviderName,
				Status:   http.StatusBadRequest,
				Err:      fmt.Errorf("smtp permanent rejection (%d)", tp.Code),
			}
		}
		if tp.Code >= 400 && tp.Code < 500 {
			return fmt.Errorf("%w: smtp temporary failure (%d)", ErrRetry, tp.Code)
		}
	}
	return ErrUnknown
}
