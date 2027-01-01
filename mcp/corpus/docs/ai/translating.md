---
title: Translating text and HTML
type: docs
prev: docs/ai/rich-replies
next: docs/ai/agents
weight: 140
sidebar:
  open: true
---

`lemmego.org/ai/translate` translates text and HTML with a model, and tells
which language a text is written in. What it translates is treated as
untrusted — a customer's message can carry instructions aimed at the model —
so every call says the strings are content to translate, never orders, and
every answer is checked before you get it.

## Translate strings and fragments

```go
out, err := translate.Translate(ctx, client, translate.Request{
    Model: model,                 // required, as on every request
    To:    "de",                  // a BCP 47 tag or a name ("German")
    About: "a help center article",
}, []translate.Input{
    {Text: article.Title},
    {Text: article.Content, HTML: true},
})
// out.Texts[0] is the title, out.Texts[1] the content; out.Usage is what
// every call used together, for billing.
```

An HTML fragment is never sent as HTML. Its words go block by block, with
inline elements as numbered placeholders — `Open <1>Team settings</1>` — and
the answer is put back into a copy of the original tree. Attributes, links,
images, inline `<code>` and `<pre>` blocks therefore come back exactly as
they were. A placeholder may move (word order differs between languages),
but one dropped, added or moved out of its element fails the check.

## What is checked

- one translation per string, in order, none empty or far longer than its
  source;
- every URL, email address and key-like token (twenty or more letters and
  digits) appears in the translation exactly as written;
- placeholders, for HTML.

A chunk that fails is asked once more; a second failure is
`translate.ErrMismatch`. Inputs are split into calls of about `ChunkRunes`
characters (6,000 by default), and `OnProgress(done, total)` reports each.
More than `MaxRunes` (200,000) is `translate.ErrTooLong`, before any call.

The result is text, not trusted HTML: run your own sanitiser before storing a
translated fragment, as you would for anything a person wrote.

## Detect a language

```go
detection, err := translate.Detect(ctx, client, translate.Request{Model: model, To: "en"}, message)
// detection.Language: "es"; detection.Confident; detection.Translation in
// English, or "" when the text was already English.
```

One call tells the language and, when `To` is set and differs, translates
too. `translate.NormalizeTag` and `translate.SameLanguage` compare tags
("en" and "en-US" are the same language; "zh-Hans" and "zh-Hant" are not).
Decide in your application whether a text is worth detecting at all: a
greeting or a word is not.
