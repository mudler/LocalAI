// SPDX-License-Identifier: MIT
package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// ToolSearch is the one tool of the add-on: the search role of the
// model-search slot.
const ToolSearch = "search"

// Declared is everything the manifest lists under capabilities.tools.
func Declared() []string { return []string{ToolSearch} }

// FilterMinSeeders is the one filter the source declares: the page lists the
// seeders of each model, so the add-on can drop the rows that few peers share.
const FilterMinSeeders = "min-seeders"

const (
	defaultBase = "https://nostrface.co"
	userAgent   = "LocalAI model search (+https://github.com/mudler/LocalAI)"
	// maxBody caps what is read from the site.
	maxBody = 8 << 20
	// maxQuery is the longest search text, in bytes.
	maxQuery = 200
)

// Options configure the runtime.
type Options struct {
	// BaseURL is the site root. Zero: https://nostrface.co. Tests point it at a
	// local server that serves a fixture.
	BaseURL string
	Client  *http.Client
}

type runtime struct {
	base   string
	client *http.Client
}

// New returns the runtime of the executable.
func New(o Options) contract.Runtime {
	if o.BaseURL == "" {
		o.BaseURL = defaultBase
	}
	if o.Client == nil {
		o.Client = httpclient.NewWithTimeout(12 * time.Second)
	}
	return &runtime{base: strings.TrimRight(o.BaseURL, "/"), client: o.Client}
}

var operationShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type args struct {
	Tool string `json:"tool"`
	contract.ModelSearchRequest
}

func answer(rows []Row, errText string) contract.Result {
	if errText != "" {
		return contract.Result{Payload: protocol.Payload(map[string]any{"results": []Row{}, "error": errText})}
	}
	if rows == nil {
		rows = []Row{}
	}
	return contract.Result{Payload: protocol.Payload(map[string]any{"results": rows})}
}

func (r *runtime) Read(ctx context.Context, env contract.Envelope) (contract.Result, error) {
	var a args
	if protocol.DecodeArgs(env.Request.Arguments, &a) != nil || a.Tool != ToolSearch || !operationShape.MatchString(env.Request.OperationID) {
		return contract.Result{}, protocol.ErrBadRequest
	}
	q := strings.TrimSpace(a.Query)
	if q == "" {
		// The source cannot list its newest models (see the manifest), so the
		// host never asks with no text; an empty answer is the safe reply.
		return answer(nil, ""), nil
	}
	if len(q) > maxQuery || a.Limit < 0 || a.Limit > 50 {
		return contract.Result{}, protocol.ErrBadRequest
	}
	var minSeeders int64
	if v, ok := a.Filters[FilterMinSeeders]; ok {
		n, isNum := v.(float64)
		if !isNum || n < 0 || n > 100 || math.Trunc(n) != n {
			return contract.Result{}, protocol.ErrBadRequest
		}
		minSeeders = int64(n)
	}
	for k := range a.Filters {
		if k != FilterMinSeeders {
			return contract.Result{}, protocol.ErrBadRequest
		}
	}
	body, err := r.fetch(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return contract.Result{}, ctx.Err()
		}
		return answer(nil, err.Error()), nil
	}
	rows, err := parseStats(body, q, a.Format, a.Limit, minSeeders)
	if err != nil {
		return answer(nil, err.Error()), nil
	}
	return answer(rows, ""), nil
}

// Only the index path leaves the server. Keep response bodies and URLs out of errors.
func (r *runtime) fetch(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.base+"/api/stats.json", nil)
	if err != nil {
		return nil, errors.New("the search address is not valid")
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("NostrFace did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("NostrFace answered status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, errors.New("NostrFace answer could not be read")
	}
	if len(b) > maxBody {
		return nil, fmt.Errorf("NostrFace answer is larger than %d bytes", maxBody)
	}
	return b, nil
}

var errNoTool = errors.New("this operation is not served by the NostrFace search add-on")

func (*runtime) Preview(context.Context, contract.Envelope) (contract.Preview, error) {
	return contract.Preview{}, errNoTool
}

func (*runtime) Apply(context.Context, contract.Envelope, contract.Revision) (contract.Receipt, error) {
	return contract.Receipt{}, errNoTool
}

func (*runtime) Receipt(context.Context, string) (contract.Receipt, error) {
	return contract.Receipt{}, errNoTool
}

func (*runtime) OpenOutput(context.Context, contract.Envelope, string) (io.ReadCloser, error) {
	return nil, errNoTool
}
