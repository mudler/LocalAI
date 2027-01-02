package failover

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/mudler/LocalAI/pkg/promptmarkers"
	"github.com/mudler/LocalAI/pkg/utils"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

var _ = DescribeTable("IsRetryable",
	func(err error, status int, want bool) {
		Expect(IsRetryable(err, status)).To(Equal(want))
	},
	Entry("nil error, no status", nil, 0, false),
	Entry("held 503", nil, http.StatusServiceUnavailable, true),
	Entry("held 500", nil, http.StatusInternalServerError, true),
	Entry("held 501", nil, http.StatusNotImplemented, false),
	Entry("client cancel", context.Canceled, 0, false),
	Entry("wrapped client cancel", fmt.Errorf("predict: %w", context.Canceled), 0, false),
	Entry("refused prompt marker", fmt.Errorf("image: %w", promptmarkers.ErrRefused), 0, false),
	Entry("invalid model name", fmt.Errorf("load: %w", utils.ErrInvalidModelName), 0, false),
	Entry("deadline", context.DeadlineExceeded, 0, true),
	Entry("echo 502", echo.NewHTTPError(http.StatusBadGateway, "x"), 0, true),
	Entry("echo 400", echo.NewHTTPError(http.StatusBadRequest, "x"), 0, false),
	Entry("echo 404", echo.NewHTTPError(http.StatusNotFound, "x"), 0, false),
	Entry("grpc unavailable", grpcstatus.Error(codes.Unavailable, "x"), 0, true),
	Entry("grpc internal", grpcstatus.Error(codes.Internal, "x"), 0, true),
	Entry("grpc deadline", grpcstatus.Error(codes.DeadlineExceeded, "x"), 0, true),
	Entry("grpc unknown", grpcstatus.Error(codes.Unknown, "x"), 0, true),
	Entry("grpc invalid argument", grpcstatus.Error(codes.InvalidArgument, "x"), 0, false),
	Entry("grpc resource exhausted (rate limit, OOM)", grpcstatus.Error(codes.ResourceExhausted, "x"), 0, true),
	Entry("cloud-proxy upstream 503", errors.New("cloud-proxy: upstream 503: no healthy nodes"), 0, true),
	Entry("cloud-proxy upstream 429 (provider rate limit)", errors.New("cloud-proxy: upstream 429: slow down"), 0, true),
	Entry("cloud-proxy upstream 402 (billing)", errors.New("cloud-proxy: upstream 402: billing_error"), 0, true),
	Entry("cloud-proxy upstream 400 credit balance", errors.New(`cloud-proxy: upstream 400: {"error":{"message":"Your credit balance is too low"}}`), 0, true),
	Entry("cloud-proxy upstream 400 malformed request", errors.New("cloud-proxy: upstream 400: messages: field required"), 0, false),
	Entry("context overflow", errors.New("the request exceeds the available context size"), 0, false),
	Entry("grpc received message over the size limit", grpcstatus.Error(codes.ResourceExhausted, "grpc: received message larger than max (60000000 vs. 52428800)"), 0, false),
	Entry("grpc sent message over the size limit", grpcstatus.Error(codes.ResourceExhausted, "grpc: trying to send message larger than max (60000000 vs. 52428800)"), 0, false),
	Entry("embeddings over the gRPC message limit", fmt.Errorf("conversation too long for per-token embeddings (gRPC message limit exceeded): %w",
		grpcstatus.Error(codes.ResourceExhausted, "grpc: received message larger than max (1 vs. 0)")), 0, false),
	Entry("dial error", errors.New("dial tcp 10.0.0.1:8080: connect: connection refused"), 0, true),
)

var _ = DescribeTable("IsCapabilityGap",
	func(err error, want bool) {
		Expect(IsCapabilityGap(err)).To(Equal(want))
	},
	Entry("nil error", nil, false),
	Entry("grpc unimplemented", grpcstatus.Error(codes.Unimplemented, "x"), true),
	Entry("wrapped grpc unimplemented", fmt.Errorf("call: %w", grpcstatus.Error(codes.Unimplemented, "x")), true),
	Entry("echo 501 (a handler that mapped Unimplemented)", echo.NewHTTPError(http.StatusNotImplemented, "x"), true),
	Entry("echo 500 is a failure, not a gap", echo.NewHTTPError(http.StatusInternalServerError, "x"), false),
	Entry("grpc resource exhausted is a failure, not a gap", grpcstatus.Error(codes.ResourceExhausted, "x"), false),
	Entry("grpc unavailable", grpcstatus.Error(codes.Unavailable, "x"), false),
	Entry("plain error", errors.New("boom"), false),
)

var _ = DescribeTable("IsUpstreamRefusal",
	func(status int, body string, want bool) {
		Expect(IsUpstreamRefusal(status, body)).To(Equal(want))
	},
	Entry("no credit (Anthropic 400)", http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, true),
	Entry("own spend limit (400)", http.StatusBadRequest, `{"error":{"message":"You have reached your specified API usage limits."}}`, true),
	Entry("billing (402)", http.StatusPaymentRequired, `{"error":{"type":"billing_error"}}`, true),
	Entry("spend cap (429)", http.StatusTooManyRequests, `{"error":{"type":"rate_limit_error","details":{"error_code":"enforced_spend_limit_reached"}}}`, true),
	Entry("invalid key (401)", http.StatusUnauthorized, `{"error":{"type":"authentication_error"}}`, true),
	Entry("no permission (403)", http.StatusForbidden, `{"error":{"type":"permission_error"}}`, true),
	Entry("hard billing limit (400)", http.StatusBadRequest, `{"error":{"code":"billing_hard_limit_reached"}}`, true),
	Entry("user text echoed beside the error (400)", http.StatusBadRequest, `{"error":{"message":"invalid messages","input":"my credit balance and usage limit"}}`, false),
	Entry("the word billing in a request error (400)", http.StatusBadRequest, `{"error":{"message":"unknown tool billing_lookup"}}`, false),
	Entry("malformed request (400)", http.StatusBadRequest, `{"error":{"type":"invalid_request_error","message":"max_tokens: field required"}}`, false),
	Entry("unknown model (404)", http.StatusNotFound, `{"error":{"type":"not_found_error"}}`, false),
	Entry("too large (413)", http.StatusRequestEntityTooLarge, `{"error":{"type":"request_too_large"}}`, false),
)
