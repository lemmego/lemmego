# Lemmego AI

`lemmego.org/ai` provides a provider-neutral API for model requests, tools,
agents, conversations, and common AI capabilities. Provider SDKs are isolated
in adapter packages; application code works with Lemmego types.

## Install

Install only the provider adapters and integrations the application uses:

```bash
go get lemmego.org/ai lemmego.org/ai/openai lemmego.org/ai/anthropic lemmego.org/ai/google lemmego.org/ai/deepseek
```

The OpenAI adapter also supports OpenAI-compatible endpoints. A provider key is
required when constructing an adapter; there is no implicit environment lookup
or default model.

## Configure a client

```go
import (
	"lemmego.org/ai"
	"lemmego.org/ai/anthropic"
	"lemmego.org/ai/deepseek"
	"lemmego.org/ai/google"
	"lemmego.org/ai/openai"
)

// env is the application's *config.Env — c.Env() in an app.Lazy builder —
// so a missing key is reported at boot with every other configuration problem.
openAI, err := openai.New(openai.Config{APIKey: env.Require("OPENAI_API_KEY")})
if err != nil { return err }
claude, err := anthropic.New(anthropic.Config{APIKey: env.Require("ANTHROPIC_API_KEY")})
if err != nil { return err }
deepseekProvider, err := deepseek.New(deepseek.Config{
	APIKey: env.Require("DEEPSEEK_API_KEY"),
	Thinking: deepseek.ThinkingDisabled,
	ReasoningEffort: deepseek.ReasoningEffortHigh,
})
if err != nil { return err }
gemini, err := google.New(google.Config{APIKey: env.Require("GOOGLE_AI_API_KEY")})
if err != nil { return err }

client, err := ai.NewClient("openai", map[string]ai.Provider{
	"openai": openAI,
	"anthropic": claude,
	"deepseek": deepseekProvider,
	"google": gemini,
})
if err != nil { return err }

response, err := client.Generate(ctx, ai.Request{
	Model: "gpt-4o-mini",
	Messages: []ai.Message{{Role: ai.RoleUser, Content: "Summarize this report."}},
})
```

Each request chooses its model explicitly. Set `Request.Provider` when a call
should use a provider other than the configured default. `Capabilities` and
`RequireCapability` let the application check what each registered adapter
actually supports before offering a feature.

To route a request through DeepSeek, set `Provider: "deepseek"` and use a
DeepSeek model ID such as `deepseek-v4-flash`. DeepSeek thinking mode and
reasoning effort are adapter defaults; leave them empty to use the service
defaults.

The `ai/provider` package can register the client and agent runtime in a
Lemmego application. Configure it in the application's provider list after
configuration has been loaded.

## Background jobs

Use Lemmego's existing `tasker/queue` for asynchronous AI work. Register an AI
runtime middleware after the AI provider is configured and before queue workers
start; the runtime is attached to each job's execution context, not serialized
with the job payload:

```go
import (
	"context"
	"errors"
	"fmt"

	"lemmego.org/ai"
	aitasker "lemmego.org/ai/tasker"
	"lemmego.org/tasker"
	"lemmego.org/tasker/queue"
)

type SummarizeJob struct { Prompt string }

func (j *SummarizeJob) Handle(ctx context.Context) error {
	runtime, ok := aitasker.RuntimeFromContext(ctx)
	if !ok { return errors.New("AI runtime is not configured in this worker") }
	_, err := runtime.Prompt(ctx, "summarizer", j.Prompt, 5)
	return err
}

// A job is stored under its Go type name, so it is registered under the same
// name: "*yourpkg.SummarizeJob". Any other name is never looked up.
func registerSummarizeJob() {
	tasker.RegisterJob(fmt.Sprintf("%T", &SummarizeJob{}), func() tasker.Job { return &SummarizeJob{} })
}

func enqueueSummary(ctx context.Context, prompt string) error {
	_, err := queue.Dispatch(ctx, &SummarizeJob{Prompt: prompt})
	return err
}
```

Install it with `tasker.AddGlobalMiddleware(aitasker.RuntimeMiddleware(runtime))`
after `ai/provider` has registered the runtime. Keep `tasker/queue.Provider`
after the database connector because it borrows that connection. Keep prompts
and outputs out of logs unless your application's privacy policy allows them.
The tasker SQL migration and worker setup remain owned by the Lemmego queue
module.

## Requests, tools, and structured output

`Generate` returns a provider response without running its tool calls. `Run`
executes declared tools in a bounded loop. `Stream` sends text deltas to a
callback and can run the same bounded tool loop. The default ceiling is 10
tool rounds; the maximum is 25 unless the client configures a lower ceiling.

Create tools with `ai.NewTool`. The JSON Schema is sent to the model, and the
typed decoder, validator, and executor are enforced locally. Treat arguments
and model output as untrusted input. A tool must scope database and API access
to authenticated application state, never to identifiers supplied only by the
model.

Use `Request.Output` with an `ai.OutputSchema` when the final answer must be
JSON. Decode it with `response.Decode[T]()` or `ai.DecodeOutput[T]`.

Tools can require human approval with `ai.WithApprovalRequired()`. A run then
returns `PendingApprovals` and a transcript instead of executing the action.
Persist the transcript with the conversation and call `Client.Resume` with an
explicit approve or decline decision for each pending tool-call ID.

## Replies: parts, safe text, and forms

A reply a person sees is more than prose: a form to fill in, quick replies,
a link card, an image, a diagram. Three packages keep the model from putting
anything on that screen the server did not build and check.

- **No HTML from the model.** `ai/safetext` parses its markdown (paragraphs,
  bold, italic, code, code blocks, lists, links, line breaks, headings from h3
  down, block quotes) into a node tree a client renders with elements and text
  nodes, never `innerHTML`. Raw HTML becomes text, images become their alt
  text, and a link survives only as http, https or mailto, without
  credentials, on a host the policy allows. `safetext.PlainText` and
  `safetext.HTML` render the same tree for email, search and server-rendered
  pages; HTML escapes every text node and gives each link
  `rel="noopener noreferrer nofollow"` and `target="_blank"`.
- **Parts only from the server.** `ai/parts` is the closed set of reply parts
  (`text`, `form`, `choices`, `link_card`, `image`, `diagram`), each written as
  `{"type":…,"v":1,…}`, capped, and stripped of control and bidirectional
  override characters. `parts.Unmarshal` refuses an unknown type, version or
  key. A tool appends a part with `parts.Append(ctx, part)`; `Run`, `Stream`
  and `Resume` return `Response.Parts`: the model's answer as a text part,
  then each appended part in order. The model only sees the tool's result
  text, so it has no part to echo or forge.
- **No URLs from model text.** A link card's URL and an image's source come
  from records the application resolved by ID, and must pass the
  `parts.Policy` set with `parts.WithPolicy(ctx, …)`, which also decides which
  links in the text stay links. With no policy, none do.

```go
ctx = parts.WithPolicy(ctx, parts.Policy{AllowHost: safetext.Hosts("help.acme.com", "*.acme.com")})
response, err := client.Run(ctx, request, 6)
// response.Parts: [text, form, …], ready to marshal for the client
```

`ai/forms` is a store of server-created, single-use forms bound to a
conversation and a visitor, and `forms.RequestTool`, a ready-made tool that
lets a model ask for details with one. Field kinds are a closed set (text,
textarea, email, phone, url, number, date, select, radio, checkbox: no
password, secret, card or file), no field has a default, a deny-list of
credential and payment words always applies (`forms.DefaultDenyWords`, plus
`Policy.DenyWords`, `Policy.DenyLabel` and an optional `Policy.Catalogue`),
and a refused form is a tool result the model relays ("I can't ask for that
here"), not an error that ends the run. `Store.Submit` reads answers strictly
against the stored schema and accepts them once, by a single conditional
UPDATE; the answers are encrypted at rest. Create its table in a migration:

```go
var _ = migration.Add("20270101000000_create_ai_forms",
	migration.SQLFor(forms.SchemaStatements),
	migration.SQL("DROP TABLE ai_forms"),
)
```

The application still owns the frame a form is shown in, which should say it
will never ask for a password, the deny words for its languages, the submit
endpoint's rate limits, and who may read `Store.Answers`.

## Translating text and HTML

`ai/translate` translates strings and HTML fragments (`translate.Translate`)
and tells which language a text is in (`translate.Detect`). The text is
untrusted: the instructions say so, and each answer is checked — one
translation per string, URLs, emails and key-like tokens unchanged, and an
HTML fragment's inline elements sent as numbered placeholders and rebuilt
from the original tree, so links, attributes and code never pass through the
model. A chunk that fails its checks is asked once more, then
`ErrMismatch`. Sanitise translated HTML before storing it.

## Agents and skills

Implement `ai.Agent` for a named assistant and `ai.AgentModel` to choose its
model. Optional interfaces provide a provider, tools, a structured output
schema, or request-scoped skills. Register definitions with `ai.Runtime` at
startup, then use `Prompt` or `Stream` for a turn. The CLI can scaffold an
agent implementation:

```bash
lemmego gen ai-agent incident_triage
```

Skills are instruction blocks selected by trusted application logic. Keep
their content and size bounded; they are prompt text, not a permissions
boundary. `ai.NewSubagentTool` supports explicit allowlisted delegation with
bounded depth and approval required by default.

## Provider capabilities

| Capability | OpenAI adapter | Anthropic adapter | Google adapter | DeepSeek adapter |
| --- | --- | --- | --- | --- |
| Text, streaming, tool calls | Yes | Yes | Yes | Yes |
| Structured output | Yes | Yes | Yes | JSON mode; schema is best-effort |
| Image input | Yes | Yes | Yes | — |
| Image generation and editing | Yes | — | — | — |
| Speech synthesis | Yes | — | — | — |
| Audio transcription | Yes | — | — | — |
| Text embeddings | Yes | — | — | — |
| Provider-managed files | Yes | — | — | — |

The DeepSeek adapter uses Genkit's DeepSeek plugin for text generation,
streaming, tools, and JSON mode. DeepSeek does not enforce arbitrary JSON
Schemas; treat schema matching as best-effort and validate decoded output in
your application. Its `Thinking` and `ReasoningEffort` settings are configured
on `deepseek.Config`. The OpenAI adapter uses the OpenAI Go SDK for image
generation/editing, text-to-speech, and transcription, and Genkit's
OpenAI-compatible adapter for
chat completions and embeddings. Anthropic and Google use Genkit provider
adapters for chat. Unsupported operations return
`ai.ErrUnsupportedCapability`; capability declarations are not promises about
every model name, account, or provider endpoint. Validate model-specific
features against the upstream service.

## Multimodal input and media operations

Text generation supports provider-neutral image parts where the selected
adapter supports image input. The OpenAI adapter accepts inline bytes or media
URLs for image input. Image editing, speech synthesis, and transcription accept
inline bytes only; the adapter does not fetch arbitrary media URLs. Requests
and results have size limits to bound memory use.

```go
images, err := client.GenerateImage(ctx, ai.ImageRequest{
	Model: "gpt-image-1", Prompt: "A simple line drawing of a lighthouse",
	AspectRatio: "square", Quality: "medium", Count: 1,
})

speech, err := client.SynthesizeSpeech(ctx, ai.SpeechRequest{
	Model: "tts-1", Voice: "alloy", Text: "Your shift starts in ten minutes.",
})

transcript, err := client.Transcribe(ctx, ai.TranscriptionRequest{
	Model: "whisper-1", Language: "en",
	Audio: ai.Media{MIMEType: "audio/wav", Data: audioBytes},
})
```

## Conversation memory

`ConversationStore` separates lifecycle and authorization from persistence.
`MemoryConversationStore` is for tests and single-process development.
`ai/sqlstore` borrows the application's configured SQL connection and registers
its migration when imported. Conversation reads and writes require a full
tenant and participant scope; build that scope from authenticated state.

Use `Runtime.StartConversation`, `ContinueConversation`, their streaming
variants, and `ResumeConversation` to persist complete turns. Run the normal
Lemmego migration command before enabling the SQL-backed store.

## MCP and filesystem tools

`ai/mcp` adapts tools from a connected MCP client session. Remote tools require
approval by default; enable automatic execution only when the remote server and
its effects are trusted. Tool results are limited to 1 MiB.

The OpenAI adapter supports provider-managed file upload, metadata lookup, and
deletion using the `user_data` purpose. Uploads are bounded to 50 MiB. Provider
files are stored outside the application's own storage, so use this only when
the chosen model feature requires provider-side file access.

`ai/fsys.NewTools` builds `read_file`, `write_file`, and `delete_file` tools over
Lemmego's storage interface. Pass a relative root derived from authenticated
tenant/workspace state. Path traversal is rejected, file sizes are bounded,
and writes/deletes require approval.

## Vector retrieval and extensions

The core defines provider-neutral interfaces for embeddings, vector stores,
reranking, classification, and provider-managed files. The OpenAI adapter
currently implements text embeddings. The remaining interfaces are extension
points; this release does not include a built-in vector database, reranker,
or classifier. Implement the relevant interface or add a separate adapter
package and register it with the client.

## Reliability and safety

- Provider fallback chains are explicit. Fallback is attempted only before a
  streaming response emits text, and only when the next provider supports the
  required request capabilities.
- Middleware wraps each provider attempt. Use it for tracing, usage accounting,
  and policy enforcement; do not log prompts, credentials, or sensitive tool
  results by default.
- Tool loops, subagent depth, skill instructions, media bytes, MCP results,
  filesystem operations, reply parts and forms have explicit bounds.
- Model output is rendered through `ai/safetext`, never as HTML, and a reply's
  rich parts come only from tools, through `ai/parts`.
- This package does not decide whether a user is authorized to call an agent,
  access a conversation, or approve a tool. Enforce those rules in the
  application before calling the SDK.

## Tests

Run the package suite with:

```bash
go test ./ai/...
```

Provider adapters use HTTP test servers; no live API keys or paid calls are
needed for the unit suite.
