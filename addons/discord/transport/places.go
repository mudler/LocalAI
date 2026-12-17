// SPDX-License-Identifier: MIT
package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The permissions of Discord that decide whether the bot can post in a
// channel.
const (
	permAdministrator = 1 << 3
	permViewChannel   = 1 << 10
	permSendMessages  = 1 << 11
)

// The channel types of a server that the bot can write messages in.
const (
	typeGuildText         = 0
	typeGuildAnnouncement = 5
)

const (
	// guildPage is the most servers one call returns; maxGuilds bounds one
	// listing, and guildsAtOnce the calls that run together.
	guildPage    = 200
	maxGuilds    = 1000
	guildsAtOnce = 4
	// defaultPlacesBudget ends a listing before the host stops waiting (3 s),
	// so that the servers that were read still reach it.
	defaultPlacesBudget = 2 * time.Second
	// maxPlaceName is what the host shows of a name, in characters, and
	// maxServerName the part of it that the server may take.
	maxPlaceName  = 80
	maxServerName = 30
)

// cut shortens s to at most runes characters and size bytes.
func cut(s string, runes, size int) string {
	n := 0
	for i, r := range s {
		if n == runes || i+utf8.RuneLen(r) > size {
			return s[:i]
		}
		n++
	}
	return s
}

// inServer names a channel of one of several servers. The names are cut so
// that the server stays in what the host shows.
func inServer(channel, server string) string {
	server = cut(server, maxServerName, maxServerName*utf8.UTFMax)
	suffix := " (" + server + ")"
	return cut(channel, maxPlaceName-utf8.RuneCountInString(suffix), contract.MaxConnectorPlaceName-len(suffix)) + suffix
}

// guild is a server the bot is in. Permissions are those of the bot in the
// server, before the rules of a channel.
type guild struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Permissions string `json:"permissions"`
}

// overwrite is a rule of a channel for a role (Type 0) or a member (Type 1).
// The role with the ID of the server is @everyone.
type overwrite struct {
	ID    string `json:"id"`
	Type  int    `json:"type"`
	Allow string `json:"allow"`
	Deny  string `json:"deny"`
}

type guildChannel struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Type       int         `json:"type"`
	Overwrites []overwrite `json:"permission_overwrites"`
}

func bits(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// canPost applies the rules of a channel in the order Discord does:
// @everyone, then the roles of the bot together, then the bot itself.
func canPost(c guildChannel, guildID, botID string, roles []string, base uint64) bool {
	if base&permAdministrator != 0 {
		return true
	}
	var everyone, mine overwrite
	var allow, deny uint64
	for _, o := range c.Overwrites {
		switch {
		case o.ID == guildID:
			everyone = o
		case o.Type == 0 && slices.Contains(roles, o.ID):
			allow |= bits(o.Allow)
			deny |= bits(o.Deny)
		case o.Type == 1 && o.ID == botID:
			mine = o
		}
	}
	p := base&^bits(everyone.Deny) | bits(everyone.Allow)
	p = p&^deny | allow
	p = p&^bits(mine.Deny) | bits(mine.Allow)
	return p&permViewChannel != 0 && p&permSendMessages != 0
}

// hidden says that not everyone in the server sees the channel.
func hidden(c guildChannel, guildID string) bool {
	return slices.ContainsFunc(c.Overwrites, func(o overwrite) bool {
		return o.ID == guildID && bits(o.Deny)&permViewChannel != 0
	})
}

func (a *API) guilds(ctx context.Context, token string) ([]guild, bool, error) {
	var out []guild
	after := ""
	for len(out) < maxGuilds {
		q := url.Values{"limit": {strconv.Itoa(guildPage)}}
		if after != "" {
			q.Set("after", after)
		}
		var page []guild
		if err := a.do(ctx, token, http.MethodGet, "/users/@me/guilds?"+q.Encode(), nil, "", &page); err != nil {
			// A later page that fails leaves the servers already named.
			if len(out) > 0 {
				return out, true, nil
			}
			return nil, false, err
		}
		out = append(out, page...)
		if len(page) < guildPage {
			return out, false, nil
		}
		// An ID goes into the next address, so only an ID is taken.
		if after = page[len(page)-1].ID; !isSnowflake(after) {
			return nil, false, errors.New("discord: a server with no ID")
		}
	}
	return out, true, nil
}

// channelsOf lists the text channels of one server that the bot can post in.
func (a *API) channelsOf(ctx context.Context, token, botID string, g guild) ([]contract.ConnectorPlace, error) {
	if !isSnowflake(g.ID) || !isSnowflake(botID) {
		return nil, errors.New("discord: not a server or bot ID")
	}
	var member struct {
		Roles []string `json:"roles"`
	}
	if err := a.do(ctx, token, http.MethodGet, "/guilds/"+g.ID+"/members/"+botID, nil, "", &member); err != nil {
		return nil, err
	}
	var channels []guildChannel
	if err := a.do(ctx, token, http.MethodGet, "/guilds/"+g.ID+"/channels", nil, "", &channels); err != nil {
		return nil, err
	}
	var out []contract.ConnectorPlace
	for _, c := range channels {
		if (c.Type == typeGuildText || c.Type == typeGuildAnnouncement) && canPost(c, g.ID, botID, member.Roles, bits(g.Permissions)) {
			out = append(out, contract.ConnectorPlace{ID: c.ID, Name: c.Name, Private: hidden(c, g.ID)})
		}
	}
	return out, nil
}

// Places lists the text channels of the servers of the bot that it can post
// in. A server that cannot be read, or not in time, is left out and the
// answer says that there are more, unless no server can be read. With more
// than one server each name says which one it is.
func (p platform) Places(ctx context.Context, token string) ([]contract.ConnectorPlace, bool, error) {
	budget := p.r.API.PlacesBudget
	if budget <= 0 {
		budget = defaultPlacesBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	me, err := p.r.API.Me(ctx, token)
	if err != nil {
		return nil, false, err
	}
	guilds, more, err := p.r.API.guilds(ctx, token)
	if err != nil {
		return nil, false, err
	}
	found := make([][]contract.ConnectorPlace, len(guilds))
	errs := make([]error, len(guilds))
	slots := make(chan struct{}, guildsAtOnce)
	var wg sync.WaitGroup
	for i, g := range guilds {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			found[i], errs[i] = p.r.API.channelsOf(ctx, token, me.ID, g)
		})
	}
	wg.Wait()
	var out []contract.ConnectorPlace
	failed := 0
	for i, g := range guilds {
		if errs[i] != nil {
			failed++
			continue
		}
		for _, c := range found[i] {
			if len(guilds) > 1 {
				c.Name = inServer(c.Name, g.Name)
			}
			out = append(out, c)
		}
	}
	if failed > 0 && failed == len(guilds) {
		return nil, false, errors.Join(errs...)
	}
	return out, more || failed > 0, nil
}
