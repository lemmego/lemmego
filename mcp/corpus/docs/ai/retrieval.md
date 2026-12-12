---
title: Embeddings and retrieval
type: docs
prev: docs/ai/file-tools
next: docs/ai/media
weight: 144
sidebar:
  open: true
---

Keyword search finds "refund" only where the text says "refund". Searching by
meaning finds "can I get my money back?" too. That works through
**embeddings**: a model turns a piece of text into a list of numbers — a
**vector** — so that texts with similar meanings get vectors close together.
Store a vector for each of your documents, turn the user's question into a
vector the same way, and the closest documents are the most relevant ones.

Giving a model those documents before it answers is called **retrieval**. The
SDK provides the embedding call and the retrieval step; you supply the place
the vectors are stored.

## Create embeddings

`Embed` turns one or more texts into vectors, one per input, in order:

```go
response, err := client.Embed(ctx, ai.EmbeddingRequest{
    Model:  "text-embedding-3-small",
    Inputs: []string{"How do I reset my password?", "Billing happens monthly."},
})
if err != nil {
    return err
}
first := response.Vectors[0] // []float32
```

The `openai` adapter is the bundled one that creates embeddings. Every input
must be non-empty. Use the same model for your documents and your queries —
vectors from different models cannot be compared.

## Store the vectors

A **vector store** keeps documents with their vectors and finds the ones
nearest a query vector. The SDK defines the interface; the storage is yours —
a Postgres table with the `pgvector` extension, a hosted vector database, or a
slice in memory for tests.

```go
// in package ai
type VectorStore interface {
    Index(context.Context, RetrievalScope, []Document, [][]float32) error
    Search(context.Context, RetrievalScope, []float32, int) ([]Document, error)
}
```

`Index` receives documents and their vectors in matching order; `Search`
receives a query vector and the most documents to return. An `ai.Document`
has an `ID`, its `Content`, and `Metadata` of your choosing.
`ai.RetrievalScope` has the same three fields as a
[conversation scope](/docs/ai/conversations#whose-conversation-it-is) —
`TenantID`, `ParticipantType`, `ParticipantID` — and your store must keep
every scope's documents apart.

Here is a store for tests and small datasets. It compares the query with every
document, so do not use it for more than a few thousand:

```go
type memoryVectors struct {
    mu   sync.Mutex
    rows map[ai.RetrievalScope][]indexed
}

type indexed struct {
    doc    ai.Document
    vector []float32
}

func (m *memoryVectors) Index(_ context.Context, scope ai.RetrievalScope, docs []ai.Document, vectors [][]float32) error {
    if len(docs) != len(vectors) {
        return errors.New("one vector per document")
    }
    m.mu.Lock()
    defer m.mu.Unlock()
    if m.rows == nil {
        m.rows = map[ai.RetrievalScope][]indexed{}
    }
    for i := range docs {
        m.rows[scope] = append(m.rows[scope], indexed{docs[i], vectors[i]})
    }
    return nil
}

func (m *memoryVectors) Search(_ context.Context, scope ai.RetrievalScope, query []float32, limit int) ([]ai.Document, error) {
    m.mu.Lock()
    rows := slices.Clone(m.rows[scope])
    m.mu.Unlock()
    slices.SortFunc(rows, func(a, b indexed) int {
        return cmp.Compare(cosine(b.vector, query), cosine(a.vector, query))
    })
    docs := make([]ai.Document, 0, limit)
    for _, row := range rows[:min(limit, len(rows))] {
        docs = append(docs, row.doc)
    }
    return docs, nil
}

func cosine(a, b []float32) float64 {
    var dot, na, nb float64
    for i := range min(len(a), len(b)) {
        dot += float64(a[i]) * float64(b[i])
        na += float64(a[i]) * float64(a[i])
        nb += float64(b[i]) * float64(b[i])
    }
    if na == 0 || nb == 0 {
        return 0
    }
    return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
```

## Index your documents

Embed each document's content and hand both to the store:

```go
docs := []ai.Document{
    {ID: "kb-12", Content: "To reset your password, open Settings → Security."},
    {ID: "kb-31", Content: "Refunds are issued to the original card within 5 days."},
}

contents := make([]string, len(docs))
for i, d := range docs {
    contents[i] = d.Content
}
embedded, err := client.Embed(ctx, ai.EmbeddingRequest{
    Model:  "text-embedding-3-small",
    Inputs: contents,
})
if err != nil {
    return err
}
err = store.Index(ctx, scope, docs, embedded.Vectors)
```

## Retrieve

`ai.Retriever` embeds a query and searches the store in one call:

```go
retriever := ai.Retriever{Client: client, Store: store}

found, err := retriever.Retrieve(ctx, scope, ai.RetrievalRequest{
    Query: "I want my money back",
    Model: "text-embedding-3-small",
    Limit: 3,
})
```

`Query`, `Model` and a positive `Limit` are required, and every scope field
must be set — otherwise `Retrieve` returns an error before calling the model
provider. Set `Provider` if the embeddings come from a model provider other
than the default.

### Let the model search

Usually you want the model to decide when to look something up. Wrap the
retriever in a [tool](/docs/ai/tools):

```go
type searchInput struct {
    Query string `json:"query"`
}

search, err := ai.NewTool(
    "search_help_center",
    "Search the help center for articles relevant to the customer's question.",
    json.RawMessage(`{
        "type": "object",
        "properties": {"query": {"type": "string"}},
        "required": ["query"],
        "additionalProperties": false
    }`),
    func(in searchInput) error {
        if strings.TrimSpace(in.Query) == "" {
            return errors.New("query is required")
        }
        return nil
    },
    func(ctx context.Context, in searchInput) (string, error) {
        found, err := retriever.Retrieve(ctx, scope, ai.RetrievalRequest{
            Query: in.Query, Model: "text-embedding-3-small", Limit: 3,
        })
        if err != nil {
            return "", err
        }
        if len(found) == 0 {
            return "No matching articles.", nil
        }
        var b strings.Builder
        for _, doc := range found {
            fmt.Fprintf(&b, "[%s] %s\n\n", doc.ID, doc.Content)
        }
        return b.String(), nil
    },
)
```

The model chooses the query; `scope` comes from your handler, so the search
only ever reaches the current tenant's documents.

## Reranking and classification

The client has two more operations for search pipelines:

- `Rerank` reorders candidate documents by how well they answer a query, and
  returns each with a `Score`. A typical use is to retrieve twenty documents
  cheaply, then rerank them and keep the best three.
- `Classify` answers fixed-choice questions about a text, such as "which team
  should handle this?" with the choices you list.

```go
ranked, _, err := client.Rerank(ctx, ai.RerankRequest{
    Provider:  "reranker",
    Model:     "my-rerank-model",
    Query:     "I want my money back",
    Documents: found,
    Limit:     3,
})
```

`ranked` holds `ai.RankedDocument` values — the `Document`, its `Score`, and
its `Index` in the list you passed — best first; the second result is the
token usage. None of the bundled adapters performs either operation, so both return
`ai.ErrUnsupportedCapability` until you register a model provider that does.
[Your own model provider](/docs/ai/reliability#write-your-own-model-provider)
shows how to add one.

## Behaviour and limits

- `Embed` returns `ai.ErrUnsupportedCapability` from a model provider that does
  not create embeddings, before any request is sent.
- Embeddings cost tokens like any other call. Embed each document once, when
  it is written, and store the vector — not on every search.
- When a document changes, embed it again and replace its vector; a stale
  vector still matches the old text.

## Next steps

- [Images, audio and files](/docs/ai/media) — the other non-text operations.
- [Fallbacks, middleware and capabilities](/docs/ai/reliability) — adding a
  model provider of your own.
