// Package schedule declares the application's recurring tasks.
package schedule

import (
	"lemmego.org/tasker/scheduler"

	"github.com/lemmego/lemmego/internal/jobs"
)

// Register declares what runs on a timer; the queue provider calls it once
// at boot (bootstrap/providers.go: Tasks: schedule.Register). Run the
// scheduler with `lemmego run schedule:work`, as one process, and see what
// it will do with `lemmego run schedule:list`.
//
// A job is queued for the workers; a console command or a closure runs in
// the scheduler's process:
//
//	s.Job[*jobs.PruneDrafts]().DailyAt("03:00").Timezone("Europe/Paris")
//	s.Command("posts:prune", "--days=30").Hourly().WithoutOverlapping()
//	s.Call("refresh-sitemap", seo.RefreshSitemap).EveryFifteenMinutes().OnOneRunner()
//	s.Job[*jobs.SyncInvoices]().Cron("*/5 * * * *")
//
// Times are read in UTC unless Timezone names a zone. A mistake — "25:00",
// an unknown zone, two tasks with one name — stops the boot.
func Register(s *scheduler.Schedule) {
	s.Job(&jobs.Hello{Name: "the scheduler"}).Daily()
}
