package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"lemmego.org/tasker"
)

// enqueueDriver is a tasker driver that keeps what it is given, so a test can
// read the payload a worker would receive without running one.
type enqueueDriver struct {
	tasker.Driver
	rows []*tasker.JobRow
	err  error
}

func (d *enqueueDriver) Enqueue(_ context.Context, row *tasker.JobRow) error {
	if d.err != nil {
		return d.err
	}
	d.rows = append(d.rows, row)
	return nil
}

func withQueue(t *testing.T, err error) *enqueueDriver {
	t.Helper()
	driver := &enqueueDriver{err: err}
	previous := tasker.Global()
	tasker.SetGlobal(tasker.NewManager(tasker.WithDriver(driver), tasker.WithNodeID("mail-test")))
	t.Cleanup(func() { tasker.SetGlobal(previous) })
	return driver
}

// queued decodes the job a worker would rebuild from the row.
func queued(t *testing.T, row *tasker.JobRow) *sendJob {
	t.Helper()
	if row.Kind != JobName {
		t.Fatalf("job kind = %q, want %q", row.Kind, JobName)
	}
	job := &sendJob{}
	if err := json.Unmarshal(row.Payload, job); err != nil {
		t.Fatalf("the payload does not decode: %v", err)
	}
	return job
}

type invoiceMail struct{}

func (invoiceMail) Build(_ Context, _ Renderer) (*Message, error) {
	m := &Message{
		To:      []Address{{Email: "ada@example.test"}},
		Cc:      []Address{{Email: "accounts@example.test"}},
		Bcc:     []Address{{Email: "audit@example.test"}},
		Subject: "Invoice",
		Text:    "Attached.",
	}
	m.Attach("invoice.pdf", []byte("%PDF\x00\xff"))
	return m, nil
}

func newTestMailer(transport Transport) *Mailer {
	return New(transport, NewRenderer("testdata/mail"), Address{Email: "billing@example.test"})
}

func TestPrepareAssignsTheSenderAndAStableMessageID(t *testing.T) {
	recorder := &coverageTransport{}
	mailer := newTestMailer(recorder)

	message, err := mailer.Prepare(context.Background(), invoiceMail{})
	if err != nil {
		t.Fatal(err)
	}
	if message.From.Email != "billing@example.test" {
		t.Errorf("From = %q, want the mailer default", message.From.Email)
	}
	id := message.MessageID
	if !strings.HasSuffix(id, "@example.test") {
		t.Fatalf("MessageID = %q", id)
	}
	if len(recorder.messages) != 0 {
		t.Fatal("Prepare delivered the message")
	}

	// The id an application stored after Prepare is the one that goes out.
	if err := mailer.SendMessage(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if got := recorder.messages[0].MessageID; got != id {
		t.Fatalf("sent with id %q, prepared with %q", got, id)
	}

	if _, err := mailer.Prepare(context.Background(), nil); err == nil {
		t.Error("Prepare(nil) was accepted")
	}
}

func TestSendAssignsAMessageIDToEveryMessage(t *testing.T) {
	recorder := &coverageTransport{}
	mailer := newTestMailer(recorder)
	if err := mailer.Send(context.Background(), invoiceMail{}); err != nil {
		t.Fatal(err)
	}
	if recorder.messages[0].MessageID == "" {
		t.Fatal("a sent message carries no Message-ID")
	}
}

func TestSendMessageRefusesNilAndInvalidMessages(t *testing.T) {
	recorder := &coverageTransport{}
	mailer := newTestMailer(recorder)
	if err := mailer.SendMessage(context.Background(), nil); !errors.Is(err, ErrNoBody) {
		t.Errorf("SendMessage(nil) = %v", err)
	}
	if err := mailer.SendMessage(context.Background(), &Message{Subject: "x", Text: "x"}); !errors.Is(err, ErrNoRecipient) {
		t.Errorf("SendMessage(no recipient) = %v", err)
	}
	if len(recorder.messages) != 0 {
		t.Fatal("an invalid message reached the transport")
	}
}

func TestQueueCarriesTheWholeMessageToTheWorker(t *testing.T) {
	driver := withQueue(t, nil)
	mailer := newTestMailer(&coverageTransport{})

	if err := mailer.Queue(context.Background(), invoiceMail{}); err != nil {
		t.Fatal(err)
	}
	if len(driver.rows) != 1 {
		t.Fatalf("enqueued %d jobs", len(driver.rows))
	}
	job := queued(t, driver.rows[0])
	m := job.Message
	if m.MessageID == "" {
		t.Error("the id was not assigned before queueing, so a retry would get a new one")
	}
	if len(m.Cc) != 1 || len(m.Bcc) != 1 {
		t.Errorf("Cc/Bcc lost in the payload: %+v %+v", m.Cc, m.Bcc)
	}
	if len(m.Attachments) != 1 || string(m.Attachments[0].Data) != "%PDF\x00\xff" {
		t.Errorf("the attachment did not survive the payload: %+v", m.Attachments)
	}
}

func TestQueueMessageEnqueuesABuiltMessage(t *testing.T) {
	driver := withQueue(t, nil)
	mailer := newTestMailer(&coverageTransport{})

	message := &Message{To: []Address{{Email: "ada@example.test"}}, Subject: "Hi", Text: "Hi", MessageID: "mine@example.test"}
	if err := mailer.QueueMessage(context.Background(), message, tasker.OnQueue("mail")); err != nil {
		t.Fatal(err)
	}
	row := driver.rows[0]
	if row.Queue != "mail" {
		t.Errorf("queue = %q, want the option to apply", row.Queue)
	}
	if got := queued(t, row).Message; got.MessageID != "mine@example.test" || got.From.Email != "billing@example.test" {
		t.Errorf("queued message = %+v", got)
	}

	if err := mailer.QueueMessage(context.Background(), &Message{}); !errors.Is(err, ErrNoRecipient) {
		t.Errorf("QueueMessage(invalid) = %v", err)
	}
	if len(driver.rows) != 1 {
		t.Fatal("an invalid message was enqueued")
	}
}

func TestQueueReportsBuildAndEnqueueFailures(t *testing.T) {
	withQueue(t, errors.New("queue unreachable"))
	mailer := newTestMailer(&coverageTransport{})

	if err := mailer.Queue(context.Background(), invoiceMail{}); err == nil || !strings.Contains(err.Error(), "queue unreachable") {
		t.Errorf("Queue() = %v", err)
	}
	if err := mailer.QueueMessage(context.Background(), &Message{To: []Address{{Email: "a@b.test"}}, Subject: "x", Text: "x"}); err == nil {
		t.Error("QueueMessage swallowed the enqueue error")
	}
	if err := mailer.Queue(context.Background(), nil); err == nil {
		t.Error("Queue(nil) was accepted")
	}
}

func TestTheQueueFacade(t *testing.T) {
	driver := withQueue(t, nil)
	previous := Global()
	t.Cleanup(func() { SetGlobal(previous) })

	SetGlobal(nil)
	if err := Queue(context.Background(), invoiceMail{}); !errors.Is(err, ErrNoMailer) {
		t.Errorf("Queue() without a mailer = %v", err)
	}

	SetGlobal(newTestMailer(&coverageTransport{}))
	if err := Queue(context.Background(), invoiceMail{}); err != nil {
		t.Fatal(err)
	}
	if len(driver.rows) != 1 {
		t.Fatal("the facade did not enqueue")
	}
}

func TestTheJobDeliversThroughTheWorkersMailer(t *testing.T) {
	previous := Global()
	t.Cleanup(func() { SetGlobal(previous) })

	job := &sendJob{Message: &Message{To: []Address{{Email: "a@b.test"}}, Subject: "x", Text: "x"}}

	SetGlobal(nil)
	if err := job.Handle(context.Background()); !errors.Is(err, ErrNoMailer) {
		t.Errorf("Handle() on a worker without the provider = %v", err)
	}

	recorder := &coverageTransport{}
	SetGlobal(newTestMailer(recorder))
	if err := job.Handle(context.Background()); err != nil || len(recorder.messages) != 1 {
		t.Fatalf("Handle() = %v, delivered %d", err, len(recorder.messages))
	}
	if err := (&sendJob{}).Handle(context.Background()); !errors.Is(err, ErrNoBody) {
		t.Errorf("Handle() of an empty job = %v", err)
	}
}

// A dead mailbox is failed at once; a busy relay is retried.
func TestBeforeRetryFailsOnlyPermanentFailures(t *testing.T) {
	job := &sendJob{}
	for _, err := range []error{
		Permanent(errors.New("550 5.1.1 no such user")),
		fmt.Errorf("sending: %w", ErrBadAddress),
		ErrNoBody,
	} {
		if got := job.BeforeRetry(context.Background(), 1, err); got == nil {
			t.Errorf("BeforeRetry(%v) allowed a retry", err)
		}
	}
	for _, err := range []error{errors.New("421 try again later"), ErrNoMailer} {
		if got := job.BeforeRetry(context.Background(), 1, err); got != nil {
			t.Errorf("BeforeRetry(%v) = %v, want a retry", err, got)
		}
	}
}
