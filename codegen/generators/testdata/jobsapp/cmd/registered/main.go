// Command registered prints the kinds of the fixture's jobs, which the
// generated files registered at init.
package main

import (
	"fmt"

	"example.com/jobsapp/internal/jobs"
	"example.com/jobsapp/internal/jobs/billing"
	"lemmego.org/tasker"
)

func main() {
	for _, job := range []tasker.Job{&jobs.SendDigest{}, jobs.PruneDrafts{}, &billing.Invoice{}} {
		kind, ok := tasker.KindOf(job)
		fmt.Println(kind, ok)
	}
}
