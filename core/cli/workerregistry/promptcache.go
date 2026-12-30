package workerregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mudler/LocalAI/core/services/workerctl"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// The refusals of the central prompt cache store that a worker handles in its
// own way. Any other failure is worth a retry.
var (
	// ErrPromptCachePurgesPending: the worker has not applied every purge
	// yet, so the frontend cannot tell whether the entry may be kept.
	ErrPromptCachePurgesPending = errors.New("the node has purges to apply first")
	// ErrPromptCachePurged: a purge covers the entry.
	ErrPromptCachePurged = errors.New("the entry was purged")
	// ErrPromptCacheNotRouted: no request of the user of the entry came to
	// this node lately, so the store does not take it now.
	ErrPromptCacheNotRouted = errors.New("no request of this user and model came to the node lately")
	// ErrPromptCacheTooLarge: the store takes no entry of this size.
	ErrPromptCacheTooLarge = errors.New("the entry is too large for the store")
	// ErrPromptCacheBusy: another node uploads the entry, or too many uploads
	// are in flight.
	ErrPromptCacheBusy = errors.New("the store is busy with other uploads")
	// ErrPromptCacheOff: the frontend keeps no cluster copy now.
	ErrPromptCacheOff = errors.New("the cluster copy is off on the frontend")
)

func promptCacheStatus(what string, code int) error {
	switch code {
	case http.StatusConflict:
		return ErrPromptCachePurgesPending
	case http.StatusGone:
		return ErrPromptCachePurged
	case http.StatusPreconditionFailed:
		return ErrPromptCacheNotRouted
	case http.StatusLocked:
		return ErrPromptCacheBusy
	case http.StatusRequestEntityTooLarge:
		return ErrPromptCacheTooLarge
	case http.StatusServiceUnavailable:
		return ErrPromptCacheOff
	}
	return fmt.Errorf("%s refused with status %d", what, code)
}

// withoutURL drops the URL from a client error. A presigned URL is a
// credential, and these errors reach the logs and the status of the node.
func withoutURL(what string, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("%s: %w", what, err)
}

func (c *RegistrationClient) promptCachePath(nodeID, rest string) string {
	return "/api/node/" + url.PathEscape(nodeID) + "/prompt-cache/" + rest
}

func (c *RegistrationClient) promptCachePost(ctx context.Context, what, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL()+path, bytes.NewReader(body))
	if err != nil {
		return withoutURL(what, err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.setAuth(req)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return withoutURL(what, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return promptCacheStatus(what, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("reading the answer of the %s: %w", what, err)
	}
	return nil
}

// PromptCacheTicket asks the frontend to accept one entry of this node.
func (c *RegistrationClient) PromptCacheTicket(ctx context.Context, nodeID string, r workerctl.PromptCacheTicketRequest) (workerctl.PromptCacheTicketReply, error) {
	var out workerctl.PromptCacheTicketReply
	err := c.promptCachePost(ctx, "prompt cache ticket", c.promptCachePath(nodeID, "tickets"), r, &out)
	return out, err
}

// PromptCacheCommit makes an uploaded entry visible to the other nodes, and
// names the entries it replaces.
func (c *RegistrationClient) PromptCacheCommit(ctx context.Context, nodeID string, id int64, supersedes []string) error {
	body := struct {
		Supersedes []string `json:"supersedes,omitempty"`
	}{supersedes}
	return c.promptCachePost(ctx, "prompt cache commit", c.promptCachePath(nodeID, "tickets/"+strconv.FormatInt(id, 10)+"/commit"), body, nil)
}

// PromptCacheUses tells the frontend when the entries of this node were last
// used, by their key and age.
func (c *RegistrationClient) PromptCacheUses(ctx context.Context, nodeID string, entries []workerctl.PromptCacheEntryRef) error {
	return c.promptCachePost(ctx, "prompt cache uses", c.promptCachePath(nodeID, "uses"), workerctl.PromptCacheUsesRequest{Entries: entries}, nil)
}

// transferRequest builds a request for target and picks the client for it.
//
// A path is on the frontend: it gets the credential of the node and goes over
// the transport of the other calls, P2P included. An absolute URL is presigned
// and names the object store: the credential must not go there, and a P2P
// transport would send it to the frontend whatever its host. Neither client
// has the timeout of the registration calls, which would cut a long transfer;
// ctx bounds it.
func (c *RegistrationClient) transferRequest(ctx context.Context, method, target string, body io.Reader) (*http.Request, *http.Client, error) {
	if strings.HasPrefix(target, "/") {
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+target, body)
		if err != nil {
			return nil, nil, err
		}
		c.setAuth(req)
		client := *c.httpClient()
		client.Timeout = 0
		return req, &client, nil
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, nil, err
	}
	if (req.URL.Scheme != "https" && req.URL.Scheme != "http") || req.URL.Host == "" {
		return nil, nil, errors.New("not a URL of an object store")
	}
	return req, objectStoreClient, nil
}

// objectStoreClient is shared so transfers reuse connections.
var objectStoreClient = httpclient.New()

// PromptCacheUpload sends the size bytes of body where the ticket says.
func (c *RegistrationClient) PromptCacheUpload(ctx context.Context, nodeID string, t workerctl.PromptCacheTicketReply, body io.Reader, size int64) error {
	const what = "prompt cache upload"
	target := t.URL
	if target == "" {
		target = c.promptCachePath(nodeID, "objects/"+strconv.FormatInt(t.ID, 10))
	}
	req, client, err := c.transferRequest(ctx, http.MethodPut, target, body)
	if err != nil {
		return withoutURL(what, err)
	}
	for k, v := range t.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Host": // net/http takes it from the request, not the headers
			if len(v) > 0 {
				req.Host = v[0]
			}
		case "Content-Length":
		default:
			req.Header[http.CanonicalHeaderKey(k)] = v
		}
	}
	req.ContentLength = size
	resp, err := client.Do(req)
	if err != nil {
		return withoutURL(what, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if client == objectStoreClient {
		// The codes of an object store do not have the meaning of ours.
		return fmt.Errorf("%s: the object store answered status %d", what, resp.StatusCode)
	}
	return promptCacheStatus(what, resp.StatusCode)
}

// PromptCacheDownload opens an entry of the store. The caller checks its size
// and hash, and closes it.
func (c *RegistrationClient) PromptCacheDownload(ctx context.Context, target string) (io.ReadCloser, error) {
	const what = "prompt cache download"
	req, client, err := c.transferRequest(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, withoutURL(what, err)
	}
	// The hash is of the stored bytes: no transparent decompression.
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		return nil, withoutURL(what, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s: status %d", what, resp.StatusCode)
	}
	return resp.Body, nil
}
