package mcpconns

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxContentBytes caps the text of a prompt or resource read from a connector.
const maxContentBytes = 256 << 10

// maxListPages bounds how many pages one list call follows, so a server that
// keeps returning a cursor cannot hold a request until its timeout.
const maxListPages = 100

// collectPages follows nextCursor until the server stops returning one. A
// failed page, or a server still offering pages after maxListPages, fails the
// whole list.
func collectPages[T any](page func(cursor string) (items []T, next string, err error)) ([]T, error) {
	var items []T
	cursor := ""
	for range maxListPages {
		got, next, err := page(cursor)
		if err != nil {
			return nil, err
		}
		items = append(items, got...)
		if next == "" {
			return items, nil
		}
		cursor = next
	}
	return nil, fmt.Errorf("the server still returned a cursor after %d pages", maxListPages)
}

// Prompt is a prompt that a connector's server offers.
type Prompt struct {
	Name, Title, Description string
	Arguments                []PromptArg
}

// PromptArg is an argument of a Prompt.
type PromptArg struct {
	Name, Description string
	Required          bool
}

// Resource is a resource that a connector's server offers.
type Resource struct {
	URI, Name, Description, MIMEType string
}

// live returns the open session of an enabled connector of the user, checking
// what every use checks: MCP is allowed for the user, the connector is theirs
// and on, and a local command is allowed here.
func (s *Service) live(ctx context.Context, user, id string) (Connector, *session, error) {
	if err := s.permit(ctx, user); err != nil {
		return Connector{}, nil, err
	}
	c, err := s.owned(ctx, user, id)
	if err != nil {
		return Connector{}, nil, err
	}
	if !c.Enabled {
		return Connector{}, nil, fmt.Errorf("%w: the connector is switched off", ErrForbidden)
	}
	if c.Transport == TransportStdio {
		if err := s.stdioAllowed(ctx, user); err != nil {
			s.drop(c.ID)
			return Connector{}, nil, err
		}
	}
	se, err := s.session(ctx, c)
	if err != nil {
		return Connector{}, nil, err
	}
	return c, se, nil
}

// fail turns an error of the server into one that holds no secret.
func (s *Service) fail(ctx context.Context, c Connector, what string, err error) error {
	sec, _ := s.open(ctx, c)
	return fmt.Errorf("the connector %s could not %s: %s", c.Name, what, redact(err.Error(), c, sec))
}

// Prompts lists the prompts of the user's connector.
func (s *Service) Prompts(ctx context.Context, user, id string) ([]Prompt, error) {
	c, se, err := s.live(ctx, user, id)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	prompts, err := collectPages(func(cursor string) ([]*mcp.Prompt, string, error) {
		res, err := se.conn.cs.ListPrompts(cctx, &mcp.ListPromptsParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return res.Prompts, res.NextCursor, nil
	})
	if err != nil {
		return nil, s.fail(ctx, c, "list its prompts", err)
	}
	hidden := se.conn.secrets(se.hidden)
	out := make([]Prompt, 0, len(prompts))
	for _, p := range prompts {
		pr := Prompt{Name: p.Name, Title: scrub(p.Title, hidden), Description: scrub(p.Description, hidden)}
		for _, a := range p.Arguments {
			pr.Arguments = append(pr.Arguments, PromptArg{Name: a.Name, Description: scrub(a.Description, hidden), Required: a.Required})
		}
		out = append(out, pr)
	}
	return out, nil
}

// GetPrompt expands a prompt of the user's connector into text: its messages,
// one block per message, headed with the role.
func (s *Service) GetPrompt(ctx context.Context, user, id, name string, args map[string]string) (string, error) {
	c, se, err := s.live(ctx, user, id)
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	res, err := se.conn.cs.GetPrompt(cctx, &mcp.GetPromptParams{Name: name, Arguments: args})
	if err != nil {
		return "", s.fail(ctx, c, "expand the prompt", err)
	}
	var b strings.Builder
	for _, m := range res.Messages {
		if tc, ok := m.Content.(*mcp.TextContent); ok {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(tc.Text)
		}
	}
	// Scrubbed before the cut, which could leave the start of a value.
	return capText(scrub(b.String(), se.conn.secrets(se.hidden))), nil
}

// Resources lists the resources of the user's connector.
func (s *Service) Resources(ctx context.Context, user, id string) ([]Resource, error) {
	c, se, err := s.live(ctx, user, id)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	resources, err := collectPages(func(cursor string) ([]*mcp.Resource, string, error) {
		res, err := se.conn.cs.ListResources(cctx, &mcp.ListResourcesParams{Cursor: cursor})
		if err != nil {
			return nil, "", err
		}
		return res.Resources, res.NextCursor, nil
	})
	if err != nil {
		return nil, s.fail(ctx, c, "list its resources", err)
	}
	hidden := se.conn.secrets(se.hidden)
	out := make([]Resource, 0, len(resources))
	for _, r := range resources {
		out = append(out, Resource{URI: r.URI, Name: scrub(r.Name, hidden), Description: scrub(r.Description, hidden), MIMEType: r.MIMEType})
	}
	return out, nil
}

// ReadText reads a resource of the user's connector as text. Binary parts are
// left out.
func (s *Service) ReadText(ctx context.Context, user, id, uri string) (string, error) {
	c, se, err := s.live(ctx, user, id)
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, s.o.CallTimeout)
	defer cancel()
	res, err := se.conn.cs.ReadResource(cctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", s.fail(ctx, c, "read the resource", err)
	}
	var parts []string
	for _, ct := range res.Contents {
		if ct.Text != "" {
			parts = append(parts, ct.Text)
		}
	}
	return capText(scrub(strings.Join(parts, "\n"), se.conn.secrets(se.hidden))), nil
}

func capText(s string) string {
	if len(s) <= maxContentBytes {
		return s
	}
	return strings.ToValidUTF8(s[:maxContentBytes], "") + "\n[cut: the content is longer than 256 KiB]"
}
