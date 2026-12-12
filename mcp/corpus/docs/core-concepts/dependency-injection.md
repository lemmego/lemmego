---
title: Dependency Injection
type: docs
prev: docs/core-concepts/tenant-feature-modules
next: docs/core-concepts/event-system
weight: 26
sidebar:
  open: true
---

Build application services with ordinary Go constructors. Put the interfaces
a service needs in its constructor and keep the resulting dependencies on
the service. Tests can supply a fake without booting the application.

```go
type Sender interface {
    Send(ctx context.Context, message string) error
}

type Notifier struct {
    sender Sender
}

func NewNotifier(sender Sender) *Notifier {
    return &Notifier{sender: sender}
}
```

Use [the service registry](../service-container/) at the application boundary,
where providers assemble services and integrations look up optional
capabilities. In a provider, resolve required dependencies during boot and
pass them into constructors:

```go
func (p *NotificationProvider) Provide(boot *app.ProviderContext) error {
    sender, err := boot.Services().Require[Sender]()
    if err != nil {
        return err
    }
    return boot.Register(NewNotifier(sender))
}
```

Build request specific values inside the request or middleware. Pass the
request context into operations that need cancellation or request metadata.
