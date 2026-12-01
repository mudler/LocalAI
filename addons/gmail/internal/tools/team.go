// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/addons/sdk/argutil"
)

type teamMember struct {
	ID         int      `json:"id"`
	TelegramID string   `json:"telegramId"`
	Email      string   `json:"email"`
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases"`
}

var telegramID = regexp.MustCompile(`^-?[1-9][0-9]{0,19}$`)

func bareEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s && len(s) <= 254
}

func teamLine(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && len(s) <= 200 &&
		utf8.ValidString(s) && !strings.ContainsAny(s, "\r\n\t") && argutil.Plain(s)
}

func readTeam(dir, account string) ([]teamMember, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("team mapping needs an absolute add-on data directory")
	}
	f, err := os.Open(filepath.Join(dir, "team-members.json"))
	if err != nil {
		return nil, fmt.Errorf("open team mapping: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return nil, fmt.Errorf("read team mapping: %w", err)
	}
	if len(b) > 65536 || !utf8.Valid(b) {
		return nil, errors.New("team mapping is too large or invalid UTF-8")
	}
	var data struct {
		Accounts map[string][]teamMember `json:"accounts"`
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&data); err != nil {
		return nil, fmt.Errorf("invalid team mapping: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("team mapping must contain one JSON object")
	}
	members, ok := data.Accounts[account]
	if !ok || members == nil {
		return nil, errors.New("Google account is not configured in team mapping")
	}
	if len(members) > 50 {
		return nil, errors.New("team mapping exceeds 50 members")
	}
	ids := map[int]bool{}
	telegramIDs := map[string]bool{}
	names := map[string]bool{}
	for _, m := range members {
		if m.ID <= 0 || m.ID > 1000000 || ids[m.ID] || !teamLine(m.Name) || len(m.Aliases) > 20 {
			return nil, errors.New("invalid or duplicate team member")
		}
		ids[m.ID] = true
		if m.TelegramID != "" {
			if !telegramID.MatchString(m.TelegramID) || telegramIDs[m.TelegramID] {
				return nil, errors.New("invalid or duplicate Telegram ID")
			}
			telegramIDs[m.TelegramID] = true
		}
		if m.Email != "" && !bareEmail(m.Email) {
			return nil, errors.New("invalid team member email")
		}
		for _, name := range append([]string{m.Name}, m.Aliases...) {
			if !teamLine(name) || names[strings.ToLower(name)] {
				return nil, errors.New("invalid or duplicate team name or alias")
			}
			names[strings.ToLower(name)] = true
		}
	}
	return members, nil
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
	var profile struct {
		Email string `json:"emailAddress"`
	}
	if err := c.r.API.GetJSON(c.ctx, c.token, "/gmail/v1/users/me/profile", nil, &profile); err != nil {
		return nil, err
	}
	account := strings.ToLower(strings.TrimSpace(profile.Email))
	if !bareEmail(account) {
		return nil, errors.New("Google returned an invalid account identity")
	}
	members, err := readTeam(c.r.teamDir, account)
	if err != nil {
		return nil, err
	}
	return map[string]any{"members": members}, nil
}
