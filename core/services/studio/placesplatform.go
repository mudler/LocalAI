// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

const (
	defaultPlacesTimeout = 3 * time.Second
	// placesAtOnce bounds the connections that are asked together.
	placesAtOnce = 8
	// placesTTL is how long an answer is used again, placesRetry how long a
	// failure is, so that a platform that is down does not slow every open.
	placesTTL   = time.Minute
	placesRetry = 15 * time.Second
	// placesFresh is the youngest answer that a refresh asks for again, so
	// that repeated refreshes do not reach the platform.
	placesFresh = 5 * time.Second
	// maxPlacesCached bounds the connections whose answer is kept.
	maxPlacesCached = 512
)

// scopeName is what a permission of a platform may look like to be shown.
var scopeName = regexp.MustCompile(`^[A-Za-z0-9:._, -]{1,128}$`)

// platformList is what one connection's platform reports.
type platformList struct {
	chats        []contract.ConnectorPlace
	missingScope bool
	scope        string
	// partial says that the platform has more channels.
	partial bool
}

type cachedPlaces struct {
	platformList
	// key names the credential of the answer (see placesKey).
	key   string
	at    time.Time
	until time.Time
}

// platformPlaces asks the platforms of the bindings for the channels of their
// bots, by binding ID. It never fails: a connection that cannot answer in
// time, or at all, reports none.
func (c *Connectors) platformPlaces(ctx context.Context, bindings []connectors.Binding, refresh bool) map[string]platformList {
	out := make([]platformList, len(bindings))
	slots := make(chan struct{}, placesAtOnce)
	timeout := c.o.PlacesTimeout
	if timeout <= 0 {
		timeout = defaultPlacesTimeout
	}
	// One deadline for all: the wait does not grow with the connections.
	bounded, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var wg sync.WaitGroup
	for i, b := range bindings {
		key, keyed := c.placesKey(ctx, b)
		if l, ok := c.cachedPlacesOf(b.ID, key, refresh); keyed && ok {
			out[i] = l
			continue
		}
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
			case <-bounded.Done():
				return
			}
			defer func() { <-slots }()
			l, ttl := c.askPlaces(bounded, b)
			out[i] = l
			// A caller that went away says nothing of the platform.
			if keyed && ctx.Err() == nil {
				c.keepPlaces(b.ID, key, l, ttl)
			}
		})
	}
	wg.Wait()
	byID := make(map[string]platformList, len(bindings))
	for i, b := range bindings {
		byID[b.ID] = out[i]
	}
	return byID
}

// askPlaces asks one platform, and says how long the answer holds.
func (c *Connectors) askPlaces(ctx context.Context, b connectors.Binding) (platformList, time.Duration) {
	acc, err := c.accessTokenFor(ctx, b)
	if err != nil {
		c.log.Debug("studio: the channels of a connection were not listed", "binding", b.ID, "kind", b.Kind, "error", err)
		return platformList{}, placesRetry
	}
	resp, err := c.o.Transport.Call(ctx, BindingConnectorScope(b), contract.ConnectorRequest{Op: contract.ConnectorOpPlaces, Kind: b.Kind, Token: acc.secret})
	switch {
	case err != nil:
		// An add-on from before the op refuses it.
		c.log.Debug("studio: the channels of a connection were not listed", "binding", b.ID, "kind", b.Kind, "error", err)
		return platformList{}, placesRetry
	case resp.Error == nil:
		l := listOf(resp)
		if l.partial {
			return l, placesRetry
		}
		return l, placesTTL
	case resp.Error.Code == contract.ConnectorUnsupported:
		return platformList{}, placesTTL
	case resp.Error.Code == contract.ConnectorMissingScope:
		l := listOf(resp)
		l.missingScope = true
		if scopeName.MatchString(resp.Error.Scope) {
			l.scope = resp.Error.Scope
		}
		return l, placesRetry
	}
	c.log.Info("studio: the channels of a connection were not listed", "binding", b.ID, "kind", b.Kind, "code", resp.Error.Code)
	return platformList{}, placesRetry
}

// listOf is the list of an answer, partial when the add-on or the bound of the
// contract left channels out.
func listOf(resp contract.ConnectorResponse) platformList {
	return platformList{chats: boundedPlaces(resp.Places), partial: resp.Truncated || len(resp.Places) > contract.MaxConnectorPlaces}
}

// placesKey names the credential that b lists with: a new token, or a new
// grant of an OAuth binding, asks again. It is false when that cannot be told.
func (c *Connectors) placesKey(ctx context.Context, b connectors.Binding) (string, bool) {
	if !b.UsesOAuth() {
		return string(b.Token), true
	}
	g, err := c.o.Store.GetGrant(ctx, b.ID)
	if err != nil {
		return "", false
	}
	return "grant " + strconv.FormatInt(g.Version, 10), true
}

// boundedPlaces holds an add-on to the bounds of the contract.
func boundedPlaces(in []contract.ConnectorPlace) []contract.ConnectorPlace {
	var out []contract.ConnectorPlace
	for _, p := range in {
		if len(out) == contract.MaxConnectorPlaces {
			break
		}
		if p.ID != "" && len(p.ID) <= contract.MaxConnectorPlaceID {
			p.Name = chatName(p.Name, false)
			out = append(out, p)
		}
	}
	return out
}

func (c *Connectors) cachedPlacesOf(binding, key string, refresh bool) (platformList, bool) {
	c.placesMu.Lock()
	defer c.placesMu.Unlock()
	e, ok := c.placesCache[binding]
	if !ok || e.key != key || !c.o.Clock().Before(e.until) || (refresh && c.o.Clock().Sub(e.at) >= placesFresh) {
		return platformList{}, false
	}
	return e.platformList, true
}

func (c *Connectors) keepPlaces(binding, key string, l platformList, ttl time.Duration) {
	c.placesMu.Lock()
	defer c.placesMu.Unlock()
	if c.placesCache == nil {
		c.placesCache = map[string]cachedPlaces{}
	}
	now := c.o.Clock()
	if len(c.placesCache) >= maxPlacesCached {
		for id, e := range c.placesCache {
			if !now.Before(e.until) {
				delete(c.placesCache, id)
			}
		}
		if len(c.placesCache) >= maxPlacesCached {
			clear(c.placesCache)
		}
	}
	c.placesCache[binding] = cachedPlaces{platformList: l, key: key, at: now, until: now.Add(ttl)}
}
