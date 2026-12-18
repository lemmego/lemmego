package mail

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lemmego.org/config"
)

// Config is how the mail provider sends: which transport, from whom, with
// which templates, and each built-in transport's settings. The provider
// resolves it in the configure phase from MAIL_* (and each transport's own
// variables) and publishes it as *mail.Config.
type Config struct {
	// Mailer names the transport: log, or any name registered with
	// RegisterTransport — smtp, mailgun, postmark, resend and brevo once
	// their packages are imported (lemmego.org/mail/transports imports them
	// all). MAIL_MAILER; default log, or smtp when MAIL_HOST is set.
	Mailer string

	// From is the sender of a message that names none. MAIL_FROM_ADDRESS,
	// and MAIL_FROM_NAME falling back to the application's name.
	From Address

	// Templates is the directory of mail templates. A locale subdirectory
	// overrides the base one per template. MAIL_TEMPLATES, default
	// resources/mail.
	Templates string

	// LogBodies makes the log transport write the rendered bodies as well as
	// the envelope. MAIL_LOG_BODIES; default on outside production, where
	// the log is the only inbox there is, and off in production, where the
	// links in a body are working credentials.
	LogBodies bool

	SMTP     SMTPConfig
	Mailgun  MailgunConfig
	Postmark PostmarkConfig
	Resend   ResendConfig
	Brevo    BrevoConfig
}

// SMTPConfig configures the smtp transport (lemmego.org/mail/smtp).
type SMTPConfig struct {
	Host     string // MAIL_HOST
	Port     int    // MAIL_PORT, default 587
	Username string // MAIL_USERNAME
	Password string `secret:"true"` // MAIL_PASSWORD
	// Encryption is tls (implicit, port 465), starttls or none; empty
	// guesses from the port. MAIL_ENCRYPTION ("ssl" is read as tls).
	Encryption string
	// EHLODomain is the name the client gives in EHLO. MAIL_EHLO_DOMAIN.
	EHLODomain string
	// Timeout bounds one conversation with the relay, so a relay that
	// accepts the connection and never answers cannot hold a request open.
	// MAIL_TIMEOUT, in seconds or as a duration; default 10s.
	Timeout time.Duration
}

// MailgunConfig configures the mailgun transport (lemmego.org/mail/mailgun).
type MailgunConfig struct {
	Domain   string // MAILGUN_DOMAIN
	Secret   string `secret:"true"` // MAILGUN_SECRET, the private API key
	Endpoint string // MAILGUN_ENDPOINT; empty is the US region
}

// PostmarkConfig configures the postmark transport
// (lemmego.org/mail/postmark).
type PostmarkConfig struct {
	Token         string `secret:"true"` // POSTMARK_TOKEN, the server token
	MessageStream string // POSTMARK_MESSAGE_STREAM; empty is "outbound"
}

// ResendConfig configures the resend transport (lemmego.org/mail/resend).
type ResendConfig struct {
	Key string `secret:"true"` // RESEND_KEY
}

// BrevoConfig configures the brevo transport (lemmego.org/mail/brevo).
type BrevoConfig struct {
	APIKey string `secret:"true"` // BREVO_API_KEY
}

// LogMailer is the name of the log transport, which this package registers
// itself.
const LogMailer = "log"

// DefaultConfig is the mail configuration with nothing set, as development
// sees it: the log transport, with bodies.
func DefaultConfig() Config { return defaultsFor("Lemmego", false) }

func defaultsFor(appName string, production bool) Config {
	return Config{
		Mailer:    LogMailer,
		From:      Address{Name: appName},
		Templates: "resources/mail",
		LogBodies: !production,
		SMTP:      SMTPConfig{Port: 587, Timeout: 10 * time.Second},
	}
}

// ConfigFromEnv reads the mail configuration from MAIL_MAILER,
// MAIL_FROM_ADDRESS, MAIL_FROM_NAME, MAIL_TEMPLATES, MAIL_LOG_BODIES,
// MAIL_HOST, MAIL_PORT, MAIL_USERNAME, MAIL_PASSWORD, MAIL_ENCRYPTION,
// MAIL_EHLO_DOMAIN, MAIL_TIMEOUT, MAILGUN_DOMAIN, MAILGUN_SECRET,
// MAILGUN_ENDPOINT, POSTMARK_TOKEN, POSTMARK_MESSAGE_STREAM, RESEND_KEY and
// BREVO_API_KEY, starting from DefaultConfig.
//
// The provider reads the same variables over defaults taken from the
// application's configuration: its name is the sender's name, and its
// environment decides LogBodies.
func ConfigFromEnv(env *config.Env) Config {
	return readEnv(env, DefaultConfig())
}

func readEnv(env *config.Env, cfg Config) Config {
	cfg.SMTP.Host = env.String("MAIL_HOST", cfg.SMTP.Host)
	if cfg.SMTP.Host != "" {
		// What a project did before MAIL_MAILER existed: a relay named is
		// a relay meant.
		cfg.Mailer = "smtp"
	}
	cfg.Mailer = env.Value("MAIL_MAILER", cfg.Mailer, parseMailer)

	cfg.From.Name = env.String("MAIL_FROM_NAME", cfg.From.Name)
	cfg.From.Email = env.String("MAIL_FROM_ADDRESS", cfg.From.Email)
	cfg.Templates = env.String("MAIL_TEMPLATES", cfg.Templates)
	cfg.LogBodies = env.Bool("MAIL_LOG_BODIES", cfg.LogBodies)

	cfg.SMTP.Port = env.Int("MAIL_PORT", cfg.SMTP.Port)
	cfg.SMTP.Username = env.String("MAIL_USERNAME", cfg.SMTP.Username)
	cfg.SMTP.Password = env.String("MAIL_PASSWORD", cfg.SMTP.Password)
	cfg.SMTP.Encryption = env.OneOf("MAIL_ENCRYPTION", cfg.SMTP.Encryption, "tls", "ssl", "starttls", "none")
	if cfg.SMTP.Encryption == "ssl" {
		cfg.SMTP.Encryption = "tls"
	}
	cfg.SMTP.EHLODomain = env.String("MAIL_EHLO_DOMAIN", cfg.SMTP.EHLODomain)
	cfg.SMTP.Timeout = env.Value("MAIL_TIMEOUT", cfg.SMTP.Timeout, config.Seconds)

	cfg.Mailgun.Domain = env.String("MAILGUN_DOMAIN", cfg.Mailgun.Domain)
	cfg.Mailgun.Secret = env.String("MAILGUN_SECRET", cfg.Mailgun.Secret)
	cfg.Mailgun.Endpoint = env.String("MAILGUN_ENDPOINT", cfg.Mailgun.Endpoint)
	cfg.Postmark.Token = env.String("POSTMARK_TOKEN", cfg.Postmark.Token)
	cfg.Postmark.MessageStream = env.String("POSTMARK_MESSAGE_STREAM", cfg.Postmark.MessageStream)
	cfg.Resend.Key = env.String("RESEND_KEY", cfg.Resend.Key)
	cfg.Brevo.APIKey = env.String("BREVO_API_KEY", cfg.Brevo.APIKey)
	return cfg
}

// parseMailer accepts a registered transport name, in any case.
func parseMailer(s string) (string, error) {
	name := strings.ToLower(strings.TrimSpace(s))
	if _, ok := lookupTransport(name); !ok {
		return "", errors.New(unregisteredReason(name))
	}
	return name, nil
}

func unregisteredReason(name string) string {
	return fmt.Sprintf("no mail transport is registered as %q (registered: %s); "+
		"import lemmego.org/mail/transports, or the one transport package you use, such as lemmego.org/mail/smtp",
		name, strings.Join(Transports(), ", "))
}

// Validate reports a mail configuration that cannot send: a transport
// nobody registered, or a registered one missing what it needs — so a
// typo fails the boot rather than every password reset.
func (c *Config) Validate() error {
	var problems config.Problems
	add := func(key, value, reason string) {
		problems = append(problems, config.Problem{Key: key, Value: value, Reason: reason})
	}
	if _, ok := lookupTransport(c.Mailer); !ok {
		add("MAIL_MAILER", c.Mailer, unregisteredReason(c.Mailer))
	}
	need := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			add(key, "", "required when MAIL_MAILER is "+c.Mailer)
		}
	}
	switch c.Mailer {
	case "smtp":
		need("MAIL_HOST", c.SMTP.Host)
		if c.SMTP.Port < 0 || c.SMTP.Port > 65535 {
			add("MAIL_PORT", strconv.Itoa(c.SMTP.Port), "not a port; use 1 to 65535")
		}
	case "mailgun":
		need("MAILGUN_DOMAIN", c.Mailgun.Domain)
		need("MAILGUN_SECRET", c.Mailgun.Secret)
	case "postmark":
		need("POSTMARK_TOKEN", c.Postmark.Token)
	case "resend":
		need("RESEND_KEY", c.Resend.Key)
	case "brevo":
		need("BREVO_API_KEY", c.Brevo.APIKey)
	}
	if c.SMTP.Timeout < 0 {
		add("MAIL_TIMEOUT", c.SMTP.Timeout.String(), "must not be negative")
	}
	if len(problems) == 0 {
		return nil
	}
	return problems
}

// TransportFactory builds a transport from the resolved configuration.
type TransportFactory func(cfg *Config) (Transport, error)

var (
	transportMu sync.RWMutex
	transports  = map[string]TransportFactory{
		LogMailer: func(cfg *Config) (Transport, error) {
			return &LogTransport{Bodies: cfg.LogBodies}, nil
		},
	}
)

// RegisterTransport makes a transport available to MAIL_MAILER under name.
//
// Transports register themselves from an init function and are selected by
// a blank import, the way cache stores and fsys drivers are: mail/smtp
// imports mail, so mail cannot import it back, and an application sending
// through one HTTP API need not link the others.
//
//	import _ "lemmego.org/mail/transports" // smtp, mailgun, postmark, resend, brevo
//
// It panics on an empty name, a nil factory or a name registered twice.
func RegisterTransport(name string, factory TransportFactory) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || factory == nil {
		panic("mail: RegisterTransport needs a name and a factory")
	}
	transportMu.Lock()
	defer transportMu.Unlock()
	if _, taken := transports[name]; taken {
		panic("mail: transport " + name + " is registered twice")
	}
	transports[name] = factory
}

// Transports lists the registered transport names, sorted.
func Transports() []string {
	transportMu.RLock()
	defer transportMu.RUnlock()
	names := make([]string, 0, len(transports))
	for name := range transports {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func lookupTransport(name string) (TransportFactory, bool) {
	transportMu.RLock()
	defer transportMu.RUnlock()
	factory, ok := transports[name]
	return factory, ok
}

// NewTransport builds the transport cfg.Mailer names.
func NewTransport(cfg *Config) (Transport, error) {
	if cfg == nil {
		defaults := DefaultConfig()
		cfg = &defaults
	}
	factory, ok := lookupTransport(cfg.Mailer)
	if !ok {
		return nil, fmt.Errorf("mail: %s", unregisteredReason(cfg.Mailer))
	}
	transport, err := factory(cfg)
	if err != nil {
		return nil, fmt.Errorf("mail: building the %s transport: %w", cfg.Mailer, err)
	}
	return transport, nil
}
