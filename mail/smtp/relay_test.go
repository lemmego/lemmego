package smtp

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"lemmego.org/mail"
)

// fakeRelay speaks enough SMTP for net/smtp to deliver one message per
// connection. refuse maps a verb (MAIL, RCPT, DATA, AUTH) to the reply that
// refuses it, and received carries each delivered message body.
type fakeRelay struct {
	addr     string
	refuse   map[string]string
	received chan string
	auth     chan string
}

func newFakeRelay(t *testing.T, refuse map[string]string) *fakeRelay {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	relay := &fakeRelay{addr: ln.Addr().String(), refuse: refuse, received: make(chan string, 1), auth: make(chan string, 1)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go relay.serve(conn)
		}
	}()
	return relay
}

func (r *fakeRelay) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReader(conn)
	reply := func(lines string) { _, _ = conn.Write([]byte(lines + "\r\n")) }
	reply("220 fake.test ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		verb := strings.ToUpper(strings.Fields(strings.TrimSpace(line) + " x")[0])
		if refusal, ok := r.refuse[verb]; ok {
			reply(refusal)
			continue
		}
		switch verb {
		case "EHLO", "HELO":
			reply("250-fake.test\r\n250-AUTH PLAIN\r\n250 8BITMIME")
		case "AUTH":
			r.auth <- strings.TrimSpace(line)
			reply("235 2.7.0 Authentication successful")
		case "DATA":
			reply("354 End data with <CR><LF>.<CR><LF>")
			var body strings.Builder
			for {
				part, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if part == ".\r\n" {
					break
				}
				body.WriteString(part)
			}
			r.received <- body.String()
			reply("250 2.0.0 queued")
		case "QUIT":
			reply("221 2.0.0 bye")
			return
		default:
			reply("250 2.0.0 ok")
		}
	}
}

func TestSendDeliversAMultipartMessage(t *testing.T) {
	relay := newFakeRelay(t, nil)
	m := message()
	m.HTML = "<p>hello</p>"
	m.ReplyTo = []mail.Address{{Name: "Support", Email: "support@example.test"}}
	m.Headers = map[string]string{"X-Campaign": "welcome"}

	if err := New(configFor(relay.addr, "none")).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	body := <-relay.received
	for _, want := range []string{
		"From: " + m.From.String(), "To: " + m.To[0].String(), "Reply-To: " + m.ReplyTo[0].String(),
		"X-Campaign: welcome", "multipart/alternative", "text/plain; charset=utf-8", "text/html; charset=utf-8",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("delivered message is missing %q:\n%s", want, body)
		}
	}
	if strings.Index(body, "text/plain") > strings.Index(body, "text/html") {
		t.Error("the HTML part must come last so clients prefer it")
	}
}

func TestSendRendersASingleBodyWithoutMultipart(t *testing.T) {
	for _, test := range []struct {
		name, html, text, want string
	}{
		{name: "html only", html: "<p>hi</p>", want: "Content-Type: text/html; charset=utf-8"},
		{name: "text only", text: "hi", want: "Content-Type: text/plain; charset=utf-8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			relay := newFakeRelay(t, nil)
			m := message()
			m.HTML, m.Text = test.html, test.text
			if err := New(configFor(relay.addr, "none")).Send(context.Background(), m); err != nil {
				t.Fatal(err)
			}
			body := <-relay.received
			if !strings.Contains(body, test.want) || strings.Contains(body, "multipart") {
				t.Fatalf("delivered message:\n%s\nwant a single %q part", body, test.want)
			}
		})
	}
}

func TestSendAuthenticatesWithTheConfiguredCredentials(t *testing.T) {
	relay := newFakeRelay(t, nil)
	cfg := configFor(relay.addr, "none")
	cfg.Username, cfg.Password = "mailer", "secret"

	if err := New(cfg).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	if got := <-relay.auth; !strings.HasPrefix(got, "AUTH PLAIN ") {
		t.Fatalf("relay received %q, want PLAIN authentication", got)
	}
}

func TestSendReportsEachRefusedStep(t *testing.T) {
	for _, test := range []struct {
		verb, reply, username, want string
	}{
		{verb: "AUTH", reply: "535 5.7.8 bad credentials", username: "mailer", want: "smtp: authenticating"},
		{verb: "MAIL", reply: "550 5.7.1 sender rejected", want: "smtp: MAIL FROM"},
		{verb: "RCPT", reply: "550 5.1.1 no such user", want: "smtp: RCPT TO to@example.test"},
		{verb: "DATA", reply: "554 5.3.0 no thanks", want: "smtp: DATA"},
	} {
		t.Run(test.verb, func(t *testing.T) {
			relay := newFakeRelay(t, map[string]string{test.verb: test.reply})
			cfg := configFor(relay.addr, "none")
			cfg.Username = test.username
			err := New(cfg).Send(context.Background(), message())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Send() = %v; want an error mentioning %q", err, test.want)
			}
		})
	}
}

func TestSendRefusesARelayWithoutStartTLS(t *testing.T) {
	relay := newFakeRelay(t, nil)
	err := New(configFor(relay.addr, "starttls")).Send(context.Background(), message())
	if err == nil || !strings.Contains(err.Error(), "does not offer STARTTLS") {
		t.Fatalf("Send() over a relay without STARTTLS = %v", err)
	}
}

func TestSendRejectsAMissingHostAndAnInvalidMessage(t *testing.T) {
	if err := New(Config{}).Send(context.Background(), message()); !errors.Is(err, ErrNoHost) {
		t.Errorf("Send() without a host = %v, want ErrNoHost", err)
	}
	m := message()
	m.To = nil
	if err := New(Config{Host: "127.0.0.1"}).Send(context.Background(), m); !errors.Is(err, mail.ErrNoRecipient) {
		t.Errorf("Send() without a recipient = %v, want ErrNoRecipient", err)
	}
}

func TestNewChoosesEncryptionFromThePort(t *testing.T) {
	for port, want := range map[int]string{0: "starttls", 587: "starttls", 2587: "starttls", 465: "tls", 2465: "tls"} {
		transport := New(Config{Host: "relay.test", Port: port})
		if transport.cfg.Encryption != want {
			t.Errorf("port %d: encryption = %q, want %q", port, transport.cfg.Encryption, want)
		}
		if transport.cfg.Timeout != 30*time.Second {
			t.Errorf("port %d: timeout = %s, want the 30s default", port, transport.cfg.Timeout)
		}
	}
	if got := New(Config{Host: "relay.test"}).cfg.Port; got != 587 {
		t.Errorf("default port = %d, want 587", got)
	}
}
