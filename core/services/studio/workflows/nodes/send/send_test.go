package send_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/core/services/studio/workflows/fields"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node"
	"github.com/mudler/LocalAI/core/services/studio/workflows/node/nodetest"
	"github.com/mudler/LocalAI/core/services/studio/workflows/nodes/send"
)

func TestSend(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Send message step")
}

type sent struct{ owner, conn, channel, text, limit string }

type fakeMessages struct {
	sent []sent
	err  error
}

func (f *fakeMessages) Send(_ context.Context, owner, conn, channel, text, limit string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.sent = append(f.sent, sent{owner, conn, channel, text, limit})
	return conn + "/" + channel, nil
}

func registry() *node.Registry {
	r := node.NewRegistry()
	node.Register(r, send.New())
	return r
}

func load(raw string) node.Config {
	c, err := registry().Load(send.Kind, 0, json.RawMessage(raw))
	Expect(err).NotTo(HaveOccurred())
	return c
}

var _ = Describe("Send message", func() {
	ctx := context.Background()
	var (
		m   *fakeMessages
		env func() node.Env
	)
	BeforeEach(func() {
		m = &fakeMessages{}
		env = func() node.Env {
			return node.Env{Owner: "u1", Workflow: "w1", Messages: m, Grants: []string{node.GrantSend}}
		}
	})

	Describe("the kind contract", func() {
		nodetest.RunKindSuite(registry(), send.Kind, func() node.Env {
			return node.Env{Owner: "u1", Workflow: "w1", Messages: &fakeMessages{}, Grants: []string{node.GrantSend}}
		}, func() []nodetest.Sample { return nodetest.LoadSamples("testdata") })
	})

	It("takes its placeholders and sends to one approved target, under a limit per workflow", func() {
		c := load(`{"connection":"b1","channel":"C1","text":"Summary: {summary} ({count})"}`)
		in, _ := c.Ports(env())
		Expect(in).To(Equal([]fields.Field{{Path: "summary", Type: fields.Text}, {Path: "count", Type: fields.Text}}))
		Expect(c.Effects(env())).To(Equal(node.Effects{Sends: true}))
		_, err := c.Run(ctx, env(), node.Values{"summary": "all good", "count": json.Number("3")})
		Expect(err).NotTo(HaveOccurred())
		Expect(m.sent).To(Equal([]sent{{"u1", "b1", "C1", "Summary: all good (3)", "workflow\x00w1"}}))
	})

	It("lists its problems, and refuses to send without act.send", func() {
		codes := func(raw string, e node.Env) []string {
			var out []string
			for _, p := range load(raw).Validate(e) {
				out = append(out, p.Code)
			}
			return out
		}
		Expect(codes(`{}`, env())).To(Equal([]string{"send.no_connection", "send.no_channel", "send.no_text"}))
		Expect(codes(`{"connection":"b/1","channel":"c","text":"t"}`, env())).To(Equal([]string{"send.bad_target"}))
		Expect(codes(`{"connection":"b","channel":"c","text":"t"}`, node.Env{})).To(Equal([]string{"send.no_grant"}))
		_, err := load(`{"connection":"b","channel":"c","text":"t"}`).Run(ctx, node.Env{Messages: m}, nil)
		Expect(err).To(HaveOccurred())
		Expect(m.sent).To(BeEmpty())
	})

	It("passes a refusal of the talk-back on, and cuts a long text", func() {
		m.err = errors.New("talk-back is off on this server")
		_, err := load(`{"connection":"b","channel":"c","text":"t"}`).Run(ctx, env(), nil)
		Expect(err).To(MatchError(ContainSubstring("talk-back is off")))
		res, err := load(`{"connection":"b","channel":"c","text":"{x}"}`).Test(ctx, env(), node.Values{"x": strings.Repeat("a", send.MaxText+10)})
		Expect(err).NotTo(HaveOccurred())
		Expect(utf8.RuneCountInString(res.Out["text"].(string))).To(Equal(send.MaxText))
	})
})

var _ = Describe("A send step in a file", func() {
	It("keeps the connection and the channel out of a file", func() {
		k, _ := registry().Kind(send.Kind)
		cfg := map[string]any{"connection": "c", "channel": "ch", "text": "x"}
		k.Port(cfg, node.Porting{})
		Expect(cfg).To(Equal(map[string]any{"text": "x"}))
	})
})

var _ = Describe("The keys of a send", func() {
	It("keys the send limit by workflow", func() {
		Expect(send.LimitKey("w1")).To(Equal("workflow\x00w1"))
	})
})
