// SPDX-License-Identifier: MIT
package nodes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mudler/xlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type operatorInputKey struct{}

// WithOperatorInput marks path as a request input that the operator chose, for
// example a reference clip named in a model configuration. The staging client
// sends that one file whatever its location. Never mark a value of a request.
func WithOperatorInput(ctx context.Context, path string) context.Context {
	return context.WithValue(ctx, operatorInputKey{}, path)
}

// resolveInput returns the real path of a request input. An input outside the
// input roots is refused as an invalid argument, so that a value which reached
// a media field unchecked cannot make this process send any of its files to a
// worker. Links are followed first: the location of the target counts.
func (f *FileStagingClient) resolveInput(ctx context.Context, localPath string) (string, error) {
	if operator, ok := ctx.Value(operatorInputKey{}).(string); ok && operator == localPath {
		return localPath, nil
	}
	resolved, err := realPath(localPath)
	if err != nil {
		// Without the path: it can be inline data that only looks like one.
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return "", fmt.Errorf("resolving input file: %w", err)
	}
	for _, root := range append([]string{os.TempDir()}, f.inputRoots...) {
		if root == "" {
			continue
		}
		realRoot, err := realPath(root)
		if err != nil {
			xlog.Warn("Cannot resolve a directory of request inputs", "directory", root, "error", err)
			continue
		}
		if rel, err := filepath.Rel(realRoot, resolved); err == nil && rel != "." && filepath.IsLocal(rel) {
			return resolved, nil
		}
	}
	xlog.Warn("Refused to stage a request input outside the input directories", "node", f.nodeID, "path", localPath)
	return "", status.Error(codes.InvalidArgument, "the input file is outside the directories of request inputs")
}

// realPath is the absolute path with every link resolved. The part that does
// not exist is kept as it is: opening it reports the missing file.
func realPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	parent := filepath.Dir(abs)
	if !errors.Is(err, fs.ErrNotExist) || parent == abs {
		return "", err
	}
	// A link to a missing target is not a missing file.
	if _, lerr := os.Lstat(abs); lerr == nil {
		return "", err
	}
	parent, err = realPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}
