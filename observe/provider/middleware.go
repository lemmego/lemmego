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
	//
	// A request that failed, 4xx or 5xx, also keeps what it answered when
	// that is JSON or plain text: an error's message is usually the only
	// thing that says why it failed. A successful response is never kept.
	Bodies bool

	// FailedBodies is Bodies for a request that failed and nothing for one
	// that did not. The production profile's default: the bodies worth
	// reading are the failed ones, and the rest carry personal data for no
	// one to read.
	FailedBodies bool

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
			// whole. Read whatever the sampling says, since a sampled-out
			// request that fails is still recorded and whether it will fail
			// is not known yet; parsed and redacted only once it is kept.
			bodies := opts.Bodies || opts.FailedBodies
			var body rawBody
			if bodies {
				body = readBody(r, opts.MaxBodyBytes)
			}

			// Handed to the client so a person reporting a problem can quote
			// the id, and a reader can go straight to that request.
			w.Header().Set("X-Request-Id", requestID)

			recording := &recordingWriter{ResponseWriter: w, status: http.StatusOK}
			if bodies {
				recording.keep = opts.MaxBodyBytes + 1
			}
			started := time.Now()

			defer func() {
				// A panic is the request most worth recording, so the entry
				// is written before the panic continues to whatever recovers
				// it. Re-panicking rather than swallowing: this middleware is
				// not the recoverer and must not quietly become one.
				if recovered := recover(); recovered != nil {
					record(recorder, ctx, r, recording, started, opts, sampled, body, recovered)
					panic(recovered)
				}
				record(recorder, ctx, r, recording, started, opts, sampled, body, nil)
			}()

			next.ServeHTTP(recording, r)
		})
	}
}

func record(recorder *observe.Recorder, ctx context.Context, r *http.Request, recording *recordingWriter,
	started time.Time, opts MiddlewareOptions, sampled bool, body rawBody, recovered any) {

	payload := requestPayload{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.RawQuery,
		Status:  recording.status,
		Bytes:   recording.written,
		IP:      clientIP(r),
		Headers: observe.RedactHeaders(r.Header),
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

	// The recorder keeps a sampled-out entry only when it is an error, so
	// the bodies of one it will drop are not worth parsing.
	failed := recovered != nil || recording.status >= 400
	if sampled || level >= slog.LevelError {
		if opts.Bodies || (opts.FailedBodies && failed) {
			request := body.redacted()
			payload.Body, payload.BodyNote = request.data, request.note
		}
		if failed && (opts.Bodies || opts.FailedBodies) {
			response := recording.responseBody(opts.MaxBodyBytes)
			payload.ResponseBody, payload.ResponseBodyNote = response.data, response.note
		}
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
	// What a failed request answered.
	ResponseBody     json.RawMessage `json:"response_body,omitempty"`
	ResponseBodyNote string          `json:"response_body_note,omitempty"`
	Panicked         bool            `json:"panicked,omitempty"`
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

// rawBody is a request body as read, before it is parsed and redacted.
type rawBody struct {
	read  []byte
	form  bool
	limit int64
	note  string
}

// readBody reads a JSON or form body and puts it back for the handler. Other
// bodies are not read.
func readBody(r *http.Request, limit int64) rawBody {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return rawBody{}
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return rawBody{}
	}
	form := mediaType == "application/x-www-form-urlencoded"
	if !form && !isJSON(mediaType) {
		return rawBody{}
	}

	read, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	// The handler reads what was read here and then the rest, as though
	// nothing had read it first.
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
	if err != nil {
		return rawBody{note: "the body could not be read"}
	}
	return rawBody{read: read, form: form, limit: limit}
}

func isJSON(mediaType string) bool {
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

// redacted is the body with secret keys withheld, or a note saying why
// there is none.
func (b rawBody) redacted() capturedBody {
	if b.note != "" {
		return capturedBody{note: b.note}
	}
	if b.read == nil {
		return capturedBody{}
	}
	if int64(len(b.read)) > b.limit {
		return capturedBody{note: tooLong(b.limit)}
	}
	if !b.form {
		return redactJSON(b.read)
	}
	values, err := url.ParseQuery(string(b.read))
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
	return marshalBody(redactBody(fields))
}

// capturedBody is a body as recorded: redacted JSON, or a note saying why
// there is none.
type capturedBody struct {
	data json.RawMessage
	note string
}

func redactJSON(read []byte) capturedBody {
	var decoded any
	if err := json.Unmarshal(read, &decoded); err != nil {
		return capturedBody{note: "not valid JSON, so not recorded"}
	}
	return marshalBody(redactBody(decoded))
}

func marshalBody(value any) capturedBody {
	data, err := json.Marshal(value)
	if err != nil {
		return capturedBody{note: "the body could not be recorded"}
	}
	return capturedBody{data: data}
}

func tooLong(limit int64) string {
	return "longer than " + strconv.FormatInt(limit, 10) + " bytes, so not recorded"
}

// responseBody is what a failed request answered: JSON redacted as a request
// body is, plain text with secrets in it withheld, and a note for anything
// else, an HTML error page among them.
func (w *recordingWriter) responseBody(limit int64) capturedBody {
	if len(w.response) == 0 {
		return capturedBody{}
	}
	if int64(len(w.response)) > limit {
		return capturedBody{note: tooLong(limit)}
	}
	contentType := w.Header().Get("Content-Type")
	if contentType == "" {
		// What net/http sends when the handler names none: it sniffs on the
		// wire, and the header map never hears of it.
		contentType = http.DetectContentType(w.response)
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	switch {
	case err != nil:
		return capturedBody{note: "no readable Content-Type, so not recorded"}
	case isJSON(mediaType):
		return redactJSON(w.response)
	case mediaType == "text/plain":
		return marshalBody(observe.RedactInline(string(w.response)))
	default:
		return capturedBody{note: mediaType + ", so not recorded"}
	}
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

	// keep is how much of a failed response to hold for the record, one
	// byte past the limit so a longer one is known to be longer. Zero holds
	// none.
	keep     int64
	response []byte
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
	if w.status >= 400 && int64(len(w.response)) < w.keep {
		w.response = append(w.response, b[:min(int64(n), w.keep-int64(len(w.response)))]...)
	}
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
