// SPDX-License-Identifier: MIT
package openresponses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/core/config"
	mcpTools "github.com/mudler/LocalAI/core/http/endpoints/mcp"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/cloudproxy"
	"github.com/mudler/LocalAI/core/services/cloudproxy/modelauth"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/openai/openai-go/v3/packages/ssestream"
)

// The provider has no stored history. Expand local IDs only after checking
// each ancestor's owner. Persist just this turn, never the expanded request.
func cloudBody(input *schema.OpenResponsesRequest, chain []chainEntry, owner string) ([]byte, error) {
	items := make([]any, 0)
	add := func(raw any) error {
		switch v := raw.(type) {
		case string:
			items = append(items, map[string]any{"role": "user", "content": v})
		case []any:
			for _, entry := range v {
				if m, ok := entry.(map[string]any); ok && m["type"] == "item_reference" {
					id, _ := m["id"].(string)
					item, _, err := GetGlobalStore().FindItem(id, owner)
					if err != nil || item == nil {
						return errors.New("referenced item not found")
					}
					entry = item
				}
				items = append(items, entry)
			}
		case nil:
		default:
			return errors.New("expected a string or array of Responses input items")
		}
		return nil
	}
	for _, turn := range chain {
		if err := add(turn.request.Input); err != nil {
			return nil, err
		}
		for _, item := range turn.response.Output {
			items = append(items, item)
		}
	}
	if err := add(input.Input); err != nil {
		return nil, err
	}
	req := *input
	req.Input = items
	req.PreviousResponseID = ""
	req.Metadata = nil
	req.Background = nil
	return json.Marshal(req)
}

type cloudTurn struct {
	id, owner           string
	input               *schema.OpenResponsesRequest
	store               *ResponseStore
	persist, background bool
}

// Keep provider-specific fields on the wire. Only the envelope fields
// describing LocalAI's own model, storage and identifiers are local.
func (t cloudTurn) consume(r io.Reader, emit func(string, json.RawMessage, bool) error) error {
	decoder := ssestream.NewDecoder(&http.Response{Body: io.NopCloser(r)})
	for decoder.Next() {
		raw := decoder.Event().Data
		var envelope struct {
			Type     string         `json:"type"`
			Response map[string]any `json:"response"`
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.Type == "" || strings.ContainsAny(envelope.Type, "\r\n") {
			return errors.New("invalid OpenAI Responses event")
		}
		kind := envelope.Type
		terminal := kind == "response.completed" || kind == "response.incomplete" || kind == "response.failed"
		if kind == "error" && t.input.Stream && !t.background {
			return emit(kind, raw, true)
		}
		if kind == "error" || terminal && envelope.Response == nil {
			return errors.New("OpenAI response failed")
		}
		if resp := envelope.Response; resp != nil {
			resp["id"], resp["model"], resp["store"], resp["background"] = t.id, t.input.Model, t.persist, t.background
			if t.input.Metadata != nil {
				resp["metadata"] = t.input.Metadata
			}
			if t.input.PreviousResponseID != "" {
				resp["previous_response_id"] = t.input.PreviousResponseID
			}
			body, err := json.Marshal(resp)
			if err != nil {
				return err
			}
			if terminal && t.store != nil {
				var result schema.ORResponseResource
				if err := json.Unmarshal(body, &result); err != nil {
					return errors.New("invalid OpenAI response")
				}
				if t.background {
					if err := t.store.UpdateResponse(t.id, &result); err != nil {
						return err
					}
				} else {
					t.store.StoreOwned(t.id, t.input, &result, t.owner)
				}
			}
			if !t.input.Stream && terminal {
				return emit(kind, body, true)
			}
			var event map[string]json.RawMessage
			if err := json.Unmarshal(raw, &event); err != nil {
				return err
			}
			event["response"] = body
			raw, err = json.Marshal(event)
			if err != nil {
				return err
			}
		}
		if t.input.Stream {
			if err := emit(kind, raw, terminal); err != nil {
				return err
			}
		}
		if terminal {
			return nil
		}
	}
	return errors.New("OpenAI stream ended before completion")
}

func serveCloudResponses(c echo.Context, cfg *config.ModelConfig, input *schema.OpenResponsesRequest, ml *model.ModelLoader, app *config.ApplicationConfig, store *ResponseStore, id string, created int64, persist bool) error {
	if mcpTools.AddonToolsFromMetadata(input.Metadata) {
		return mcpTools.RejectAddonTools(c)
	}
	owner := ownerFromContext(c)
	chain, _, err := previousChain([]previousResponseStoreSource{{store: store}}, input.PreviousResponseID, owner)
	if err != nil {
		var missing *previousResponseNotFoundError
		if errors.As(err, &missing) {
			return sendOpenResponsesError(c, 404, "not_found", err.Error(), "previous_response_id")
		}
		return sendOpenResponsesError(c, 400, "invalid_request", err.Error(), "previous_response_id")
	}
	body, err := cloudBody(input, chain, owner)
	if err != nil {
		return sendOpenResponsesError(c, 400, "invalid_request", err.Error(), "input")
	}
	svc := cloudproxy.Authorization(c)
	turn := cloudTurn{id: id, owner: owner, input: input, persist: persist}
	if persist {
		turn.store = store
	}
	if input.Background != nil && *input.Background {
		if !persist {
			return sendOpenResponsesError(c, 400, "invalid_request", "background=true requires store=true", "background")
		}
		turn.background = true
		queued := buildORResponse(id, created, nil, schema.ORStatusQueued, input, []schema.ORItemField{}, nil, true)
		reply, err := json.Marshal(queued)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithCancel(context.WithoutCancel(c.Request().Context()))
		store.StoreBackgroundOwned(id, input, queued, cancel, input.Stream, owner)
		go func() {
			defer cancel()
			stop := context.AfterFunc(app.Context, cancel)
			defer stop()
			_ = store.UpdateStatus(id, schema.ORStatusInProgress, nil)
			err := cloudproxy.AuthorizedResponses(ctx, svc, cfg, body, ml, app, func(r io.Reader) error {
				return turn.consume(r, func(_ string, data json.RawMessage, _ bool) error {
					if !input.Stream {
						return nil
					}
					var event schema.ORStreamEvent
					if err := json.Unmarshal(data, &event); err != nil {
						return err
					}
					return store.AppendEvent(id, &event)
				})
			})
			if err != nil {
				now := time.Now().Unix()
				_ = store.UpdateStatus(id, schema.ORStatusFailed, &now)
			}
		}()
		return c.JSONBlob(http.StatusOK, reply)
	}
	err = cloudproxy.AuthorizedResponses(c.Request().Context(), svc, cfg, body, ml, app, func(r io.Reader) error {
		return turn.consume(r, func(kind string, data json.RawMessage, _ bool) error {
			if !input.Stream {
				return c.JSONBlob(http.StatusOK, data)
			}
			w := c.Response()
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data); err != nil {
				return err
			}
			w.Flush()
			return nil
		})
	})
	if errors.Is(err, modelauth.ErrConnect) {
		return cloudproxy.NeedsAuthorization(c, cfg.Name)
	}
	if err != nil && !c.Response().Committed {
		var he *echo.HTTPError
		if errors.As(err, &he) {
			return sendOpenResponsesError(c, he.Code, "model_error", fmt.Sprint(he.Message), "")
		}
		return sendOpenResponsesError(c, 502, "model_error", "OpenAI response interrupted", "")
	}
	return err
}
