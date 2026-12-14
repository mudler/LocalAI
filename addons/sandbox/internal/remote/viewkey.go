// SPDX-License-Identifier: MIT

package remote

import (
	"context"
	"errors"

	coresandbox "github.com/mudler/LocalAI/core/services/studio/sandbox"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
)

var _ coresandbox.ViewKeyer = (*Store)(nil)

// errNoViewKey is the answer of a host that gives no key.
var errNoViewKey = errors.New("remote: the host did not name the content of the view")

type keyed struct {
	Revision int64  `json:"revision"`
	ViewKey  string `json:"viewKey"`
}

// ViewKey asks the host to name the content that the call reaches through the
// mounts of v. A host older than contract.ViewKeyFeatureLevel refuses the
// argument, which is an error here: the sandbox then copies its files. Only
// the host computes a key, since only it knows what the access of the call
// resolves to.
func (s *Store) ViewKey(ctx context.Context, v workspace.View) (string, error) {
	op, err := operation(ctx)
	if err != nil {
		return "", err
	}
	var got keyed
	if err := s.do(ctx, op, "workspace.materialize", map[string]any{"mounts": mountsOf(v), "key": true}, &got); err != nil {
		return "", err
	}
	if got.ViewKey == "" {
		return "", errNoViewKey
	}
	return got.ViewKey, nil
}

// MaterializeKeyed is Materialize that also returns the key of what the host
// built.
func (s *Store) MaterializeKeyed(ctx context.Context, v workspace.View, dir string) (int64, string, error) {
	op, err := operation(ctx)
	if err != nil {
		return 0, "", err
	}
	rel, err := s.rel(dir)
	if err != nil {
		return 0, "", err
	}
	var got keyed
	if err := s.do(ctx, op, "workspace.materialize", map[string]any{"mounts": mountsOf(v), "dir": rel, "key": true}, &got); err != nil {
		return 0, "", err
	}
	if got.ViewKey == "" {
		return 0, "", errNoViewKey
	}
	return got.Revision, got.ViewKey, nil
}
