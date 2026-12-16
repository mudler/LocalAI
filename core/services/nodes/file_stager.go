package nodes

import (
	"context"
	"fmt"
	"path"
	"strings"
)

// FileStager abstracts file transfer between frontend and backend nodes
// in distributed mode. Two implementations exist:
//
//  1. S3FileStager (primary): Both sides have FileManager with same S3.
//     Frontend uploads to S3, sends the file verb to the backend (a NATS
//     request-reply, or an HTTP request to its control plane on the tunnel)
//     to download locally.
//
//  2. HTTPFileStager (fallback): Frontend pushes/pulls files directly over
//     HTTP to a small file transfer server on the backend node (no S3 needed).
//
// S3FileStager returns ErrNoRoute when no route to the node exists;
// HTTPFileStager reports connection failures as ordinary errors. See ErrNoRoute
// for what a caller may do with it.
type FileStager interface {
	// EnsureRemote ensures a local file is available on the remote node.
	// Returns the remote-local path.
	EnsureRemote(ctx context.Context, nodeID, localPath, key string) (string, error)

	// FetchRemote retrieves a file from the remote node to a local path.
	FetchRemote(ctx context.Context, nodeID, remotePath, localDst string) error

	// FetchRemoteByKey retrieves a file from the remote node using an explicit
	// storage key (e.g. "data/quantization/...") instead of deriving it from the path.
	FetchRemoteByKey(ctx context.Context, nodeID, key, localDst string) error

	// AllocRemoteTemp allocates a temp file on the remote node.
	// Returns the remote-local path.
	AllocRemoteTemp(ctx context.Context, nodeID string) (string, error)

	// StageRemoteToStore uploads a remote file to shared storage.
	StageRemoteToStore(ctx context.Context, nodeID, remotePath, key string) error

	// ReleaseRemote removes one ephemeral key from the remote node.
	ReleaseRemote(ctx context.Context, nodeID, key string) error

	// ListRemoteDir returns relative file paths within a directory on the remote node.
	// keyPrefix is a storage-style key prefix (e.g. "models/mymodel").
	ListRemoteDir(ctx context.Context, nodeID, keyPrefix string) ([]string, error)
}

// RemoteFileSizer reports how many bytes of a staging key a node already
// holds. The disk-headroom check uses it to demand only what staging would
// still write to a node: an upload overwrites the file under its key, so the
// bytes already there are given back as the new ones land. It is optional: a
// stager without it leaves the check demanding the whole payload.
type RemoteFileSizer interface {
	// RemoteFileSize returns the size of the file, finished or partial, that
	// the node stores under key, and 0 when it has none.
	RemoteFileSize(ctx context.Context, nodeID, key string) (int64, error)
}

// RequestFileReleaser removes all ephemeral keys staged for one inference in
// one transport operation. FileStagingClient falls back to ReleaseRemote for
// stagers that do not implement this optional rolling-upgrade extension.
type RequestFileReleaser interface {
	ReleaseRemoteRequest(ctx context.Context, nodeID, requestID string, keys []string) error
}

func validateEphemeralRequestRelease(requestID string, keys []string) error {
	if err := validateEphemeralRequestID(requestID); err != nil {
		return err
	}
	if len(keys) == 0 {
		return fmt.Errorf("release batch must contain at least one key")
	}
	for _, key := range keys {
		if err := validateEphemeralReleaseKey(key); err != nil {
			return err
		}
		parts := strings.Split(key, "/")
		if parts[2] != requestID {
			return fmt.Errorf("release batch mixes request IDs %q and %q", requestID, parts[2])
		}
	}
	return nil
}

func validateEphemeralRequestID(requestID string) error {
	if requestID == "" || strings.ContainsAny(requestID, "/\\") || path.Clean(requestID) != requestID || requestID == "." || requestID == ".." {
		return fmt.Errorf("invalid ephemeral request ID %q", requestID)
	}
	return nil
}

func validateEphemeralReleaseKey(key string) error {
	if strings.Contains(key, "\\") || path.Clean(key) != key {
		return fmt.Errorf("invalid ephemeral key %q", key)
	}
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != "ephemeral" {
		return fmt.Errorf("release key %q must identify one file below ephemeral/", key)
	}
	for _, part := range parts[1:] {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid ephemeral key %q", key)
		}
	}
	return nil
}

// The prefixes and the suffix of the files a worker allocates for the output
// of one inference (AllocRemoteTemp): the HTTP file transfer server creates
// "localai-output-*.tmp" in its staging directory, and the object storage
// carrier creates "localai-staging-*.tmp" in its cache. A transform stem
// written beside such a file keeps its prefix and suffix.
const (
	OutputTempHTTPPrefix  = "localai-output-"
	OutputTempStorePrefix = "localai-staging-"
	OutputTempSuffix      = ".tmp"
)

// IsOutputTempName reports whether name is the base name of an output file
// that a worker allocated with AllocRemoteTemp. It accepts a base name only,
// never a path, so a release can never reach outside the directory the worker
// allocates in.
func IsOutputTempName(name string) bool {
	if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	if !strings.HasSuffix(name, OutputTempSuffix) {
		return false
	}
	return strings.HasPrefix(name, OutputTempHTTPPrefix) || strings.HasPrefix(name, OutputTempStorePrefix)
}

// RemoteTempReleaser removes an output file that AllocRemoteTemp allocated on
// a worker, once the frontend fetched it or the call failed. It is optional:
// a stager without it leaves the file to the age-based sweep of the worker.
// A worker that predates the release answers with an error, which the caller
// only logs.
type RemoteTempReleaser interface {
	ReleaseRemoteTemp(ctx context.Context, nodeID, remotePath string) error
}

func validateOutputTempRelease(remotePath string) (string, error) {
	name := remoteBase(remotePath)
	if !IsOutputTempName(name) {
		return "", fmt.Errorf("%q is not an output file allocated on the worker", remotePath)
	}
	return name, nil
}
