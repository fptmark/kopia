// Package email provides email notification support.
package email

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/smtp"
	"strings"

	"github.com/google/uuid"
	"github.com/pkg/errors"

	"github.com/kopia/kopia/notification/sender"
)

// ProviderType defines the type of the email notification provider.
const ProviderType = "email"

const defaultSMTPPort = 587

type emailProvider struct {
	opt Options
}

func (p *emailProvider) Send(_ context.Context, msg *sender.Message) error {
	var auth smtp.Auth

	if p.opt.SMTPUsername != "" {
		auth = smtp.PlainAuth(p.opt.SMTPIdentity, p.opt.SMTPUsername, p.opt.SMTPPassword, p.opt.SMTPServer)
	}

	var msgPayload []byte

	headers := []string{
		"Subject: " + msg.Subject,
		"From: " + p.opt.From,
		"To: " + p.opt.To,
	}

	if p.Format() == sender.FormatHTML {
		headers = append(headers,
			"MIME-version: 1.0;",
			"Content-Type: text/html; charset=\"UTF-8\";",
		)
	}

	for k, v := range msg.Headers {
		headers = append(headers, fmt.Sprintf("%v: %v", k, v))
	}

	// Every notification to the same From/To pair threads into one ongoing conversation in the
	// recipient's mail client: a fixed References/In-Reply-To anchor derived from that pair, plus a
	// fresh Message-Id per send. A template can still opt out by setting its own of these headers.
	if _, ok := msg.Headers["Message-Id"]; !ok {
		headers = append(headers, "Message-Id: "+p.newMessageID())
	}

	_, hasReferences := msg.Headers["References"]
	_, hasInReplyTo := msg.Headers["In-Reply-To"]

	if !hasReferences && !hasInReplyTo {
		threadID := p.threadID()
		headers = append(headers, "References: "+threadID, "In-Reply-To: "+threadID)
	}

	msgPayload = []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + msg.Body)

	//nolint:wrapcheck
	return smtp.SendMail(
		fmt.Sprintf("%v:%d", p.opt.SMTPServer, p.opt.SMTPPort),
		auth,
		p.opt.From,
		strings.Split(p.opt.To, ","),
		msgPayload)
}

// threadID is a stable Message-Id-shaped anchor shared by every message this provider sends, so mail
// clients group them into one conversation. It does not need to be, and never is, the Message-Id of an
// actual sent message -- References/In-Reply-To only need to agree across messages to thread them.
func (p *emailProvider) threadID() string {
	sum := sha256.Sum256([]byte(p.opt.From + "\x00" + p.opt.To))
	return fmt.Sprintf("<kopia-thread-%x@kopia.local>", sum[:8])
}

func (p *emailProvider) newMessageID() string {
	return fmt.Sprintf("<kopia-%s@kopia.local>", uuid.NewString())
}

func (p *emailProvider) Summary() string {
	return fmt.Sprintf("SMTP server: %q, Mail from: %q Mail to: %q Format: %q", p.opt.SMTPServer, p.opt.From, p.opt.To, p.Format())
}

func (p *emailProvider) Format() string {
	return p.opt.Format
}

func init() {
	sender.Register(ProviderType, func(ctx context.Context, options *Options) (sender.Provider, error) {
		if err := options.ApplyDefaultsAndValidate(ctx); err != nil {
			return nil, errors.Wrap(err, "invalid notification configuration")
		}

		return &emailProvider{
			opt: *options,
		}, nil
	})
}
