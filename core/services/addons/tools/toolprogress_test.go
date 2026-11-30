// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/addons/apps"
	"github.com/mudler/LocalAI/core/services/addons/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/progress"
)

// A read provider with no execution capability. A long-running search can
// give up its progress indicator before returning the actual search result.
type searchProvider struct {
	*fake
	store          progress.Store
	reads          atomic.Int32
	clear, release chan struct{}
}

func (s *searchProvider) Dispatch(ctx context.Context, a contract.Actor, r contract.Request) (contract.Result, error) {
	env := contract.Envelope{Authority: contract.Authority{Actor: a}, Request: r}
	var args struct{ Tool, Query string }
	if err := json.Unmarshal(r.Arguments, &args); err != nil {
		return contract.Result{}, err
	}
	if args.Tool == contract.ToolProgressTool {
		s.reads.Add(1)
		return s.store.Read(env)
	}
	if args.Query == "index" {
		report, finish := s.store.Begin(env)
		defer finish()
		n := 40
		report(&contract.ToolProgress{Message: "Indexing documents", Percent: &n})
		select {
		case <-s.clear:
		case <-ctx.Done():
			return contract.Result{}, ctx.Err()
		}
		report(nil)
	}
	select {
	case <-s.release:
	case <-ctx.Done():
		return contract.Result{}, ctx.Err()
	}
	return contract.Result{Payload: json.RawMessage(`{"matches":[]}`)}, nil
}

func TestSearchProviderToolProgress(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		name := "opt-in"
		if !enabled {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("../../../../tests/addons/fixtures/contracts/search-progress.json")
			if err != nil {
				t.Fatal(err)
			}
			manifest, err := contract.ParseManifest(raw)
			if err != nil {
				t.Fatal(err)
			}
			app := apps.App{ID: manifest.ID, Generation: 1, Enabled: true, State: "running", Tools: manifest.Capabilities.Tools, ToolDefinitions: manifest.Capabilities.ToolDefinitions}
			if !enabled {
				// Same UI-only read and schema, but a legacy provider never opted in.
				app.ToolDefinitions[1].Progress = false
			}
			owner := &searchProvider{fake: &fake{list: apps.List{Apps: []apps.App{app}}}, clear: make(chan struct{}), release: make(chan struct{})}
			adapter := tools.NewToolAdapter(owner)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			done := make(chan error, 2)
			run := func(query string) chan *contract.ToolProgress {
				events := make(chan *contract.ToolProgress, 4)
				go func() {
					_, err := adapter.Execute(tools.WithToolProgress(ctx, func(p *contract.ToolProgress) { events <- p }), member, tools.ToolName("library", "search"), json.RawMessage(`{"query":"`+query+`"}`))
					done <- err
				}()
				return events
			}
			index, unrelated := run("index"), run("lookup")
			if enabled {
				select {
				case p := <-index:
					if p == nil || p.Message != "Indexing documents" || p.Percent == nil || *p.Percent != 40 {
						t.Fatal(p)
					}
				case <-ctx.Done():
					t.Fatal("no search progress")
				}
				close(owner.clear)
				select {
				case p := <-index:
					if p != nil {
						t.Fatal("not cleared")
					}
				case <-ctx.Done():
					t.Fatal("clear missing before search result")
				}
			} else {
				time.Sleep(1200 * time.Millisecond)
				close(owner.clear)
			}
			close(owner.release)
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if len(unrelated) != 0 || len(index) != 0 {
				t.Fatal("unexpected progress event")
			}
			if !enabled && owner.reads.Load() != 0 {
				t.Fatal("polled a legacy provider")
			}
		})
	}
}
