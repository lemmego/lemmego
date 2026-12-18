package oauth2

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lemmego.org/ratelimit"
)

var (
	_ ClientPruner = (*SQLStore)(nil)
	_ ClientPruner = (*MemoryStore)(nil)
)

// ClientMetadata is what a client registers with, RFC 7591 section 2 — the
// subset this server accepts.
//
// Everything else a registrant sends is ignored and never stored: logo_uri,
// client_uri, policy_uri and tos_uri above all. Those are shown to a person
// on a consent screen, which makes them a phishing kit when anyone on the
// internet can set them.
type ClientMetadata struct {
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method,omitempty"`
	GrantTypes              []string `json:"grant_types,omitempty"`
	ResponseTypes           []string `json:"response_types,omitempty"`
	ClientName              string   `json:"client_name,omitempty"`
	Scope                   string   `json:"scope,omitempty"`
}

// RegisteredClient is the registration response, RFC 7591 section 3.2.1:
// the client's credentials and the metadata as it was accepted, which may
// differ from what was sent.
type RegisteredClient struct {
	ClientID              string `json:"client_id"`
	ClientSecret          string `json:"client_secret,omitempty"`
	ClientIDIssuedAt      int64  `json:"client_id_issued_at"`
	ClientSecretExpiresAt *int64 `json:"client_secret_expires_at,omitempty"`
	ClientMetadata
}

// WithClientIP replaces how the registration rate limit identifies a caller.
// The default is ratelimit.ClientIPFromRequest, so the registration limit
// reads the forwarded address exactly as the application's own rate limits
// do once it has called ratelimit.TrustProxies — and the connection's
// address until it has.
func WithClientIP(clientIP func(*http.Request) string) ServerOption {
	return func(s *Server) { s.clientIP = clientIP }
}

func (s *Server) callerIP(r *http.Request) string {
	if s.clientIP != nil {
		if ip := s.clientIP(r); ip != "" {
			return ip
		}
	}
	return ratelimit.ClientIPFromRequest(r)
}

// registrationBodyLimit bounds what an unauthenticated caller can make the
// server parse. Five redirect URIs and a name fit many times over.
const registrationBodyLimit = 64 << 10

// HandleRegister serves RFC 7591 dynamic client registration.
func (s *Server) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}

	// Limited per address before anything is parsed: the endpoint is public,
	// and every success writes a row.
	cfg := s.cfg.Registration
	if allowed, retryAfter := s.limiter.Allow(r.Context(), "register:"+s.callerIP(r), cfg.Limit, cfg.Window); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Round(time.Second)/time.Second)+1))
		writeError(w, &Error{
			Code:        ErrCodeTemporarilyUnavailable,
			Description: "too many registrations from this address; try again later",
			Status:      http.StatusTooManyRequests,
		})
		return
	}

	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeError(w, errorf(ErrCodeInvalidClientMetadata, "the registration must be sent as application/json"))
		return
	}

	var metadata ClientMetadata
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, registrationBodyLimit))
	if err := decoder.Decode(&metadata); err != nil {
		writeError(w, errorf(ErrCodeInvalidClientMetadata, "the registration is not a valid client metadata document"))
		return
	}

	registered, err := s.RegisterClient(r.Context(), metadata)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, registered)
}

// RegisterClient validates client metadata and registers a dynamic client
// bound to the issuer ctx resolved to.
//
// It does not check Registration.Enabled or rate limit: those belong to the
// public endpoint, and an application calling this directly has already
// decided to register the client.
func (s *Server) RegisterClient(ctx Context, metadata ClientMetadata) (*RegisteredClient, error) {
	accepted, err := s.acceptMetadata(metadata)
	if err != nil {
		return nil, err
	}

	id, err := randomToken(16)
	if err != nil {
		return nil, err
	}
	now := s.now()
	client := &Client{
		ID:           id,
		Name:         accepted.ClientName,
		RedirectURIs: accepted.RedirectURIs,
		GrantTypes:   accepted.GrantTypes,
		Scopes:       ParseScopes(accepted.Scope),
		Dynamic:      true,
		Issuer:       s.issuer(ctx),
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	registered := &RegisteredClient{ClientID: id, ClientIDIssuedAt: now.Unix(), ClientMetadata: accepted}
	if accepted.TokenEndpointAuthMethod != "none" {
		secret, err := randomToken(32)
		if err != nil {
			return nil, err
		}
		client.Confidential = true
		client.SecretHash = HashSecret(secret)
		registered.ClientSecret = secret
		never := int64(0)
		registered.ClientSecretExpiresAt = &never
	}

	if client.Name == "" {
		// A consent screen needs something to call the client. The host it
		// redirects to is the one fact about it that is not self-asserted.
		client.Name = redirectHost(client.RedirectURIs[0])
	}

	if err := s.store.CreateClient(ctx, client); err != nil {
		return nil, errorf(ErrCodeServerError, "could not register the client").WithCause(err)
	}
	return registered, nil
}

// acceptMetadata applies the registration rules and returns the metadata as
// it will be registered.
func (s *Server) acceptMetadata(metadata ClientMetadata) (ClientMetadata, error) {
	cfg := s.cfg.Registration
	var accepted ClientMetadata

	if len(metadata.RedirectURIs) == 0 {
		return accepted, errorf(ErrCodeInvalidRedirectURI, "redirect_uris is required")
	}
	if len(metadata.RedirectURIs) > cfg.MaxRedirectURIs {
		return accepted, errorf(ErrCodeInvalidRedirectURI,
			"no more than "+strconv.Itoa(cfg.MaxRedirectURIs)+" redirect URIs may be registered")
	}
	seen := map[string]bool{}
	for _, uri := range metadata.RedirectURIs {
		if err := s.ValidateRedirectURI(uri); err != nil {
			return accepted, errorf(ErrCodeInvalidRedirectURI, uri+": "+asProtocolError(err).Description)
		}
		if !seen[uri] {
			seen[uri] = true
			accepted.RedirectURIs = append(accepted.RedirectURIs, uri)
		}
	}

	switch method := metadata.TokenEndpointAuthMethod; method {
	case "", "none":
		accepted.TokenEndpointAuthMethod = "none"
	case "client_secret_basic", "client_secret_post":
		if !cfg.AllowConfidential {
			return accepted, errorf(ErrCodeInvalidClientMetadata,
				"only public clients may register here; use token_endpoint_auth_method none with PKCE")
		}
		accepted.TokenEndpointAuthMethod = method
	default:
		return accepted, errorf(ErrCodeInvalidClientMetadata, "unsupported token_endpoint_auth_method")
	}

	grants := metadata.GrantTypes
	if len(grants) == 0 {
		grants = []string{GrantAuthorizationCode, GrantRefreshToken}
	}
	hasCode := false
	for _, grant := range dedupe(grants) {
		switch grant {
		case GrantAuthorizationCode:
			hasCode = true
		case GrantRefreshToken:
		default:
			// client_credentials and the device grant are for clients the
			// application registered itself, not ones that walked in.
			return accepted, errorf(ErrCodeInvalidClientMetadata,
				"the "+grant+" grant cannot be registered here")
		}
		accepted.GrantTypes = append(accepted.GrantTypes, grant)
	}
	if !hasCode {
		return accepted, errorf(ErrCodeInvalidClientMetadata, "grant_types must include authorization_code")
	}

	for _, responseType := range metadata.ResponseTypes {
		if responseType != "code" {
			return accepted, errorf(ErrCodeInvalidClientMetadata, "only the code response_type is supported")
		}
	}
	accepted.ResponseTypes = []string{"code"}

	scopes := ParseScopes(metadata.Scope)
	for _, scope := range scopes {
		if _, registered := s.cfg.Scopes[scope]; !registered || scope == Wildcard {
			return accepted, errorf(ErrCodeInvalidClientMetadata, "unknown scope "+strconv.Quote(scope))
		}
	}
	accepted.Scope = scopes.String()

	accepted.ClientName = sanitizeClientName(metadata.ClientName)
	return accepted, nil
}

// maxClientNameRunes is as much of a self-chosen name as a consent screen
// shows.
const maxClientNameRunes = 100

// sanitizeClientName makes a registrant's name safe to show a person.
//
// Control characters go, and so do format characters — the bidirectional
// overrides among them, which can make a name read as something other than
// what it is.
func sanitizeClientName(name string) string {
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "")
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	cleaned = strings.TrimSpace(cleaned)
	if utf8.RuneCountInString(cleaned) > maxClientNameRunes {
		cleaned = strings.TrimSpace(string([]rune(cleaned)[:maxClientNameRunes]))
	}
	return cleaned
}

func redirectHost(uri string) string {
	if parsed, err := url.Parse(uri); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return uri
}

func dedupe(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// servesIssuer reports whether a client may be used under the issuer this
// operation runs under. A client bound to another issuer is treated as if it
// did not exist, so one tenant's registrations are invisible on another.
func (s *Server) servesIssuer(ctx Context, client *Client) bool {
	return client.Issuer == "" || client.Issuer == s.issuer(ctx)
}

// Prune removes expired rows, then self-registered clients that were never
// used within Registration.UnusedClientTTL.
//
// The clients go second, so a client whose only grant has just expired and
// been removed is removed with it.
func (s *Server) Prune(ctx Context, before time.Time) (PruneResult, error) {
	result, err := s.store.Prune(ctx, before)
	if err != nil {
		return result, err
	}
	pruner, ok := s.store.(ClientPruner)
	if !ok {
		return result, nil
	}
	removed, err := pruner.PruneDynamicClients(ctx, s.now().Add(-s.cfg.Registration.UnusedClientTTL))
	if err != nil {
		return result, errors.Join(errors.New("oauth2: pruning unused dynamic clients"), err)
	}
	result.DynamicClients = removed
	return result, nil
}
