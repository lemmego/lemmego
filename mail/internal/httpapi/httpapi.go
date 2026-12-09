// Package httpapi is the request plumbing the HTTP email drivers share: one
// POST, one decoded reply, and one way of turning a refusal into a
// *mail.APIError that says whether it is permanent.
package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"lemmego.org/mail"
)

// DefaultClient bounds a request the way smtp.Config.Timeout bounds a
// conversation: an API having a slow minute must not hold a worker.
func DefaultClient() *http.Client { return &http.Client{Timeout: 30 * time.Second} }

// maxResponse caps how much of a reply is read. A reply is a few hundred
// bytes of JSON; anything larger is not one, and is not worth holding.
const maxResponse = 1 << 20

// Request is one call to a provider.
type Request struct {
	Provider    string
	URL         string
	ContentType string
	Body        []byte
	Header      http.Header
	Client      *http.Client
}

// Refusal reads a provider's error reply: its code, its message, and whether
// sending the same message again could ever succeed.
type Refusal func(status int, body []byte) (code, message string, permanent bool)

// Post sends the request and decodes a 2xx reply into out.
//
// A 2xx reply that does not decode is not an error. The provider has
// accepted the message, and reporting a failure would have a queue send it
// again; the cost is only that out stays empty.
//
// A network failure is returned as it is, and is never permanent: the
// message may well be deliverable once the network is.
func Post(ctx context.Context, r Request, out any, refusal Refusal) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return fmt.Errorf("mail: %s: %w", r.Provider, err)
	}
	maps.Copy(req.Header, r.Header)
	req.Header.Set("Content-Type", r.ContentType)
	req.Header.Set("Accept", "application/json")

	client := r.Client
	if client == nil {
		client = DefaultClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("mail: %s: %w", r.Provider, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err == nil {
			_ = json.Unmarshal(body, out)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("mail: %s answered %d and the reply could not be read: %w", r.Provider, resp.StatusCode, err)
	}

	code, message, permanent := refusal(resp.StatusCode, body)
	if message == "" {
		message = string(bytes.TrimSpace(body))
	}
	refused := &mail.APIError{Provider: r.Provider, Status: resp.StatusCode, Code: code, Message: message}
	if permanent {
		return mail.Permanent(refused)
	}
	return refused
}

// PermanentStatus is the classification every provider shares: the request
// itself is wrong (400), too large (413) or unprocessable (422), so it will
// be refused the same way every time.
//
// Everything else may pass on another attempt. 401, 403 and 404 are a key or
// a domain to fix, and the queued message is still good once someone has;
// 408, 429 and 5xx are the provider having a bad minute.
func PermanentStatus(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// Basic is the value of an HTTP Basic Authorization header.
func Basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}
