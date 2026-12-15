---
title: API documentation
type: docs
prev: docs/http/context
next: docs/frontend/
weight: 37
sidebar:
  open: true
---

**OpenAPI** is a standard JSON format for describing an HTTP API: its paths,
what each one takes and what it answers. Tools read it to show a browsable
reference, generate client libraries in other languages, and test an API
against its description. `openapi.Provider` builds an OpenAPI 3.1 document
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
paths; leave it empty to describe every route. The two docs routes are never
in the document themselves, even when they sit under one of your prefixes.

## What it describes

Every path, method and path parameter the router knows. Each operation is
named after its handler — `AdminBoardShowHandler_get`, summarised as "Admin
board show" — so a reader can search the code for it, and is tagged by the
first path segment after the prefix, skipping version segments: routes under
`/api/v1/admin/...` are tagged `admin`.

It does not guess request or response bodies. Go handlers do not declare them,
and a document that invents a shape is worse than one that leaves it out.
When you want them in the document — for an API other people integrate
with, say — [describe each operation](#describe-an-operation) yourself.

## Describe an operation

`openapi.Describe` says what one route is for, what it takes and what it
answers. Name the route the way you registered it, method first, with the
group's prefix and the parameter names as written:

```go
package routes

import (
    "lemmego.org/app"
    "lemmego.org/openapi"

    "example.com/myapp/internal/handlers"
)

func APIRoutes(a app.App) {
    api := a.Router().Group("/api/v1")
    api.Get("/posts", handlers.PostIndex)
    api.Post("/posts", handlers.PostStore)
    api.Get("/posts/{post}", handlers.PostShow)

    // PostList, PostCreate and Post are your body types: see below.
    openapi.Describe("GET /api/v1/posts", openapi.Spec{
        Summary:     "List posts",
        Description: "Lists published posts, newest first.",
        Query: []openapi.Param{
            {Name: "page", Type: "integer", Description: "The page to answer, from 1."},
            {Name: "tag", Description: "Only posts with this tag."},
        },
        Response: PostList{},
    })
    openapi.Describe("POST /api/v1/posts", openapi.Spec{
        Summary:  "Create a post",
        Request:  PostCreate{},
        Response: Post{},
        Status:   201,
        Errors:   map[int]string{422: "A field is invalid. The body says which."},
    })
    openapi.Describe("GET /api/v1/posts/{post}", openapi.Spec{
        Summary:  "Get a post",
        Response: Post{},
        Errors:   map[int]string{404: "There is no post with this id."},
    })
}
```

`Request` and `Response` take a value of the Go type the body is encoded
from. Only its type is read, so an empty value will do. See
[Types become schemas](#types-become-schemas).

Call `Describe` in the same route callback that registers the routes, as
above. The document is built each time someone asks for it, from whatever has
been described by then, and a test that boots your application registers the
descriptions along with the routes. Describing a route again replaces its
description. A route you don't describe keeps what the router says about it.

| `Spec` field | What it documents |
|---|---|
| `Summary` | A one-line title, shown in the list of operations. Empty keeps the one made from the handler's name |
| `Description` | A longer explanation, shown on the operation's page |
| `Query` | The query string parameters, as `openapi.Param` values |
| `Request` | The JSON body the operation takes; documented as required |
| `Response` | The JSON body of a successful answer |
| `Status` | The success status; `200` when zero |
| `AlsoStatus` | Other success statuses answering the same body |
| `Errors` | The error statuses it can answer, each with what it means |
| `ErrorBody` | The JSON body of every error response |
| `Example` | A success body to show, as it would be encoded |

An `openapi.Param` has a `Name`, a `Description`, a `Type` — `string`,
`integer`, `number` or `boolean`, and `string` when empty — and `Required`.
Path parameters such as `{post}` are already in the document from the route.

### Success and error responses

Most operations answer one status on success. Set `Status` when it isn't
`200`: `201` for something created, `204` for an answer with no body (leave
`Response` empty). An upsert that answers `201` when it creates and `200`
when it updates lists both, with the same body:

```go
openapi.Describe("PUT /api/v1/users", openapi.Spec{
    Summary:    "Create or update a user",
    Request:    UserUpsert{},
    Response:   User{},
    AlsoStatus: []int{201},
})
```

List every error a client should handle in `Errors`, and give them one body
type with `ErrorBody`. A helper of your own keeps the errors every operation
shares in one place:

```go
type APIError struct {
    Message string              `json:"message" doc:"What went wrong, in a sentence."`
    Errors  map[string][]string `json:"errors,omitempty" doc:"On a 422, the messages for each field at fault."`
}

// describe adds the errors every API call can answer.
func describe(route string, spec openapi.Spec) {
    spec.ErrorBody = APIError{}
    if spec.Errors == nil {
        spec.Errors = map[int]string{}
    }
    spec.Errors[401] = "The API key is missing, wrong or revoked."
    spec.Errors[429] = "Too many requests. Wait for the Retry-After seconds."
    openapi.Describe(route, spec)
}
```

## Types become schemas

The document describes each body with a **JSON Schema**: the fields an
object has, the type of each, and which are always present. `openapi.SchemaOf`
writes one from a Go type, reading it the way `encoding/json` encodes it, so
the schema matches what your handler actually sends:

```go
type Post struct {
    ID          int64      `json:"id"`
    Title       string     `json:"title" doc:"Up to 200 characters."`
    Body        *string    `json:"body" doc:"Markdown, or null for a post with only a title."`
    Tags        []string   `json:"tags,omitempty"`
    PublishedAt *time.Time `json:"published_at"`
    Draft       bool       `json:"-"`
}
```

becomes:

```json
{
  "type": "object",
  "properties": {
    "id": { "type": "integer" },
    "title": { "type": "string", "description": "Up to 200 characters." },
    "body": { "type": ["string", "null"], "description": "Markdown, or null for a post with only a title." },
    "tags": { "type": "array", "items": { "type": "string" } },
    "published_at": { "type": ["string", "null"], "format": "date-time" }
  },
  "required": ["body", "id", "published_at", "title"]
}
```

| In the Go type | In the schema |
|---|---|
| A field's `json` name | The property's name; the Go name when there is no tag |
| `json:"-"`, or an unexported field | Left out |
| `omitempty` | Optional |
| No `omitempty` | Required — `encoding/json` always writes it |
| A pointer | Nullable: its type and `"null"`. Still required without `omitempty`, since a nil pointer is written as `null` |
| `doc:"..."` | The property's description |
| `time.Time` | A `date-time` string |
| `[]byte` | A base64 string |
| A slice or array | An array of the element's schema |
| A map | An object whose values have the element's schema |
| A struct embedded without a `json` tag, exported or not | Its exported fields, as though they were the outer struct's |
| A struct that contains itself | `{"type": "object"}` where it repeats |

Generic types work too, so one envelope can describe every answer:

```go
type Envelope[T any] struct {
    Data T `json:"data"`
}

openapi.Describe("GET /api/v1/posts/{post}", openapi.Spec{Response: Envelope[Post]{}})
```

If your handlers encode an `app.M` or a map rather than a struct, write a
struct that mirrors it, field for field, just for the documentation. Keeping
those types in a package of their own lets them carry `doc` tags without
cluttering your models. [A test](#responses-match-their-schemas) keeps the
two in step.

## Document authentication and servers

A reader needs two more things before they can call your API: where it is,
and how to authenticate. Set them on the provider:

```go
&openapi.Provider{
    Info:              openapi.Info{Title: "Acme API", Version: "1.0"},
    Prefixes:          []string{"/api/v1"},
    Servers:           []openapi.Server{{URL: "https://api.acme.example"}},
    BearerAuth:        true,
    BearerDescription: "An API key, created under Settings → API keys. Keys begin acme_.",
}
```

`Servers` are the base URLs the API is called at. The reference page and
client generators use them as the API's address.

`BearerAuth` documents every operation as taking an `Authorization: Bearer`
token, and `BearerDescription` tells the reader what that token is and where
to get one — an [API key](/docs/security/api-keys), an
[OAuth2 access token](/docs/oauth2), or a JWT.

When your API lives on each tenant's own host, the address depends on the
request. `ServersFor` gives the servers per request, and takes precedence over
`Servers`:

```go
&openapi.Provider{
    Info:     openapi.Info{Title: "Acme API", Version: "1.0"},
    Prefixes: []string{"/api/v1"},
    DocsPath: "/api/v1/docs",
    ServersFor: func(c app.Context) []openapi.Server {
        scheme := "https"
        if c.Request().TLS == nil && c.Request().Header.Get("X-Forwarded-Proto") != "https" {
            scheme = "http"
        }
        return []openapi.Server{{URL: scheme + "://" + c.Request().Host}}
    },
    BearerAuth: true,
}
```

Only trust `X-Forwarded-Proto` when a proxy you run sets it. Here it changes
nothing but a URL in the document.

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

A reference for a public API is meant to be read by anyone. Return `true`,
and keep `Prefixes` to the public API's routes so nothing else is listed:

```go
&openapi.Provider{
    Info:      openapi.Info{Title: "Acme API", Version: "1.0"},
    Prefixes:  []string{"/api/v1"},
    DocsPath:  "/api/v1/docs",
    Authorize: func(app.Context) bool { return true },
}
```

You can register the provider more than once, each with its own `DocsPath`:
say, an internal reference of every route for your team, and a public one of
the API your customers use.

## Keep the docs honest

A description is written once and the code keeps changing. Two tests stop
them drifting apart.

### Every route is described

`openapi.Described` reports whether a route has a description. Walk your
API's routes and fail on any that doesn't, so a new endpoint added without one
fails by name:

```go
import (
    "net/http"
    "strings"
    "testing"

    "lemmego.org/apptest"
    "lemmego.org/openapi"
)

func TestEveryAPIRouteIsDescribed(t *testing.T) {
    a := apptest.New(t, apptest.WithRoutes(routes.APIRoutes))
    checked := 0
    for _, route := range a.App().Router().Routes() {
        if !strings.HasPrefix(route.Path, "/api/v1/") ||
            route.Method == http.MethodHead || route.Method == http.MethodOptions {
            continue
        }
        checked++
        if !openapi.Described(route.Method, route.Path) {
            t.Errorf("%s %s has no openapi.Describe", route.Method, route.Path)
        }
    }
    if checked == 0 {
        t.Fatal("no API routes were found, so nothing was checked")
    }
}
```

The last check matters: a test that finds no routes, because a prefix
changed, would otherwise pass while checking nothing.

### Responses match their schemas

A description can still be wrong: a field renamed in the handler and not in
the documentation type, a field that turned out to be nullable. Call each
endpoint in a test, and hold its answer to the schema the document gives for
that status. This checker covers what `SchemaOf` writes — types, required
fields, and fields the document doesn't list:

```go
import (
    "fmt"
    "math"
)

// conforms lists where a decoded JSON value breaks a schema.
func conforms(schema map[string]any, value any, at string) []string {
    if !hasType(schema["type"], value) {
        return []string{fmt.Sprintf("%s: %v is not %v", at, value, schema["type"])}
    }
    var problems []string
    switch v := value.(type) {
    case map[string]any:
        required, _ := schema["required"].([]any)
        for _, name := range required {
            if _, ok := v[name.(string)]; !ok {
                problems = append(problems, at+"."+name.(string)+": missing")
            }
        }
        properties, _ := schema["properties"].(map[string]any)
        values, _ := schema["additionalProperties"].(map[string]any)
        for name, field := range v {
            switch property, ok := properties[name].(map[string]any); {
            case ok:
                problems = append(problems, conforms(property, field, at+"."+name)...)
            case values != nil:
                problems = append(problems, conforms(values, field, at+"."+name)...)
            case properties != nil:
                problems = append(problems, at+"."+name+": not in the documentation")
            }
        }
    case []any:
        if items, ok := schema["items"].(map[string]any); ok {
            for i, item := range v {
                problems = append(problems, conforms(items, item, fmt.Sprintf("%s[%d]", at, i))...)
            }
        }
    }
    return problems
}

func hasType(want, value any) bool {
    switch w := want.(type) {
    case nil:
        return true // the schema doesn't say
    case []any:
        for _, one := range w {
            if hasType(one, value) {
                return true
            }
        }
        return false
    case string:
        switch v := value.(type) {
        case nil:
            return w == "null"
        case bool:
            return w == "boolean"
        case float64:
            return w == "number" || w == "integer" && v == math.Trunc(v)
        case string:
            return w == "string"
        case []any:
            return w == "array"
        case map[string]any:
            return w == "object"
        }
    }
    return false
}
```

Fetch the document from your application, find the operation's schema, and
check a real answer against it:

```go
import (
    "encoding/json"
    "strconv"
    "testing"

    "lemmego.org/app"
    "lemmego.org/apptest"
    "lemmego.org/openapi"
)

func TestPostShowMatchesItsDocs(t *testing.T) {
    a := apptest.New(t,
        apptest.WithProviders(&openapi.Provider{
            Prefixes:  []string{"/api/v1"},
            Authorize: func(app.Context) bool { return true },
        }),
        apptest.WithRoutes(routes.APIRoutes),
    )
    var document map[string]any
    if err := json.Unmarshal(a.Get("/docs/api.json").Send().AssertStatus(200).Body, &document); err != nil {
        t.Fatal(err)
    }

    response := a.Get("/api/v1/posts/1").Send() // with the records and key your API needs
    schema := schemaFor(t, document, "get", "/api/v1/posts/{post}", response.StatusCode)
    var body any
    if err := json.Unmarshal(response.Body, &body); err != nil {
        t.Fatal(err)
    }
    for _, problem := range conforms(schema, body, "body") {
        t.Error(problem)
    }
}

// schemaFor is the schema the document gives an operation's answer with a
// status; a status the document doesn't list fails the test.
func schemaFor(t *testing.T, document map[string]any, method, path string, status int) map[string]any {
    t.Helper()
    paths, _ := document["paths"].(map[string]any)
    item, _ := paths[path].(map[string]any)
    operation, _ := item[method].(map[string]any)
    responses, _ := operation["responses"].(map[string]any)
    response, ok := responses[strconv.Itoa(status)].(map[string]any)
    if !ok {
        t.Fatalf("%s %s answered %d, which the document doesn't list", method, path, status)
    }
    content, _ := response["content"].(map[string]any)
    media, _ := content["application/json"].(map[string]any)
    schema, _ := media["schema"].(map[string]any)
    return schema
}
```

Fill every list your endpoint answers with at least one record before you
call it. An empty list passes any item schema, so it checks nothing.

## Next steps

- [API keys](/docs/security/api-keys) — letting your users call the API you
  are documenting.
- [Request handling](/docs/http/request-handling) — binding and validating
  the bodies you describe here.
- [Testing](/docs/testing) — the `apptest` requests these checks use.
