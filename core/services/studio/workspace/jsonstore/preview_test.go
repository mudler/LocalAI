// SPDX-License-Identifier: MIT
package jsonstore

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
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

// Hold the preview at a cancellation check after it pins the snapshot.
// This barrier detects a read lock held through traversal, without sleeps.
type pausedPreview struct {
	context.Context
	checks          atomic.Int32
	entered, resume chan struct{}
}

func (p *pausedPreview) Err() error {
	// The first check is at entry; subsequent checks are in the node loop.
	if p.checks.Add(1) == 2 {
		close(p.entered)
		<-p.resume
	}
	return p.Context.Err()
}

func TestPreviewDoesNotHoldWriterDuringTraversal(t *testing.T) {
	ctx := context.Background()
	b, err := blob.NewFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New("", b, Options{Admin: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin, user := ws.Actor{Principal: "admin"}, ws.Actor{Principal: "user"}
	if _, err = s.Put(ctx, admin, "/home/data", strings.NewReader("abc"), ws.PutOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = s.Grant(ctx, admin, user.Principal, "/home", ws.ModeWrite); err != nil {
		t.Fatal(err)
	}
	if err = s.Delete(ctx, admin, "/home/data"); err != nil {
		t.Fatal(err)
	}
	p := &pausedPreview{Context: ctx, entered: make(chan struct{}), resume: make(chan struct{})}
	release := sync.OnceFunc(func() { close(p.resume) })
	defer release()
	type outcome struct {
		r   ws.PurgeResult
		err error
	}
	done := make(chan outcome, 1)
	go func() { r, err := s.PurgeAll(p, user, "/home", true); done <- outcome{r, err} }()
	select {
	case <-p.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("preview did not start")
	}
	writer := make(chan error, 1)
	go func() { writer <- s.Revoke(ctx, admin, user.Principal, "/home") }()
	select {
	case err := <-writer:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("preview blocked revoke")
	}
	release()
	old := <-done
	if old.err != nil || old.r.PurgeCount != (ws.PurgeCount{Files: 1, Bytes: 3}) {
		t.Fatal(old)
	}
	fresh, err := s.PurgeAll(ctx, user, "/home", true)
	if err != nil || len(fresh.ByRev) != 0 {
		t.Fatal(fresh, err)
	}
	actual, err := s.PurgeAll(ctx, admin, "/home", false)
	if err != nil || !reflect.DeepEqual(old.r, actual) {
		t.Fatal(actual, err)
	}
}
