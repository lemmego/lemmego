package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"lemmego.org/tasker"
)

func TestManagementEndpointsExerciseTheirReadAndWritePaths(t *testing.T) {
	driver := &stubDriver{
		jobs:  []*tasker.JobRow{{ID: 7, Kind: "mail.send", Queue: "default", State: tasker.StateAvailable}},
		nodes: []tasker.NodeInfo{{ID: "worker-1", Status: "active"}},
		queues: map[tasker.QueueName]*tasker.QueueStats{
			"default": {Queue: "default", Available: 1},
		},
	}
	s := openServer(t, driver)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/stats", ""},
		{http.MethodGet, "/api/jobs?limit=25&offset=10&states=available,failed&queues=default&kinds=mail.send&search=mail&order_by=created_at&order=desc", ""},
		{http.MethodGet, "/api/jobs/not-an-id", ""},
		{http.MethodGet, "/api/jobs/7", ""},
		{http.MethodPost, "/api/jobs/not-an-id/retry", ""},
		{http.MethodPost, "/api/jobs/7/retry", ""},
		{http.MethodPost, "/api/jobs/7/cancel", ""},
		{http.MethodPost, "/api/jobs/batch/retry", `{"ids":[7,8]}`},
		{http.MethodPost, "/api/jobs/batch/cancel", `{"ids":[7,8]}`},
		{http.MethodPost, "/api/jobs/batch/retry", "not-json"},
		{http.MethodPost, "/api/jobs/batch/cancel", "not-json"},
		{http.MethodGet, "/api/workers", ""},
		{http.MethodGet, "/api/metrics/jobs", ""},
		{http.MethodGet, "/api/metrics/queues", ""},
		{http.MethodPost, "/api/prune", ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			res := httptest.NewRecorder()
			s.ServeHTTP(res, req)
			if res.Code < 200 || res.Code >= 500 {
				t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestListJobsClampsInvalidAndOutOfRangePagination(t *testing.T) {
	s := openServer(t)
	for _, query := range []string{"?limit=bad&offset=nope", "?limit=0", "?limit=999999&offset=-1"} {
		res := httptest.NewRecorder()
		s.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/jobs"+query, nil))
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"data"`) {
			t.Errorf("GET /api/jobs%s = %d %s", query, res.Code, res.Body.String())
		}
	}
}
