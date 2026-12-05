package oauth2

import (
	"errors"
	"net/url"
	"testing"
)

func TestClientCredentialsGrantValidationAndIssue(t *testing.T) {
	h := newHarness(t)
	ctx := ctxOf(t)

	if _, err := h.server.ClientCredentialsGrant(ctx, &Client{ID: "wrong-grant"}, url.Values{}); protocolCode(err) != ErrCodeUnauthorizedClient {
		t.Fatalf("wrong grant error = %v", err)
	}
	if _, err := h.server.ClientCredentialsGrant(ctx, &Client{
		ID: "public", GrantTypes: []string{GrantClientCredentials}, Confidential: false,
	}, url.Values{}); protocolCode(err) != ErrCodeUnauthorizedClient {
		t.Fatalf("public client error = %v", err)
	}

	client, _ := h.confidentialClient("service", GrantClientCredentials)
	response, err := h.server.ClientCredentialsGrant(ctx, client, url.Values{"scope": {"read write"}})
	if err != nil {
		t.Fatal(err)
	}
	if response.AccessToken == "" || response.RefreshToken != "" || response.TokenType != "Bearer" {
		t.Fatalf("client credentials response = %#v", response)
	}
}

func TestPersonalAccessTokenValidationAndIssue(t *testing.T) {
	h := newHarness(t)
	ctx := ctxOf(t)

	if _, _, err := h.server.CreatePersonalAccessToken(ctx, "", "cli", Scopes{"read"}); protocolCode(err) != ErrCodeInvalidRequest {
		t.Fatalf("empty user error = %v", err)
	}
	if _, _, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "cli", Scopes{"read"}); protocolCode(err) != ErrCodeServerError {
		t.Fatalf("missing client error = %v", err)
	}

	client := &Client{
		ID: PersonalAccessClientID, Name: "Personal tokens",
		GrantTypes: []string{GrantPersonalAccess}, Confidential: true,
	}
	if err := h.store.CreateClient(ctx, client); err != nil {
		t.Fatal(err)
	}
	response, token, err := h.server.CreatePersonalAccessToken(ctx, "user-1", "laptop", Scopes{"read"})
	if err != nil {
		t.Fatal(err)
	}
	if response.AccessToken == "" || token == nil || token.Name != "laptop" || token.UserID != "user-1" {
		t.Fatalf("personal access token response=%#v token=%#v", response, token)
	}
}

func TestAuthorizationDenialAndProtocolErrors(t *testing.T) {
	h := newHarness(t)
	client := h.publicClient("browser", GrantAuthorizationCode)
	request := &AuthorizeRequest{Client: client, RedirectURI: "https://app.example.com/cb", State: "state-1"}
	denial := h.server.DenyAuthorization(request)
	if denial == nil || denial.Location() == "" {
		t.Fatal("authorization denial did not produce a redirect")
	}
	if got := errorf(ErrCodeInvalidRequest, "bad request").Error(); got != "invalid_request: bad request" {
		t.Fatalf("protocol Error.Error() = %q", got)
	}
	if got := (&Error{Code: ErrCodeInvalidClient}).Error(); got != ErrCodeInvalidClient {
		t.Fatalf("empty-description error = %q", got)
	}
	cause := errors.New("private database detail")
	protocol := errorf(ErrCodeServerError, "generic message").WithCause(cause)
	if errors.Unwrap(protocol) != cause || protocol.Error() != "server_error: generic message" {
		t.Fatalf("cause changed public error: %v / %v", errors.Unwrap(protocol), protocol)
	}
}

func protocolCode(err error) string {
	var protocol *Error
	if errors.As(err, &protocol) {
		return protocol.Code
	}
	return ""
}
