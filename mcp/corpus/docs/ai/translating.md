---
title: Translating text and HTML
type: docs
prev: docs/ai/rich-replies
next: docs/ai/agents
weight: 141
sidebar:
  open: true
---

`lemmego.org/ai/translate` translates text and HTML with a model, and tells
you which language a text is written in. Reach for it when you want a help
center article in German, or a customer's message in your team's language.
What you translate is treated as untrusted — a customer's message can carry
instructions aimed at the model — so every call tells the model the strings
are content to translate, never orders, and every answer is checked before
you get it.

The package ships in `lemmego.org`; there is nothing extra to install. It
uses the `ai.Client` you already have, so set up a model provider first (see
[Providers](/docs/ai/providers)).

## Translate strings and fragments

Pass `translate.Translate` the language to translate into and the things to
translate, in order. Mark an HTML fragment with `HTML: true`:

```go
import (
    aiprovider "lemmego.org/ai/provider"
    "lemmego.org/ai/translate"
)

client, err := aiprovider.Require(c.App())
if err != nil {
    return err
}

out, err := translate.Translate(c, client, translate.Request{
    Model: "gpt-4o-mini",          // required, as on every request
    To:    "German",               // a name, or a BCP 47 tag such as "de"
    About: "a help center article",
}, []translate.Input{
    {Text: article.Title},
    {Text: article.Content, HTML: true},
})
if err != nil {
    return err
}

title, content := out.Texts[0], out.Texts[1]
```

`out.Texts` holds one translation per input, in the order you passed them.
`out.Usage` is what every call used together, so you can bill or record it,
and `out.Calls` is how many calls that took.

An input with no letters in it — an empty string, a time, an emoji — comes
back as it was, without a call.

### HTML fragments

An HTML fragment is never sent to the model as HTML. Its words go block by
block — a paragraph, a list item, a heading — with each inline element
replaced by a numbered placeholder:

```text
Open <1>Team settings</1> and press <2/>.
```

The answer is put back into a copy of the original tree. Links, attributes,
images, inline `<code>` and whole `<pre>` blocks therefore come back exactly
as they were; only text changes. A placeholder may move, because word order
differs between languages, but it must stay inside the element it was in.

## Choose the model and the bounds

The fields of `translate.Request`:

| Field | |
|---|---|
| `Model` | Required. The model ID, as the model provider spells it. |
| `Provider` | Which registered model provider to use. Empty uses the default. |
| `To` | Required by `Translate`. The language to translate into: a name (`"German"`) or a tag (`"de"`, `"pt-BR"`). |
| `From` | The language the text is in, when you know it. Empty lets the model tell. |
| `About` | A few words on what is translated — `"a customer support chat message"` — which helps the model keep the register. |
| `ChunkRunes` | How many characters of source one call sends. Default 3,000. |
| `MaxRunes` | The most one `Translate` call accepts in all. Default 200,000. |
| `MaxTokens` | The most each call's answer may be, in tokens. Zero leaves it to the model provider. |
| `OnProgress` | Called after each chunk with how many are done and how many there are. |

Long inputs are split into chunks, one call each. A chunk is made of whole
inputs and whole HTML blocks, so one plain string or one paragraph longer
than `ChunkRunes` goes in a call of its own.

Each chunk's answer has to fit in `MaxTokens`. With it left at zero, every
adapter answers at least 4,096 tokens, which holds a default chunk in any
language. If you raise `ChunkRunes`, raise `MaxTokens` with it.

### Translate a long article in a job

A long article takes one call per chunk, one after another. Translate it in
a background job rather than in the request, and use `OnProgress` to show
how far it has got:

```go
request := translate.Request{
    Model: "gpt-4o-mini",
    To:    "ja",
    About: "a help center article",
    OnProgress: func(done, total int) {
        progress.Save(ctx, articleID, done, total)
    },
}
out, err := translate.Translate(ctx, client, request, []translate.Input{
    {Text: article.Content, HTML: true},
})
```

See [Background jobs](/docs/ai/background-jobs) for running a model call from
a queue.

## Detect a language

`translate.Detect` tells you which language a text is in. Set `To` and it
translates the text in the same call, when the language differs:

```go
detection, err := translate.Detect(c, client, translate.Request{
    Model: "gpt-4o-mini",
    To:    "en",
    About: "a customer support chat message",
}, message.Body)
if err != nil {
    return err
}

// detection.Language is a BCP 47 tag such as "es", or "" when the model
// could not tell. detection.Translation is the message in English, or ""
// when it was already English.
if detection.Confident {
    conversation.Language = detection.Language
}
```

`Confident` is true only when the text was long and clear enough to be sure.
A greeting, a name or a single word is not, so keep a language you learned
from a longer message rather than overwriting it with an unconfident one.

A text with no letters makes no call. A text longer than `ChunkRunes` is
detected from its start and not translated, because only part of it was
sent; translate it with `Translate`.

### Compare language tags

Use `translate.SameLanguage` rather than comparing strings. It ignores the
region and respects the script:

```go
translate.SameLanguage("en", "en-US")        // true
translate.SameLanguage("pt-BR", "es")        // false
translate.SameLanguage("zh-Hans", "zh-Hant") // false: different scripts
translate.NormalizeTag("pt-br")              // "pt-BR"
```

`NormalizeTag` returns `""` for anything that is not a tag, such as
`"German"`, and for `"und"`, the tag for an unknown language.

## What is checked

Every answer is checked before you get it:

- one translation per string, in order, none empty and none more than about
  three times as long as its source;
- every URL, email address and key-like token — twenty or more letters and
  digits, mixing both — appears in the translation exactly as written, so a
  link or a secret cannot change;
- for HTML, every placeholder appears once, in the element it was in and in
  its form: `<1>…</1>` still wraps words and `<2/>` still stands alone.

A chunk whose answer fails a check is asked for once more. A second failure
is `translate.ErrMismatch`.

## Behaviour and limits

- **Errors.** `translate.ErrNoLanguage` is a request without `To`.
  `translate.ErrTooLong` is more than `MaxRunes` characters, returned before
  any call. `translate.ErrMismatch` is an answer that failed its checks twice.
  An error from the model provider — a timeout, a refused key, an answer that
  is not the JSON asked for — comes back as it is, without a retry; wrap the
  client as [Reliability](/docs/ai/reliability) shows to retry or fall back.
- **Partial results.** `Translate` returns all the inputs or none. On an
  error, `Output.Usage` still holds what the calls that answered used, so
  you can bill them.
- **Order.** Chunks are translated one at a time, in order.
- **Attributes are not translated.** An image's `alt` or a link's `title`
  stays in the source language, because attributes never reach the model.
- **Unusual text is left alone.** A block whose own words look like
  placeholders (`<1>`) is kept as written, since its answer could not be
  checked.

## Security notes

- The translation is text, not trusted HTML. Run your own sanitiser before
  you store or show a translated fragment, as you would for anything a person
  wrote.
- Don't put the text to translate in `About`, `From` or `To`. Those go into
  the model's instructions; the text goes only where it is marked as content.
- A translation can still be wrong. Show the original beside it where a
  mistake matters — a support conversation, a legal page.

## Next steps

- [Generating text](/docs/ai/generating-text) — the request and response
  underneath every call.
- [Background jobs](/docs/ai/background-jobs) — translate long articles off
  the request.
- [Localization](/docs/localization) — translating your application's own
  messages, which needs no model.
