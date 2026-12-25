---
title: Service Container
type: docs
prev: docs/core-concepts/application-bootstrap
next: docs/core-concepts/provider-plugin-system
weight: 22
sidebar:
  open: true
---

## Register and read services

Providers register fully constructed services during boot. The registry stores
one instance under each exact Go type for the life of the application.

```go
func (p *MailProvider) Provide(boot *app.ProviderContext) error {
    return boot.Register[*Mailer](p.Mailer)
}
```

Register against an interface when consumers depend on that interface. The
registration is keyed by the declared interface, so a lookup by implementation
type will miss unless it was registered separately.

```go
return boot.Register[Sender](smtpSender)
```

Use `Require[T]` while building a provider that depends on a service.
Return its error from `Provide` so startup reports which provider and type
are missing. Declare the dependency with `Needs`, and your provider starts
after the one that supplies it wherever the two are listed — see
[Declaring what a provider needs](/docs/core-concepts/provider-plugin-system#declaring-what-a-provider-needs).

```go
sender, err := boot.Services().Require[Sender]()
if err != nil {
    return err
}
return boot.Register(NewNotifier(sender))
```

Handlers and commands have a read view. Use `Lookup[T]` for a service
that is genuinely optional. Use `Require[T]` when a missing dependency should
be returned as an error, or `Get[T]` only when absence is a programming
error. Prefer passing required dependencies into handlers when constructing them.

```go
db := c.Services().Get[*orm.DB]()          // in a handler
db := a.Services().Get[*orm.DB]()          // on an App, in a command or provider
```

`Get[T]` is `MustGet[T]` under the name the package function `app.Get[T](a)`
uses, and either spelling panics naming the missing type.

{{< callout type="info" >}}
**Why `c.Services().Get[T]()` and not `c.Get[T]()`.** `App` and `Context` are
interfaces, and Go does not allow an interface method to have type
parameters — generic methods exist only on concrete types. `ServiceView` is
one, so the type-parameterised lookups live there.
{{< /callout >}}

```go
sender, enabled := c.Services().Lookup[Sender]()
```

Duplicate registrations and nil values are errors. Use
`RegisterIfAbsent[T]` only when the service is an intentional fallback.
Providers that own resources implement `ShutdownProvider`. Cleanup runs
in reverse order, including after partial startup.


## Boot and shutdown

Call `Boot()` once before serving requests. Concurrent calls share the same
startup result. If a provider fails, already-entered providers are shut down
in reverse order and cleanup errors are joined with the startup error. Call
`Shutdown(ctx)` to stop the application explicitly; `Run()` also drains HTTP
requests before shutdown.
