// Package cloudflare implements customdomain.Edge with Cloudflare for SaaS
// custom hostnames: Cloudflare terminates TLS for the customer's hostname
// and forwards to the zone's fallback origin.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"lemmego.org/tenancy/customdomain"
)

// APIBase is Cloudflare's API root.
const APIBase = "https://api.cloudflare.com/client/v4"

const maxResponseBody = 1 << 20

// Config configures the edge. APIToken needs SSL and Certificates edit
// permission on the zone that owns the fallback origin.
type Config struct {
	APIToken   string
	ZoneID     string
	BaseURL    string
	HTTPClient *http.Client
}

// Edge is the Cloudflare for SaaS implementation of customdomain.Edge.
type Edge struct {
	cfg    Config
	client *http.Client
	base   string
}

var _ customdomain.Edge = (*Edge)(nil)

// New returns an edge for one zone. It fails when the token or zone is
// missing, so a misconfigured deployment is refused at boot rather than at
// the first customer's request.
func New(cfg Config) (*Edge, error) {
	if strings.TrimSpace(cfg.APIToken) == "" || strings.TrimSpace(cfg.ZoneID) == "" {
		return nil, errors.New("cloudflare: an API token and a zone ID are required")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	if base == "" {
		base = APIBase
	}
	return &Edge{cfg: cfg, client: client, base: base}, nil
}

type sslSettings struct {
	Method string `json:"method"`
	Type   string `json:"type"`
}

// Create registers name with a domain-validated certificate checked over HTTP.
func (e *Edge) Create(ctx context.Context, name string) (customdomain.Hostname, error) {
	body := map[string]any{"hostname": name, "ssl": sslSettings{Method: "http", Type: "dv"}}
	var result hostnameResult
	err := e.do(ctx, http.MethodPost, e.hostnamesPath(""), body, &result)
	return result.hostname(), err
}

func (e *Edge) Get(ctx context.Context, id string) (customdomain.Hostname, error) {
	var result hostnameResult
	err := e.do(ctx, http.MethodGet, e.hostnamesPath(id), nil, &result)
	return result.hostname(), err
}

func (e *Edge) Find(ctx context.Context, name string) (customdomain.Hostname, bool, error) {
	var results []hostnameResult
	if err := e.do(ctx, http.MethodGet, e.hostnamesPath("")+"?hostname="+url.QueryEscape(name), nil, &results); err != nil {
		return customdomain.Hostname{}, false, err
	}
	if len(results) == 0 {
		return customdomain.Hostname{}, false, nil
	}
	return results[0].hostname(), true, nil
}

// Delete removes the hostname. One already gone is not an error.
func (e *Edge) Delete(ctx context.Context, id string) error {
	err := e.do(ctx, http.MethodDelete, e.hostnamesPath(id), nil, nil)
	if errors.Is(err, customdomain.ErrNotFound) {
		return nil
	}
	return err
}

func (e *Edge) SetSSLMethod(ctx context.Context, id, method string) (customdomain.Hostname, error) {
	body := map[string]any{"ssl": sslSettings{Method: method, Type: "dv"}}
	var result hostnameResult
	err := e.do(ctx, http.MethodPatch, e.hostnamesPath(id), body, &result)
	return result.hostname(), err
}

func (e *Edge) hostnamesPath(id string) string {
	path := "/zones/" + url.PathEscape(e.cfg.ZoneID) + "/custom_hostnames"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	return path
}

type hostnameResult struct {
	ID                    string `json:"id"`
	Hostname              string `json:"hostname"`
	Status                string `json:"status"`
	OwnershipVerification *struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"ownership_verification"`
	SSL *struct {
		Method string `json:"method"`
	} `json:"ssl"`
}

func (r hostnameResult) hostname() customdomain.Hostname {
	host := customdomain.Hostname{ID: r.ID, Name: r.Hostname, Status: r.Status}
	if r.SSL != nil {
		host.SSLMethod = r.SSL.Method
	}
	// The record is only wanted while the hostname is pending.
	if r.OwnershipVerification != nil && r.Status != customdomain.StatusActive {
		host.OwnershipTXTName, host.OwnershipTXTValue = r.OwnershipVerification.Name, r.OwnershipVerification.Value
	}
	return host
}

type envelope struct {
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

func (e *Edge) do(ctx context.Context, method, path string, body, out any) error {
	request, err := e.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	response, err := e.client.Do(request)
	if err != nil {
		return fmt.Errorf("cloudflare: %s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBody))
	if err != nil {
		return fmt.Errorf("cloudflare: read response: %w", err)
	}
	return decode(response.StatusCode, raw, out)
}

func (e *Edge) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, e.base+path, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+e.cfg.APIToken)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return request, nil
}

func decode(status int, raw []byte, out any) error {
	if status == http.StatusNotFound {
		return customdomain.ErrNotFound
	}
	var reply envelope
	if err := json.Unmarshal(raw, &reply); err != nil {
		return fmt.Errorf("cloudflare: status %d with an unreadable body: %w", status, err)
	}
	if status >= 300 || !reply.Success {
		message := "request failed"
		if len(reply.Errors) > 0 {
			message = reply.Errors[0].Message
		}
		return fmt.Errorf("cloudflare: status %d: %s", status, message)
	}
	if out == nil || len(reply.Result) == 0 {
		return nil
	}
	return json.Unmarshal(reply.Result, out)
}
