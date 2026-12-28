package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mudler/LocalAI/core/privacy"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
)

const (
	hideOutputSuffix  = "/hide"
	hideOutputLease   = time.Minute
	hideOutputRenew   = 20 * time.Second
	hideOutputGrace   = 2 * time.Second
	hideOutputTimeout = 5 * time.Second
)

// hideOutputRequest asks a worker to hide the output of a process for a while.
type hideOutputRequest struct {
	Holder  string `json:"holder"`
	Seconds int    `json:"seconds"`
}

func hideBackendOutput(w http.ResponseWriter, r *http.Request, logs *model.BackendLogStore, process string) {
	var req hideOutputRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.Holder == "" || req.Seconds <= 0 {
		http.Error(w, "holder and seconds are required", http.StatusBadRequest)
		return
	}
	logs.HideOutput(process, req.Holder, time.Duration(req.Seconds)*time.Second)
	w.WriteHeader(http.StatusNoContent)
}

// OutputHider keeps the output of the backends of the workers out of their logs
// while a request runs that may not leave any content. A worker stores its logs
// and does not see the requests, so the frontend tells it.
//
// A worker older than this call does not store its logs, and its answer is
// ignored. When a worker cannot be reached the request goes on: its own call to
// the backend takes the same way.
type OutputHider struct {
	dialFor WorkerNetDialerFor
	token   string
	holder  string

	mu   sync.Mutex
	held map[hiddenProcess]*hideHold
}

type hiddenProcess struct{ nodeID, process string }

type hideHold struct {
	users int
	ready chan struct{} // closed once the worker was told
	stop  chan struct{}
}

// NewOutputHider returns the hider of a frontend that reaches its workers with
// dialFor.
func NewOutputHider(dialFor WorkerNetDialerFor, token string) *OutputHider {
	return &OutputHider{dialFor: dialFor, token: token, holder: uuid.NewString(), held: map[hiddenProcess]*hideHold{}}
}

// Hide hides the output of a process when the request of ctx may not leave
// content, until release is called.
func (h *OutputHider) Hide(ctx context.Context, node *BackendNode, process string) (release func()) {
	if h == nil || node == nil || privacy.Allows(ctx, privacy.StoreContent) {
		return func() {}
	}
	key := hiddenProcess{node.ID, process}
	host := WorkerHTTPHost(node.ID, node.HTTPAddress)
	h.mu.Lock()
	hold := h.held[key]
	first := hold == nil
	if first {
		hold = &hideHold{ready: make(chan struct{}), stop: make(chan struct{})}
		h.held[key] = hold
	}
	hold.users++
	h.mu.Unlock()
	if first {
		served := h.tell(key, host, hideOutputLease)
		close(hold.ready)
		if served {
			go h.renew(key, host, hold.stop)
		}
	} else {
		<-hold.ready
	}
	return sync.OnceFunc(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if hold.users--; hold.users == 0 {
			delete(h.held, key)
			close(hold.stop)
		}
	})
}

func (h *OutputHider) renew(key hiddenProcess, host string, stop <-chan struct{}) {
	tick := time.NewTicker(hideOutputRenew)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			h.tell(key, host, hideOutputLease)
		case <-stop:
			h.mu.Lock()
			_, again := h.held[key]
			h.mu.Unlock()
			if !again { // another request holds the same lease now
				h.tell(key, host, hideOutputGrace)
			}
			return
		}
	}
}

// tell sends one lease, and returns false when the worker does not serve it.
func (h *OutputHider) tell(key hiddenProcess, host string, lease time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), hideOutputTimeout)
	defer cancel()
	status, err := h.post(ctx, key, host, lease)
	switch {
	case err != nil:
		xlog.Warn("Could not ask a worker to hide the output of a backend for a zero-retention request",
			"node", key.nodeID, "process", key.process, "error", err)
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return false
	case status != http.StatusNoContent:
		xlog.Warn("A worker refused to hide the output of a backend for a zero-retention request",
			"node", key.nodeID, "process", key.process, "status", status)
	}
	return true
}

func (h *OutputHider) post(ctx context.Context, key hiddenProcess, host string, lease time.Duration) (int, error) {
	if h.dialFor == nil {
		return 0, fmt.Errorf("no way to reach the worker")
	}
	body, err := json.Marshal(hideOutputRequest{Holder: h.holder, Seconds: int(lease.Seconds())})
	if err != nil {
		return 0, err
	}
	target := fmt.Sprintf("http://%s/v1/backend-logs/%s%s", host, url.PathEscape(key.process), hideOutputSuffix)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	t := httpclient.HardenedTransport()
	t.DialContext = h.dialFor(key.nodeID)
	t.DisableKeepAlives = true
	if IsTunnelOnlyHost(host) {
		t.Proxy = nil // the tunnel cannot carry a request to a proxy
	}
	resp, err := httpclient.NewWithTimeout(hideOutputTimeout, httpclient.WithTransport(t)).Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
