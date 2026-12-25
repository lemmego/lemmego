// Package billing declares queue itself, so the generated import is renamed.
package billing

import "context"

var queue = "billing"

// Invoice is a job.
type Invoice struct {
	OrderID int `json:"order_id"`
}

func (*Invoice) Handle(context.Context) error { return nil }
