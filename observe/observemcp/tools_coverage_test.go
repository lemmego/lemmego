package observemcp

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"lemmego.org/observe"
	"lemmego.org/observe/store/memory"
)

func TestToolsReturnRecordedObservations(t *testing.T) {
	ctx := context.Background()
	store := memory.New()
	recorder := observe.New(store)
	recorder.Watching("sql")
	observe.SetDefault(recorder)
	t.Cleanup(func() {
		observe.SetDefault(nil)
		_ = recorder.Close(context.Background())
	})

	now := time.Now().UTC()
	if err := store.Record(ctx, []observe.Entry{
		{ID: "req-1", Kind: observe.KindRequest, RequestID: "r1", Summary: "GET /users", At: now, Duration: 250 * time.Millisecond},
		{ID: "q-1", Kind: observe.KindQuery, RequestID: "r1", Summary: "SELECT * FROM users WHERE id = ?", At: now.Add(time.Millisecond), Duration: 5 * time.Millisecond, Watcher: "sql"},
		{ID: "q-2", Kind: observe.KindQuery, RequestID: "r1", Summary: "SELECT * FROM users WHERE id = ?", At: now.Add(2 * time.Millisecond), Duration: 20 * time.Millisecond, Watcher: "sql"},
		{ID: "q-3", Kind: observe.KindQuery, RequestID: "r1", Summary: "SELECT * FROM users WHERE id = ?", At: now.Add(3 * time.Millisecond), Duration: 10 * time.Millisecond, Watcher: "sql"},
		{ID: "err-1", Kind: observe.KindLog, RequestID: "r1", Summary: "request failed", Err: "database unavailable", Level: slog.LevelError, At: now.Add(4 * time.Millisecond)},
		{ID: "tag-1", Kind: observe.KindRequest, RequestID: "r2", Summary: "GET /private", Tags: []string{"tenant:7", "failed"}, At: now.Add(5 * time.Millisecond), Duration: time.Second},
	}); err != nil {
		t.Fatal(err)
	}

	tools := &tools{}
	requestsResult, requests, err := tools.requests(ctx, nil, requestsInput{Path: "/users"})
	if err != nil || len(requests.Requests) != 1 || !strings.Contains(textContent(requestsResult), "GET /users") {
		t.Fatalf("requests result = %+v, output = %+v, err = %v", requestsResult, requests, err)
	}
	requestsResult, requests, err = tools.requests(ctx, nil, requestsInput{Status: "failed"})
	if err != nil || len(requests.Requests) != 0 || !strings.Contains(textContent(requestsResult), "Watching: sql") {
		t.Fatalf("empty failed requests result = %+v, output = %+v, err = %v", requestsResult, requests, err)
	}

	requestResult, request, err := tools.request(ctx, nil, requestInput{RequestID: "r1"})
	if err != nil || len(request.Entries) != 5 || !strings.Contains(textContent(requestResult), "SELECT * FROM users") {
		t.Fatalf("request result = %+v, output = %+v, err = %v", requestResult, request, err)
	}
	if _, _, err := tools.request(ctx, nil, requestInput{}); err != nil {
		t.Fatal(err)
	}

	slowResult, slow, err := tools.slowQueries(ctx, nil, slowQueriesInput{Limit: 1, SinceMin: 1})
	if err != nil || len(slow.Queries) != 1 || slow.Queries[0].DurationMS != 20 || !strings.Contains(textContent(slowResult), "users") {
		t.Fatalf("slow queries result = %+v, output = %+v, err = %v", slowResult, slow, err)
	}

	repeatedResult, repeated, err := tools.repeatedQueries(ctx, nil, repeatedInput{Threshold: 2})
	if err != nil || len(repeated.Findings) != 1 || !strings.Contains(textContent(repeatedResult), "GET /users") {
		t.Fatalf("repeated query result = %+v, output = %+v, err = %v", repeatedResult, repeated, err)
	}

	errorsResult, errorsOut, err := tools.errors(ctx, nil, errorsInput{Contains: "failed", SinceMin: 1})
	if err != nil || len(errorsOut.Errors) != 1 || !strings.Contains(textContent(errorsResult), "database unavailable") {
		t.Fatalf("errors result = %+v, output = %+v, err = %v", errorsResult, errorsOut, err)
	}

	taggedResult, tagged, err := tools.tagged(ctx, nil, taggedInput{Tags: []string{"tenant:7", "failed"}, SinceMin: 1})
	if err != nil || len(tagged.Entries) != 1 || !strings.Contains(textContent(taggedResult), "GET /private") {
		t.Fatalf("tagged result = %+v, output = %+v, err = %v", taggedResult, tagged, err)
	}
	if result, _, err := tools.tagged(ctx, nil, taggedInput{}); err != nil || !result.IsError {
		t.Fatalf("tagged without tags = %+v, err = %v", result, err)
	}
}

func TestToolStoreAndPresentationHelpers(t *testing.T) {
	tool := &tools{}
	observe.SetDefault(nil)
	if _, err := tool.store(); err == nil {
		t.Fatal("store without a recorder should explain that observe is disabled")
	}
	recorder := observe.New(memory.New())
	observe.SetDefault(recorder)
	t.Cleanup(func() {
		observe.SetDefault(nil)
		_ = recorder.Close(context.Background())
	})
	if got := tool.note(0); !strings.Contains(got, "no watchers") {
		t.Fatalf("note without watchers = %q", got)
	}
	if got := tool.note(1); got != "" {
		t.Fatalf("note with results = %q, want empty", got)
	}

	if got := text("  \n"); !strings.Contains(textContent(got), "Nothing recorded") {
		t.Fatalf("empty text result = %+v", got)
	}
	if got := failure("problem %d", 3); !got.IsError || !strings.Contains(textContent(got), "problem 3") {
		t.Fatalf("failure result = %+v", got)
	}
	if got := failedMarker(observe.Entry{Err: "bad"}); got == "" {
		t.Fatal("failed entry should have a marker")
	}
	if got := failedMarker(observe.Entry{}); got != "" {
		t.Fatalf("successful entry marker = %q", got)
	}
}

func textContent(result *sdk.CallToolResult) string {
	if result == nil || len(result.Content) == 0 {
		return ""
	}
	if content, ok := result.Content[0].(*sdk.TextContent); ok {
		return content.Text
	}
	return ""
}
