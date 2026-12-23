package main

import (
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/openaicompat"
)

// openAI is how coli serve takes the OpenAI-compatible requests. Its
// gateway refuses most of the sampling settings LocalAI fills with defaults
// (top_k, min_p, penalties, seed), so only the ones it takes are sent; the
// docs list them. It returns at most 32 logprobs for a completion.
var openAI = openaicompat.Settings{
	Backend:               backendName,
	Server:                "coli serve",
	MaxCompletionLogprobs: 32,
}

// checkRequest refuses what colibri cannot do, instead of answering
// without it.
func checkRequest(opts *pb.PredictOptions) error { return openAI.CheckRequest(opts) }

// buildRequest translates PredictOptions into a chat or completions body.
func buildRequest(opts *pb.PredictOptions, model string, stream bool) ([]byte, error) {
	return openAI.BuildRequest(opts, model, stream)
}
