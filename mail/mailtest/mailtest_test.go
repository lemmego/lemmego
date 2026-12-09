package mailtest_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"lemmego.org/mail"
	"lemmego.org/mail/mailtest"
)

func message(subject string, to, cc, bcc []mail.Address) *mail.Message {
	return &mail.Message{Subject: subject, To: to, Cc: cc, Bcc: bcc}
}

func TestRecorderKeepsEverythingInOrder(t *testing.T) {
	r := mailtest.NewRecorder()
	if r.Last() != nil || r.Count() != 0 || len(r.Messages()) != 0 {
		t.Fatal("a new recorder is not empty")
	}

	first := message("one", []mail.Address{{Email: "a@example.test"}}, nil, nil)
	second := message("two", []mail.Address{{Email: "b@example.test"}}, nil, nil)
	for _, m := range []*mail.Message{first, second} {
		if err := r.Send(context.Background(), m); err != nil {
			t.Fatal(err)
		}
	}

	if r.Count() != 2 || r.Last() != second {
		t.Fatalf("Count() = %d, Last() = %v", r.Count(), r.Last())
	}
	messages := r.Messages()
	if messages[0] != first || messages[1] != second {
		t.Fatal("Messages() is not in send order")
	}
	// A copy, so a test that appends to it cannot corrupt the recorder.
	messages[0] = nil
	if r.Messages()[0] != first {
		t.Fatal("Messages() returned the recorder's own slice")
	}

	r.Reset()
	if r.Count() != 0 || r.Last() != nil {
		t.Fatal("Reset() kept messages")
	}
}

func TestRecorderErrRefusesAndRecordsNothing(t *testing.T) {
	r := mailtest.NewRecorder()
	r.Err = errors.New("relay refused")
	if err := r.Send(context.Background(), message("x", nil, nil, nil)); !errors.Is(err, r.Err) {
		t.Fatalf("Send() = %v, want the configured error", err)
	}
	if r.Count() != 0 {
		t.Fatal("a refused message was recorded")
	}
}

func TestToMatchesOnlyToAndForMatchesTheEnvelope(t *testing.T) {
	r := mailtest.NewRecorder()
	direct := message("direct", []mail.Address{{Email: "Ada@Example.test"}}, nil, nil)
	copied := message("copied", []mail.Address{{Email: "grace@example.test"}}, []mail.Address{{Email: "ada@example.test"}}, nil)
	blind := message("blind", nil, nil, []mail.Address{{Email: "ADA@example.test"}})
	other := message("other", []mail.Address{{Email: "linus@example.test"}}, nil, nil)
	for _, m := range []*mail.Message{direct, copied, blind, other} {
		_ = r.Send(context.Background(), m)
	}

	if got := r.To("ada@example.test"); len(got) != 1 || got[0] != direct {
		t.Errorf("To() = %d messages; it matches the To header only, case-insensitively", len(got))
	}
	got := r.For("ada@example.test")
	if len(got) != 3 || got[0] != direct || got[1] != copied || got[2] != blind {
		t.Errorf("For() = %d messages, want direct, copied and blind", len(got))
	}
	if len(r.For("nobody@example.test")) != 0 {
		t.Error("For() matched an address nothing was sent to")
	}
}

func TestRecorderIsSafeForConcurrentUse(t *testing.T) {
	r := mailtest.NewRecorder()
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			_ = r.Send(context.Background(), message("x", []mail.Address{{Email: "a@example.test"}}, nil, nil))
			_ = r.For("a@example.test")
			_ = r.Count()
		})
	}
	wg.Wait()
	if r.Count() != 50 {
		t.Fatalf("Count() = %d, want 50", r.Count())
	}
}
