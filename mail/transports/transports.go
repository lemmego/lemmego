// Package transports registers every built-in mail transport, so
// MAIL_MAILER can name any of them.
//
// Import it for its side effects:
//
//	import _ "lemmego.org/mail/transports"
//
// To link only the transport an application sends through, import that one
// package instead:
//
//	import _ "lemmego.org/mail/smtp"
package transports

import (
	_ "lemmego.org/mail/brevo"
	_ "lemmego.org/mail/mailgun"
	_ "lemmego.org/mail/postmark"
	_ "lemmego.org/mail/resend"
	_ "lemmego.org/mail/smtp"
)
