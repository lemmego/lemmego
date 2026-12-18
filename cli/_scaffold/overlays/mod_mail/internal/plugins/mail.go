package plugins

import (
	"lemmego.org/app"
	"lemmego.org/mail"
	// Every built-in transport, so MAIL_MAILER can name smtp, mailgun,
	// postmark, resend or brevo. Import only the one you send through to
	// link nothing else.
	_ "lemmego.org/mail/transports"
)

// Mail registers the mailer. What it sends through, and from whom, is read
// from MAIL_* — see .env.example.
//
// With no MAIL_MAILER and no MAIL_HOST the log transport stays in place, and
// that is the right default rather than a placeholder: outside production it
// writes the rendered body as well as the envelope, so a verification link is
// readable in the log during development without a relay to send it through.
//
// An unknown MAIL_MAILER, or a transport missing its credentials, stops the
// boot. Falling back to the log would be quieter and worse: a typo in
// production would write every password reset to a log and send none of them.
func Mail() app.Provider {
	return &mail.Provider{}
}
