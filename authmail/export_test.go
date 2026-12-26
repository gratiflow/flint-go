package authmail

import (
	"context"
	"net"
	"net/smtp"

	"go.laravel.com/mail"
)

func DeliverOnConnForTest(ctx context.Context, t *SMTPTransport, conn net.Conn, email *mail.Email) error {
	raw, err := email.MIME(ctx)
	if err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, t.cfg.Host)
	if err != nil {
		return classifyPreDataSMTPError(err)
	}
	defer func() { _ = client.Close() }()
	return t.deliverClient(client, email, raw)
}

func EffectiveEncryptionForTest(t *SMTPTransport) string {
	return t.effectiveEncryption()
}
