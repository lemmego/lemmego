package mail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"strings"
	"testing"
	"time"
)

var encodedAt = time.Date(2026, 12, 9, 10, 30, 0, 0, time.UTC)

func baseMessage() *Message {
	return &Message{
		From:    Address{Name: "Acme", Email: "hello@acme.test"},
		To:      []Address{{Name: "Ada", Email: "ada@example.test"}},
		Subject: "Your invoice",
		Text:    "Hello Ada",
	}
}

// parsed is an encoded message read back the way a client reads it.
type parsed struct {
	header netmail.Header
	body   io.Reader
	raw    string
}

func encodeAndParse(t *testing.T, m *Message) parsed {
	t.Helper()
	data, err := m.encode(encodedAt)
	if err != nil {
		t.Fatalf("encode() = %v", err)
	}
	for line := range strings.SplitSeq(string(data), "\r\n") {
		if strings.Contains(line, "\n") {
			t.Fatalf("a bare LF survived into the encoded message: %q", line)
		}
		if len(line) > 998 {
			t.Fatalf("a line passes SMTP's 998-character limit: %d", len(line))
		}
	}
	msg, err := netmail.ReadMessage(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the encoded message does not parse: %v\n%s", err, data)
	}
	return parsed{header: msg.Header, body: msg.Body, raw: string(data)}
}

// part is one leaf of a parsed MIME tree.
type part struct {
	contentType string
	params      map[string]string
	header      map[string][]string
	body        []byte
}

// leaves walks the MIME tree depth-first and returns the leaf parts with
// their transfer encodings undone, plus the multipart types on the way down.
func leaves(t *testing.T, contentType string, header map[string][]string, body io.Reader) ([]part, []string) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("content type %q: %v", contentType, err)
	}
	if !strings.HasPrefix(mediaType, "multipart/") {
		raw, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		switch first(header["Content-Transfer-Encoding"]) {
		case "quoted-printable":
			raw, err = io.ReadAll(quotedprintable.NewReader(bytes.NewReader(raw)))
		case "base64":
			raw, err = base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\r\n", ""))
		}
		if err != nil {
			t.Fatal(err)
		}
		return []part{{contentType: mediaType, params: params, header: header, body: raw}}, nil
	}

	var out []part
	structure := []string{mediaType}
	reader := multipart.NewReader(body, params["boundary"])
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		inner, innerStructure := leaves(t, p.Header.Get("Content-Type"), p.Header, p)
		out = append(out, inner...)
		structure = append(structure, innerStructure...)
	}
	return out, structure
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func treeOf(t *testing.T, m *Message) ([]part, []string, parsed) {
	t.Helper()
	p := encodeAndParse(t, m)
	parts, structure := leaves(t, p.header.Get("Content-Type"), p.header, p.body)
	return parts, structure, p
}

func TestEncodeWritesTheEnvelopeHeaders(t *testing.T) {
	m := baseMessage()
	m.Cc = []Address{{Name: "Grace", Email: "grace@example.test"}}
	m.Bcc = []Address{{Email: "audit@acme.test"}}
	m.ReplyTo = []Address{{Email: "billing@acme.test"}}
	m.MessageID = "abc@acme.test"
	m.Subject = "Ihre Rechnung — März"
	m.Headers = map[string]string{"X-Tag": "Größe", "List-Unsubscribe": "<https://acme.test/u>"}

	p := encodeAndParse(t, m)

	if to, _ := p.header.AddressList("To"); len(to) != 1 || to[0].Address != "ada@example.test" {
		t.Errorf("To = %v", to)
	}
	if cc, _ := p.header.AddressList("Cc"); len(cc) != 1 || cc[0].Address != "grace@example.test" {
		t.Errorf("Cc = %v", cc)
	}
	if reply, _ := p.header.AddressList("Reply-To"); len(reply) != 1 || reply[0].Address != "billing@acme.test" {
		t.Errorf("Reply-To = %v", reply)
	}
	if strings.Contains(p.raw, "audit@acme.test") || p.header.Get("Bcc") != "" {
		t.Error("a Bcc recipient appeared in the message, which tells every reader who else got it")
	}
	if got := p.header.Get("Message-Id"); got != "<abc@acme.test>" {
		t.Errorf("Message-ID = %q", got)
	}
	if got, _ := new(mime.WordDecoder).DecodeHeader(p.header.Get("Subject")); got != m.Subject {
		t.Errorf("Subject decodes to %q", got)
	}
	if got, _ := new(mime.WordDecoder).DecodeHeader(p.header.Get("X-Tag")); got != "Größe" {
		t.Errorf("X-Tag decodes to %q", got)
	}
	if got := p.header.Get("List-Unsubscribe"); got != "<https://acme.test/u>" {
		t.Errorf("an ASCII header was altered: %q", got)
	}
	if date, err := p.header.Date(); err != nil || !date.Equal(encodedAt) {
		t.Errorf("Date = %v (%v)", date, err)
	}
	if p.header.Get("Mime-Version") != "1.0" {
		t.Error("MIME-Version is missing")
	}
	if strings.Index(p.raw, "List-Unsubscribe:") > strings.Index(p.raw, "X-Tag:") {
		t.Error("custom headers are not written in a stable order")
	}
}

func TestEncodeIsDeterministicApartFromBoundaries(t *testing.T) {
	m := baseMessage()
	m.Headers = map[string]string{"X-A": "1", "X-B": "2", "X-C": "3", "X-D": "4"}
	one, _ := m.encode(encodedAt)
	for range 20 {
		again, _ := m.encode(encodedAt)
		if !bytes.Equal(one, again) {
			t.Fatalf("the same message encoded differently:\n%s\n---\n%s", one, again)
		}
	}
}

func TestEncodeOmitsAnUnsetMessageID(t *testing.T) {
	p := encodeAndParse(t, baseMessage())
	if p.header.Get("Message-Id") != "" {
		t.Error("Encode assigned a Message-ID; that is EnsureMessageID's job")
	}
}

func TestEncodeAddressesABccOnlyMessageToUndisclosedRecipients(t *testing.T) {
	m := baseMessage()
	m.To = nil
	m.Bcc = []Address{{Email: "one@example.test"}, {Email: "two@example.test"}}
	p := encodeAndParse(t, m)
	if got := p.header.Get("To"); got != "undisclosed-recipients:;" {
		t.Errorf("To = %q", got)
	}
	if strings.Contains(p.raw, "one@example.test") {
		t.Error("a Bcc recipient leaked into the message")
	}
}

func TestEncodeFoldsALongRecipientList(t *testing.T) {
	m := baseMessage()
	m.To = nil
	for i := range 40 {
		m.To = append(m.To, Address{Name: "Recipient Number", Email: "person" + string(rune('a'+i%26)) + "@example.test"})
	}
	p := encodeAndParse(t, m)
	headerBlock := p.raw[:strings.Index(p.raw, "\r\n\r\n")]
	for line := range strings.SplitSeq(headerBlock, "\r\n") {
		if len(line) > 78 {
			t.Errorf("header line of %d characters: %q", len(line), line)
		}
	}
	to, err := p.header.AddressList("To")
	if err != nil || len(to) != 40 {
		t.Fatalf("folded To reads back as %d addresses (%v)", len(to), err)
	}
}

func TestEncodeChoosesTheSmallestStructure(t *testing.T) {
	logo := []byte("\x89PNG\r\n\x1a\n-logo")
	invoice := []byte("%PDF-1.7 invoice")

	for _, test := range []struct {
		name      string
		mutate    func(*Message)
		structure []string
		leaves    []string
	}{
		{"text only", func(m *Message) {}, nil, []string{"text/plain"}},
		{"html only", func(m *Message) { m.Text, m.HTML = "", "<p>Hi</p>" }, nil, []string{"text/html"}},
		{"both bodies", func(m *Message) { m.HTML = "<p>Hi</p>" },
			[]string{"multipart/alternative"}, []string{"text/plain", "text/html"}},
		{"inline image", func(m *Message) {
			m.HTML = `<img src="` + m.Embed("logo.png", logo) + `">`
		}, []string{"multipart/related", "multipart/alternative"}, []string{"text/plain", "text/html", "image/png"}},
		{"attachment", func(m *Message) { m.Attach("invoice.pdf", invoice) },
			[]string{"multipart/mixed"}, []string{"text/plain", "application/pdf"}},
		{"everything", func(m *Message) {
			m.HTML = `<img src="cid:logo.png">`
			m.Embed("logo.png", logo)
			m.Attach("invoice.pdf", invoice)
		}, []string{"multipart/mixed", "multipart/related", "multipart/alternative"},
			[]string{"text/plain", "text/html", "image/png", "application/pdf"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := baseMessage()
			test.mutate(m)
			parts, structure, _ := treeOf(t, m)
			if strings.Join(structure, ">") != strings.Join(test.structure, ">") {
				t.Errorf("structure = %v, want %v", structure, test.structure)
			}
			var types []string
			for _, p := range parts {
				types = append(types, p.contentType)
			}
			if strings.Join(types, ",") != strings.Join(test.leaves, ",") {
				t.Errorf("leaves = %v, want %v", types, test.leaves)
			}
		})
	}
}

func TestEncodeCarriesBodiesAndAttachmentsIntact(t *testing.T) {
	m := baseMessage()
	m.Text = "Grüße — " + strings.Repeat("a long line with a URL https://acme.test/verify?token=abc ", 10) + "\nsecond line"
	m.HTML = `<p>Grüße</p><img src="cid:logo.png">`
	logo := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 0, 1, 2, 255}, 40)
	invoice := bytes.Repeat([]byte("%PDF binary \x00\xff "), 30)
	m.Embed("logo.png", logo)
	m.Attachments = append(m.Attachments, Attachment{Filename: "Rechnung März.pdf", Data: invoice})

	parts, _, p := treeOf(t, m)
	if got := string(parts[0].body); got != strings.ReplaceAll(m.Text, "\n", "\r\n") {
		t.Errorf("text body = %q", got)
	}
	if got := string(parts[1].body); got != m.HTML {
		t.Errorf("html body = %q", got)
	}

	inline := parts[2]
	if !bytes.Equal(inline.body, logo) {
		t.Error("the inline image did not survive base64")
	}
	// The multipart reader canonicalises the key; the raw message is what
	// a client sees, and it should read Content-ID, as everyone writes it.
	if got := first(inline.header["Content-Id"]); got != "<logo.png>" {
		t.Errorf("Content-ID = %q", got)
	}
	if !strings.Contains(p.raw, "\r\nContent-ID: <logo.png>\r\n") {
		t.Error("Content-ID was not written in its conventional spelling")
	}
	if got := first(inline.header["Content-Disposition"]); !strings.HasPrefix(got, "inline;") {
		t.Errorf("inline disposition = %q", got)
	}

	attached := parts[3]
	if !bytes.Equal(attached.body, invoice) {
		t.Error("the attachment did not survive base64")
	}
	_, params, err := mime.ParseMediaType(first(attached.header["Content-Disposition"]))
	if err != nil || params["filename"] != "Rechnung März.pdf" {
		t.Errorf("a non-ASCII filename read back as %q (%v)", params["filename"], err)
	}
	if attached.params["name"] != "Rechnung März.pdf" {
		t.Errorf("Content-Type name = %q", attached.params["name"])
	}

	// RFC 2387: related names the type of its root part.
	if !strings.Contains(p.raw, `multipart/related; boundary=`) || !strings.Contains(p.raw, `type="multipart/alternative"`) {
		t.Error("multipart/related does not name its root type")
	}
	// Bodies stay inside RFC 5322's 78-character recommendation. The MIME
	// headers that carry a random boundary or a filename are exempt from it
	// — 78 is a SHOULD, and only 998 is a MUST, which encodeAndParse holds
	// every line to.
	for line := range strings.SplitSeq(p.raw, "\r\n") {
		if len(line) > 78 && !strings.HasPrefix(line, "Content-Type: ") && !strings.HasPrefix(line, "Content-Disposition: ") {
			t.Fatalf("an encoded line of %d characters: %q", len(line), line)
		}
	}
}

func TestEncodeInfersAnAttachmentsContentType(t *testing.T) {
	for _, test := range []struct {
		attachment Attachment
		want       string
		param      string
	}{
		{Attachment{Filename: "a.pdf", Data: []byte("x")}, "application/pdf", ""},
		{Attachment{Filename: "noext", Data: []byte("\x89PNG\r\n\x1a\n")}, "image/png", ""},
		{Attachment{Filename: "noext", Data: []byte{0, 1, 2}}, "application/octet-stream", ""},
		{Attachment{Filename: "a.txt", ContentType: "text/csv; charset=latin1", Data: []byte("x")}, "text/csv", "latin1"},
	} {
		got := contentTypeFor(test.attachment)
		mediaType, params, err := mime.ParseMediaType(got)
		if err != nil || mediaType != test.want || params["name"] != test.attachment.Filename {
			t.Errorf("contentTypeFor(%s) = %q, want %s with the filename as name", test.attachment.Filename, got, test.want)
		}
		if test.param != "" && params["charset"] != test.param {
			t.Errorf("an explicit parameter was dropped: %q", got)
		}
	}

	// Validate refuses an unreadable type; this is the floor beneath that.
	if got := contentTypeFor(Attachment{Filename: "x", ContentType: ";;"}); !strings.HasPrefix(got, "application/octet-stream;") {
		t.Errorf("an unreadable type became %q", got)
	}
}

func TestEncodeRefusesAnInvalidMessage(t *testing.T) {
	m := baseMessage()
	m.Headers = map[string]string{"X-Evil": "a\r\nBcc: x@y.test"}
	if _, err := m.Encode(); !errors.Is(err, ErrBadHeader) {
		t.Fatalf("Encode() = %v, want ErrBadHeader", err)
	}
	if data, err := baseMessage().Encode(); err != nil || len(data) == 0 {
		t.Fatalf("Encode() of a valid message = %v", err)
	}
}

// failAfter is a writer that accepts n writes and then fails, so each write
// an encoder makes can be made to fail in turn.
type failAfter struct{ n int }

var errWrite = errors.New("disk full")

func (f *failAfter) Write(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, errWrite
	}
	f.n--
	return len(p), nil
}

func TestEntityWritersReportAFailedWrite(t *testing.T) {
	long := strings.Repeat("x", 200)
	for _, test := range []struct {
		name   string
		entity entity
		writes int
	}{
		{"text, first write", textEntity("text/plain", long), 0},
		{"text, on close", textEntity("text/plain", "short"), 0},
		{"base64, first line", attachmentEntity(Attachment{Filename: "a", Data: bytes.Repeat([]byte("a"), 200)}), 0},
		{"base64, last line", attachmentEntity(Attachment{Filename: "a", Data: bytes.Repeat([]byte("a"), 100)}), 1},
		{"multipart, opening a part", multipartEntity("mixed", textEntity("text/plain", "x")), 0},
		{"multipart, a part's body", multipartEntity("mixed", textEntity("text/plain", long)), 1},
		{"multipart, closing", multipartEntity("mixed", attachmentEntity(Attachment{Filename: "a", Data: []byte("a")})), 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.entity.body(&failAfter{n: test.writes}); !errors.Is(err, errWrite) {
				t.Fatalf("body() = %v, want the write error", err)
			}
		})
	}
}

func TestWriteToStreamsWhatEncodeReturns(t *testing.T) {
	m := baseMessage()
	m.HTML = "<p>Hi</p>"
	m.Attach("a.pdf", bytes.Repeat([]byte("x"), 500))

	var streamed bytes.Buffer
	n, err := m.writeTo(&streamed, encodedAt)
	if err != nil || n != int64(streamed.Len()) {
		t.Fatalf("writeTo() = %d, %v; wrote %d bytes", n, err, streamed.Len())
	}
	if _, err := netmail.ReadMessage(bytes.NewReader(streamed.Bytes())); err != nil {
		t.Fatalf("the streamed message does not parse: %v", err)
	}
	if n, err := m.WriteTo(io.Discard); err != nil || n == 0 {
		t.Fatalf("WriteTo() = %d, %v", n, err)
	}

	invalid := baseMessage()
	invalid.Subject = ""
	var nothing bytes.Buffer
	if n, err := invalid.WriteTo(&nothing); !errors.Is(err, ErrNoSubject) || n != 0 || nothing.Len() != 0 {
		t.Fatalf("WriteTo(invalid) = %d, %v and wrote %d bytes", n, err, nothing.Len())
	}
}

func TestWriteToReportsAFailedWrite(t *testing.T) {
	for _, writes := range []int{0, 1} {
		m := baseMessage()
		m.Text = strings.Repeat("long body ", 50)
		if _, err := m.WriteTo(&failAfter{n: writes}); !errors.Is(err, errWrite) {
			t.Errorf("WriteTo() failing after %d writes = %v", writes, err)
		}
	}
}
