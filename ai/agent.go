package ai

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrAgentNotFound   = errors.New("ai: agent not found")
	ErrAgentRegistered = errors.New("ai: agent is already registered")
)

// Agent is a code-defined assistant. Optional interfaces add capabilities only
// where needed, so a simple agent does not need to implement tools or output
// configuration.
type Agent interface {
	Name() string
	Instructions(context.Context) (string, error)
}

// AgentModel selects the model for one invocation. Requiring explicit model
// selection avoids silently changing cost or behavior when provider defaults
// change.
type AgentModel interface {
	Model(context.Context) (string, error)
}

// AgentProvider optionally selects a registered provider for an invocation.
type AgentProvider interface {
	Provider(context.Context) (string, error)
}

// AgentTools provides tools for one invocation. Tools should be derived from
// authenticated request context and must enforce authorization themselves.
type AgentTools interface {
	Tools(context.Context) ([]Tool, error)
}

// AgentOutput supplies an optional structured response schema.
type AgentOutput interface {
	Output() *OutputSchema
}

// Skill is a reusable block of domain instructions that an agent can attach
// to a prompt when relevant to the current application workflow.
type Skill struct {
	Name         string
	Description  string
	Instructions string
}

// AgentSkills optionally supplies request-scoped skills. Applications should
// choose skills from trusted state and keep them within a prompt-size budget.
type AgentSkills interface {
	Skills(context.Context) ([]Skill, error)
}

// Runtime registers stable agent definitions and executes them with a Client.
// Register agents during application startup; their methods may still resolve
// request-specific state from each call's context.
type Runtime struct {
	client *Client
	mu     sync.RWMutex
	agents map[string]Agent
}

// NewRuntime creates a runtime for the configured AI client.
func NewRuntime(client *Client) (*Runtime, error) {
	if client == nil {
		return nil, ErrNoProvider
	}
	return &Runtime{client: client, agents: make(map[string]Agent)}, nil
}

// Register adds an agent under its stable name. Names are trimmed before
// storage; duplicate names are rejected instead of silently replacing agents.
func (r *Runtime) Register(agent Agent) error {
	if r == nil || agent == nil {
		return fmt.Errorf("%w: agent is required", ErrInvalidInput)
	}
	name := strings.TrimSpace(agent.Name())
	if name == "" {
		return fmt.Errorf("%w: agent name is required", ErrInvalidInput)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.agents[name]; exists {
		return fmt.Errorf("%w: %q", ErrAgentRegistered, name)
	}
	r.agents[name] = agent
	return nil
}

// Agent returns a registered agent by its stable name.
func (r *Runtime) Agent(name string) (Agent, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	agent, ok := r.agents[strings.TrimSpace(name)]
	return agent, ok
}

// Prompt invokes a registered agent. Tools are executed only when the agent
// explicitly supplies them; otherwise provider tool calls are returned to the
// caller through the normal Generate response.
func (r *Runtime) Prompt(ctx context.Context, name, prompt string, maxSteps int) (Response, error) {
	_, request, err := r.request(ctx, name, prompt)
	if err != nil {
		return Response{}, err
	}
	return r.execute(ctx, request, maxSteps, nil)
}

// Stream invokes an agent and streams text deltas as they are received. When
// tools are configured, the same bounded tool loop used by Client.Stream is
// applied.
func (r *Runtime) Stream(ctx context.Context, name, prompt string, maxSteps int, onText func(string) error) (Response, error) {
	if onText == nil {
		return Response{}, fmt.Errorf("%w: stream callback is required", ErrInvalidInput)
	}
	_, request, err := r.request(ctx, name, prompt)
	if err != nil {
		return Response{}, err
	}
	return r.execute(ctx, request, maxSteps, onText)
}

func (r *Runtime) request(ctx context.Context, name, prompt string) (Agent, Request, error) {
	if ctx == nil || strings.TrimSpace(prompt) == "" {
		return nil, Request{}, fmt.Errorf("%w: context and prompt are required", ErrInvalidInput)
	}
	agent, request, err := r.agentRequest(ctx, name)
	if err != nil {
		return nil, Request{}, err
	}
	request.Messages = []Message{{Role: RoleUser, Content: prompt}}
	return agent, request, nil
}

func (r *Runtime) agentRequest(ctx context.Context, name string) (Agent, Request, error) {
	if r == nil || r.client == nil {
		return nil, Request{}, ErrNoProvider
	}
	if ctx == nil {
		return nil, Request{}, fmt.Errorf("%w: context is required", ErrInvalidInput)
	}
	agent, ok := r.Agent(name)
	if !ok {
		return nil, Request{}, fmt.Errorf("%w: %q", ErrAgentNotFound, name)
	}
	modelSelector, ok := agent.(AgentModel)
	if !ok {
		return nil, Request{}, fmt.Errorf("%w: agent %q must implement AgentModel", ErrInvalidInput, name)
	}
	instructions, err := agent.Instructions(ctx)
	if err != nil {
		return nil, Request{}, err
	}
	if skills, ok := agent.(AgentSkills); ok {
		provided, err := skills.Skills(ctx)
		if err != nil {
			return nil, Request{}, err
		}
		instructions, err = appendSkills(instructions, provided)
		if err != nil {
			return nil, Request{}, err
		}
	}
	model, err := modelSelector.Model(ctx)
	if err != nil {
		return nil, Request{}, err
	}
	request := Request{
		Instructions: instructions,
		Model:        model,
	}
	if selector, ok := agent.(AgentProvider); ok {
		request.Provider, err = selector.Provider(ctx)
		if err != nil {
			return nil, Request{}, err
		}
	}
	if toolSource, ok := agent.(AgentTools); ok {
		request.Tools, err = toolSource.Tools(ctx)
		if err != nil {
			return nil, Request{}, err
		}
	}
	if output, ok := agent.(AgentOutput); ok {
		request.Output = output.Output()
	}
	return agent, request, nil
}

func appendSkills(instructions string, skills []Skill) (string, error) {
	if len(skills) == 0 {
		return instructions, nil
	}
	var builder strings.Builder
	builder.WriteString(strings.TrimSpace(instructions))
	seen := make(map[string]struct{}, len(skills))
	for _, skill := range skills {
		name := strings.TrimSpace(skill.Name)
		body := strings.TrimSpace(skill.Instructions)
		if name == "" || body == "" {
			return "", fmt.Errorf("%w: every agent skill needs a name and instructions", ErrInvalidInput)
		}
		if _, duplicate := seen[name]; duplicate {
			return "", fmt.Errorf("%w: duplicate agent skill %q", ErrInvalidInput, name)
		}
		seen[name] = struct{}{}
		if builder.Len()+len(name)+len(skill.Description)+len(body)+64 > 65536 {
			return "", fmt.Errorf("%w: agent skills exceed the 64 KiB instruction limit", ErrInvalidInput)
		}
		builder.WriteString("\n\n## Skill: ")
		builder.WriteString(name)
		if description := strings.TrimSpace(skill.Description); description != "" {
			builder.WriteString("\n")
			builder.WriteString(description)
		}
		builder.WriteString("\n")
		builder.WriteString(body)
	}
	return strings.TrimSpace(builder.String()), nil
}
