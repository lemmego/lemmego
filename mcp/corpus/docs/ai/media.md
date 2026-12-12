---
title: Images, audio and files
type: docs
prev: docs/ai/retrieval
next: docs/ai/reliability
weight: 145
sidebar:
  open: true
---

Beyond text, the client can generate and edit images, turn text into speech,
turn speech into text, and upload files to a model provider. Among the bundled
adapters, the `openai` adapter performs all four; the others return
`ai.ErrUnsupportedCapability` before sending anything.

Each operation returns media as an `ai.Media` value holding the bytes in
`Data` and their type in `MIMEType`. Save the bytes to a
[storage disk](/docs/filesystem/) if you want to keep them.

## Generate an image

```go
images, err := client.GenerateImage(ctx, ai.ImageRequest{
    Model:       "gpt-image-1",
    Prompt:      "A simple line drawing of a lighthouse at dusk",
    AspectRatio: "landscape",
    Quality:     "medium",
})
if err != nil {
    return err
}

disk, err := c.App().FileSystem().Disk("public")
if err != nil {
    return err
}
err = disk.Write("generated/lighthouse.png", images.Images[0].Data)
```

`Model` and `Prompt` are required. The `openai` adapter accepts the models
`gpt-image-1`, `dall-e-2` and `dall-e-3`, and returns PNG unless the model
provider says otherwise — check `MIMEType`.

| Field | Values | Default |
|---|---|---|
| `AspectRatio` | `square`; `landscape` or `16:9`; `portrait` or `9:16`. `dall-e-2` makes only squares. | `square` |
| `Quality` | `auto`; `low`, `medium`, `high` for `gpt-image-1`; `standard` for the `dall-e` models; `hd` for `dall-e-3` | `auto`, or `standard` for `dall-e-2` |
| `Count` | 1 to 10 images; `dall-e-3` makes one at a time | 1 |

An unsupported combination — `hd` on `gpt-image-1`, a portrait from
`dall-e-2` — returns `ai.ErrInvalidInput` before anything is sent.

### Edit an image

Put the source images in `Input` and describe the change in `Prompt`:

```go
edited, err := client.GenerateImage(ctx, ai.ImageRequest{
    Model:  "gpt-image-1",
    Prompt: "Replace the background with a plain white studio backdrop",
    Input:  []ai.Media{{MIMEType: "image/png", Data: original}},
})
```

Sources must be PNG, JPEG or WebP bytes of at most 50 MiB each. `gpt-image-1`
takes up to 16 sources and `dall-e-2` exactly one; `dall-e-3` cannot edit.
Sources given as a `URL` are refused — the adapter never fetches a link on
the model's or the user's behalf, so download and check the file yourself
first.

## Turn text into speech

```go
speech, err := client.SynthesizeSpeech(ctx, ai.SpeechRequest{
    Model: "tts-1",
    Voice: "alloy",
    Text:  "Your shift starts in ten minutes.",
})
if err != nil {
    return err
}
// speech.Audio.Data holds the audio; speech.Audio.MIMEType says its format.
```

`Model`, `Voice` and `Text` are required, and `Text` may be at most 4,096
characters. Set `Format` — such as `"mp3"`, `"wav"` or `"opus"` — to choose
the audio format; left empty, the model provider chooses, which for OpenAI is
MP3. Audio longer than 32 MiB is refused.

## Turn speech into text

```go
transcript, err := client.Transcribe(ctx, ai.TranscriptionRequest{
    Model:    "whisper-1",
    Language: "en",
    Audio:    ai.Media{MIMEType: "audio/wav", Data: recording},
})
if err != nil {
    return err
}
fmt.Println(transcript.Text)
```

The audio must be bytes in `Data` — at most 25 MiB — not a `URL`. The accepted
types are `audio/wav`, `audio/x-wav`, `audio/mpeg`, `audio/mp3`, `audio/mp4`,
`audio/x-m4a`, `audio/ogg`, `audio/flac` and `audio/webm`. `Language` is
optional; naming it helps accuracy on short clips.

## Provider-managed files

Some model features read files the model provider stores for you. The client
can upload a file, read its details, and delete it:

```go
uploaded, err := client.UploadFile(ctx, "openai", ai.FileUpload{
    Name:     "handbook.pdf",
    MIMEType: "application/pdf",
    Content:  file, // any io.Reader
})
if err != nil {
    return err
}

details, err := client.GetFile(ctx, "openai", uploaded.ID)
err = client.DeleteFile(ctx, "openai", uploaded.ID)
```

`Name`, `MIMEType` and `Content` are required, and an empty model provider
name uses the default. The `openai` adapter uploads
with OpenAI's `user_data` purpose, accepts files from 1 byte to 50 MiB, and
requires `Name` to be a plain file name with no folders.

A provider-managed file lives on the model provider's servers, under their
retention rules, not in your storage. `ai.Request` has no field that refers to
one, so upload a file only when you use it through a model provider feature
outside this SDK.

## Behaviour and limits

- **Memory.** Images, audio and uploads are held in memory whole. The size
  limits above bound how much one call can take.
- **Usage.** `Usage` on an image or transcription response holds the token
  counts the model provider reported; speech reports none.
- **Content rules.** A model provider can refuse a prompt or an image under
  its own policies. That arrives as an error from the call.

## Next steps

- [Fallbacks, middleware and capabilities](/docs/ai/reliability) — check
  before calling what a model provider can do.
- [File System](/docs/filesystem/) — where to keep what you generate.
