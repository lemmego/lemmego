package mail

import "errors"

// ErrPermanent marks a failure that sending the same message again will not
// fix: a mailbox that does not exist, a body the relay has refused as spam.
//
// A transport reports one by wrapping its error with Permanent, and a queued
// message that fails that way is failed at once instead of retried. Retrying
// it is not harmless: every attempt is another refusal from the same relay
// against the same sender, and a sender that keeps knocking on a dead mailbox
// is what a reputation system is built to notice.
var ErrPermanent = errors.New("mail: the message was refused permanently")

// Permanent marks err as a permanent failure. It returns nil for nil, so a
// transport can wrap whatever it got back.
//
// The original error is kept: errors.Is and errors.As see through to it, and
// its text is the message.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

type permanentError struct{ err error }

func (e *permanentError) Error() string        { return e.err.Error() }
func (e *permanentError) Unwrap() error        { return e.err }
func (e *permanentError) Is(target error) bool { return target == ErrPermanent }

// invalid are the errors Validate returns. A message that fails validation
// fails it the same way on every attempt, which makes each of them permanent
// without a transport having to say so.
var invalid = []error{
	ErrPermanent, ErrNoRecipient, ErrNoSender, ErrBadSender, ErrNoSubject,
	ErrNoBody, ErrBadAddress, ErrBadHeader, ErrBadAttachment,
}

// IsPermanent reports whether err means the message will never be sent as it
// stands: a transport marked it with Permanent, or the message itself is
// invalid.
//
// ErrNoMailer is not permanent. It is a worker booted without the provider,
// which is a deployment to fix, and the queued message is still good once it
// is fixed.
func IsPermanent(err error) bool {
	if err == nil {
		return false
	}
	for _, target := range invalid {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
