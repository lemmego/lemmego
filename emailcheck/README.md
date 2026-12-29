# lemmego/emailcheck

Checks an email address for two things its shape cannot tell you: whether it
belongs to a disposable (throwaway) mail service, and whether its domain can
receive mail at all.

```go
v.Field("email", i.Email).Required().Email().
    Check(emailcheck.NotDisposable(c)).
    Check(emailcheck.ReceivesMail(c))
```

| Rule | Fails when | Message key |
|---|---|---|
| `NotDisposable(ctx)` | the domain, or a parent of it, is on the disposable list (or, with `CheckMXHosts`, its mail servers belong to a disposable service) | `validation.email_not_disposable` — "Please use a permanent email address" |
| `ReceivesMail(ctx)` | the domain does not exist, publishes a null MX (RFC 7505), or has neither MX nor A/AAAA records | `validation.email_receives_mail` — "This email domain doesn't receive mail" |

A DNS lookup that cannot be answered — a timeout, SERVFAIL, no network, a
cancelled request — **passes** and is logged at debug level, so a DNS outage
never blocks a sign-up. Lookups take the request's context, are bounded at two
seconds, and are cached in memory (an hour for a domain that receives mail, ten
minutes for one that does not; failures are never cached).

## Configuration

List `&emailcheckprovider.Provider{}` (`lemmego.org/emailcheck/provider`) with
your providers to configure the checks from the environment. Without it the
rules use `emailcheck.Default()`, with default options.

| Variable | Default | Meaning |
|---|---|---|
| `EMAILCHECK_ALLOW` | — | domains never treated as disposable, comma separated; allow wins |
| `EMAILCHECK_BLOCK` | — | domains added to the disposable list |
| `EMAILCHECK_MX_HOSTS` | `false` | also treat a domain served by a disposable service's mail servers as disposable |
| `EMAILCHECK_DNS` | `true` | `false` turns every lookup off (tests, offline development) |
| `EMAILCHECK_DNS_TIMEOUT` | `2s` | bound on the lookups for one domain |
| `EMAILCHECK_CACHE_TTL` | `1h` | how long a domain that receives mail is remembered; `0s` turns it off |
| `EMAILCHECK_NEGATIVE_CACHE_TTL` | `10m` | how long a domain that does not is remembered; `0s` turns it off |

In code, `emailcheck.New(emailcheck.Options{...})` builds a Checker with the
same options and a `Resolver` of your own, and `emailcheck.WithChecker(ctx, c)`
makes the rules use it.

## The list

`disposable_domains.txt.gz` is the blocklist of the
[disposable-email-domains](https://github.com/disposable-email-domains/disposable-email-domains)
project, released under CC0 1.0 (a public domain dedication; see
`disposable_domains_LICENSE.txt`, which names the upstream commit). It is
embedded in the binary gzipped (about 70 KB) and unpacked into a set on the
first lookup that needs it (under two milliseconds, once per process), so
importing the package or booting the provider costs nothing. A lookup takes
well under a microsecond and allocates nothing for an ASCII domain.

The list ships with each release. To refresh it:

```shell
cd emailcheck
go generate .                                       # the upstream main branch
go run ./internal/gendisposable -ref <commit>       # or a pinned commit
```

The generator prints how many domains were added and removed (`-v` lists
them); the compressed file shows no diff of its own. Commit
`disposable_domains.txt.gz` and `disposable_domains_LICENSE.txt` together. The
output is reproducible: the same upstream commit gives the same bytes. Set
`GITHUB_TOKEN` if the GitHub API refuses an anonymous request; without it the
generator resolves the commit with `git ls-remote`.

`mxhosts.go` holds a short, reviewed list of mail servers used by disposable
services whose own domain is not on the list. `go run ./internal/gendisposable
-mx-candidates 50` prints candidates for it; add only servers dedicated to
disposable mail, never a large provider, a forwarding service or a parking
service a real user's domain might also use.

## Dependencies

The standard library, `golang.org/x/net/idna` and `lemmego.org/ctxkey`. The
framework is reached only from `emailcheck/provider`. A test asserts both.
