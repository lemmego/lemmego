package plugins

import (
	"fmt"
	"time"

	"lemmego.org/app"
	"lemmego.org/config"
	"lemmego.org/mail"
	"lemmego.org/mail/mailgun"
	"lemmego.org/mail/postmark"
	"lemmego.org/mail/resend"
	mailsmtp "lemmego.org/mail/smtp"
)

// Mail registers the mailer.
//
// With no MAIL_MAILER and no MAIL_HOST the log transport stays in place, and
// that is the right default rather than a placeholder: outside production it
// writes the rendered body as well as the envelope, so a verification link is
// readable in the log during development without a relay to send it through.
// A transport that silently dropped the body instead reads as a broken
// feature.
func Mail() app.Provider {
	return &mail.Provider{
		Transport: mailTransport(),
		From: mail.Address{
			Name:  config.MustEnv("MAIL_FROM_NAME", config.MustEnv("APP_NAME", "Lemmego")),
			Email: config.MustEnv("MAIL_FROM_ADDRESS", "hello@example.com"),
		},
		// Where the bodies live. A template is looked up by base name, and a
		// locale subdirectory overrides the base one — so resources/mail/fr/
		// needs only the bodies actually translated.
		Templates: config.MustEnv("MAIL_TEMPLATES", "resources/mail"),
	}
}

// mailTransport picks the transport MAIL_MAILER names.
//
// Left empty it is smtp when MAIL_HOST is set and the log transport when it
// is not, which is what this project did before MAIL_MAILER existed. Nil
// leaves the log transport in place: rather than a zero-valued SMTP transport,
// because one configured with no host fails on every send at the point where
// somebody is waiting for a password reset.
//
// An unknown name stops the boot. Falling back to the log would be quieter
// and worse: a typo in production would write every password reset to a log
// and send none of them.
func mailTransport() mail.Transport {
	mailer := config.MustEnv("MAIL_MAILER", "")
	if mailer == "" && config.MustEnv("MAIL_HOST", "") != "" {
		mailer = "smtp"
	}

	switch mailer {
	case "", "log":
		return nil
	case "smtp":
		return mailsmtp.New(mailsmtp.Config{
			Host:       config.MustEnv("MAIL_HOST", ""),
			Port:       config.MustEnv("MAIL_PORT", 587),
			Username:   config.MustEnv("MAIL_USERNAME", ""),
			Password:   config.MustEnv("MAIL_PASSWORD", ""),
			Encryption: config.MustEnv("MAIL_ENCRYPTION", ""),
			LocalName:  config.MustEnv("MAIL_EHLO_DOMAIN", ""),
			// A relay that accepts the connection and then never answers
			// would otherwise hold the request open for as long as it liked.
			Timeout: 10 * time.Second,
		})
	// The HTTP APIs, for a host that blocks outbound SMTP on every port.
	case "mailgun":
		return mailgun.New(mailgun.Config{
			Domain:   config.MustEnv("MAILGUN_DOMAIN", ""),
			APIKey:   config.MustEnv("MAILGUN_SECRET", ""),
			Endpoint: config.MustEnv("MAILGUN_ENDPOINT", ""),
		})
	case "postmark":
		return postmark.New(postmark.Config{
			ServerToken:   config.MustEnv("POSTMARK_TOKEN", ""),
			MessageStream: config.MustEnv("POSTMARK_MESSAGE_STREAM", ""),
		})
	case "resend":
		return resend.New(resend.Config{APIKey: config.MustEnv("RESEND_KEY", "")})
	}
	panic(fmt.Sprintf("mail: MAIL_MAILER=%q is not one of log, smtp, mailgun, postmark or resend", mailer))
}
