package accounts

import (
	"context"
	"errors"
	"log/slog"
	"net/textproto"
	"slices"
	"time"

	gomail "github.com/wneessen/go-mail"
	gomailsmtp "github.com/wneessen/go-mail/smtp"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// lettre's default network timeout.
const smtpTimeout = 60 * time.Second

// effectiveSMTP is the saved mail server, else OWLEE_SMTP_*.
func effectiveSMTP(ctx context.Context, a *app.App) (platform.SMTPConfig, bool) {
	settings, err := loadInstance(ctx, a.DB, a.Config.AppKey)
	if err != nil {
		slog.Error("loading instance mail server", "error", err)
	} else if settings.smtp != nil {
		return settings.smtp.config(), true
	}
	if a.Config.SMTP != nil {
		return *a.Config.SMTP, true
	}
	return platform.SMTPConfig{}, false
}

// sendAccountMail sends registration, recovery, and invitation mail in the
// background, so the response time does not tell whether the address has an
// account. Tests read App.Outbox instead.
func sendAccountMail(ctx context.Context, a *app.App, to, subject, text string) {
	smtp, ok := effectiveSMTP(ctx, a)
	if !ok {
		slog.Warn("no mail server is configured, so an account mail was not sent", "subject", subject)
		return
	}
	if a.Outbox != nil {
		a.Outbox.Add(app.SentMail{To: to, Subject: subject, Text: text})
		return
	}
	app.Go("account mail", func() {
		if err := sendEmail(context.WithoutCancel(ctx), smtp, to, subject, text); err != nil {
			slog.Warn("sending an account mail failed", "error", err, "subject", subject)
		}
	})
}

func sendEmail(ctx context.Context, smtp platform.SMTPConfig, to, subject, text string) error {
	message := gomail.NewMsg()
	if err := message.From(smtp.From); err != nil {
		return &MailError{Reason: trimReason(err.Error())}
	}
	if err := message.To(to); err != nil {
		return &MailError{Reason: trimReason(err.Error())}
	}
	message.Subject(subject)
	message.SetBodyString(gomail.TypeTextPlain, text)
	options := []gomail.Option{
		gomail.WithPort(int(smtp.Port)),
		gomail.WithSSL(),
		gomail.WithTimeout(smtpTimeout),
	}
	if smtp.Username != nil && smtp.Password != nil {
		options = append(options,
			gomail.WithSMTPAuthCustom(&lettreAuth{smtp.Host, *smtp.Username, *smtp.Password, nil}))
	}
	client, err := gomail.NewClient(smtp.Host, options...)
	if err != nil {
		return &MailError{Reason: trimReason(err.Error())}
	}
	if err := client.DialAndSendWithContext(ctx, message); err != nil {
		return &MailError{Reason: trimReason(err.Error()), Transient: !permanentSMTP(err)}
	}
	return nil
}

// lettreAuth uses the first of PLAIN and LOGIN that the server offers, as
// lettre's DEFAULT_MECHANISMS, with names matched exactly as lettre parses
// EHLO. go-mail's auto-discovery may pick SCRAM or CRAM-MD5, which the Rust
// server never used.
type lettreAuth struct {
	host, username, password string
	chosen                   gomailsmtp.Auth
}

func (l *lettreAuth) Start(server *gomailsmtp.ServerInfo) (string, []byte, error) {
	switch {
	case slices.Contains(server.Auth, "PLAIN"):
		l.chosen = gomailsmtp.PlainAuth("", l.username, l.password, l.host, false)
	case slices.Contains(server.Auth, "LOGIN"):
		l.chosen = gomailsmtp.LoginAuth(l.username, l.password, l.host, false)
	default:
		return "", nil, errors.New("No compatible authentication mechanism was found")
	}
	return l.chosen.Start(server)
}

func (l *lettreAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	return l.chosen.Next(fromServer, more)
}

// permanentSMTP is a 5xx reply, which lettre calls permanent. Connection,
// TLS, and 4xx failures may pass on a later attempt.
func permanentSMTP(err error) bool {
	var send *gomail.SendError
	if errors.As(err, &send) && send.ErrorCode() >= 500 && send.ErrorCode() < 600 {
		return true
	}
	var reply *textproto.Error
	return errors.As(err, &reply) && reply.Code >= 500 && reply.Code < 600
}

func trimReason(reason string) string {
	runes := []rune(reason)
	if len(runes) > 500 {
		return string(runes[:500])
	}
	return reason
}
