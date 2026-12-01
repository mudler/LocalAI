// SPDX-License-Identifier: MIT
package team

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestAssignmentsPersistAndAreScoped(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"user-1", "user-2"} {
		if err := s.AddMember(ctx, "team-a", p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetAssignments(ctx, "team-a", "task", "id", []string{"user-2", "user-1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAssignments(ctx, "team-a", "task", "id", []string{"missing"}); !errors.Is(err, ErrUnknownMember) {
		t.Fatalf("unknown member: %v", err)
	}
	if err := s.SetAssignmentsIfCurrent(ctx, "team-a", "task", "id", []string{"user-1"}, []string{"user-1"}); !errors.Is(err, ErrStaleAssignments) {
		t.Fatalf("stale assignment: %v", err)
	}
	if err := s.RemoveMember(ctx, "team-a", "user-1"); err == nil {
		t.Fatal("removed a member with existing assignments")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.Assignments(ctx, "team-a", "task", "id")
	if err != nil || !reflect.DeepEqual(got, []string{"user-1", "user-2"}) {
		t.Fatalf("persisted assignments: %v %v", got, err)
	}
	for _, q := range [][3]string{{"team-b", "task", "id"}, {"team-a", "event", "id"}} {
		got, err := s.Assignments(ctx, q[0], q[1], q[2])
		if err != nil || len(got) != 0 {
			t.Fatalf("unexpected assignments: %v %v", got, err)
		}
	}
	if err := s.SetAssignments(ctx, "team-a", "task", "id", nil); err != nil {
		t.Fatal(err)
	}
	got, err = s.Assignments(ctx, "team-a", "task", "id")
	if err != nil || len(got) != 0 {
		t.Fatalf("cleared assignments: %v %v", got, err)
	}
}
