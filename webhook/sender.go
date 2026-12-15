package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrForbiddenAddress means an endpoint's host resolves to an address a
// webhook may not reach: loopback, a private network, link-local (which
// includes cloud metadata services), or unspecified. Endpoints are typed in
// by users; without this, one could point a webhook at the application's
// own internal services.
var ErrForbiddenAddress = errors.New("webhook: the endpoint resolves to a private or local address")

// ErrInvalidURL means an endpoint is not an absolute http(s) URL, or is
// plain http where the Sender requires https.
var ErrInvalidURL = errors.New("webhook: the endpoint must be an absolute https URL")

// Message is one event to deliver. ID identifies it across retries, so a
// receiver can ignore a delivery it has already handled; keep it the same
// on every attempt.
type Message struct {
	ID        string
	Timestamp time.Time
	Body      []byte
}

// Result is how one attempt went.
type Result struct {
	// StatusCode is the receiver's response status, 0 when none came back.
	StatusCode int
	// Response is the start of the response body, for showing the user
	// why a receiver refused.
	Response string
	Duration time.Duration
	// Retryable says whether a later attempt might succeed: no response,
	// a timeout, 408, 429 or a 5xx. A 2xx needs no retry, and any other
	// status is the receiver refusing the message, which retrying will not
	// change.
	Retryable bool
}

// OK is whether the receiver accepted the message.
func (r Result) OK() bool { return r.StatusCode >= 200 && r.StatusCode < 300 }

// Sender delivers messages. The zero value is usable: a 10-second timeout,
// https only, and private addresses refused.
type Sender struct {
	// Timeout bounds one attempt, connection to last byte. 10s when zero.
	Timeout time.Duration
	// AllowHTTP permits plain http endpoints. Leave it off in production:
	// the payload and its signature would cross the network readable.
	AllowHTTP bool
	// AllowPrivateNetworks lets endpoints reach loopback and private
	// addresses. For tests and local development only.
	AllowPrivateNetworks bool
	// UserAgent is sent with each request. "Lemmego-Webhook" when empty.
	UserAgent string
}

// ValidateURL checks an endpoint as a user enters it: absolute, http(s),
// https unless AllowHTTP, and naming no private address outright. A name
// that resolves to one is caught when Send connects, since DNS can change
// after the check.
func (s Sender) ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ErrInvalidURL
	}
	if u.Scheme == "http" && !s.AllowHTTP {
		return ErrInvalidURL
	}
	if s.AllowPrivateNetworks {
		return nil
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrForbiddenAddress
	}
	if ip := net.ParseIP(host); ip != nil && forbidden(ip) {
		return ErrForbiddenAddress
	}
	return nil
}

// Send makes one attempt to deliver a message to an endpoint, signed with
// its secret. An error means the attempt could not be made or completed;
// the Result says whether trying again could help either way.
func (s Sender) Send(ctx context.Context, endpoint, secret string, message Message) (Result, error) {
	if err := s.ValidateURL(endpoint); err != nil {
		return Result{}, err
	}
	timestamp := message.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now()
	}
	signature, err := Sign(secret, message.ID, timestamp, message.Body)
	if err != nil {
		return Result{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(message.Body))
	if err != nil {
		return Result{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", s.userAgent())
	request.Header.Set(HeaderID, message.ID)
	request.Header.Set(HeaderTimestamp, strconv.FormatInt(timestamp.Unix(), 10))
	request.Header.Set(HeaderSignature, signature)

	started := time.Now()
	response, err := s.client().Do(request)
	result := Result{Duration: time.Since(started)}
	if err != nil {
		if errors.Is(err, ErrForbiddenAddress) {
			return result, ErrForbiddenAddress
		}
		result.Retryable = true
		return result, fmt.Errorf("webhook: deliver: %w", err)
	}
	defer response.Body.Close()
	head, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	result.StatusCode, result.Response = response.StatusCode, string(head)
	result.Retryable = response.StatusCode == http.StatusRequestTimeout ||
		response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500
	return result, nil
}

func (s Sender) userAgent() string {
	if s.UserAgent != "" {
		return s.UserAgent
	}
	return "Lemmego-Webhook"
}

func (s Sender) client() *http.Client {
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	if !s.AllowPrivateNetworks {
		// Checked on the address actually dialled, after DNS, so a name
		// that resolves to a private address is refused too.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if ip := net.ParseIP(host); ip == nil || forbidden(ip) {
				return ErrForbiddenAddress
			}
			return nil
		}
	}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		// No proxy from the environment: a proxy would dial the private
		// address on the sender's behalf, past the check above.
		Proxy: nil,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		// A redirect is not followed: the receiver answers at the URL
		// the user gave, and a redirect could lead to a private address
		// by another route.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// forbidden is whether a webhook may not reach an address.
func forbidden(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || sharedAddressSpace(ip)
}

// sharedAddressSpace is 100.64.0.0/10, carrier-grade NAT, which net.IP
// does not count as private.
func sharedAddressSpace(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64
}
