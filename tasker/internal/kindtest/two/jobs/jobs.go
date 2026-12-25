// Package jobs is one of two packages named jobs declaring a job named Ping,
// which v0.7 gave the same kind, "*jobs.Ping". The registry tests use them.
package jobs

import "context"

// Ping is a job; Runs counts its runs in this package.
type Ping struct {
	N int `json:"n"`
}

// Runs is how many times a Ping from this package ran.
var Runs int

// Handle counts the run.
func (p *Ping) Handle(context.Context) error {
	Runs += p.N
	return nil
}
