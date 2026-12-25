package openresponses

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mudler/LocalAI/core/http/auth"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("WebSocket Responses model access", func() {
	It("checks the model each message names", func() {
		var asked []string
		authorize := func(model string) *auth.ModelDenied {
			asked = append(asked, model)
			return &auth.ModelDenied{Status: http.StatusForbidden, Type: "authorization_error", Message: "access denied to model: " + model}
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := wsUpgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer ws.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			handleWebSocketConnection(ctx, &lockedConn{Conn: ws}, "owner", nil, nil, nil, nil, nil, nil, authorize)
		}))
		DeferCleanup(srv.Close)
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
		Expect(err).ToNot(HaveOccurred())
		DeferCleanup(conn.Close)
		Expect(conn.SetReadDeadline(time.Now().Add(10 * time.Second))).To(Succeed())
		Expect(conn.WriteMessage(websocket.TextMessage,
			[]byte(`{"type":"response.create","model":"denied","input":"hi"}`))).To(Succeed())
		_, msg, err := conn.ReadMessage()
		Expect(err).ToNot(HaveOccurred())
		Expect(string(msg)).To(ContainSubstring("access denied to model: denied"))
		Expect(asked).To(Equal([]string{"denied"}))
	})
})
