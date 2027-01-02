package failover

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/utils"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

// cloud-proxy translate mode reports upstream failures as plain text, so the
// status is only visible in the message.
var upstreamStatusRe = regexp.MustCompile(`upstream (\d{3})`)

// Errors that the next target would reject in the same way.
var requestErrorMarkers = []string{
	"exceeds the available context size",
	"is larger than the max context size",
	"maximum context length",
	// A payload over the gRPC message cap is ResourceExhausted too, but it
	// is the request's size, not the target's load: every target has the
	// same cap.
	"larger than max",
	"gRPC message limit exceeded",
}

// IsRetryable reports whether a failed attempt should move to the next
// target. status is the HTTP status a handler wrote, or 0 when it returned err
// without writing.
func IsRetryable(err error, status int) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	// The request itself is wrong: no target would take it, and none is broken.
	if errors.Is(err, utils.ErrInvalidModelName) || errors.Is(err, promptmarkers.ErrRefused) {
		return false
	}
	if status != 0 {
		return retryableStatus(status)
	}
	if err == nil {
		return false
	}
	var he *echo.HTTPError
	if errors.As(err, &he) {
		return retryableStatus(he.Code)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if st, ok := grpcstatus.FromError(err); ok {
		switch st.Code() {
		// ResourceExhausted (a rate-limited upstream, what localai-proxy
		// returns for a 429, or a backend out of memory) is retried
		// elsewhere and trips the target: a gap would skip a chronically
		// exhausted target forever without moving traffic off it.
		case codes.Unavailable, codes.Internal, codes.DeadlineExceeded, codes.Unknown, codes.ResourceExhausted:
			return !isRequestError(st.Message())
		default:
			return false
		}
	}
	msg := err.Error()
	if m := upstreamStatusRe.FindStringSubmatch(msg); m != nil {
		code, _ := strconv.Atoi(m[1])
		return retryableStatus(code) || IsUpstreamRefusal(code, msg)
	}
	// Anything else is usually a dial or load failure of this target.
	return !isRequestError(msg)
}

// IsCapabilityGap reports a target that cannot serve this kind of request at
// all (gRPC Unimplemented, anywhere in the error chain, or the HTTP 501 that
// the non-OpenAI endpoints map it to). The next target may serve it, and this
// target is not broken: the failure carries no signal about its health, so
// callers must skip it without tripping.
func IsCapabilityGap(err error) bool {
	if err == nil {
		return false
	}
	var he *echo.HTTPError
	if errors.As(err, &he) && he.Code == http.StatusNotImplemented {
		return true
	}
	st, ok := grpcstatus.FromError(err)
	return ok && st.Code() == codes.Unimplemented
}

// IsUpstreamRefusal reports an answer of a remote provider, relayed by a
// cloud-proxy model, that refuses this target rather than the request: the
// account has no credit left or reached a spend limit, the key is not valid or
// lacks the permission, or the provider rate-limits the account. Another target
// of the chain, another provider or a local model, can serve the same request,
// so the chain moves on. status is the upstream's HTTP status, body its answer.
//
// A 400 is a refusal only when it names a credit or spend limit: providers
// answer an exhausted spend limit with a 400 (Anthropic), but a 400 usually
// means a malformed request, which the next target would reject as well.
func IsUpstreamRefusal(status int, body string) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusTooManyRequests:
		return true
	case http.StatusBadRequest:
		b := strings.ToLower(upstreamErrorText(body))
		for _, m := range upstreamLimitMarkers {
			if strings.Contains(b, m) {
				return true
			}
		}
	}
	return false
}

// Phrases of a 400 that refuses the account, not the request.
var upstreamLimitMarkers = []string{
	"credit balance",
	"usage limit",
	"spend limit",
	"spending limit",
	"billing_error",
	"billing_hard_limit_reached",
	"insufficient_quota",
}

// upstreamErrorText returns error.message, error.type and error.code of a
// provider's answer, or nothing when it is not that JSON. The rest of the body
// can repeat the request, and a user's own words must not take a target down.
// The answer may follow a "cloud-proxy: upstream 400: " prefix.
func upstreamErrorText(body string) string {
	start := strings.IndexByte(body, '{')
	if start < 0 {
		return ""
	}
	var answer struct {
		Error struct {
			Message any `json:"message"`
			Type    any `json:"type"`
			Code    any `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(strings.NewReader(body[start:])).Decode(&answer); err != nil {
		return ""
	}
	return fmt.Sprint(answer.Error.Message, "\n", answer.Error.Type, "\n", answer.Error.Code)
}

func retryableStatus(code int) bool {
	return code >= 500 && code != http.StatusNotImplemented
}

func isRequestError(msg string) bool {
	for _, m := range requestErrorMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}
