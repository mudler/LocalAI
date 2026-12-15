// SPDX-License-Identifier: MIT

//go:build !darwin

package sharedbase

import "errors"

// cloneTree has clonefile only on macOS. A Linux backend layers instead.
func cloneTree(_, _ string) error { return errors.ErrUnsupported }
