// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mudler/LocalAI/addons/nextcloud/internal/account"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/ncapi"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/tools"
	"github.com/mudler/LocalAI/addons/nextcloud/nextcloudtest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTools(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Nextcloud add-on tools")
}

const appPassword = "APP-PASSWORD-SECRET-xxxxx-yyyyy"

var _ = Describe("the manifest", func() {
	It("is valid for the host, matches the tools and keeps both tools away from models", func() {
		b, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
		h := contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 2, DataFormat: 1, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}
		Expect(contract.ValidateManifest(m, h)).To(Succeed())
		Expect(m.Capabilities.Tools).To(ConsistOf(tools.Declared()))
		Expect(m.Capabilities.Credentials).To(HaveLen(1))
		Expect(m.Capabilities.Credentials[0].Kind).To(Equal(contract.CredentialKindToken))
		Expect(m.Capabilities.Connector.Kinds).To(HaveLen(1))
		Expect(m.Capabilities.Connector.Kinds[0].ID).To(Equal("nextcloud"))
		Expect(m.Capabilities.Connector.Kinds[0].ToolOnly).To(BeTrue())
		for _, d := range m.Capabilities.ToolDefinitions {
			Expect(d.Kind).To(Equal(contract.ToolKindRead), d.Name)
			Expect(d.UIOnly).To(BeTrue(), d.Name+" returns a secret: only the page may call it")
			Expect(string(d.InputSchema)).NotTo(ContainSubstring("assword\""), d.Name+" must not take a password")
		}
	})
})

type reply map[string]any

func call(rt *tools.Runtime, tool string, args map[string]any) (reply, error) {
	args["tool"] = tool
	raw, _ := json.Marshal(args)
	res, err := rt.Read(context.Background(), contract.Envelope{Request: contract.Request{AddonID: "nextcloud", OperationID: "op1", Arguments: raw}})
	if err != nil {
		return nil, err
	}
	var r reply
	Expect(json.Unmarshal(res.Payload, &r)).To(Succeed())
	return r, nil
}

var _ = Describe("connecting with Login Flow v2", func() {
	var (
		fake *nextcloudtest.Server
		rt   *tools.Runtime
	)
	BeforeEach(func() { fake = nextcloudtest.New(); rt = tools.New(ncapi.New()) })
	AfterEach(func() { fake.Close() })

	start := func() reply {
		r, err := call(rt, tools.ToolLoginStart, map[string]any{"server": fake.Base() + "/"})
		Expect(err).NotTo(HaveOccurred())
		return r
	}

	It("starts a flow and returns what the page needs, with no secret", func() {
		r := start()
		Expect(r["status"]).To(Equal("started"))
		Expect(r["server"]).To(Equal(fake.Base()))
		Expect(r["loginUrl"]).To(HavePrefix(fake.Base()))
		Expect(r["pollEndpoint"]).To(Equal(fake.Base() + "/login/v2/poll"))
		Expect(r["pollToken"]).NotTo(BeEmpty())
		Expect(r["expiresInSeconds"]).To(BeEquivalentTo(1200))
		Expect(r["plainHttp"]).To(BeTrue())
		Expect(r["notice"]).To(ContainSubstring("never sees your account password"))
	})

	It("reports pending until the person grants access, then returns the record once", func() {
		s := start()
		poll := map[string]any{"server": s["server"], "pollEndpoint": s["pollEndpoint"], "pollToken": s["pollToken"]}
		r, err := call(rt, tools.ToolLoginPoll, poll)
		Expect(err).NotTo(HaveOccurred())
		Expect(r).To(Equal(reply{"status": "pending"}))

		fake.Approve(s["pollToken"].(string), "alice", appPassword)
		r, err = call(rt, tools.ToolLoginPoll, poll)
		Expect(err).NotTo(HaveOccurred())
		Expect(r["status"]).To(Equal("done"))
		Expect(r["username"]).To(Equal("alice"))
		Expect(r["server"]).To(Equal(fake.Base()))

		// The record is what the host seals: the app password, the login
		// and the address, and it parses back.
		a, err := account.Parse(r["credential"].(string))
		Expect(err).NotTo(HaveOccurred())
		Expect(a.AppPassword).To(Equal(appPassword))
		Expect(a.Username).To(Equal("alice"))
		Expect(a.Server).To(Equal(fake.Base()))
		// The app password is only in the credential, not in a second field.
		r["credential"] = ""
		b, _ := json.Marshal(r)
		Expect(string(b)).NotTo(ContainSubstring(appPassword))

		r, err = call(rt, tools.ToolLoginPoll, poll)
		Expect(err).NotTo(HaveOccurred())
		Expect(r["status"]).To(Equal("pending"))
	})

	It("takes no password: an unknown argument is refused", func() {
		_, err := call(rt, tools.ToolLoginStart, map[string]any{"server": fake.Base(), "password": "my-main-password"})
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue())
		Expect(err.Error()).NotTo(ContainSubstring("my-main-password"))
		_, err = call(rt, tools.ToolLoginPoll, map[string]any{"server": fake.Base(), "pollEndpoint": fake.Base() + "/login/v2/poll", "pollToken": "t", "appPassword": "x"})
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue())
	})

	DescribeTable("refuses a request that is not for one server",
		func(args map[string]any) {
			_, err := call(rt, tools.ToolLoginStart, args)
			Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue(), "%v", err)
			Expect(fake.Calls()).To(BeEmpty())
		},
		Entry("no server", map[string]any{}),
		Entry("a file", map[string]any{"server": "file:///etc/passwd"}),
		Entry("an address with a password", map[string]any{"server": "https://u:p@cloud.example"}),
		Entry("a server that is not text", map[string]any{"server": 12}),
	)

	It("refuses a poll endpoint on another host and sends nothing there", func() {
		s := start()
		_, err := call(rt, tools.ToolLoginPoll, map[string]any{"server": s["server"], "pollEndpoint": "https://evil.example/login/v2/poll", "pollToken": s["pollToken"]})
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue())
		for _, c := range fake.Calls() {
			Expect(c.Path).NotTo(ContainSubstring("poll"))
		}
	})

	It("refuses a server that sends the person to another host", func() {
		fake.ForeignLogin = "https://evil.example"
		_, err := call(rt, tools.ToolLoginStart, map[string]any{"server": fake.Base()})
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue())
		Expect(err.Error()).To(ContainSubstring("another host"))
	})

	It("maps an outage, a rate limit and an unknown tool", func() {
		fake.Status = 500
		_, err := call(rt, tools.ToolLoginStart, map[string]any{"server": fake.Base()})
		Expect(errors.Is(err, ncapi.ErrUnavailable)).To(BeTrue())

		fake.Status = 429
		_, err = call(rt, tools.ToolLoginStart, map[string]any{"server": fake.Base()})
		var rl *contract.ErrRateLimited
		Expect(errors.As(err, &rl)).To(BeTrue())

		_, err = call(rt, "list-folder", map[string]any{})
		Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue())
	})

	It("refuses arguments that are not an object", func() {
		_, err := tools.New(ncapi.New()).Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: json.RawMessage(`[1]`)}})
		Expect(err).To(HaveOccurred())
		_, err = tools.New(ncapi.New()).Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: json.RawMessage(`{}`)}})
		Expect(err).To(HaveOccurred())
	})

	It("never lets the app password reach an error", func() {
		s := start()
		fake.Approve(s["pollToken"].(string), "alice", appPassword)
		fake.Garbage = true
		_, err := call(rt, tools.ToolLoginPoll, map[string]any{"server": s["server"], "pollEndpoint": s["pollEndpoint"], "pollToken": s["pollToken"]})
		Expect(err).To(HaveOccurred())
		Expect(strings.Contains(err.Error(), appPassword)).To(BeFalse())
	})
})
