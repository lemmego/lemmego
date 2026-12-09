package mail

import "fmt"

// APIError is a refusal from an HTTP email API, such as mail/mailgun,
// mail/postmark or mail/resend.
//
// One type for all of them, so an application that acts on a refusal — stops
// mailing an address, alerts on a revoked key — does it once rather than per
// provider. Whether the refusal is permanent is decided by the driver, which
// knows its provider's codes, and is read with IsPermanent like any other.
type APIError struct {
	// Provider names the API: "mailgun", "postmark", "resend".
	Provider string
	// Status is the HTTP status code.
	Status int
	// Code is the provider's own error code or name, when it gives one.
	Code string
	// Message is the provider's explanation, or the response body when it
	// gives none.
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("mail: %s refused the message (%d, %s): %s", e.Provider, e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("mail: %s refused the message (%d): %s", e.Provider, e.Status, e.Message)
}
