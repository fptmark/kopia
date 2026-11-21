package notifyhub

import (
	"context"
	"strings"

	"github.com/pkg/errors"

	"github.com/kopia/kopia/notification/sender"
	"github.com/kopia/kopia/notification/sender/email"
)

// SMTPSettings is the mail server every "email" destination sends through. There is one, shared by every
// email destination -- a destination's own From overrides it only when set.
type SMTPSettings struct {
	Server   string `json:"server,omitempty"`
	Port     int    `json:"port,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from,omitempty"`
}

// validateSMTP rejects SMTP settings that could not be used to send the email destinations in ds.
func validateSMTP(smtp SMTPSettings, ds []Destination) error {
	needed := false

	for _, d := range ds {
		if d.Type == TypeEmail {
			needed = true
		}
	}

	if !needed {
		return nil
	}

	if smtp.Server == "" {
		return errors.New("an email destination needs an SMTP server (Preferences > Notifications > Email server)")
	}

	if !strings.Contains(smtp.From, "@") {
		return errors.New("the SMTP server needs a From address")
	}

	return nil
}

// smtpEmailProvider sends "email" destinations over SMTP (RFC 5321/5322) -- plain Go net/smtp, no OS-specific
// dependency, so it works the same on macOS, Windows and Linux. It defers to notification/sender/email, which
// already threads every message to the same recipient into one ongoing mail-client conversation.
type smtpEmailProvider struct {
	settingsPath string
}

func (p smtpEmailProvider) Send(ctx context.Context, d Destination, title, body string) error {
	set, err := LoadSettings(p.settingsPath)
	if err != nil {
		return errors.Wrap(err, "unable to read SMTP settings")
	}

	smtp := set.SMTP
	if smtp.Server == "" {
		return errors.New("no SMTP server is configured (Preferences > Notifications > Email server)")
	}

	from := strings.TrimSpace(d.From)
	if from == "" {
		from = smtp.From
	}

	s, err := sender.GetSender(ctx, d.ID, email.ProviderType, &email.Options{
		SMTPServer:   smtp.Server,
		SMTPPort:     smtp.Port,
		SMTPUsername: smtp.Username,
		SMTPPassword: smtp.Password,
		From:         from,
		To:           strings.TrimSpace(d.Target),
		Format:       sender.FormatPlainText,
	})
	if err != nil {
		return errors.Wrap(err, "unable to configure the SMTP sender")
	}

	return errors.Wrap(s.Send(ctx, &sender.Message{Subject: title, Body: body}), "unable to send email")
}

// BuiltinProviders are senders with no OS-specific dependency, available on every platform. Combine with
// SystemProviders (macOS-only today) for the full set a Hub should use.
func BuiltinProviders(settingsPath string) map[string]Provider {
	return map[string]Provider{TypeEmail: smtpEmailProvider{settingsPath: settingsPath}}
}
