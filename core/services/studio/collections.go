package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

// CollectionHit is one passage a collection search found.
type CollectionHit struct {
	Content    string
	Similarity float32
	Metadata   map[string]string
}

// ErrNoCollection means the user has no collection of that name. Another user's
// collection is the same answer.
var ErrNoCollection = errors.New("studio: collection not found")

// Collections is the knowledge base the chats can search. Every call runs as
// the user and sees only the user's own collections.
type Collections interface {
	// Allowed reports whether the user may use collections at all.
	Allowed(ctx context.Context, user string) bool
	List(ctx context.Context, user string) ([]string, error)
	Search(ctx context.Context, user, collection, query string, limit int) ([]CollectionHit, error)
}

// The bounds of a search answer, so one search cannot fill the context.
const (
	collectionDefaultHits = 5
	collectionMaxHits     = 20
	collectionHitChars    = 2000
	collectionAnswerBytes = 16 * 1024
)

// namedOnlyTools are host tools a sub-agent gets only when its parent names
// them: asking for all of the parent's tools does not include them.
var namedOnlyTools = map[string]bool{"list_collections": true, "search_collection": true}

// collectionTools returns the two collection tools, or none when the server
// has no collections or the user may not use them.
//
// A chat with an agent gets them only when the agent names collections, and
// then they list and search those collections only. A chat can also be
// restricted to some collections (ChatRecord.Collections); the tools then see
// the intersection of the two lists. A collection outside the set is invisible
// to the list and answers like an unknown one. The second result names the
// granted collections the user does not have.
func (s *Service) collectionTools(ctx context.Context, a workspace.Actor, sc *scope, restrict []string) ([]session.Tool, []string) {
	c := s.d.Collections
	if c == nil || !c.Allowed(ctx, a.Principal) || (sc != nil && len(sc.collections) == 0) {
		return nil, nil
	}
	only := set(restrict)
	// visible says whether the chat may see a collection by name.
	visible := func(n string) bool {
		return (sc == nil || sc.collections[n]) && (len(only) == 0 || only[n])
	}
	var missing []string
	if sc != nil {
		mine, err := c.List(ctx, a.Principal)
		if err == nil {
			have := set(mine)
			for _, n := range sc.collNames {
				if !have[n] {
					missing = append(missing, "collection "+n)
				}
			}
		}
	}
	tools := []session.Tool{
		{
			Name: "list_collections",
			// It only names collections: an unattended run may list them,
			// but they are the person's own, so tool.call does not.
			ReadOnly:    true,
			Private:     true,
			Description: "List the names of your collections, the knowledge bases you can search.",
			Schema:      json.RawMessage(`{"type":"object","properties":{}}`),
			Run: func(ctx context.Context, _ json.RawMessage) (string, error) {
				names, err := c.List(ctx, a.Principal)
				if err != nil {
					return "", fmt.Errorf("could not list collections: %w", err)
				}
				names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !visible(n) })
				if names == nil {
					names = []string{}
				}
				b, _ := json.Marshal(map[string]any{"collections": names})
				return string(b), nil
			},
		},
		{
			Name:        "search_collection",
			Description: "Search your collections and get the passages that match best. Name a collection, or leave it out to search all of them at once.",
			Schema: json.RawMessage(`{"type":"object","properties":{` +
				`"collection":{"type":"string","description":"The collection's name, from list_collections. Leave it out to search every collection you can see."},` +
				`"query":{"type":"string","description":"What to look for."},` +
				`"limit":{"type":"integer","description":"How many passages, 1 to 20. Default 5."}},` +
				`"required":["query"]}`),
			Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
				var args struct {
					Collection string `json:"collection"`
					Query      string `json:"query"`
					Limit      int    `json:"limit"`
				}
				if err := json.Unmarshal(raw, &args); err != nil {
					return "", fmt.Errorf("bad arguments: %w", err)
				}
				if strings.TrimSpace(args.Query) == "" {
					return "", errors.New("query is required")
				}
				limit := args.Limit
				if limit <= 0 {
					limit = collectionDefaultHits
				}
				limit = min(limit, collectionMaxHits)
				if strings.TrimSpace(args.Collection) == "" {
					return searchAllCollections(ctx, c, a.Principal, visible, args.Query, limit)
				}
				if !visible(args.Collection) {
					return "", errors.New("collection not found")
				}
				hits, err := c.Search(ctx, a.Principal, args.Collection, args.Query, limit)
				if errors.Is(err, ErrNoCollection) {
					return "", errors.New("collection not found")
				}
				if err != nil {
					return "", fmt.Errorf("the search failed: %w", err)
				}
				return collectionAnswer(hits, limit), nil
			},
		},
	}
	return tools, missing
}

// searchAllCollectionsParallel bounds how many collections are searched at
// once: each search costs one embedding call.
const searchAllCollectionsParallel = 4

// searchAllCollections searches every collection the chat can see and merges
// the hits. Each hit names its collection in the metadata key "collection", so
// the model can cite it and search it again. A collection that fails is left
// out; the search fails only when all do.
//
// Hits are ordered by their rank inside their own collection first and by
// similarity second. Collections can use different embedding models, and
// their raw scores are not comparable, so a score never moves a hit ahead of
// a better-ranked hit of another collection. The best hit of every collection
// comes before the second hit of any.
func searchAllCollections(ctx context.Context, c Collections, user string, visible func(string) bool, query string, limit int) (string, error) {
	names, err := c.List(ctx, user)
	if err != nil {
		return "", fmt.Errorf("could not list collections: %w", err)
	}
	var searchable []string
	for _, n := range names {
		if visible(n) {
			searchable = append(searchable, n)
		}
	}
	type outcome struct {
		hits []CollectionHit
		err  error
	}
	results := make([]outcome, len(searchable))
	var wg sync.WaitGroup
	sem := make(chan struct{}, searchAllCollectionsParallel)
	for i, n := range searchable {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i].hits, results[i].err = c.Search(ctx, user, n, query, limit)
		}()
	}
	wg.Wait()

	type ranked struct {
		hit  CollectionHit
		rank int
	}
	var hits []ranked
	failed := 0
	var lastErr error
	for i, r := range results {
		if r.err != nil {
			failed++
			lastErr = r.err
			continue
		}
		for rank, h := range r.hits {
			meta := make(map[string]string, len(h.Metadata)+1)
			for k, v := range h.Metadata {
				meta[k] = v
			}
			meta["collection"] = searchable[i]
			h.Metadata = meta
			hits = append(hits, ranked{h, rank})
		}
	}
	if len(searchable) > 0 && failed == len(searchable) {
		return "", fmt.Errorf("the search failed: %w", lastErr)
	}
	slices.SortStableFunc(hits, func(x, y ranked) int {
		switch {
		case x.rank != y.rank:
			return x.rank - y.rank
		case x.hit.Similarity > y.hit.Similarity:
			return -1
		case x.hit.Similarity < y.hit.Similarity:
			return 1
		}
		return 0
	})
	out := make([]CollectionHit, len(hits))
	for i, h := range hits {
		out[i] = h.hit
	}
	return collectionAnswer(out, limit), nil
}

// collectionAnswer renders hits as JSON within the bounds above.
func collectionAnswer(hits []CollectionHit, limit int) string {
	type hit struct {
		Content    string            `json:"content"`
		Similarity float32           `json:"similarity,omitempty"`
		Metadata   map[string]string `json:"metadata,omitempty"`
	}
	out := make([]hit, 0, min(len(hits), limit))
	size := 0
	for _, h := range hits {
		if len(out) >= limit {
			break
		}
		content := h.Content
		if len(content) > collectionHitChars {
			content = content[:collectionHitChars] + "…"
		}
		if size+len(content) > collectionAnswerBytes && len(out) > 0 {
			break
		}
		size += len(content)
		out = append(out, hit{Content: content, Similarity: h.Similarity, Metadata: h.Metadata})
	}
	b, _ := json.Marshal(map[string]any{"results": out})
	return string(b)
}

// collectionRefused is the refusal for a knowledge write to a collection that
// the chat is restricted away from, in the words of an unknown collection. A
// chat with no record has no restriction. Any other failure to read the chat
// refuses too, so a limit never opens because of a read error.
func (s *Service) collectionRefused(ctx context.Context, user, chatID, name string) error {
	rec, err := s.getChatEffective(ctx, user, chatID)
	if errors.Is(err, session.ErrNotFound) {
		return nil
	}
	if err != nil || (len(rec.Collections) > 0 && !slices.Contains(rec.Collections, name)) {
		return fmt.Errorf("there is no collection %q", name)
	}
	return nil
}
