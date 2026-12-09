// Package mailtest records mail instead of sending it, for tests.
package mailtest

import (
	"context"
	"strings"
	"sync"

	"lemmego.org/mail"
)

// Recorder keeps every message it is given.
type Recorder struct {
	mu       sync.Mutex
	messages []*mail.Message
	// Err, when set, is returned by Send, so a test can exercise what
	// happens when the relay refuses.
	Err error
}

// NewRecorder returns an empty recorder.
func NewRecorder() *Recorder { return &Recorder{} }

func (r *Recorder) Send(_ context.Context, m *mail.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Err != nil {
		return r.Err
	}
	r.messages = append(r.messages, m)
	return nil
}

// Messages returns everything recorded, in order.
func (r *Recorder) Messages() []*mail.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*mail.Message{}, r.messages...)
}

// Count returns how many messages were recorded.
func (r *Recorder) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.messages)
}

// Last returns the most recent message, or nil.
func (r *Recorder) Last() *mail.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.messages) == 0 {
		return nil
	}
	return r.messages[len(r.messages)-1]
}

// Reset forgets everything recorded.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = nil
}

// To returns the messages whose To header names an email.
//
// Only To, which is what the name says and what it has always matched. Use
// For to ask whether an address received a message at all.
func (r *Recorder) To(email string) []*mail.Message {
	var out []*mail.Message
	for _, m := range r.Messages() {
		if contains(m.To, email) {
			out = append(out, m)
		}
	}
	return out
}

// For returns the messages an email received, whether it was in To, Cc or
// Bcc — every message the relay would have delivered to that mailbox.
func (r *Recorder) For(email string) []*mail.Message {
	var out []*mail.Message
	for _, m := range r.Messages() {
		if contains(m.To, email) || contains(m.Cc, email) || contains(m.Bcc, email) {
			out = append(out, m)
		}
	}
	return out
}

func contains(addresses []mail.Address, email string) bool {
	for _, address := range addresses {
		if strings.EqualFold(address.Email, email) {
			return true
		}
	}
	return false
}
