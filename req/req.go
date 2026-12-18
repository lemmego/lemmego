// Package req binds an HTTP request onto a Go struct.
//
// One decoder per shape of body and no more: encoding/json for a JSON body,
// and DecodeForm for everything else — URL-encoded, multipart, or a query
// string on a request that has no body. Which one runs is decided by the
// Content-Type, never by a struct tag.
//
// That last point matters: with one binder per body shape, a field binds the
// same way whatever tags it carries. Two binders chosen by tag would disagree
// about which array shapes bind, whether a checkbox's `on` is true, and
// whether files bind at all — and each disagreement shows up as a value
// silently dropped while the request reports success.
package req

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

const InKey = "input"

// Validator defines an interface for structs that can validate themselves.
// Types implementing this interface can provide custom validation logic.
type Validator interface {
	Validate() error
}

// RequestResponder provides access to HTTP request and response writer.
// This interface is typically implemented by framework context types.
type RequestResponder interface {
	Request() *http.Request
	ResponseWriter() http.ResponseWriter
}

// GetSetter provides key-value storage for request-scoped data.
// This allows storing and retrieving arbitrary values during request processing.
type GetSetter interface {
	Get(key string) any
	Set(key string, value any)
}

// Context combines request/response access with key-value storage.
// This interface is typically implemented by HTTP context types.
type Context interface {
	RequestResponder
	GetSetter
}

type MalformedRequest struct {
	Status  int
	Message string
}

func (mr *MalformedRequest) Error() string {
	return mr.Message
}

// WantsJSON reports whether the client prefers JSON to a page: the type it
// ranks first in Accept is JSON, or, from an XHR (X-Requested-With:
// XMLHttpRequest, as fetch wrappers and axios send), it would take anything.
// It is Laravel's expectsJson.
//
// Merely accepting JSON is not enough. Every browser ends its Accept with
// */*;q=0.8, so a browser accepts JSON too, and treating that as a preference
// answered a signed-out browser 401 where it should be sent to sign in, and
// rendered its error pages as JSON.
func WantsJSON(r *http.Request) bool {
	preferred, ok := preferredMediaType(r)
	if !ok {
		return false
	}
	if preferred == "*/*" {
		return strings.EqualFold(r.Header.Get("X-Requested-With"), "XMLHttpRequest")
	}
	specificity, matches := mediaTypeSpecificity(preferred, "json")
	return matches && specificity == 2
}

// preferredMediaType is the type Accept ranks first: the highest quality,
// then the most specific, then the earliest. A header with no acceptable
// type has none.
func preferredMediaType(r *http.Request) (string, bool) {
	best, bestQuality, bestSpecificity := "", 0.0, -1
	for _, headerValue := range r.Header.Values("Accept") {
		for _, value := range strings.Split(headerValue, ",") {
			mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(value))
			if err != nil {
				continue
			}
			if kind, sub, ok := strings.Cut(mediaType, "/"); !ok || kind == "" || sub == "" {
				continue // "not-a-media-type" parses, but is no type/subtype
			}
			quality := 1.0
			if rawQuality, ok := params["q"]; ok {
				quality, err = strconv.ParseFloat(rawQuality, 64)
				if err != nil || quality <= 0 || quality > 1 {
					continue
				}
			}
			specificity := 2
			if mediaType == "*/*" {
				specificity = 0
			} else if strings.HasSuffix(mediaType, "/*") {
				specificity = 1
			}
			if quality > bestQuality || (quality == bestQuality && specificity > bestSpecificity) {
				best, bestQuality, bestSpecificity = mediaType, quality, specificity
			}
		}
	}
	return best, best != ""
}

func WantsHTML(r *http.Request) bool {
	return acceptsMediaType(r, "html")
}

func WantsXML(r *http.Request) bool {
	return acceptsMediaType(r, "xml")
}

func acceptsMediaType(r *http.Request, kind string) bool {
	bestSpecificity := -1
	accepted := false
	for _, headerValue := range r.Header.Values("Accept") {
		for _, value := range strings.Split(headerValue, ",") {
			mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(value))
			if err != nil {
				continue
			}

			quality := 1.0
			if rawQuality, ok := params["q"]; ok {
				quality, err = strconv.ParseFloat(rawQuality, 64)
				if err != nil || quality < 0 || quality > 1 {
					continue
				}
			}

			specificity, matches := mediaTypeSpecificity(mediaType, kind)
			if !matches || specificity < bestSpecificity {
				continue
			}
			if specificity > bestSpecificity || quality > 0 {
				bestSpecificity = specificity
				accepted = quality > 0
			}
		}
	}
	return accepted
}

func mediaTypeSpecificity(mediaType, kind string) (int, bool) {
	parts := strings.SplitN(mediaType, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return 0, false
	}

	typePart, subtype := parts[0], parts[1]
	if typePart == "*" && subtype == "*" {
		return 0, true
	}
	if subtype == "*" {
		switch kind {
		case "json":
			return 1, typePart == "application"
		case "xml":
			return 1, typePart == "application" || typePart == "text"
		case "html":
			return 1, typePart == "text"
		}
		return 0, false
	}

	switch kind {
	case "json":
		return 2, typePart == "application" && (subtype == "json" || strings.HasSuffix(subtype, "+json"))
	case "html":
		return 2, typePart == "text" && subtype == "html"
	case "xml":
		return 2, (typePart == "application" || typePart == "text") && (subtype == "xml" || strings.HasSuffix(subtype, "+xml"))
	default:
		return 0, false
	}
}

// UnknownFieldsRejecter is implemented by an input that wants a JSON body
// naming a field it does not declare refused with 400. Without it the field
// is ignored, as a form's or an XML body's always has been.
type UnknownFieldsRejecter interface {
	RejectUnknownFields() bool
}

// BodyLimiter is implemented by an input that takes bodies larger than the
// 1 MiB every other input is limited to, such as a batch of recorded events.
//
// ctx is the request's context, which carries its application, so a limit
// can be the application's setting rather than a constant:
//
//	func (*ReplayBatchInput) MaxBodyBytes(ctx context.Context) int64 {
//	    return configs.From(ctx).ReplayMaxBatchBytes
//	}
//
// Zero or less keeps the default.
type BodyLimiter interface {
	MaxBodyBytes(ctx context.Context) int64
}

// bodyLimit is the input's own limit for the request ctx belongs to, or the
// default.
func bodyLimit(ctx context.Context, dst any) int64 {
	if limiter, ok := dst.(BodyLimiter); ok {
		if limit := limiter.MaxBodyBytes(ctx); limit > 0 {
			return limit
		}
	}
	return maxBodyBytes
}

// tooLarge is the refusal of a body past limit: 413, and the limit in words
// a client's developer can act on.
func tooLarge(limit int64) *MalformedRequest {
	size := strconv.FormatInt(limit, 10) + " bytes"
	if limit%(1<<20) == 0 {
		size = strconv.FormatInt(limit>>20, 10) + "MB"
	}
	return &MalformedRequest{Status: http.StatusRequestEntityTooLarge, Message: "Request body must not be larger than " + size}
}

// readBody reads a body up to limit. Past it, the refusal is a 413: the
// error MaxBytesReader returns used to be passed on as a 400 carrying
// net/http's own wording.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	body, err := io.ReadAll(r.Body)
	var maxBytes *http.MaxBytesError
	if errors.As(err, &maxBytes) {
		return nil, tooLarge(limit)
	}
	if err != nil {
		return nil, &MalformedRequest{Status: http.StatusBadRequest, Message: err.Error()}
	}
	return body, nil
}

func DecodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	// Classified the same way ParseInput classifies, so the two cannot
	// disagree: a suffixed type such as application/vnd.api+json is JSON, and
	// a body with no type at all is allowed through because something has
	// evidently decided it is JSON by calling this.
	//
	// The previous check compared the media type to "application/json"
	// exactly, so every +json API was refused with 415 by a decoder that
	// would have parsed it perfectly.
	if media := mediaType(r); media != "" && KindOf(r) != BodyJSON {
		return &MalformedRequest{
			Status:  http.StatusUnsupportedMediaType,
			Message: fmt.Sprintf("Content-Type %s is not JSON", media),
		}
	}
	bodyBytes, err := readBody(w, r, bodyLimit(r.Context(), dst))
	if err != nil {
		return err
	}

	dec := json.NewDecoder(bytes.NewReader(bodyBytes))
	// Ignored unless the input asks otherwise. A client sending a field the
	// server does not read is the ordinary case — a wizard's step number, a
	// page title the server has no column for — and refusing it failed every
	// such request with 400 while the same fields posted as a form went
	// through.
	if strict, ok := dst.(UnknownFieldsRejecter); ok && strict.RejectUnknownFields() {
		dec.DisallowUnknownFields()
	}

	err = dec.Decode(&dst)

	// Repopulate the body for potential future-streaming from the buffer.
	r.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))

	if err != nil {
		var syntaxError *json.SyntaxError
		var unmarshalTypeError *json.UnmarshalTypeError

		switch {
		case errors.As(err, &syntaxError):
			msg := fmt.Sprintf("Request body contains badly-formed JSON (at position %d)", syntaxError.Offset)
			return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}

		case errors.Is(err, io.ErrUnexpectedEOF):
			msg := "Request body contains badly-formed JSON"
			return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}

		case errors.As(err, &unmarshalTypeError):
			prefix := "json: cannot unmarshal string into Go value of type map[string]interface"
			if strings.HasPrefix(err.Error(), prefix) {
				msg := "Request body contains unprocessable JSON"
				return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}
			}
			msg := fmt.Sprintf("Request body contains an invalid value for the %#q field (at position %d)", unmarshalTypeError.Field, unmarshalTypeError.Offset)
			return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}

		case strings.HasPrefix(err.Error(), "json: unknown field "):
			fieldName := strings.TrimPrefix(err.Error(), "json: unknown field ")
			msg := fmt.Sprintf("Request body contains unknown field %s", fieldName)
			return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}

		case errors.Is(err, io.EOF):
			msg := "Request body must not be empty"
			return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}

		case err.Error() == "http: request body too large":
			msg := "Request body must not be larger than 1MB"
			return &MalformedRequest{Status: http.StatusRequestEntityTooLarge, Message: msg}

		default:
			return err
		}
	}

	err = dec.Decode(&struct{}{})
	if err != io.EOF {
		msg := "Request body must only contain a single JSON object"
		return &MalformedRequest{Status: http.StatusBadRequest, Message: msg}
	}

	return nil
}

func HasMultiPart(r *http.Request) bool {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	return contentType != "" && strings.HasPrefix(contentType, "multipart/")
}

func HasFormData(r *http.Request) bool {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	return contentType != "" && strings.HasPrefix(contentType, "multipart/form-data")
}

// maxBodyBytes is how much of a body is read before it is refused.
//
// One megabyte: a JSON or XML document bigger than that is not a form
// submission, and reading an unbounded body into memory is how one request
// takes a process down. A file upload is not affected — it travels as
// multipart, which streams to disk past maxMultipartMemory. An input that
// takes larger bodies raises its own limit with BodyLimiter.
const maxBodyBytes = 1 << 20

func HasFormUrlEncoded(r *http.Request) bool {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	return contentType != "" && strings.HasPrefix(contentType, "application/x-www-form-urlencoded")
}

func HasJSON(r *http.Request) bool {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	return contentType != "" && strings.HasPrefix(contentType, "application/json")
}

// ParseInput binds a request onto an input struct.
//
// Two shapes of body, and the Content-Type decides which:
//
//   - application/json, or anything ending +json, is decoded by encoding/json
//     onto `json:` tags.
//   - application/xml, text/xml, or anything ending +xml, is decoded by
//     encoding/xml onto `xml:` tags.
//   - anything else is a form — URL-encoded, multipart, or a query string on
//     a request with no body — and is decoded by DecodeForm, onto `form:` or
//     `in:"form=..."` tags.
//
// Which one runs is decided by the Content-Type and never by which tags the
// target happens to carry.
//
// That rule is what keeps binding predictable. If a struct tag chose the
// binder instead, a single character on one field would decide which of two
// sets of answers an input got — about which array shapes bind, whether a
// checkbox's `on` is true, and whether files bind at all — and each
// difference shows up as a value dropped in silence while the request answers
// 302.
func ParseInput(rr RequestResponder, inputStruct any) error {
	// A request without a body binds from its query string whatever its
	// Content-Type says. A fetch() wrapper commonly sets application/json on
	// every call, GETs included, and decoding that empty body as JSON failed
	// a request that carried everything it needed in the URL — Laravel's
	// $request->input() reads the query there and never noticed.
	if r := rr.Request(); hasNoBody(r) {
		return DecodeForm(r, inputStruct)
	}
	switch KindOf(rr.Request()) {
	case BodyJSON:
		return DecodeJSONBody(rr.ResponseWriter(), rr.Request(), inputStruct)
	case BodyXML:
		return DecodeXMLBody(rr.ResponseWriter(), rr.Request(), inputStruct)
	default:
		return DecodeForm(rr.Request(), inputStruct)
	}
}

// In is ParseInput, with the result also stashed on the context.
func In(c Context, inputStruct any) error {
	if err := ParseInput(c, inputStruct); err != nil {
		return err
	}
	c.Set(InKey, inputStruct)
	return nil
}

// hasNoBody reports a request that cannot carry a body: a GET or HEAD, or one
// that declared a zero length. A body of unknown length (-1, chunked) is
// still read.
func hasNoBody(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	return r.ContentLength == 0 && (r.Body == nil || r.Body == http.NoBody)
}
