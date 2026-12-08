package studio

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mudler/LocalAI/core/services/studio/builtins"
	"github.com/mudler/LocalAI/core/services/studio/session"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the tool call count of a trigger run", func() {
	It("counts a deferred tool called through tool_call once", func() {
		s := &Service{}
		rec := session.ChatRecord{ID: "c", Origin: session.OriginTrigger}
		failing := session.Tool{Name: "probe", Run: func(context.Context, json.RawMessage) (string, error) {
			return "", errors.New("boom")
		}}
		// As a turn builds them: the deferred tool is wrapped, then the bridge.
		deferred := s.gateBuiltinActsWith(rec, builtins.ActPolicy{}, []session.Tool{failing})
		bridge := s.gateBuiltinActsWith(rec, builtins.ActPolicy{}, toolSearchTools(deferred, nil))
		call := bridge[slices.IndexFunc(bridge, func(t session.Tool) bool { return t.Name == toolCallName })]

		_, err := call.Run(context.Background(), json.RawMessage(`{"name":"probe"}`))
		Expect(err).To(MatchError("boom"))
		Expect(s.failedCalls("c")).To(Equal("1 of 1 tool calls failed"))
	})
})
