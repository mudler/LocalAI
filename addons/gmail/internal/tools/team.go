// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"errors"
	"net/mail"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/addons/gmail/internal/team"
	"github.com/mudler/LocalAI/pkg/addons/sdk/argutil"
)

func (r *Runtime) teams() (*team.Store, error) {
	r.teamOnce.Do(func() { r.teamStore, r.teamErr = team.Open(r.teamDir) })
	return r.teamStore, r.teamErr
}

func (c *call) checkMembers(account string, principals []string) error {
	if len(principals) > 50 {
		return bad("too many team members")
	}
	store, err := c.r.teams()
	if err != nil {
		return err
	}
	members, err := store.Members(c.ctx, account)
	if err != nil {
		return err
	}
	for i, principal := range principals {
		if !slices.Contains(members, principal) || slices.Contains(principals[:i], principal) {
			return bad("team member is unknown or repeated")
		}
	}
	return nil
}

// account identifies the Google account using the credential, never an agent
// argument. ResourceID cannot be used: ALL has the same ID on every binding.
func (c *call) account() (string, error) {
	var profile struct {
		Email string `json:"emailAddress"`
	}
	if err := c.r.API.GetJSON(c.ctx, c.token, "/gmail/v1/users/me/profile", nil, &profile); err != nil {
		return "", err
	}
	email := strings.ToLower(strings.TrimSpace(profile.Email))
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || a.Name != "" {
		return "", errors.New("Google returned an invalid account identity")
	}
	return email, nil
}

func (c *call) listTeam(raw map[string]json.RawMessage) (any, error) {
	var a struct {
		Label string `json:"label"`
	}
	if err := argutil.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := c.checkLabel(a.Label); err != nil {
		return nil, err
	}
	if !c.wholeMailbox() {
		return nil, bad("team members require the ALL connection scope")
	}
	account, err := c.account()
	if err != nil {
		return nil, err
	}
	store, err := c.r.teams()
	if err != nil {
		return nil, err
	}
	members, err := store.Members(c.ctx, account)
	if err != nil {
		return nil, err
	}
	return map[string]any{"principals": members}, nil
}
