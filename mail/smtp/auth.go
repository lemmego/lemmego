package smtp

import (
	"errors"
	"fmt"
	"net"
	"net/smtp"
)

// LoginAuth returns an Auth for the LOGIN mechanism: the username and the
// password sent one after the other, each in answer to a prompt.
//
// LOGIN was never standardised and is what Microsoft 365 and several older
// relays offer instead of PLAIN. The transport picks it on its own when a
// relay advertises it and not PLAIN, so this is exported only for a Config
// that wants to choose it explicitly.
//
// Like net/smtp's PlainAuth it refuses to send the password over a
// connection that is neither encrypted nor to localhost.
func LoginAuth(username, password, host string) smtp.Auth {
	return &loginAuth{username: username, password: password, host: host}
}

type loginAuth struct {
	username, password, host string
	step                     int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if err := secure(server, a.host); err != nil {
		return "", nil, err
	}
	a.step = 0
	return "LOGIN", nil, nil
}

// Next answers by position rather than by reading the prompt. The prompts are
// conventionally "Username:" and "Password:", but nothing requires that, and
// a relay that phrased them differently would otherwise be unusable.
func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.username), nil
	case 2:
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("smtp: unexpected LOGIN challenge %q", fromServer)
}

// XOAuth2 returns an Auth for the XOAUTH2 mechanism, which Gmail and
// Microsoft 365 use for a mailbox that no longer accepts a password.
//
// token is called on every connection rather than once, because an access
// token expires within the hour and a transport lives for the whole process.
// An oauth2.TokenSource adapts in one line:
//
//	smtp.XOAuth2("me@example.com", func() (string, error) {
//	    t, err := source.Token()
//	    if err != nil {
//	        return "", err
//	    }
//	    return t.AccessToken, nil
//	})
func XOAuth2(username string, token func() (string, error)) smtp.Auth {
	return &xoauth2{username: username, token: token}
}

type xoauth2 struct {
	username string
	token    func() (string, error)
}

func (a *xoauth2) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if err := secure(server, ""); err != nil {
		return "", nil, err
	}
	token, err := a.token()
	if err != nil {
		return "", nil, fmt.Errorf("smtp: fetching the XOAUTH2 token: %w", err)
	}
	return "XOAUTH2", []byte("user=" + a.username + "\x01auth=Bearer " + token + "\x01\x01"), nil
}

// Next answers a refusal. A relay that rejects the token sends a challenge
// carrying the reason as JSON and expects an empty line back before it sends
// the final error, which is the reply worth reporting.
func (a *xoauth2) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return []byte{}, nil
	}
	return nil, nil
}

// secure refuses to send a credential in the clear, as net/smtp does for
// PLAIN: over TLS, or to this machine, and to the host it was meant for.
func secure(server *smtp.ServerInfo, host string) error {
	if !server.TLS && !isLocalhost(server.Name) {
		return errors.New("smtp: refusing to authenticate over an unencrypted connection")
	}
	if host != "" && server.Name != host {
		return errors.New("smtp: the server name does not match the host the credentials are for")
	}
	return nil
}

func isLocalhost(name string) bool {
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback()
}
