---
title: Calling Third-Party APIs
type: docs
prev: docs/oauth2/tokens-and-keys
next: docs/cli/
weight: 158
sidebar:
  open: true
---

Sometimes your application needs to act inside somebody else's: create a Jira
issue for a workspace, post to a Slack channel, read a GitHub repository. You
cannot ask your users for their Jira password, so you use OAuth2 from the
other side. Your application is the **client**: it sends the user to Jira to
approve the connection, Jira sends them back with a one-time **code**, and you
trade that code for an **access token** — a key that opens their Jira account
to your application, within the permissions they approved. Most providers
also hand you a **refresh token**, which you use to get a new access token
when the old one expires, without asking the user again.

The `oauth2/client` package handles the parts every integration repeats:

- a `state` parameter that proves, when the user comes back, which workspace
  and user the connection is for (`NewState`, `ReadState`);
- the link to send the user to, and the code-for-token exchange
  (`Config.AuthorizeURL`, `Config.Exchange`);
- a current access token whenever you need one, refreshed and saved for you
  when it has expired (`Config.AccessToken` with a `TokenStore`).

The rest of this section covers the opposite role — your application issuing
tokens to others. You don't need the OAuth2 server provider to use this
package; there is nothing to register.

## Describe the provider

Register your application with the provider first. It gives you a client id
and a client secret, and asks for your callback URL. Then describe it with a
`client.Config`. Keep the credentials in your application's settings, so they
are read from `.env` with the rest of its configuration:

```go
// internal/configs/configs.go
type Settings struct {
    JiraClientID     string
    JiraClientSecret string `secret:"true"`
}

func New(env *config.Env) Settings {
    return Settings{
        JiraClientID:     env.String("JIRA_CLIENT_ID", ""),
        JiraClientSecret: env.String("JIRA_CLIENT_SECRET", ""),
    }
}
```

and build the `client.Config` from the application a context belongs to:

```go
import (
    "context"

    "lemmego.org/app"
    "lemmego.org/oauth2/client"

    "example.com/my-project/internal/configs"
)

func Jira(ctx context.Context) *client.Config {
    settings := configs.From(ctx)
    return &client.Config{
        ClientID:     settings.JiraClientID,
        ClientSecret: settings.JiraClientSecret,
        AuthURL:      "https://auth.atlassian.com/authorize",
        TokenURL:     "https://auth.atlassian.com/oauth/token",
        RedirectURL:  app.ConfigFrom(ctx).URL + "/integrations/jira/callback",
        Scopes:       []string{"read:jira-work", "write:jira-work", "offline_access"},
        AuthParams:   map[string]string{"audience": "api.atlassian.com", "prompt": "consent"},
    }
}
```

`AuthURL`, `TokenURL` and the scope names come from the provider's
documentation. `AuthParams` adds whatever extra parameters the provider wants
on the authorize link — Atlassian's `audience`, Slack's `user_scope`, and so
on. Scopes are sent space-separated; if a provider wants another separator,
pass the whole string as `AuthParams["scope"]` instead.

| Field | Default |
|---|---|
| `AuthStyle` | `client.AuthStyleAutoDetect` — tries HTTP Basic credentials, then the request body, and remembers which worked. Set `AuthStyleInHeader` or `AuthStyleInParams` if you know. |
| `RefreshSkew` | `client.DefaultRefreshSkew`, one minute: a token is refreshed when it has less than this left |
| `HTTPClient` | `http.DefaultClient`, for the token requests |

## Send the user to authorize

When the user clicks "Connect Jira", redirect them to the provider with a
signed `state`:

```go
type connectState struct {
    WorkspaceID string `json:"w"`
    UserID      string `json:"u"`
}

// stateKey signs the state with the application's APP_KEY.
func stateKey(c app.Context) []byte { return []byte(c.Config().Key) }

func ConnectJira(c app.Context) error {
    state, err := client.NewState(stateKey(c), connectState{
        WorkspaceID: currentWorkspaceID(c),
        UserID:      currentUserID(c),
    }, 10*time.Minute)
    if err != nil {
        return err
    }
    return c.Redirect(Jira(c.RequestContext()).AuthorizeURL(state))
}
```

`NewState` encodes whatever you give it as JSON and signs it with your key, so
the value that comes back cannot be swapped for another workspace's. This
matters because the callback often arrives without the session that started
the flow — on another host, after the provider's redirect — and an unsigned
state would let anyone attach their Jira account to someone else's workspace.

The state is readable by anyone who sees the URL; it is signed, not
encrypted. Put ids in it, not secrets.

## Handle the callback

The provider redirects the user to your `RedirectURL` with `code` and `state`
in the query string. Check the state, then exchange the code:

```go
func JiraCallback(c app.Context) error {
    var state connectState
    if err := client.ReadState(stateKey(c), c.Query("state"), &state); err != nil {
        return c.Forbidden(err)
    }
    if c.Query("error") != "" {
        return c.Redirect("/settings/integrations?jira=denied")
    }

    token, err := Jira(c.RequestContext()).Exchange(c.RequestContext(), c.Query("code"))
    if err != nil {
        return c.BadRequest(err)
    }

    store := &IntegrationStore{WorkspaceID: state.WorkspaceID, Provider: "jira"}
    if err := store.Save(c.RequestContext(), token); err != nil {
        return err
    }
    return c.Redirect("/settings/integrations?jira=connected")
}
```

`ReadState` returns `client.ErrInvalidState` for a state that was altered or
signed with another key, and `client.ErrExpiredState` when the user took
longer than the lifetime you gave `NewState`.

The returned `*client.Token` has `AccessToken`, `RefreshToken`, `TokenType`,
`Expiry` (zero for a token that never expires) and `Scope` — what the user
actually granted, which can be less than you asked for. Anything else the
provider put in the response, such as Slack's `team`, is available from
`token.Extra("team")` at this point; only the named fields survive being
saved and loaded.

## Store the tokens

Where the tokens live is up to you — usually a row in an integrations table,
one per workspace and provider. Implement `client.TokenStore` over it:

```go
type IntegrationStore struct {
    WorkspaceID string
    Provider    string
}

func (s *IntegrationStore) Load(ctx context.Context) (*client.Token, error) {
    row, err := findIntegration(ctx, s.WorkspaceID, s.Provider)
    if errors.Is(err, orm.ErrNotFound) {
        return nil, client.ErrNoToken
    }
    if err != nil {
        return nil, err
    }
    return &client.Token{
        AccessToken:  row.AccessToken,
        RefreshToken: row.RefreshToken,
        Expiry:       row.ExpiresAt,
    }, nil
}

func (s *IntegrationStore) Save(ctx context.Context, token *client.Token) error {
    return saveIntegration(ctx, s.WorkspaceID, s.Provider, &Integration{
        AccessToken:  token.AccessToken,
        RefreshToken: token.RefreshToken,
        ExpiresAt:    token.Expiry,
    })
}
```

`Load` returns `client.ErrNoToken` (or a nil token) when the workspace has
not connected. A refresh token is as good as a password to that account, so
consider [encrypting](/docs/security/encryption) both tokens before they reach
the database.

## Call the API

Whenever you need to call the provider, ask the config for a token:

```go
func ListJiraProjects(ctx context.Context, workspaceID, cloudID string) (*http.Response, error) {
    store := &IntegrationStore{WorkspaceID: workspaceID, Provider: "jira"}
    accessToken, err := Jira(ctx).AccessToken(ctx, store)
    if client.IsNoToken(err) || errors.Is(err, client.ErrNoRefreshToken) {
        return nil, errors.New("jira is not connected; ask the user to connect it again")
    }
    if err != nil {
        return nil, err
    }

    req, err := http.NewRequestWithContext(ctx, http.MethodGet,
        "https://api.atlassian.com/ex/jira/"+cloudID+"/rest/api/3/project", nil)
    if err != nil {
        return nil, err
    }
    req.Header.Set("Authorization", "Bearer "+accessToken)
    return http.DefaultClient.Do(req)
}
```

Don't worry about expiry yourself. `AccessToken` loads the token, and if it
has expired or will within `RefreshSkew`, refreshes it and saves the new one
through your store before returning it. If the provider did not send a new
refresh token, the old one is kept.

| Error | Meaning |
|---|---|
| `client.ErrNoToken` (check with `client.IsNoToken`) | Nothing is stored: the workspace never connected, or disconnected |
| `client.ErrNoRefreshToken` | The access token expired and there is nothing to renew it with; the user has to connect again |
| Any other error | Your store failed, or the provider refused the refresh — typically because the user revoked access |

`Config.Refresh(ctx, refreshToken)` is there if you need to refresh outside
`AccessToken`.

## Refreshing from more than one process

Some providers — Atlassian and Linear among them — **rotate** refresh tokens:
using one invalidates it and returns a new one. If two processes notice an
expired token at the same moment and both refresh, one of them spends a
refresh token the other has already used, and the connection breaks until
the user reconnects.

If more than one process serves your application, make your store a
`client.Locker` as well. `AccessToken` then takes the lock, reads the token
again, and only refreshes if no one else just did. A [cache
lock](/docs/cache/locks) on a shared Redis is the usual way to build it:

```go
func (s *IntegrationStore) Lock(ctx context.Context) (func(), error) {
    lock := cache.NewLock(ctx, "oauth-refresh:"+s.Provider+":"+s.WorkspaceID, 30*time.Second)
    acquired, err := lock.Block(ctx, 10*time.Second)
    if err != nil {
        return nil, err
    }
    if !acquired {
        return nil, errors.New("another process is refreshing this connection")
    }
    return func() { lock.Release(context.WithoutCancel(ctx)) }, nil
}
```

The lock is only taken when a refresh is needed, so an ordinary call with a
fresh token costs one `Load`.

## Limits

- **No PKCE.** The exchange authenticates with your client secret and sends
  no PKCE verifier, which suits a server-side application. A provider that
  requires PKCE is not supported.
- **A state can be replayed until it expires.** It proves who started the
  flow, not that this is the first time it came back; keep its lifetime to
  minutes.
- **Signing users in is a different job.** This package keeps tokens for
  calling an API. Letting people sign in to your application with an outside
  account is `auth`'s social sign-in (`auth.SocialProvider`), which keeps an
  identity rather than tokens.

## Next steps

- [Encryption](/docs/security/encryption) — protecting the stored tokens.
- [Atomic locks](/docs/cache/locks) — the lock behind `client.Locker`.
- [Queue](/docs/queue) — calling the provider from a background job.
