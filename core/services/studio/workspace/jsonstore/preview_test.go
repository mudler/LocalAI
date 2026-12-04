// SPDX-License-Identifier: MIT
package jsonstore

import (
	"context"
	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPreviewDuringWriter(t *testing.T) {
	ctx := context.Background()
	a := ws.Actor{Principal: "admin"}
	b, err := blob.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(t.TempDir(), b, Options{Admin: a.Principal})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"/folder/a", "/still-live"} {
		if _, err := s.Put(ctx, a, p, strings.NewReader("1234"), ws.PutOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.Delete(ctx, a, "/folder"); err != nil {
		t.Fatal(err)
	}
	tx, err := s.Begin(ctx, a, "uncommitted deletion")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := tx.Delete(ctx, "/still-live"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		r ws.PurgeResult
		e error
	}
	read := make(chan result, 1)
	go func() { r, e := s.PurgeAll(ctx, a, "/", true); read <- result{r, e} }()
	var before ws.PurgeResult
	select {
	case out := <-read:
		if out.e != nil {
			t.Fatal(out.e)
		}
		before = out.r
	case <-time.After(2 * time.Second):
		t.Fatal("preview blocked behind uncommitted writer")
	}
	if before.PurgeCount != (ws.PurgeCount{Dirs: 1, Files: 1, Bytes: 4}) {
		t.Fatal(before)
	}
	if _, err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var oldRev int64
	for rev := range before.ByRev {
		oldRev = rev
	}
	selected, err := s.Purge(ctx, a, "/", []int64{oldRev, oldRev}, true)
	if err != nil || !reflect.DeepEqual(before, selected) {
		t.Fatal(selected, err)
	}
	actual, err := s.Purge(ctx, a, "/", []int64{oldRev}, false)
	if err != nil || !reflect.DeepEqual(before, actual) {
		t.Fatal(actual, err)
	}
	remaining, err := s.PurgeAll(ctx, a, "/", true)
	if err != nil || remaining.PurgeCount != (ws.PurgeCount{Files: 1, Bytes: 4}) {
		t.Fatal(remaining, err)
	}
}
