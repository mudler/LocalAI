// SPDX-License-Identifier: MIT
package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/agents"
	"github.com/mudler/LocalAI/core/services/studio/pages"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The page_grant change: the owner of a page publishes one model or agent for
// it, so that the viewers of the page call it as the owner, within limits.
//
// The assistant may only propose it. The grant starts to work when the owner
// confirms the card, and only for the version of the page that the owner
// saw: the proposal keeps the page's node ID and hash as its base
// ("<id>:<hash>"), and a page that changed before the confirmation settles the
// proposal as stale. Undo takes the grant back by that node ID, so it holds
// for a page that was renamed after the confirmation. A grant that
// a page's own page.json declares is only a request; nothing else (the page,
// the model, an approval setting) can publish it. The owner's own screen
// reaches the same effect with PUT /api/chats/pages/{name}/grants/published,
// which accepts a person's browser session only.

// maxPageGrantBytes bounds the content of a page_grant proposal.
const maxPageGrantBytes = 2 << 10

// pageGrantContent is the content of the proposal.
type pageGrantContent struct {
	Kind   string             `json:"kind"`
	ID     string             `json:"id,omitempty"`
	Limits *pages.GrantLimits `json:"limits,omitempty"`
}

// parsePageGrant reads and checks the content of a page_grant proposal.
func parsePageGrant(content string) (pageGrantContent, error) {
	var c pageGrantContent
	dec := json.NewDecoder(bytes.NewReader([]byte(content)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() {
		return c, errors.New(`the content of a page_grant is JSON like {"kind":"model","id":"<model>","limits":{"rate_per_minute":20,"daily_tokens":50000}}`)
	}
	g, err := pages.Grant{Kind: c.Kind, ID: c.ID, Mode: pages.ModeAuthor, Limits: c.Limits}.Normalize()
	if err != nil {
		return c, errors.New(trimGrantErr(err))
	}
	if g.Kind == pages.GrantChat {
		return c, errors.New("only a model or an agent can be published for a page")
	}
	c.Kind, c.ID = g.Kind, g.ID
	if c.Limits != nil {
		// No limits: the publish takes the ones the page declares.
		c.Limits = g.Limits
	}
	return c, nil
}

// pageGrantBase is the base of a page_grant proposal: the page's node ID and
// its version.
func pageGrantBase(pageID int64, hash string) string {
	return strconv.FormatInt(pageID, 10) + ":" + hash
}

// parsePageGrantBase reads what pageGrantBase wrote.
func parsePageGrantBase(base string) (int64, string, error) {
	id, hash, ok := strings.Cut(base, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	if !ok || err != nil || n <= 0 || hash == "" {
		return 0, "", errors.New("the proposal does not name a version of the page")
	}
	return n, hash, nil
}

func trimGrantErr(err error) string {
	return err.Error()[len(pages.ErrBadGrant.Error())+2:]
}

// pageNameOf is the page name of a stored proposal: the last folder of its
// target.
func pageNameOf(p contract.ChangeProposal) string { return targetName(p) }

func (c *Changes) pageGrantKind() proposals.Kind {
	s := c.s
	grants := func() *pages.Grants { return s.pageGrants }
	return proposals.Kind{
		Name:      contract.ChangePageGrant,
		Grant:     contract.CapPagesWrite,
		Sensitive: true,
		MaxBytes:  maxPageGrantBytes,
		Path: func(a proposals.Aim) (string, error) {
			switch {
			case a.Scope != contract.ScopeUser:
				return "", fmt.Errorf("%w: a page grant belongs to a page of the user's home: use scope user", proposals.ErrBadTarget)
			case !pages.ValidName(a.Target):
				return "", fmt.Errorf("%w: the target of a page grant is the page name: lowercase letters, digits and dashes, at most 64", proposals.ErrBadTarget)
			}
			return pageFolderTop + "/" + a.Target, nil
		},
		Check: func(in proposals.CheckInput) error {
			_, err := parsePageGrant(in.Content)
			return err
		},
		Dest: &proposals.Destination{
			// The page must exist and declare the grant in author mode, and
			// the version of the page is what the confirmation binds to.
			Base: func(ctx context.Context, in proposals.ApplyInput) (string, error) {
				pg, err := parsePageGrant(in.Proposal.Content)
				if err != nil {
					return "", err
				}
				id, hash, err := grants().Base(ctx, in.Owner, pageNameOf(in.Proposal), pg.Kind, pg.ID)
				switch {
				case errors.Is(err, pages.ErrNotFound):
					return "", errors.New("there is no such page")
				case errors.Is(err, pages.ErrNotDeclared):
					return "", errors.New("the page does not declare this grant with mode author in its page.json: write that first, then propose the grant")
				case err != nil:
					return "", err
				}
				return pageGrantBase(id, hash), nil
			},
			Prepare: func(ctx context.Context, in proposals.ApplyInput) error {
				pg, err := parsePageGrant(in.Proposal.Content)
				if err != nil {
					return err
				}
				if pg.Kind != pages.GrantAgent {
					return nil
				}
				if s.d.Agents == nil {
					return errors.New("the agent cannot be read")
				}
				if _, err := s.chatAgent(ctx, in.Owner, pg.ID); err != nil {
					if errors.Is(err, agents.ErrNotFound) {
						return fmt.Errorf("there is no saved agent %q", pg.ID)
					}
					return fmt.Errorf("cannot read the agent: %v", err)
				}
				return nil
			},
			Apply: func(ctx context.Context, in proposals.ApplyInput) error {
				pg, err := parsePageGrant(in.Proposal.Content)
				if err != nil {
					return err
				}
				_, hash, err := parsePageGrantBase(in.Proposal.BaseHash)
				if err != nil {
					return err
				}
				_, err = grants().Publish(ctx, in.Owner, pageNameOf(in.Proposal), pg.Kind, pg.ID, pg.Limits, hash)
				if errors.Is(err, pages.ErrChanged) {
					return ErrTargetChanged
				}
				return err
			},
			Undo: func(ctx context.Context, in proposals.ApplyInput) error {
				pg, err := parsePageGrant(in.Proposal.Content)
				if err != nil {
					return err
				}
				pageID, _, err := parsePageGrantBase(in.Proposal.BaseHash)
				if err != nil {
					return err
				}
				return grants().RevokePage(ctx, in.Owner, pageID, pg.Kind, pg.ID)
			},
		},
	}
}
