---
title: API documentation
type: docs
prev: docs/http/context
next: docs/frontend/
weight: 37
sidebar:
  open: true
---

`openapi.Provider` describes your HTTP API as an OpenAPI 3.1 document built
from the routes you registered, and serves a page to browse it.

## Register the provider

```go
&openapi.Provider{
    Info:     openapi.Info{Title: "Productshore API", Version: "1.0.0"},
    Prefixes: []string{"/api"},
}
```

| Path | Contents |
|---|---|
| `/docs/api.json` | The OpenAPI document |
| `/docs/api` | The same document in Stoplight Elements |

`DocsPath` moves both. `Prefixes` limits the document to routes under those
paths; leave it empty to describe every route.

## What it describes

Every path, method and path parameter the router knows. Each operation is
named after its handler — `AdminBoardShowHandler_get`, summarised as "Admin
board show" — so a reader can search the code for it, and is tagged by the
first path segment after the prefix, skipping version segments: routes under
`/api/v1/admin/...` are tagged `admin`.

It does not guess request or response bodies. Go handlers do not declare them,
and a document that invents a shape is worse than one that leaves it out.

## Who can read it

The document lists every route, so it is open only when `APP_ENV` is `local`,
`development`, `dev`, `testing` or `test`, and answers 403 elsewhere. Set
`Authorize` to decide otherwise:

```go
&openapi.Provider{
    Prefixes:  []string{"/api"},
    Authorize: func(c app.Context) bool { return isStaff(c) },
}
```
