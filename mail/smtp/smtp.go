// Package smtp delivers mail over SMTP.
package smtp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strings"
	"time"

	"lemmego.org/mail"
)

// Config describes the relay.
type Config struct {
	Host     string
	Port     int
	Username string
	Password string
	// Encryption is "tls" for implicit TLS (port 465), "starttls" to upgrade
	// an open connection (587), or "none".
	Encryption string
	// Timeout bounds the whole conversation. A relay having a slow minute
	// must not hold a worker indefinitely.
	Timeout time.Duration
	// InsecureSkipVerify disables certificate verification. It exists for a
	// local relay with a self-signed certificate and for nothing else —
	// against a real relay it makes the TLS pointless, since an interceptor
	// can present any certificate and read every message.
	InsecureSkipVerify bool
	// LocalName is the name this client gives in EHLO. Left empty it is
	// "localhost", which is net/smtp's default and which some relays and
	// most spam filters score against: a server introducing itself as
	// localhost from a public address is either misconfigured or lying.
	LocalName string
	// Auth overrides how the transport authenticates. Left nil, a Username
	// makes it pick from what the relay advertises — PLAIN, then LOGIN, then
	// CRAM-MD5 — with Username and Password. Set it for anything else, such
	// as XOAuth2 for a mailbox that no longer accepts a password.
	Auth smtp.Auth
}

// Transport sends over SMTP.
type Transport struct{ cfg Config }

// init registers this transport as MAIL_MAILER=smtp, built from the
// resolved *mail.Config.
func init() {
	mail.RegisterTransport("smtp", func(cfg *mail.Config) (mail.Transport, error) {
		return New(Config{
			Host:       cfg.SMTP.Host,
			Port:       cfg.SMTP.Port,
			Username:   cfg.SMTP.Username,
			Password:   cfg.SMTP.Password,
			Encryption: cfg.SMTP.Encryption,
			LocalName:  cfg.SMTP.EHLODomain,
			Timeout:    cfg.SMTP.Timeout,
		}), nil
	})
}

// New returns an SMTP transport.
func New(cfg Config) *Transport {
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.Encryption == "" {
		cfg.Encryption = encryptionForPort(cfg.Port)
	}
	return &Transport{cfg: cfg}
}

// encryptionForPort guesses the mode from the port, for a Config that did not
// say.
//
// 465 is implicit TLS and 587 is STARTTLS, which is the pair everyone knows.
// 2465 and 2587 are the same two shifted, and they are not obscure: a cloud
// platform that blocks outbound SMTP to stop its customers sending spam
// blocks 25, 465 and 587, so the alternates are what every relay publishes
// for people deploying there — and therefore exactly what somebody reaches
// for after a dial to 465 times out.
//
// Guessing STARTTLS for 2465 is the bad failure. The server is waiting for a
// TLS ClientHello and gets a plaintext EHLO, so there is no clean refusal to
// read: it hangs until something times out, which looks identical to the
// blocked port that sent you there in the first place.
func encryptionForPort(port int) string {
	switch port {
	case 465, 2465:
		return "tls"
	default:
		return "starttls"
	}
}

// ErrNoHost means the transport was built with no relay to talk to.
var ErrNoHost = errors.New("smtp: no host is configured")

// Send delivers the message, or reports why it did not.
//
// An error means nobody received it. A refused recipient therefore aborts the
// whole message before DATA rather than sending to the others: a partial
// delivery reported as a failure would be retried, and everyone who did get
// it would get it again. Every refused recipient is reported, not just the
// first, in a *RejectedError.
//
// A refusal the relay calls permanent — a 5xx reply to a recipient or to the
// message itself — is marked with mail.Permanent, so a queued send fails at
// once instead of retrying a mailbox that does not exist. A 5xx to AUTH or
// MAIL FROM is not marked: those are about this account's configuration
// rather than this message, and once someone fixes the configuration the
// queued mail should still go out.
func (t *Transport) Send(ctx context.Context, m *mail.Message) error {
	if t.cfg.Host == "" {
		return ErrNoHost
	}
	// Refused here, before a relay is dialled, rather than halfway through
	// a conversation with one.
	if err := m.Validate(); err != nil {
		return err
	}
	// Assigned before writing, so the message carries it and the caller can
	// read it back off m once Send returns.
	m.EnsureMessageID()

	ctx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()

	client, err := t.dial(ctx)
	if err != nil {
		return err
	}
	defer client.Close()

	if t.cfg.LocalName != "" {
		if err := client.Hello(t.cfg.LocalName); err != nil {
			return fmt.Errorf("smtp: EHLO: %w", err)
		}
	}

	if t.cfg.Encryption == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{
				ServerName:         t.cfg.Host,
				InsecureSkipVerify: t.cfg.InsecureSkipVerify,
			}); err != nil {
				return fmt.Errorf("smtp: starttls: %w", err)
			}
		} else {
			// Refuse rather than fall back to plaintext. A relay that has
			// stopped offering STARTTLS is as likely to be an interceptor
			// that stripped it as a misconfiguration.
			return errors.New("smtp: the relay does not offer STARTTLS; refusing to send credentials in the clear")
		}
	}

	auth, err := t.auth(client)
	if err != nil {
		return err
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp: authenticating: %w", err)
		}
	}

	if err := client.Mail(m.From.Email); err != nil {
		return fmt.Errorf("smtp: MAIL FROM: %w", err)
	}
	var rejected RejectedError
	for _, recipient := range m.Recipients() {
		if err := client.Rcpt(recipient); err != nil {
			var reply *textproto.Error
			if !errors.As(err, &reply) {
				// Not a refusal but a broken conversation: nothing after
				// it can be trusted, so there is nothing to collect.
				return fmt.Errorf("smtp: RCPT TO %s: %w", recipient, err)
			}
			rejected.Rejections = append(rejected.Rejections, Rejection{Recipient: recipient, Err: reply})
		}
	}
	if len(rejected.Rejections) > 0 {
		if rejected.permanent() {
			return mail.Permanent(&rejected)
		}
		return &rejected
	}

	writer, err := client.Data()
	if err != nil {
		return classify(fmt.Errorf("smtp: DATA: %w", err))
	}
	if _, err := m.WriteTo(writer); err != nil {
		return fmt.Errorf("smtp: writing the message: %w", err)
	}
	// Close is where the relay answers for the message itself — the reply
	// to the final dot — so a refusal of the content arrives here.
	if err := writer.Close(); err != nil {
		return classify(fmt.Errorf("smtp: closing the message: %w", err))
	}

	// The message was accepted when Close returned. A QUIT that then fails
	// changes nothing about that, and reporting it would have a queue send
	// the message a second time to everyone who already has it.
	_ = client.Quit()
	return nil
}

// auth picks how to authenticate, or nil when there is nothing to say.
func (t *Transport) auth(client *smtp.Client) (smtp.Auth, error) {
	if t.cfg.Auth != nil {
		return t.cfg.Auth, nil
	}
	if t.cfg.Username == "" {
		return nil, nil
	}
	ok, advertised := client.Extension("AUTH")
	if !ok {
		return nil, errors.New("smtp: a username is configured but the relay does not offer AUTH")
	}
	mechanisms := strings.Fields(strings.ToUpper(advertised))
	switch {
	case slices.Contains(mechanisms, "PLAIN"):
		return smtp.PlainAuth("", t.cfg.Username, t.cfg.Password, t.cfg.Host), nil
	case slices.Contains(mechanisms, "LOGIN"):
		// Microsoft 365's relay offers LOGIN and XOAUTH2 and not PLAIN, so
		// without this a password that works in every mail client is
		// refused here.
		return LoginAuth(t.cfg.Username, t.cfg.Password, t.cfg.Host), nil
	case slices.Contains(mechanisms, "CRAM-MD5"):
		return smtp.CRAMMD5Auth(t.cfg.Username, t.cfg.Password), nil
	}
	return nil, fmt.Errorf("smtp: the relay offers AUTH %s and this transport speaks none of them; set Config.Auth", advertised)
}

// RejectedError reports the recipients a relay refused. When Send returns
// one, nothing was sent to anybody.
//
// It is the error an application inspects to act on a bad address — to stop
// mailing it, or to ask the user to correct it — which is why it names each
// recipient rather than only the first.
type RejectedError struct {
	Rejections []Rejection
}

// Rejection is one refused recipient and the relay's reply.
type Rejection struct {
	Recipient string
	Err       *textproto.Error
}

func (e *RejectedError) Error() string {
	parts := make([]string, 0, len(e.Rejections))
	for _, r := range e.Rejections {
		parts = append(parts, fmt.Sprintf("smtp: RCPT TO %s: %v", r.Recipient, r.Err))
	}
	return strings.Join(parts, "; ")
}

// permanent is true only when every refusal is. One 4xx among them — a
// greylisted mailbox, a full one — means the message may yet be delivered
// whole on a retry, and failing it now would lose it for the others too.
func (e *RejectedError) permanent() bool {
	for _, r := range e.Rejections {
		if !permanentReply(r.Err) {
			return false
		}
	}
	return true
}

// classify marks an error carrying a 5xx reply as permanent.
func classify(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) && permanentReply(reply) {
		return mail.Permanent(err)
	}
	return err
}

func permanentReply(reply *textproto.Error) bool {
	return reply.Code >= 500 && reply.Code < 600
}

func (t *Transport) dial(ctx context.Context) (*smtp.Client, error) {
	address := net.JoinHostPort(t.cfg.Host, fmt.Sprint(t.cfg.Port))
	dialer := &net.Dialer{}
	deadline, bounded := ctx.Deadline()
	if bounded {
		dialer.Deadline = deadline
	}

	var conn net.Conn
	var err error
	if t.cfg.Encryption == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", address, &tls.Config{
			ServerName:         t.cfg.Host,
			InsecureSkipVerify: t.cfg.InsecureSkipVerify,
		})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return nil, fmt.Errorf("smtp: dialing %s: %w", address, err)
	}

	if bounded {
		// SetDeadline on a socket that has just connected fails only when
		// the socket is already closed — and then the greeting read below
		// fails at once, so nothing can hang on the unchecked error.
		_ = conn.SetDeadline(deadline)
	}
	return smtp.NewClient(conn, t.cfg.Host)
}
