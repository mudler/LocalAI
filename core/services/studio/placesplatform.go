// SPDX-License-Identifier: MIT
package studio

import (
	"context"
	"regexp"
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
}

type cachedPlaces struct {
	platformList
	// token is the sealed token of the answer: a new one asks again.
	token string
	until time.Time
}

// platformPlaces asks the platforms of the bindings for the channels of their
// bots, by binding ID. It never fails: a connection that cannot answer in
// time, or at all, reports none.
func (c *Connectors) platformPlaces(ctx context.Context, bindings []connectors.Binding) map[string]platformList {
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
		if l, ok := c.cachedPlacesOf(b); ok {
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
			if ctx.Err() == nil {
				c.keepPlaces(b, l, ttl)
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
		return platformList{chats: boundedPlaces(resp.Places)}, placesTTL
	case resp.Error.Code == contract.ConnectorUnsupported:
		return platformList{}, placesTTL
	case resp.Error.Code == contract.ConnectorMissingScope:
		l := platformList{missingScope: true}
		if scopeName.MatchString(resp.Error.Scope) {
			l.scope = resp.Error.Scope
		}
		return l, placesRetry
	}
	c.log.Info("studio: the channels of a connection were not listed", "binding", b.ID, "kind", b.Kind, "code", resp.Error.Code)
	return platformList{}, placesRetry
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

func (c *Connectors) cachedPlacesOf(b connectors.Binding) (platformList, bool) {
	c.placesMu.Lock()
	defer c.placesMu.Unlock()
	e, ok := c.placesCache[b.ID]
	if !ok || e.token != string(b.Token) || !c.o.Clock().Before(e.until) {
		return platformList{}, false
	}
	return e.platformList, true
}

func (c *Connectors) keepPlaces(b connectors.Binding, l platformList, ttl time.Duration) {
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
	c.placesCache[b.ID] = cachedPlaces{platformList: l, token: string(b.Token), until: now.Add(ttl)}
}
