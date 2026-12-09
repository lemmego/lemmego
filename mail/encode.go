package mail

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/textproto"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Encode renders the message as an RFC 5322 document with CRLF line endings,
// which is what an SMTP DATA command and every raw-message HTTP API accept.
//
// It lives here rather than in a transport so a second transport is a
// delivery mechanism and nothing else: the MIME structure is decided once.
//
// The structure is the smallest one that holds the message:
//
//	text or html                          one part
//	text and html                         multipart/alternative
//	  + inline images                     multipart/related around that
//	  + attachments                       multipart/mixed around that
//
// Bcc is never written. Its recipients are on the envelope only.
//
// Encode validates first, and does not assign a Message-ID: a message
// without one is encoded without one, which is the caller's decision to make
// (see EnsureMessageID).
func (m *Message) Encode() ([]byte, error) {
	return m.encode(time.Now())
}

// WriteTo streams the encoded message to w, which is what Encode does into a
// buffer. A transport writing to a connection should prefer it: a message
// with a large attachment is then never held in memory twice, once as the
// message and again as its encoding.
//
// It validates first, like Encode, and writes nothing if the message is
// invalid.
func (m *Message) WriteTo(w io.Writer) (int64, error) {
	return m.writeTo(w, time.Now())
}

func (m *Message) encode(now time.Time) ([]byte, error) {
	var b bytes.Buffer
	if _, err := m.writeTo(&b, now); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (m *Message) writeTo(w io.Writer, now time.Time) (int64, error) {
	if err := m.Validate(); err != nil {
		return 0, err
	}

	// Headers are small and assembled whole; only the bodies stream.
	var b bytes.Buffer
	writeHeader(&b, "From", m.From.String())
	if len(m.To) > 0 {
		writeHeader(&b, "To", addressList("To", m.To))
	} else {
		// RFC 5322's own spelling for a message whose recipients are all
		// blind. Leaving To out works too, and a spam filter scores it.
		writeHeader(&b, "To", "undisclosed-recipients:;")
	}
	if len(m.Cc) > 0 {
		writeHeader(&b, "Cc", addressList("Cc", m.Cc))
	}
	if len(m.ReplyTo) > 0 {
		writeHeader(&b, "Reply-To", addressList("Reply-To", m.ReplyTo))
	}
	writeHeader(&b, "Subject", m.EncodedSubject())
	writeHeader(&b, "Date", now.Format(time.RFC1123Z))
	if m.MessageID != "" {
		writeHeader(&b, "Message-ID", "<"+m.MessageID+">")
	}
	writeHeader(&b, "MIME-Version", "1.0")

	// Sorted, so the same message encodes to the same bytes: a map's order
	// is random, and a test or a signature over the headers should not be.
	names := make([]string, 0, len(m.Headers))
	for name := range m.Headers {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		writeHeader(&b, name, mime.QEncoding.Encode("utf-8", m.Headers[name]))
	}

	root := m.structure()
	for _, name := range sortedKeys(root.header) {
		for _, value := range root.header[name] {
			writeHeader(&b, name, value)
		}
	}
	b.WriteString("\r\n")

	counter := &countingWriter{w: w}
	if _, err := counter.Write(b.Bytes()); err != nil {
		return counter.n, err
	}
	err := root.body(counter)
	return counter.n, err
}

// countingWriter counts what reaches w, which io.WriterTo has to report.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// entity is one MIME part: its headers, and a function that writes its body.
type entity struct {
	header textproto.MIMEHeader
	body   func(io.Writer) error
}

func (m *Message) structure() entity {
	var root entity
	switch {
	case m.HTML != "" && m.Text != "":
		// Text first: a client shows the last part it understands, so the
		// HTML has to come second to be preferred.
		root = multipartEntity("alternative",
			textEntity("text/plain; charset=utf-8", m.Text),
			textEntity("text/html; charset=utf-8", m.HTML))
	case m.HTML != "":
		root = textEntity("text/html; charset=utf-8", m.HTML)
	default:
		root = textEntity("text/plain; charset=utf-8", m.Text)
	}

	var inline, attached []entity
	for _, a := range m.Attachments {
		if a.Inline() {
			inline = append(inline, attachmentEntity(a))
		} else {
			attached = append(attached, attachmentEntity(a))
		}
	}
	if len(inline) > 0 {
		root = multipartEntity("related", append([]entity{root}, inline...)...)
	}
	if len(attached) > 0 {
		root = multipartEntity("mixed", append([]entity{root}, attached...)...)
	}
	return root
}

// textEntity is a body in quoted-printable, which keeps a non-ASCII body
// intact and keeps every line under SMTP's length limit — the limit that
// would otherwise break a long URL, which in a verification email is the one
// thing that has to survive.
func textEntity(contentType, body string) entity {
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentType)
	header.Set("Content-Transfer-Encoding", "quoted-printable")
	return entity{header: header, body: func(w io.Writer) error {
		qp := quotedprintable.NewWriter(w)
		if _, err := io.WriteString(qp, body); err != nil {
			return err
		}
		return qp.Close()
	}}
}

func multipartEntity(subtype string, parts ...entity) entity {
	// The boundary is chosen before the body is written, because it has to
	// appear in this part's header, which is written first.
	boundary := multipart.NewWriter(io.Discard).Boundary()
	params := map[string]string{"boundary": boundary}
	if subtype == "related" {
		// RFC 2387: the type of the root part, which is the first.
		params["type"], _, _ = mime.ParseMediaType(parts[0].header.Get("Content-Type"))
	}

	header := textproto.MIMEHeader{}
	header.Set("Content-Type", mime.FormatMediaType("multipart/"+subtype, params))
	return entity{header: header, body: func(w io.Writer) error {
		writer := multipart.NewWriter(w)
		// A boundary multipart generated itself is always one it accepts.
		_ = writer.SetBoundary(boundary)
		for _, part := range parts {
			pw, err := writer.CreatePart(part.header)
			if err != nil {
				return err
			}
			if err := part.body(pw); err != nil {
				return err
			}
		}
		return writer.Close()
	}}
}

func attachmentEntity(a Attachment) entity {
	disposition := "attachment"
	if a.Inline() {
		disposition = "inline"
	}

	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentTypeFor(a))
	header.Set("Content-Transfer-Encoding", "base64")
	// FormatMediaType applies RFC 2231 to a non-ASCII filename, so "Rechnung
	// März.pdf" arrives with its umlaut rather than as a question mark.
	header.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": a.Filename}))
	if a.Inline() {
		// Assigned rather than Set: Set would canonicalise it to Content-Id,
		// which every client reads and nobody writes.
		header["Content-ID"] = []string{"<" + a.ContentID + ">"}
	}
	return entity{header: header, body: func(w io.Writer) error {
		return writeBase64(w, a.Data)
	}}
}

// MediaType is the attachment's content type: its own, or one inferred from
// its filename's extension, or from its first bytes. A type that cannot be
// read falls back to application/octet-stream, which every client accepts.
//
// An HTTP driver whose provider takes attachments as fields reads this, so
// it infers the same type the MIME encoding would have written.
func (a Attachment) MediaType() string {
	contentType := a.ContentType
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(a.Filename))
	}
	if contentType == "" {
		contentType = http.DetectContentType(a.Data)
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil {
		return "application/octet-stream"
	}
	return contentType
}

// contentTypeFor is MediaType with the filename as the name parameter, which
// some clients still read instead of the disposition's.
func contentTypeFor(a Attachment) string {
	mediaType, params, _ := mime.ParseMediaType(a.MediaType())
	params["name"] = a.Filename
	return mime.FormatMediaType(mediaType, params)
}

// writeBase64 writes data as base64 in 76-character lines, RFC 2045's limit.
func writeBase64(w io.Writer, data []byte) error {
	encoded := base64.StdEncoding.EncodeToString(data)
	for len(encoded) > 76 {
		if _, err := io.WriteString(w, encoded[:76]+"\r\n"); err != nil {
			return err
		}
		encoded = encoded[76:]
	}
	_, err := io.WriteString(w, encoded)
	return err
}

func writeHeader(b *bytes.Buffer, name, value string) {
	b.WriteString(name)
	b.WriteString(": ")
	b.WriteString(value)
	b.WriteString("\r\n")
}

// addressList joins addresses for a header, folding onto a new line before
// one would pass 76 characters.
//
// A To with forty recipients on one line passes SMTP's 998-character limit,
// and a relay that enforces it rejects the message outright.
func addressList(name string, addresses []Address) string {
	var b strings.Builder
	lineLength := len(name) + len(": ")
	for i, address := range addresses {
		rendered := address.String()
		if i > 0 {
			if lineLength+len(", ")+len(rendered) > 76 {
				b.WriteString(",\r\n ")
				lineLength = 1
			} else {
				b.WriteString(", ")
				lineLength += 2
			}
		}
		b.WriteString(rendered)
		lineLength += len(rendered)
	}
	return b.String()
}

func sortedKeys(header textproto.MIMEHeader) []string {
	keys := make([]string, 0, len(header))
	for key := range header {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
