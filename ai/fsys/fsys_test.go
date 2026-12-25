package fsys_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"lemmego.org/ai"
	aifsys "lemmego.org/ai/fsys"
	"lemmego.org/fs"
	"lemmego.org/fsys"
)

// memoryDisk is an application disk over the memory driver, which is what
// NewTools is given in an application: c.Disk or fs.Use.
func memoryDisk(t *testing.T) *fs.Disk {
	t.Helper()
	disk, err := fs.NewFileSystem(&fs.Config{Default: "scratch", Disks: map[string]fsys.Disk{
		"scratch": {Driver: fsys.DRIVER_MEMORY},
	}}).Disk()
	if err != nil {
		t.Fatal(err)
	}
	return disk
}

type scriptedProvider struct {
	responses []ai.Response
	requests  []ai.Request
}

func (p *scriptedProvider) Generate(_ context.Context, request ai.Request) (ai.Response, error) {
	p.requests = append(p.requests, request)
	response := p.responses[0]
	p.responses = p.responses[1:]
	return response, nil
}
func (p *scriptedProvider) Stream(ctx context.Context, request ai.Request, _ func(string) error) (ai.Response, error) {
	return p.Generate(ctx, request)
}

func TestNewToolsRestrictsPathsAndRequiresApprovalForWrites(t *testing.T) {
	storage := memoryDisk(t)
	if err := storage.Put(context.Background(), "tenant-a/report.txt", []byte("guard report")); err != nil {
		t.Fatal(err)
	}
	tools, err := aifsys.NewTools(storage, "tenant-a", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 3 {
		t.Fatalf("tools = %d, want read/write/delete", len(tools))
	}
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "write-1", Name: "write_file", Arguments: json.RawMessage(`{"path":"new.txt","content":"new"}`)}}},
		{Content: "saved"},
	}}
	client, err := ai.NewClient("test", map[string]ai.Provider{"test": provider})
	if err != nil {
		t.Fatal(err)
	}
	request := ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "save"}}, Tools: tools}
	paused, err := client.Run(context.Background(), request, 2)
	if err != nil || len(paused.PendingApprovals) != 1 {
		t.Fatalf("Run = %+v, %v", paused, err)
	}
	if exists, _ := storage.Exists(context.Background(), "tenant-a/new.txt"); exists {
		t.Fatal("write ran before approval")
	}
	request.Messages = append(request.Messages, ai.Message{Role: ai.RoleAssistant, ToolCalls: paused.ToolCalls})
	if _, err := client.Resume(context.Background(), request, 2, map[string]bool{"write-1": true}); err != nil {
		t.Fatal(err)
	}
	if exists, _ := storage.Exists(context.Background(), "tenant-a/new.txt"); !exists {
		t.Fatal("approved write did not reach scoped storage")
	}
}

func TestNewToolsRejectsTraversalAndEnforcesReadLimit(t *testing.T) {
	storage := memoryDisk(t)
	if err := storage.Put(context.Background(), "tenant-a/large.txt", []byte(strings.Repeat("x", 10))); err != nil {
		t.Fatal(err)
	}
	tools, err := aifsys.NewTools(storage, "tenant-a", 5)
	if err != nil {
		t.Fatal(err)
	}
	provider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "read-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"../tenant-b/secret.txt"}`)}}},
	}}
	client, _ := ai.NewClient("test", map[string]ai.Provider{"test": provider})
	_, err = client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "read"}}, Tools: tools}, 1)
	if err == nil {
		t.Fatal("read_file accepted a traversal path")
	}
	provider = &scriptedProvider{responses: []ai.Response{{ToolCalls: []ai.ToolCall{{ID: "read-2", Name: "read_file", Arguments: json.RawMessage(`{"path":"large.txt"}`)}}}}}
	client, _ = ai.NewClient("test", map[string]ai.Provider{"test": provider})
	_, err = client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "read"}}, Tools: tools}, 1)
	if err == nil || !errors.Is(err, ai.ErrInvalidInput) {
		t.Fatalf("oversized read error = %v", err)
	}
}

func TestNewToolsReadAndDeleteWithinStorageRoot(t *testing.T) {
	storage := memoryDisk(t)
	if err := storage.Put(context.Background(), "tenant-a/nested/item.txt", []byte("private note")); err != nil {
		t.Fatal(err)
	}
	tools, err := aifsys.NewTools(storage, "tenant-a/", 0)
	if err != nil {
		t.Fatal(err)
	}
	readProvider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"nested/item.txt"}`)}}},
		{Content: "read"},
	}}
	client, _ := ai.NewClient("test", map[string]ai.Provider{"test": readProvider})
	if _, err := client.Run(context.Background(), ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "read"}}, Tools: tools}, 2); err != nil {
		t.Fatal(err)
	}
	if got := readProvider.requests[1].Messages; len(got) != 3 || got[2].Role != ai.RoleTool || got[2].Content != "private note" {
		t.Fatalf("read tool result in follow-up = %+v", got)
	}
	deleteProvider := &scriptedProvider{responses: []ai.Response{
		{ToolCalls: []ai.ToolCall{{ID: "delete", Name: "delete_file", Arguments: json.RawMessage(`{"path":"nested/item.txt"}`)}}},
		{Content: "deleted"},
	}}
	client, _ = ai.NewClient("test", map[string]ai.Provider{"test": deleteProvider})
	request := ai.Request{Model: "test", Messages: []ai.Message{{Role: ai.RoleUser, Content: "delete"}}, Tools: tools}
	paused, err := client.Run(context.Background(), request, 2)
	if err != nil || len(paused.PendingApprovals) != 1 {
		t.Fatalf("delete Run = %+v, %v", paused, err)
	}
	request.Messages = append(request.Messages, ai.Message{Role: ai.RoleAssistant, ToolCalls: paused.ToolCalls})
	if _, err := client.Resume(context.Background(), request, 2, map[string]bool{"delete": true}); err != nil {
		t.Fatal(err)
	}
	if exists, _ := storage.Exists(context.Background(), "tenant-a/nested/item.txt"); exists {
		t.Fatal("approved delete left the file in storage")
	}
	for _, root := range []string{"", "/absolute", "../outside", `tenant\outside`} {
		if _, err := aifsys.NewTools(storage, root, 20); err == nil {
			t.Errorf("NewTools accepted root %q", root)
		}
	}
}
