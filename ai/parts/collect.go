package parts

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"lemmego.org/ai/safetext"
)

var (
	// ErrNoCollector means Append was called outside a run: nothing is
	// collecting this reply's parts.
	ErrNoCollector = errors.New("parts: no reply is being collected in this context; append from a tool during ai.Client.Run, Stream or Resume")
	// ErrTooMany means a reply already holds MaxParts parts.
	ErrTooMany = fmt.Errorf("%w: a reply holds at most %d parts", ErrInvalid, MaxParts)
	// ErrHost means a URL names a host the context's Policy does not allow.
	ErrHost = fmt.Errorf("%w: the URL's host is not allowed; resolve URLs from your own records and allow their hosts with parts.WithPolicy", ErrInvalid)
)

// Policy is what an application allows a reply to link to. It covers the
// links in a text part, a link card's URL and an image's src alike.
type Policy struct {
	// AllowHost reports whether a URL may name host. Nil allows none: a text
	// part keeps no links, and a link card or an absolute image src is
	// refused. Build one with safetext.Hosts, or use AnyHost.
	AllowHost func(host string) bool
}

// AnyHost allows every host. It suits an application whose parts only ever
// carry URLs it built itself; the default, allowing none, suits one that is
// not sure.
func AnyHost(string) bool { return true }

// LinkPolicy is the policy as a safetext link policy, for a text part.
func (p Policy) LinkPolicy() safetext.LinkPolicy {
	if p.AllowHost == nil {
		return safetext.LinkPolicy{AllowHost: func(string) bool { return false }}
	}
	return safetext.LinkPolicy{AllowHost: p.AllowHost}
}

// Check validates p and, for a link card or an image, its URL against the
// policy's hosts.
func (p Policy) Check(part Part) error {
	if part == nil {
		return invalid("a part is required")
	}
	if err := part.Validate(); err != nil {
		return err
	}
	var host string
	var err error
	switch v := part.(type) {
	case LinkCard:
		host, err = checkURL("url", v.clean().URL, false)
	case Image:
		if v.clean().Src == "" {
			return nil
		}
		host, err = checkURL("src", v.clean().Src, true)
		if host == "" {
			return err
		}
	default:
		return nil
	}
	if err != nil {
		return err
	}
	if p.AllowHost == nil || !p.AllowHost(strings.ToLower(host)) {
		return fmt.Errorf("%w (%s)", ErrHost, host)
	}
	return nil
}

type policyKey struct{}
type collectorKey struct{}

// WithPolicy sets the Policy for runs started with the returned context.
func WithPolicy(ctx context.Context, policy Policy) context.Context {
	return context.WithValue(ctx, policyKey{}, policy)
}

// PolicyFrom is the context's Policy, or the zero Policy, which allows no host.
func PolicyFrom(ctx context.Context) Policy {
	if ctx == nil {
		return Policy{}
	}
	policy, _ := ctx.Value(policyKey{}).(Policy)
	return policy
}

// Collector gathers the parts tools append during one run, in the order
// they were appended. It is safe for concurrent use.
type Collector struct {
	mu     sync.Mutex
	policy Policy
	parts  List
}

// NewCollector collects parts under policy.
func NewCollector(policy Policy) *Collector { return &Collector{policy: policy} }

// Append adds parts, all or none: each must validate and pass the policy,
// and the reply may not grow past MaxParts less the text part it leads with.
func (c *Collector) Append(parts ...Part) error {
	for _, part := range parts {
		if err := c.policy.Check(part); err != nil {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.parts)+len(parts) > MaxParts-1 {
		return ErrTooMany
	}
	for _, part := range parts {
		c.parts = append(c.parts, cleanPart(part))
	}
	return nil
}

// Parts is a copy of what was appended.
func (c *Collector) Parts() List {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(List(nil), c.parts...)
}

// Policy is the policy the collector checks against.
func (c *Collector) Policy() Policy { return c.policy }

// WithCollector is ctx carrying c, for a run's tools.
func WithCollector(ctx context.Context, c *Collector) context.Context {
	return context.WithValue(ctx, collectorKey{}, c)
}

// CollectorFrom is the collector of the run ctx belongs to.
func CollectorFrom(ctx context.Context) (*Collector, bool) {
	if ctx == nil {
		return nil, false
	}
	c, ok := ctx.Value(collectorKey{}).(*Collector)
	return c, ok && c != nil
}

// Append adds parts to the reply of the run ctx belongs to; a tool calls it
// with the context it was given. ErrNoCollector means there is no run.
func Append(ctx context.Context, parts ...Part) error {
	c, ok := CollectorFrom(ctx)
	if !ok {
		return ErrNoCollector
	}
	return c.Append(parts...)
}

// Reply is a run's parts: a text part for the model's answer when it said
// anything, rendered under policy, then what tools appended.
func Reply(answer string, policy Policy, appended List) List {
	var reply List
	if text := NewText(answer); strings.TrimSpace(text.Text) != "" {
		reply = append(reply, text.Render(policy.LinkPolicy()))
	}
	return append(reply, appended...)
}

// PlainText is the reply as text, for a surface that shows no parts — an
// inbox preview, an email transcript, a search index: the text as plain
// text, a form as its purpose, choices as their labels, a link card as its
// title and URL, an image as its alt text and a diagram as its source.
func PlainText(list List) string {
	var blocks []string
	for _, part := range list {
		switch v := part.(type) {
		case Text:
			nodes := v.Nodes
			if nodes == nil {
				nodes = safetext.Parse(v.Text, safetext.LinkPolicy{AllowHost: func(string) bool { return false }})
			}
			blocks = append(blocks, safetext.PlainText(nodes))
		case Form:
			v = v.clean()
			labels := make([]string, len(v.Fields))
			for i, field := range v.Fields {
				labels[i] = field.Label
			}
			blocks = append(blocks, "["+v.Purpose+": "+strings.Join(labels, ", ")+"]")
		case Choices:
			blocks = append(blocks, strings.Join(v.clean().Options, " | "))
		case LinkCard:
			v = v.clean()
			blocks = append(blocks, v.Title+" ("+v.URL+")")
		case Image:
			if alt := v.clean().Alt; alt != "" {
				blocks = append(blocks, "["+alt+"]")
			}
		case Diagram:
			blocks = append(blocks, v.clean().Source)
		}
	}
	return strings.Join(blocks, "\n\n")
}
