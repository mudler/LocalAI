// SPDX-License-Identifier: MIT
package studio

import (
	"encoding/json"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/schema"
)

var _ = Describe("pause and resume of a saved agent", func() {
	It("is the owner's action, keeps through an edit and refuses a message with agent_paused", func() {
		r := newShareAPI(false)
		r.secretAgent()
		paused := func() bool {
			code, body := r.call("alice", http.MethodGet, "/api/chats/agents/ag1", "")
			Expect(code).To(Equal(http.StatusOK), body)
			var a schema.ChatsAgent
			Expect(json.Unmarshal([]byte(body), &a)).To(Succeed())
			return a.Paused
		}
		code, body := r.call("bob", http.MethodPost, "/api/chats/agents/ag1/pause", "")
		Expect(code).To(Equal(http.StatusNotFound), body)
		code, body = r.call("alice", http.MethodPost, "/api/chats", `{"model":"m","agent_id":"ag1"}`)
		Expect(code).To(Equal(http.StatusCreated), body)
		var conv schema.ChatsConversation
		Expect(json.Unmarshal([]byte(body), &conv)).To(Succeed())

		code, body = r.call("alice", http.MethodPost, "/api/chats/agents/ag1/pause", "")
		Expect(code).To(Equal(http.StatusOK), body)
		code, body = r.call("alice", http.MethodPut, "/api/chats/agents/ag1", `{"name":"Mailer","model":"m","paused":false}`)
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(paused()).To(BeTrue())

		code, body = r.call("alice", http.MethodPost, "/api/chats/"+conv.ID+"/messages", `{"text":"go"}`)
		Expect(code).To(Equal(http.StatusConflict), body)
		Expect(body).To(ContainSubstring(`"type":"agent_paused"`))

		code, body = r.call("alice", http.MethodPost, "/api/chats/agents/ag1/resume", "")
		Expect(code).To(Equal(http.StatusOK), body)
		Expect(paused()).To(BeFalse())
	})
})
