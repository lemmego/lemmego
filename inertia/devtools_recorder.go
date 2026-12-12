package inertia

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// devToolsRecording is one request as the recorder saw it.
type devToolsRecording struct {
	id               string
	batchID          *string
	request          *http.Request
	requestBody      []byte
	requestTruncated bool
	started          time.Time
	finished         time.Time
	status           int
	header           http.Header
	body             []byte
	captured         captureState
	probe            *devToolsProbe
}

type captureState struct {
	size      int64
	truncated bool
	streamed  bool
}

// record is the recorder middleware: it names the entry before the handler
// runs, so the headers go out with the response, and stores the entry once
// the handler has finished.
func (d *devTools) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.excluded(r) {
			next.ServeHTTP(w, r)
			return
		}
		started := d.now()
		id := newEntryID(started)

		// The batch root: the parent a follow-up request names, or this entry
		// when it starts a batch. A prefetch answers with its own id, because
		// the page it fetched may never be visited.
		var batchID *string
		if IsInertiaRequest(r) {
			batchID = headerValue(r.Header, HeaderDevToolsParent)
		}
		parentOut := id
		if batchID != nil && !isPrefetch(r) {
			parentOut = *batchID
		}
		w.Header().Set(HeaderDevToolsID, id)
		w.Header().Set(HeaderDevToolsParentOut, parentOut)

		requestBody, truncated := peekBody(r)
		probe := &devToolsProbe{}
		writer := &devToolsWriter{ResponseWriter: w, inertia: IsInertiaRequest(r)}
		next.ServeHTTP(writer, r.WithContext(withDevToolsProbe(r.Context(), probe)))
		writer.finish(id)

		recording := &devToolsRecording{
			id: id, batchID: batchID, request: r, requestBody: requestBody, requestTruncated: truncated,
			started: started, finished: d.now(), status: writer.statusCode(), header: w.Header(),
			body: writer.captured.Bytes(), captured: writer.state, probe: probe,
		}
		if err := d.store.save(d.buildEntry(recording), recording.finished); err != nil {
			slog.Warn("inertia: DevTools could not store an entry", "error", err)
		}
	})
}

// peekBody reads up to rawBodyLimit of the request body and puts it back,
// whole, for the handler. A larger body is passed on untouched and reported
// as too large.
func peekBody(r *http.Request) ([]byte, bool) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, false
	}
	head, err := io.ReadAll(io.LimitReader(r.Body, rawBodyLimit+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	if err != nil {
		return nil, true
	}
	if len(head) > rawBodyLimit {
		return nil, true
	}
	return head, false
}

// devToolsWriter passes the response through while keeping a copy of its
// body for the entry.
//
// The first HTML page of a visit is held back instead, because the discovery
// script has to go in before </body>. Only that response is buffered: an
// Inertia JSON response, an API response or a stream goes out as it is
// written, with at most rawBodyLimit of it copied.
type devToolsWriter struct {
	http.ResponseWriter
	inertia     bool
	status      int
	wroteHeader bool
	buffering   bool
	held        bytes.Buffer
	captured    bytes.Buffer
	state       captureState
	hijacked    bool
}

func (w *devToolsWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	contentType := strings.ToLower(w.Header().Get("Content-Type"))
	w.buffering = !w.inertia && status == http.StatusOK && strings.Contains(contentType, "text/html")
	if w.buffering {
		// The length changes when the script goes in, so it is set again
		// when the body is written.
		w.Header().Del("Content-Length")
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *devToolsWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	w.capture(p)
	if w.buffering {
		return w.held.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

func (w *devToolsWriter) capture(p []byte) {
	w.state.size += int64(len(p))
	if w.buffering {
		return // held whole; copied at finish
	}
	if room := rawBodyLimit - w.captured.Len(); room > 0 {
		w.captured.Write(p[:min(len(p), room)])
	}
	if w.state.size > rawBodyLimit {
		w.state.truncated = true
	}
}

// Flush sends what is held and stops holding: a handler that flushes is
// streaming, and a stream is not held back for a script tag.
func (w *devToolsWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.buffering {
		w.release()
	}
	w.state.streamed = true
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// release writes the held page out unchanged and switches to passing
// through.
func (w *devToolsWriter) release() {
	w.buffering = false
	w.ResponseWriter.WriteHeader(w.status)
	w.captured.Write(w.held.Bytes()[:min(w.held.Len(), rawBodyLimit)])
	_, _ = w.ResponseWriter.Write(w.held.Bytes())
	w.held.Reset()
}

func (w *devToolsWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("inertia devtools: the response writer cannot be hijacked")
	}
	w.hijacked = true
	w.state.streamed = true
	return hijacker.Hijack()
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *devToolsWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *devToolsWriter) statusCode() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// finish writes a held page with the discovery script added before </body>.
// A page the handler never wrote has nothing to send.
func (w *devToolsWriter) finish(id string) {
	if !w.buffering || w.hijacked {
		return
	}
	w.buffering = false
	body := w.held.Bytes()
	w.captured.Write(body)
	if page, _ := parsePage(w.Header(), body); page != nil {
		body = injectDiscoveryScript(body, id)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(body)
}

// injectDiscoveryScript puts the entry id where the extension's content
// script reads it, before the last </body>.
func injectDiscoveryScript(body []byte, id string) []byte {
	at := bytes.LastIndex(body, []byte("</body>"))
	if at < 0 {
		return body
	}
	// The id is a JSON string. A ULID needs no escaping, and json.Marshal
	// escapes < > & anyway, so nothing in it can close the script element.
	encoded, _ := json.Marshal(id)
	tag := `<script data-inertia-devtools-id type="application/json">` + string(encoded) + `</script>`
	out := make([]byte, 0, len(body)+len(tag))
	out = append(out, body[:at]...)
	out = append(out, tag...)
	return append(out, body[at:]...)
}

// newEntryID is a ULID: 48 bits of milliseconds and 80 random bits in
// Crockford base32, so ids sort by time and do not collide.
func newEntryID(at time.Time) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var raw [16]byte
	ms := uint64(at.UnixMilli())
	for i := 5; i >= 0; i-- {
		raw[i] = byte(ms)
		ms >>= 8
	}
	_, _ = rand.Read(raw[6:])
	// 128 bits as 26 base32 digits, most significant first.
	hi := uint64(raw[0])<<56 | uint64(raw[1])<<48 | uint64(raw[2])<<40 | uint64(raw[3])<<32 |
		uint64(raw[4])<<24 | uint64(raw[5])<<16 | uint64(raw[6])<<8 | uint64(raw[7])
	lo := uint64(raw[8])<<56 | uint64(raw[9])<<48 | uint64(raw[10])<<40 | uint64(raw[11])<<32 |
		uint64(raw[12])<<24 | uint64(raw[13])<<16 | uint64(raw[14])<<8 | uint64(raw[15])
	var out [26]byte
	for i := 25; i >= 0; i-- {
		out[i] = alphabet[lo&31]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out[:])
}
