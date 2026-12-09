package smtp

import (
	"context"
	"errors"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"

	"lemmego.org/mail"
)

func noMessage(t *testing.T, relay *fakeRelay) {
	t.Helper()
	select {
	case body := <-relay.received:
		t.Fatalf("a message was delivered when none should have been:\n%s", body)
	default:
	}
}

func TestSendDeliversToCcAndBccWithoutNamingBcc(t *testing.T) {
	relay := newFakeRelay(t, nil)
	m := message()
	m.Cc = []mail.Address{{Email: "copy@example.test"}}
	m.Bcc = []mail.Address{{Email: "blind@example.test"}, {Email: "TO@example.test"}}

	if err := New(configFor(relay.addr, "none")).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	body := <-relay.received
	envelope := <-relay.envelope
	if strings.Join(envelope, ",") != "to@example.test,copy@example.test,blind@example.test" {
		t.Errorf("RCPT TO = %v; want To, Cc and Bcc, each mailbox once", envelope)
	}
	if !strings.Contains(body, "Cc: copy@example.test") {
		t.Error("the Cc header is missing")
	}
	if strings.Contains(body, "blind@example.test") {
		t.Error("a Bcc recipient was named in the message every recipient reads")
	}
}

func TestSendCarriesAttachmentsAndAMessageID(t *testing.T) {
	relay := newFakeRelay(t, nil)
	m := message()
	m.Attach("invoice.pdf", []byte("%PDF-1.7"))

	if err := New(configFor(relay.addr, "none")).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if m.MessageID == "" {
		t.Fatal("Send did not leave the Message-ID on the message for the caller")
	}
	body := <-relay.received
	for _, want := range []string{
		"Message-ID: <" + m.MessageID + ">",
		"multipart/mixed",
		`Content-Disposition: attachment; filename=invoice.pdf`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("delivered message is missing %q:\n%s", want, body)
		}
	}
}

func TestSendKeepsAnExplicitMessageID(t *testing.T) {
	relay := newFakeRelay(t, nil)
	m := message()
	m.MessageID = "order-42@example.test"
	if err := New(configFor(relay.addr, "none")).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if body := <-relay.received; !strings.Contains(body, "Message-ID: <order-42@example.test>") {
		t.Errorf("the explicit id was not used:\n%s", body)
	}
}

func TestSendIntroducesItselfWithTheConfiguredName(t *testing.T) {
	relay := newFakeRelay(t, nil)
	cfg := configFor(relay.addr, "none")
	cfg.LocalName = "mail.acme.test"
	if err := New(cfg).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	if got := <-relay.hello; got != "EHLO mail.acme.test" {
		t.Fatalf("greeting = %q", got)
	}

	// Refusing both EHLO and HELO: net/smtp falls back from one to the other.
	refusing := newFakeRelay(t, map[string]string{"EHLO": "554 go away", "HELO": "554 go away"})
	cfg = configFor(refusing.addr, "none")
	cfg.LocalName = "mail.acme.test"
	if err := New(cfg).Send(context.Background(), message()); err == nil || !strings.Contains(err.Error(), "smtp: EHLO") {
		t.Fatalf("Send() with a refused greeting = %v", err)
	}
}

func TestSendPicksTheMechanismTheRelayOffers(t *testing.T) {
	for _, test := range []struct {
		mechs, want string
	}{
		{"PLAIN LOGIN", "AUTH PLAIN "},
		{"LOGIN XOAUTH2", "LOGIN mailer secret"},
		{"login", "LOGIN mailer secret"},
		{"CRAM-MD5", "CRAM-MD5 mailer "},
	} {
		t.Run(test.mechs, func(t *testing.T) {
			relay := newRelay(t, relayOptions{mechs: test.mechs})
			cfg := configFor(relay.addr, "none")
			cfg.Username, cfg.Password = "mailer", "secret"
			if err := New(cfg).Send(context.Background(), message()); err != nil {
				t.Fatal(err)
			}
			if got := <-relay.auth; !strings.HasPrefix(got, test.want) {
				t.Fatalf("relay saw %q, want %q", got, test.want)
			}
		})
	}
}

func TestSendExplainsAnAuthenticationItCannotDo(t *testing.T) {
	for _, test := range []struct {
		mechs, want string
	}{
		{"-", "does not offer AUTH"},
		{"GSSAPI NTLM", "set Config.Auth"},
	} {
		t.Run(test.mechs, func(t *testing.T) {
			relay := newRelay(t, relayOptions{mechs: test.mechs})
			cfg := configFor(relay.addr, "none")
			cfg.Username = "mailer"
			err := New(cfg).Send(context.Background(), message())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Send() = %v, want %q", err, test.want)
			}
			noMessage(t, relay)
		})
	}
}

func TestSendUsesAnExplicitAuth(t *testing.T) {
	relay := newRelay(t, relayOptions{mechs: "XOAUTH2"})
	cfg := configFor(relay.addr, "none")
	cfg.Auth = XOAuth2("me@example.test", func() (string, error) { return "ya29.token", nil })
	if err := New(cfg).Send(context.Background(), message()); err != nil {
		t.Fatal(err)
	}
	got := <-relay.auth
	if !strings.HasPrefix(got, "AUTH XOAUTH2 ") {
		t.Fatalf("relay saw %q", got)
	}
	if initial := decode(strings.TrimPrefix(got, "AUTH XOAUTH2 ")); initial != "user=me@example.test\x01auth=Bearer ya29.token\x01\x01" {
		t.Fatalf("XOAUTH2 initial response = %q", initial)
	}
}

func TestSendReportsAFailedTokenFetch(t *testing.T) {
	relay := newRelay(t, relayOptions{mechs: "XOAUTH2"})
	cfg := configFor(relay.addr, "none")
	cfg.Auth = XOAuth2("me@example.test", func() (string, error) { return "", errors.New("refresh token revoked") })
	err := New(cfg).Send(context.Background(), message())
	if err == nil || !strings.Contains(err.Error(), "refresh token revoked") {
		t.Fatalf("Send() = %v", err)
	}
}

func TestSendOverSTARTTLSAndImplicitTLS(t *testing.T) {
	t.Run("starttls", func(t *testing.T) {
		relay := newRelay(t, relayOptions{starttls: true})
		cfg := configFor(relay.addr, "starttls")
		cfg.Username, cfg.Password = "mailer", "secret"
		if err := New(cfg).Send(context.Background(), message()); err != nil {
			t.Fatal(err)
		}
		<-relay.received
	})
	t.Run("implicit tls", func(t *testing.T) {
		relay := newRelay(t, relayOptions{tls: true, mechs: "LOGIN"})
		cfg := configFor(relay.addr, "tls")
		cfg.Username, cfg.Password = "mailer", "secret"
		if err := New(cfg).Send(context.Background(), message()); err != nil {
			t.Fatal(err)
		}
		if got := <-relay.auth; got != "LOGIN mailer secret" {
			t.Fatalf("relay saw %q", got)
		}
	})
	t.Run("certificates are verified unless told otherwise", func(t *testing.T) {
		relay := newRelay(t, relayOptions{starttls: true})
		cfg := configFor(relay.addr, "starttls")
		cfg.InsecureSkipVerify = false
		err := New(cfg).Send(context.Background(), message())
		if err == nil || !strings.Contains(err.Error(), "smtp: starttls") {
			t.Fatalf("Send() to a self-signed relay = %v", err)
		}
	})
}

// A refused recipient aborts the whole message, and every refusal is named.
func TestARefusedRecipientSendsToNobody(t *testing.T) {
	relay := newRelay(t, relayOptions{refuseRcpt: map[string]string{
		"gone@example.test": "550 5.1.1 no such user",
	}})
	m := message()
	m.Cc = []mail.Address{{Email: "gone@example.test"}, {Email: "fine@example.test"}}

	err := New(configFor(relay.addr, "none")).Send(context.Background(), m)
	var rejected *RejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("Send() = %v, want a *RejectedError", err)
	}
	if len(rejected.Rejections) != 1 || rejected.Rejections[0].Recipient != "gone@example.test" ||
		rejected.Rejections[0].Err.Code != 550 {
		t.Fatalf("rejections = %+v", rejected.Rejections)
	}
	if !mail.IsPermanent(err) {
		t.Error("a 550 for a mailbox is permanent, and a queue would retry it")
	}
	noMessage(t, relay)
}

func TestRejectionsArePermanentOnlyWhenAllAre(t *testing.T) {
	for _, test := range []struct {
		name      string
		refuse    map[string]string
		permanent bool
	}{
		{"all 5xx", map[string]string{"a@example.test": "550 no", "b@example.test": "553 no"}, true},
		{"one greylisted", map[string]string{"a@example.test": "550 no", "b@example.test": "450 try later"}, false},
		{"only greylisted", map[string]string{"a@example.test": "451 try later"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			relay := newRelay(t, relayOptions{refuseRcpt: test.refuse})
			m := message()
			m.To = []mail.Address{{Email: "a@example.test"}, {Email: "b@example.test"}}
			err := New(configFor(relay.addr, "none")).Send(context.Background(), m)
			if err == nil {
				t.Fatal("Send() succeeded")
			}
			if mail.IsPermanent(err) != test.permanent {
				t.Fatalf("IsPermanent(%v) = %v, want %v", err, !test.permanent, test.permanent)
			}
			for address := range test.refuse {
				if !strings.Contains(err.Error(), "smtp: RCPT TO "+address) {
					t.Errorf("the error does not name %s: %v", address, err)
				}
			}
		})
	}
}

func TestADroppedConnectionDuringRcptIsNotARejection(t *testing.T) {
	relay := newRelay(t, relayOptions{refuseRcpt: map[string]string{"to@example.test": "close"}})
	err := New(configFor(relay.addr, "none")).Send(context.Background(), message())
	var rejected *RejectedError
	if err == nil || errors.As(err, &rejected) || mail.IsPermanent(err) {
		t.Fatalf("Send() = %v; a hang-up is a transient failure, not a refusal", err)
	}
}

func TestEachRefusalIsClassified(t *testing.T) {
	for _, test := range []struct {
		verb, reply, username string
		permanent             bool
	}{
		// About this message: permanent.
		{verb: "DATA", reply: "554 5.3.0 no thanks", permanent: true},
		{verb: "END", reply: "554 5.7.1 message content rejected as spam", permanent: true},
		// Temporary: retry.
		{verb: "DATA", reply: "451 4.3.0 try again"},
		{verb: "END", reply: "452 4.3.1 insufficient storage"},
		// About this account's configuration: fixable, so not permanent.
		{verb: "MAIL", reply: "550 5.7.1 sender not authorised"},
		{verb: "AUTH", reply: "535 5.7.8 bad credentials", username: "mailer"},
	} {
		t.Run(test.verb+" "+test.reply[:3], func(t *testing.T) {
			relay := newFakeRelay(t, map[string]string{test.verb: test.reply})
			cfg := configFor(relay.addr, "none")
			cfg.Username = test.username
			err := New(cfg).Send(context.Background(), message())
			if err == nil {
				t.Fatal("Send() succeeded")
			}
			if mail.IsPermanent(err) != test.permanent {
				t.Fatalf("IsPermanent(%v) = %v, want %v", err, !test.permanent, test.permanent)
			}
			var reply *textproto.Error
			if !errors.As(err, &reply) {
				t.Errorf("the relay's reply is not reachable through %v", err)
			}
		})
	}
}

// Once the relay has said 250 to the message it is delivered. A failed QUIT
// reported as a failed send would have a queue deliver it again.
func TestAFailedQuitAfterAcceptanceIsStillASuccess(t *testing.T) {
	relay := newFakeRelay(t, map[string]string{"QUIT": "421 4.4.2 closing"})
	if err := New(configFor(relay.addr, "none")).Send(context.Background(), message()); err != nil {
		t.Fatalf("Send() = %v after the relay accepted the message", err)
	}
	<-relay.received
}

func TestSendRefusesAnInvalidMessageBeforeDialling(t *testing.T) {
	m := message()
	m.Headers = map[string]string{"X-Note": "a\r\nBcc: everyone@example.test"}
	// Nothing listens on this address; a dial would fail differently.
	if err := New(Config{Host: "127.0.0.1", Port: 1}).Send(context.Background(), m); !errors.Is(err, mail.ErrBadHeader) {
		t.Fatalf("Send() = %v, want ErrBadHeader", err)
	}
}

func TestLoginAuth(t *testing.T) {
	auth := LoginAuth("mailer", "secret", "relay.test")
	tlsServer := &smtp.ServerInfo{Name: "relay.test", TLS: true}

	mech, initial, err := auth.Start(tlsServer)
	if mech != "LOGIN" || initial != nil || err != nil {
		t.Fatalf("Start() = %q, %q, %v", mech, initial, err)
	}
	// Answered by position, whatever the prompt says.
	for _, want := range []string{"mailer", "secret"} {
		got, err := auth.Next([]byte("Whatever:"), true)
		if err != nil || string(got) != want {
			t.Fatalf("Next() = %q, %v; want %q", got, err, want)
		}
	}
	if _, err := auth.Next([]byte("Again:"), true); err == nil {
		t.Fatal("a third challenge was answered")
	}
	if got, err := auth.Next(nil, false); got != nil || err != nil {
		t.Fatalf("Next(done) = %q, %v", got, err)
	}

	// Start resets, so one Auth serves every connection.
	if _, _, err := auth.Start(tlsServer); err != nil {
		t.Fatal(err)
	}
	if got, _ := auth.Next([]byte("Username:"), true); string(got) != "mailer" {
		t.Fatalf("after a restart Next() = %q, want the username again", got)
	}

	if _, _, err := auth.Start(&smtp.ServerInfo{Name: "relay.test"}); err == nil {
		t.Error("LOGIN sent a password over an unencrypted connection")
	}
	if _, _, err := auth.Start(&smtp.ServerInfo{Name: "elsewhere.test", TLS: true}); err == nil {
		t.Error("LOGIN sent credentials to a host they were not for")
	}
}

func TestXOAuth2(t *testing.T) {
	auth := XOAuth2("me@example.test", func() (string, error) { return "token", nil })
	if _, _, err := auth.Start(&smtp.ServerInfo{Name: "smtp.gmail.test"}); err == nil {
		t.Error("XOAUTH2 sent a token over an unencrypted connection")
	}
	mech, _, err := auth.Start(&smtp.ServerInfo{Name: "smtp.gmail.test", TLS: true})
	if mech != "XOAUTH2" || err != nil {
		t.Fatalf("Start() = %q, %v", mech, err)
	}
	// A refusal arrives as a challenge that wants an empty line back.
	if got, err := auth.Next([]byte(`{"status":"401"}`), true); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Next(challenge) = %q, %v; want an empty response", got, err)
	}
	if got, err := auth.Next(nil, false); got != nil || err != nil {
		t.Fatalf("Next(done) = %q, %v", got, err)
	}
}

func TestLocalhostIsTheOnlyPlaintextException(t *testing.T) {
	for name, want := range map[string]bool{
		"localhost": true, "127.0.0.1": true, "::1": true,
		"relay.test": false, "10.0.0.1": false, "": false,
	} {
		if got := isLocalhost(name); got != want {
			t.Errorf("isLocalhost(%q) = %v", name, got)
		}
	}
}

func TestRejectedErrorNamesEveryRecipient(t *testing.T) {
	err := &RejectedError{Rejections: []Rejection{
		{Recipient: "a@example.test", Err: &textproto.Error{Code: 550, Msg: "no such user"}},
		{Recipient: "b@example.test", Err: &textproto.Error{Code: 452, Msg: "mailbox full"}},
	}}
	want := "smtp: RCPT TO a@example.test: " + err.Rejections[0].Err.Error() +
		"; smtp: RCPT TO b@example.test: " + err.Rejections[1].Err.Error()
	if err.Error() != want {
		t.Fatalf("Error() = %q", err.Error())
	}
	if err.permanent() {
		t.Error("a 452 among the refusals made the whole set permanent")
	}
}

// A relay that hangs up mid-body is a broken conversation, not a refusal, and
// the message is worth retrying.
func TestAConnectionLostWhileWritingTheBodyIsTransient(t *testing.T) {
	relay := newRelay(t, relayOptions{hangUpInData: true})
	m := message()
	// Large enough to outrun every buffer between here and the closed socket.
	m.Attach("archive.bin", make([]byte, 8<<20))

	err := New(configFor(relay.addr, "none")).Send(context.Background(), m)
	if err == nil {
		t.Fatal("Send() succeeded against a relay that hung up")
	}
	if mail.IsPermanent(err) {
		t.Fatalf("a dropped connection was marked permanent: %v", err)
	}
	noMessage(t, relay)
}
