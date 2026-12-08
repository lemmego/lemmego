package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const DefaultMaxSubagentDepth = 3

var ErrSubagentNeedsApproval = errors.New("ai: delegated agent has an action awaiting approval")

type subagentContextKey struct{}

type subagentConfig struct {
	maxDepth        int
	requireApproval bool
}

// SubagentOption configures the bounded delegation tool.
type SubagentOption func(*subagentConfig) error

// WithMaxSubagentDepth limits nested agent delegation for this tool. The
// default is DefaultMaxSubagentDepth.
func WithMaxSubagentDepth(limit int) SubagentOption {
	return func(config *subagentConfig) error {
		if limit < 1 || limit > 10 {
			return fmt.Errorf("%w: subagent depth must be between 1 and 10", ErrInvalidInput)
		}
		config.maxDepth = limit
		return nil
	}
}

// AllowAutomaticSubagents allows this tool to run without a human approval
// pause. Delegation requires approval by default because the delegated agent
// may use tools of its own.
func AllowAutomaticSubagents() SubagentOption {
	return func(config *subagentConfig) error {
		config.requireApproval = false
		return nil
	}
}

// NewSubagentTool creates a tool that delegates a bounded prompt to one of
// the named agents already registered in runtime. It never accepts an agent
// name outside that explicit allowlist.
func NewSubagentTool(runtime *Runtime, allowedAgents []string, maxSteps int, options ...SubagentOption) (Tool, error) {
	if runtime == nil || runtime.client == nil || len(allowedAgents) == 0 {
		return Tool{}, fmt.Errorf("%w: runtime and at least one allowed agent are required", ErrInvalidInput)
	}
	if maxSteps < 1 || maxSteps > runtime.client.MaxToolSteps() {
		return Tool{}, fmt.Errorf("%w: subagent steps must be between 1 and %d", ErrInvalidInput, runtime.client.MaxToolSteps())
	}
	config := subagentConfig{maxDepth: DefaultMaxSubagentDepth, requireApproval: true}
	for _, option := range options {
		if option == nil {
			return Tool{}, fmt.Errorf("%w: subagent options cannot be nil", ErrInvalidInput)
		}
		if err := option(&config); err != nil {
			return Tool{}, err
		}
	}
	allowed := make(map[string]struct{}, len(allowedAgents))
	names := make([]string, 0, len(allowedAgents))
	for _, candidate := range allowedAgents {
		name := strings.TrimSpace(candidate)
		if name == "" || len(name) > 128 {
			return Tool{}, fmt.Errorf("%w: subagent names must be non-empty and at most 128 characters", ErrInvalidInput)
		}
		if _, duplicate := allowed[name]; duplicate {
			return Tool{}, fmt.Errorf("%w: duplicate allowed subagent %q", ErrInvalidInput, name)
		}
		if _, ok := runtime.Agent(name); !ok {
			return Tool{}, fmt.Errorf("%w: allowed subagent %q is not registered", ErrAgentNotFound, name)
		}
		allowed[name] = struct{}{}
		names = append(names, name)
	}
	encodedNames, err := json.Marshal(names)
	if err != nil {
		return Tool{}, err
	}
	schema := json.RawMessage(`{"type":"object","properties":{"agent":{"type":"string","enum":` + string(encodedNames) + `},"prompt":{"type":"string","minLength":1}},"required":["agent","prompt"],"additionalProperties":false}`)
	toolOptions := []ToolOption{}
	if config.requireApproval {
		toolOptions = append(toolOptions, WithApprovalRequired())
	}
	type input struct {
		Agent  string `json:"agent"`
		Prompt string `json:"prompt"`
	}
	return NewTool("delegate_to_agent", "Ask an approved specialist agent to handle a bounded subtask", schema,
		func(value input) error {
			if _, ok := allowed[value.Agent]; !ok || strings.TrimSpace(value.Prompt) == "" {
				return fmt.Errorf("%w: choose an allowlisted agent and provide a prompt", ErrInvalidInput)
			}
			return nil
		},
		func(ctx context.Context, value input) (string, error) {
			depth, _ := ctx.Value(subagentContextKey{}).(int)
			if depth >= config.maxDepth {
				return "", fmt.Errorf("%w: maximum subagent depth reached", ErrMaxSteps)
			}
			response, err := runtime.Prompt(context.WithValue(ctx, subagentContextKey{}, depth+1), value.Agent, value.Prompt, maxSteps)
			if err != nil {
				return "", err
			}
			if len(response.PendingApprovals) > 0 {
				return "", ErrSubagentNeedsApproval
			}
			return response.Content, nil
		}, toolOptions...,
	)
}
