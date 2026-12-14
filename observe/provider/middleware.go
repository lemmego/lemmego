package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"lemmego.org/app"
	"lemmego.org/observe"
)

// WatcherHTTP is the watcher name request entries carry.
const WatcherHTTP = "http"

// Middleware mints a request id, puts it in the context, and records the
// request when it finishes.
//
// This is where correlation begins. Everything else observe records is
// recorded by something that already receives a context — a driver's
// QueryerContext, an slog handler, a cache listener — so putting the id in
// the context here is what makes "every query this request issued" a question
// with an answer.
//
// It is an app.HTTPMiddleware rather than an app.Handler on purpose. The
// router's own middleware runs after pattern matching, so a request that
// matched nothing, or that was refused by something earlier in the chain,
// would go unrecorded — and those are the requests somebody is most often
// trying to explain.
func Middleware(recorder *observe.Recorder) app.HTTPMiddleware {
	return MiddlewareWith(recorder, MiddlewareOptions{})
}

// DefaultMaxBodyBytes is how much of a request body is recorded when
// MiddlewareOptions.MaxBodyBytes is zero.
const DefaultMaxBodyBytes = 64 << 10

// MiddlewareOptions says what the request middleware leaves out and what it
// adds.
type MiddlewareOptions struct {
	// Ignore are paths recorded not at all: neither the request nor anything
	// recorded under it, such as its queries. A path ending in "*" matches
	// every path that starts with what comes before it; any other matches
	// exactly. The provider adds the dashboard's own paths, so reading the
	// dashboard does not fill it.
	Ignore []string

	// Bodies records a request's JSON or form body, with secret keys
	// withheld as headers are. Other bodies, multipart uploads among them,
	// are not read. A body longer than MaxBodyBytes is noted and not
	// recorded, since a cut-off body cannot be parsed to find its secrets.
	Bodies bool

	// MaxBodyBytes caps a recorded body. Zero means DefaultMaxBodyBytes.
	MaxBodyBytes int64
}

// MiddlewareWith is Middleware with paths left out and bodies recorded.
func MiddlewareWith(recorder *observe.Recorder, opts MiddlewareOptions) app.HTTPMiddleware {
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if recorder == nil {
				next.ServeHTTP(w, r)
				return
			}
			if ignored(opts.Ignore, r.URL.Path) {
				// Sampled out as well as unrecorded, so the queries an
				// ignored request runs stay out with it.
				next.ServeHTTP(w, r.WithContext(observe.WithSampling(r.Context(), false)))
				return
			}

			requestID := observe.NewID()
			ctx := observe.WithRequestID(r.Context(), requestID)

			// The sampling decision, made once here and read by every watcher
			// that fires under this request. Here because this is where the
			// id exists for the first time, and the id is all the decision
			// needs — which is what lets a sampled-out request skip building
			// its entries rather than building and discarding them.
			sampled := recorder.ShouldSampleRequest(requestID)
			ctx = observe.WithSampling(ctx, sampled)

			r = r.WithContext(ctx)

			// Read before the handler, which consumes it, and handed back
			// whole. Only for a kept request: a body is the costliest thing
			// recorded here, and a sampled-out request is not shown.
			var body capturedBody
			if opts.Bodies && sampled {
				body = captureBody(r, opts.MaxBodyBytes)
			}

			// Handed to the client so a person reporting a problem can quote
			// the id, and a reader can go straight to that request.
			w.Header().Set("X-Request-Id", requestID)

			recording := &recordingWriter{ResponseWriter: w, status: http.StatusOK}
			started := time.Now()

			defer func() {
				// A panic is the request most worth recording, so the entry
				// is written before the panic continues to whatever recovers
				// it. Re-panicking rather than swallowing: this middleware is
				// not the recoverer and must not quietly become one.
				if recovered := recover(); recovered != nil {
					record(recorder, ctx, r, recording, started, body, recovered)
					panic(recovered)
				}
				record(recorder, ctx, r, recording, started, body, nil)
			}()

			next.ServeHTTP(recording, r)
		})
	}
}

func record(recorder *observe.Recorder, ctx context.Context, r *http.Request,
	recording *recordingWriter, started time.Time, body capturedBody, recovered any) {

	payload := requestPayload{
		Method:   r.Method,
		Path:     r.URL.Path,
		Query:    r.URL.RawQuery,
		Status:   recording.status,
		Bytes:    recording.written,
		IP:       clientIP(r),
		Headers:  observe.RedactHeaders(r.Header),
		Body:     body.data,
		BodyNote: body.note,
	}
	if recovered != nil {
		payload.Panicked = true
	}

	level := slog.LevelInfo
	switch {
	case recovered != nil || recording.status >= 500:
		level = slog.LevelError
	case recording.status >= 400:
		level = slog.LevelWarn
	}

	entry := observe.Entry{
		Kind:     observe.KindRequest,
		At:       started,
		Duration: time.Since(started),
		Level:    level,
		Summary:  r.Method + " " + r.URL.Path,
		Watcher:  WatcherHTTP,
		// On the request entry only, not on the context: a status belongs to
		// the response and tagging the context with it would be tagging every
		// query the request made with an outcome it had no part in. The
		// recorder adds "failed" itself, and whoever is signed in belongs on
		// the context — see observe.WithTags.
		Tags: []string{
			"method:" + r.Method,
			"status:" + strconv.Itoa(recording.status),
			// The class too, so "every server error" is one filter rather
			// than one per code.
			"status:" + strconv.Itoa(recording.status/100) + "xx",
		},
	}
	if data, err := json.Marshal(payload); err == nil {
		entry.Data = data
	}
	if recovered != nil {
		entry.Err = "panic: " + stringify(recovered)
	}

	recorder.Record(ctx, entry)
}

type requestPayload struct {
	Method   string              `json:"method"`
	Path     string              `json:"path"`
	Query    string              `json:"query,omitempty"`
	Status   int                 `json:"status"`
	Bytes    int64               `json:"bytes"`
	IP       string              `json:"ip,omitempty"`
	Headers  map[string][]string `json:"headers,omitempty"`
	Body     json.RawMessage     `json:"body,omitempty"`
	BodyNote string              `json:"body_note,omitempty"`
	Panicked bool                `json:"panicked,omitempty"`
}

// ignored reports whether a path is on the ignore list.
func ignored(patterns []string, path string) bool {
	for _, pattern := range patterns {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		} else if path == pattern {
			return true
		}
	}
	return false
}

// capturedBody is a request body as recorded: redacted JSON, or a note
// saying why there is none.
type capturedBody struct {
	data json.RawMessage
	note string
}

// captureBody reads a JSON or form body, puts it back for the handler, and
// returns it with secret keys withheld.
func captureBody(r *http.Request, limit int64) capturedBody {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return capturedBody{}
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return capturedBody{}
	}
	form := mediaType == "application/x-www-form-urlencoded"
	if !form && mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		return capturedBody{}
	}

	read, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	// The handler reads what was read here and then the rest, as though
	// nothing had read it first.
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
	if err != nil {
		return capturedBody{note: "the body could not be read"}
	}
	if int64(len(read)) > limit {
		return capturedBody{note: "longer than " + strconv.FormatInt(limit, 10) + " bytes, so not recorded"}
	}

	var redacted any
	if form {
		values, err := url.ParseQuery(string(read))
		if err != nil {
			return capturedBody{note: "not a valid form, so not recorded"}
		}
		fields := make(map[string]any, len(values))
		for key, list := range values {
			if len(list) == 1 {
				fields[key] = list[0]
			} else {
				fields[key] = list
			}
		}
		redacted = redactBody(fields)
	} else {
		var decoded any
		if err := json.Unmarshal(read, &decoded); err != nil {
			return capturedBody{note: "not valid JSON, so not recorded"}
		}
		redacted = redactBody(decoded)
	}
	data, err := json.Marshal(redacted)
	if err != nil {
		return capturedBody{note: "the body could not be recorded"}
	}
	return capturedBody{data: data}
}

// redactBody withholds secret keys at any depth, through arrays as well as
// objects: a password in a list of users is still a password.
func redactBody(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, inner := range typed {
			if observe.RedactKey(key) {
				out[key] = observe.Redacted
			} else {
				out[key] = redactBody(inner)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, inner := range typed {
			out[i] = redactBody(inner)
		}
		return out
	case []string:
		out := make([]string, len(typed))
		for i, inner := range typed {
			out[i] = observe.RedactInline(inner)
		}
		return out
	case string:
		return observe.RedactInline(typed)
	default:
		return value
	}
}

// recordingWriter captures the status and the size.
//
// It forwards Flush, Hijack, Push and ReadFrom explicitly, and declares
// Unwrap. Both are needed and for different reasons: http.ResponseController
// follows Unwrap, but a type assertion traverses nothing, and plenty of code
// — including tasker's dashboard — asserts directly. Wrapping without these
// is what had every event stream in this framework answering 500 "streaming
// not supported", and a WebSocket upgrade 501.
type recordingWriter struct {
	http.ResponseWriter
	status      int
	written     int64
	wroteHeader bool
}

var (
	_ http.ResponseWriter = (*recordingWriter)(nil)
	_ http.Flusher        = (*recordingWriter)(nil)
	_ http.Hijacker       = (*recordingWriter)(nil)
)

func (w *recordingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *recordingWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *recordingWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.written += int64(n)
	return n, err
}

func stringify(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case error:
		return typed.Error()
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return "unprintable panic value"
		}
		return string(encoded)
	}
}

func clientIP(r *http.Request) string {
	// Deliberately the peer address, never X-Forwarded-For. The header is
	// client-supplied, and recording it as the client's address would let
	// anybody write whatever they liked into the debugger an operator reads.
	host, _, found := cut(r.RemoteAddr, ':')
	if !found {
		return r.RemoteAddr
	}
	return host
}

func cut(s string, sep byte) (before, after string, found bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
