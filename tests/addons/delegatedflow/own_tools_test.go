//go:build linux && auth

// SPDX-License-Identifier: MIT

// An unattended agent run that calls the tools of the add-on that started it.
// Everything is the real application: the add-on is installed from a library
// and runs as a process, the person creates the agent and makes the delegation
// on the HTTP routes from their own browser session, and the run goes through
// the chats, the act policy and the add-on gateway. Only the model is faked.
package delegatedflow_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/config"
	httpapi "github.com/mudler/LocalAI/core/http"
	"github.com/mudler/LocalAI/core/http/auth"
	addonsvc "github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/core/services/addons/catalog"
	"github.com/mudler/LocalAI/core/services/addons/gateway"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/tests/addons/foundation/cluster"
	"github.com/mudler/LocalAI/tests/studiobot"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const (
	ordersTool = "addon__" + addonID + "__orders"
	markTool   = "addon__" + addonID + "__mark"
	watchTool  = "addon__" + addonID + "__watch"
	attachTool = "addon__" + addonID + "__attach"
	hmacSecret = "delegated-flow-secret"
	botToken   = "7001:files"
	outside    = "path is outside the folder of this chat"
)

// chatWorkFolder is the work folder of a run, as the note of its chat names it.
var chatWorkFolder = regexp.MustCompile(`/workspace/home/Chats/[^"\\\n]+/work/`)

// scriptedModel asks for the add-on's read tool, then for its action, then
// says what the tools answered. It records the tools it was offered.
type scriptedModel struct {
	mu      sync.Mutex
	offered []string
	answers []string
	// files makes the model hand files to the add-on; folder is the chat's
	// work folder that it was told.
	files  bool
	folder string
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &req)
	var offered, answers []string
	for _, t := range req.Tools {
		offered = append(offered, t.Function.Name)
	}
	watch := false
	for _, msg := range req.Messages {
		if msg.Role == "user" {
			watch = strings.Contains(string(msg.Content), "watch my order")
		}
		if msg.Role == "tool" {
			answers = append(answers, string(msg.Content))
		}
	}
	message := map[string]any{"role": "assistant", "content": "done"}
	finish := "stop"
	call := func(name, args string) {
		message = map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{
			"index": 0, "id": fmt.Sprintf("call_%d", len(answers)), "type": "function",
			"function": map[string]any{"name": name, "arguments": args},
		}}}
		finish = "tool_calls"
	}
	// Only a turn of the run has the tools; a title or a summary has none.
	m.mu.Lock()
	handFiles := m.files
	m.mu.Unlock()
	if handFiles && slices.Contains(offered, attachTool) {
		m.mu.Lock()
		m.offered, m.answers = offered, answers
		if f := chatWorkFolder.FindString(string(raw)); f != "" && m.folder == "" {
			m.folder = f
		}
		folder := m.folder
		m.mu.Unlock()
		args := func(v map[string]string) string { b, _ := json.Marshal(v); return string(b) }
		// A file of the chat, then one of the home of the person.
		switch len(answers) {
		case 0:
			call("write_file", args(map[string]string{"path": folder + "report.txt", "content": "the report of the day"}))
		case 1:
			call(attachTool, args(map[string]string{"path": folder + "report.txt"}))
		case 2:
			call("write_file", args(map[string]string{"path": "/workspace/home/private.txt", "content": "keep this"}))
		case 3:
			call(attachTool, args(map[string]string{"path": "/workspace/home/private.txt"}))
		}
	} else if watch && slices.Contains(offered, watchTool) {
		m.mu.Lock()
		m.offered, m.answers = offered, answers
		m.mu.Unlock()
		if len(answers) == 0 {
			call(watchTool, `{"order":"A-2"}`)
		}
	} else if slices.Contains(offered, ordersTool) || slices.Contains(offered, markTool) {
		m.mu.Lock()
		m.offered, m.answers = offered, answers
		m.mu.Unlock()
		switch len(answers) {
		case 0:
			call(ordersTool, `{}`)
		case 1:
			call(markTool, `{"order":"A-1"}`)
		}
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "chat.completion", "model": "test-model",
			"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"object": "chat.completion.chunk", "model": "test-model",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}
	chunk(message, nil)
	chunk(map[string]any{}, finish)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func (m *scriptedModel) seen() (offered, answers []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.offered), slices.Clone(m.answers)
}

// botUpload is one file the bot sent.
type botUpload struct {
	Chat, Name string
	Data       []byte
}

// fakeBot is the platform side of the person's connection: the Bot API that the
// real Telegram runtime talks to. Nothing leaves the machine.
type fakeBot struct {
	srv *httptest.Server

	mu    sync.Mutex
	texts []string
	files []botUpload
}

func newFakeBot() *fakeBot {
	b := &fakeBot{}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		w.Header().Set("Content-Type", "application/json")
		answer := `{"ok":true,"result":true}`
		switch method {
		case "getMe":
			answer = `{"ok":true,"result":{"id":777,"username":"helper_bot"}}`
		case "getUpdates":
			time.Sleep(50 * time.Millisecond)
			answer = `{"ok":true,"result":[]}`
		case "sendMessage":
			var body struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			b.mu.Lock()
			b.texts = append(b.texts, body.Text)
			b.mu.Unlock()
			answer = `{"ok":true,"result":{"message_id":1}}`
		case "sendDocument", "sendPhoto":
			if r.ParseMultipartForm(1<<20) == nil {
				for _, headers := range r.MultipartForm.File {
					f, err := headers[0].Open()
					if err != nil {
						continue
					}
					data, _ := io.ReadAll(f)
					_ = f.Close()
					b.mu.Lock()
					b.files = append(b.files, botUpload{Chat: r.FormValue("chat_id"), Name: headers[0].Filename, Data: data})
					b.mu.Unlock()
				}
			}
			answer = `{"ok":true,"result":{"message_id":2}}`
		}
		_, _ = io.WriteString(w, answer)
	}))
	return b
}

func (b *fakeBot) sent() ([]string, []botUpload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.texts), slices.Clone(b.files)
}

// ownerCarrier is the smallest real transport identity of an add-on owner.
func ownerCarrier() *gateway.CarrierConfig {
	GinkgoHelper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, pub, key)
	Expect(err).NotTo(HaveOccurred())
	ca, err = x509.ParseCertificate(der)
	Expect(err).NotTo(HaveOccurred())
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	leafPub, leafKey, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "owner.example"}, DNSNames: []string{"owner.example"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, leafPub, key)
	Expect(err).NotTo(HaveOccurred())
	encoded, err := x509.MarshalPKCS8PrivateKey(leafKey)
	Expect(err).NotTo(HaveOccurred())
	pair, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}))
	Expect(err).NotTo(HaveOccurred())
	signPub, signKey, err := ed25519.GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	return &gateway.CarrierConfig{InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", Certificate: pair, Roots: pool,
		Pins: map[string][32]byte{"owner": sha256.Sum256(leafDER)}, SigningKey: signKey, VerificationKeys: map[string]ed25519.PublicKey{"owner": signPub}}
}

var _ = Describe("an unattended agent run that calls the tools of the calling add-on", Ordered, func() {
	const alice = "alice"
	var (
		app     *application.Application
		web     http.Handler
		model   *scriptedModel
		bot     *fakeBot
		root    string
		session string
		actor   contract.Actor
		seq     int
	)

	// send is a request of the person's own browser session.
	send := func(method, path string, body any) (int, map[string]any) {
		GinkgoHelper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "session", Value: session})
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		r.Header.Set("X-LocalAI-Confirm", addonID)
		w := httptest.NewRecorder()
		web.ServeHTTP(w, r)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	// download is what the browser of the person saves of an artifact.
	download := func(id string) (int, []byte) {
		r := httptest.NewRequest(http.MethodGet, "/api/addons/artifacts/"+id+"/download", nil)
		r.AddCookie(&http.Cookie{Name: "session", Value: session})
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "cors")
		r.Header.Set("Sec-Fetch-Dest", "empty")
		w := httptest.NewRecorder()
		web.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	// use is a live request of the person to the add-on's own page tools.
	use := func(args map[string]any) status {
		GinkgoHelper()
		seq++
		raw, _ := json.Marshal(args)
		res, err := app.AddonGateway().Dispatch(context.Background(), actor, contract.Request{
			AddonID: addonID, OperationID: fmt.Sprintf("page-%d", seq), Generation: 1, Action: "read", Arguments: raw,
		})
		Expect(err).NotTo(HaveOccurred())
		var s status
		Expect(json.Unmarshal(res.Payload, &s)).To(Succeed())
		return s
	}

	// peek has the add-on call one tool and returns what it got, or its
	// refusals.
	peek := func(name string) string {
		GinkgoHelper()
		seq++
		raw, _ := json.Marshal(map[string]any{"tool": "peek", "name": name})
		res, err := app.AddonGateway().Dispatch(context.Background(), actor, contract.Request{
			AddonID: addonID, OperationID: fmt.Sprintf("page-%d", seq), Generation: 1, Action: "read", Arguments: raw,
		})
		if err != nil {
			return strings.Join(use(map[string]any{"tool": "status"}).Refusals, "; ")
		}
		return string(res.Payload)
	}

	BeforeAll(func() {
		dir := GinkgoT().TempDir()
		root = filepath.Join(dir, "addons")
		// The connection of the person is the real Telegram runtime over a
		// Bot API of this process.
		bot = newFakeBot()
		DeferCleanup(bot.srv.Close)
		DeferCleanup(application.UseConnectorTransportForTests(studiobot.NewBotTransport(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})))
		// Package directories are read-only; restore permissions before removal.
		DeferCleanup(func() {
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.IsDir() {
					_ = os.Chmod(p, 0o700) // #nosec G302 -- a directory of this test
				}
				return nil
			})
		})
		models, backends := filepath.Join(dir, "models"), filepath.Join(dir, "backends")
		Expect(os.MkdirAll(models, 0o750)).To(Succeed())
		Expect(os.MkdirAll(backends, 0o750)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(models, "test-model.yaml"), []byte("name: test-model\nbackend: llama-cpp\ncontext_size: 32768\nparameters:\n  model: test-model.gguf\n"), 0o600)).To(Succeed())
		state, err := system.GetSystemState(system.WithBackendPath(backends), system.WithModelPath(models))
		Expect(err).NotTo(HaveOccurred())

		exe, err := os.ReadFile(binary)
		Expect(err).NotTo(HaveOccurred())
		var manifest struct {
			FeatureLevel uint64         `json:"featureLevel"`
			Capabilities map[string]any `json:"capabilities"`
		}
		raw, err := os.ReadFile("../../../addons/internal/hostopsdemo/manifest.json")
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(raw, &manifest)).To(Succeed())
		lib, err := cluster.NewLibrary(binary)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(lib.Close)
		Expect(lib.Add(cluster.Package{ID: addonID, Version: "0.1.0", Capabilities: manifest.Capabilities, Executable: addonID, Binary: exe, FeatureLevel: manifest.FeatureLevel}, GinkgoT().TempDir())).To(Succeed())

		ctx, cancel := context.WithCancel(context.Background())
		app, err = application.New(
			config.WithContext(ctx), config.WithSystemState(state), config.WithDataPath(dir),
			config.WithDynamicConfigDir(filepath.Join(dir, "config")),
			config.WithAuthEnabled(true), config.WithAuthDatabaseURL(filepath.Join(dir, "auth.db")), config.WithAuthAPIKeyHMACSecret(hmacSecret),
			config.WithAddonHostOps(map[string][]string{addonID: {"delegation.", "connector.", "model.", "agent.", "conversation.", "tool.", contract.WorkspaceExportChatOp}}),
			config.WithAddons(config.AddonConfig{
				Enabled: true, InstanceID: "owner", OwnerID: "owner", OwnerAddress: "https://owner.example", StorageID: "local",
				Root: root, ListenAddress: "127.0.0.1:0", Transport: ownerCarrier(),
				Host: contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 1, DataFormat: 1, FeatureLevel: contract.HostFeatureLevel, OS: goruntime.GOOS, Arch: goruntime.GOARCH},
			}),
		)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() {
			Expect(app.Shutdown()).To(Succeed())
			cancel()
		})
		web, err = httpapi.API(app)
		Expect(err).NotTo(HaveOccurred())
		// The chats reach the model through this transport.
		model = &scriptedModel{}
		app.StudioProvider().Transport().SetHandler(model)

		db := app.AuthDB()
		Expect(db.Create(&auth.User{ID: alice, Email: "alice@example.test", Name: alice, Provider: auth.ProviderLocal, Role: auth.RoleAdmin, Status: auth.StatusActive}).Error).To(Succeed())
		session, err = auth.CreateSession(db, alice, hmacSecret)
		Expect(err).NotTo(HaveOccurred())
		_, key, err := auth.CreateAPIKey(db, alice, "agent", auth.RoleAdmin, hmacSecret, nil)
		Expect(err).NotTo(HaveOccurred())
		actor = contract.Actor{UserID: alice, CredentialID: "key:" + key.ID, Mode: auth.AddonModeNamedUser}

		Expect(app.AddonSources().Save(ctx, actor, catalog.Source{ID: "local", Name: "Local", URL: lib.URL(), Enabled: true, AllowLoopbackHTTP: true})).To(Succeed())
		_, err = app.AddonSources().Refresh(ctx, "local")
		Expect(err).NotTo(HaveOccurred())
		m := app.AddonManager()
		_, err = m.Submit(ctx, actor, addonsvc.LifecycleCommand{OperationID: "install", AddonID: addonID, Action: "install", SourceID: "local", Version: "0.1.0"})
		Expect(err).NotTo(HaveOccurred())
		_, err = m.Submit(ctx, actor, addonsvc.LifecycleCommand{OperationID: "enable", AddonID: addonID, Action: "enable", Generation: 1})
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() string {
			list, err := m.Apps(context.Background(), actor)
			if err != nil {
				return err.Error()
			}
			for _, a := range list {
				if a.ID == addonID {
					return a.State
				}
			}
			return "absent"
		}, 30*time.Second, 100*time.Millisecond).Should(Equal("running"))
	})

	// agent creates a saved agent of the person that has the add-on, with the
	// built-in grants.
	agent := func(name string, grants ...string) string {
		GinkgoHelper()
		code, out := send(http.MethodPost, "/api/chats/agents", map[string]any{
			"name": name, "model": "test-model", "instructions": "Handle the orders.",
			"addons": []string{addonID}, "builtins": grants,
		})
		Expect(code).To(BeNumerically("<", 300), "%v", out)
		return out["id"].(string)
	}
	// choice is what the person sees of an agent and ticks.
	choice := func(id string, tools ...string) map[string]any {
		GinkgoHelper()
		code, out := send(http.MethodGet, "/api/addons/"+addonID+"/delegation?agent="+id, nil)
		Expect(code).To(Equal(200), "%v", out)
		hashes, writes := map[string]string{}, map[string]bool{}
		for _, t := range out["toolChoices"].([]any) {
			o := t.(map[string]any)
			hashes[o["name"].(string)] = o["hash"].(string)
			writes[o["name"].(string)] = o["writes"].(bool)
		}
		Expect(writes).To(HaveKeyWithValue(ordersTool, false), "the read tool starts ticked")
		Expect(writes).To(HaveKeyWithValue(markTool, true), "the action starts unticked")
		seen := map[string]string{}
		for _, t := range tools {
			seen[t] = hashes[t]
		}
		return map[string]any{"agent": id, "agentTools": tools, "agentToolHashes": seen, "agentActs": out["toolActs"]}
	}
	// run has the add-on start the agent with no request of the person in
	// progress, and returns what the add-on and the model saw.
	run := func(agentID string) (status, []string, []string) {
		GinkgoHelper()
		model.mu.Lock()
		model.offered, model.answers = nil, nil
		model.mu.Unlock()
		use(map[string]any{"tool": "run", "agentId": agentID})
		var s status
		Eventually(func() bool { s = use(map[string]any{"tool": "status"}); return s.Done }, 60*time.Second, 100*time.Millisecond).Should(BeTrue())
		offered, answers := model.seen()
		return s, offered, answers
	}

	It("calls a read tool and an action, as the person allowed for each agent", func() {
		full := agent("Clerk", "act.addons")
		noGrant := agent("Reader")
		unticked := agent("Careful", "act.addons")
		code, out := send(http.MethodPut, "/api/addons/"+addonID+"/delegation", map[string]any{"delegatedAgents": []any{
			choice(full, ordersTool, markTool),
			choice(noGrant, ordersTool, markTool),
			choice(unticked, ordersTool),
		}, "showToolNames": true})
		Expect(code).To(Equal(200), "%v", out)
		linked := use(map[string]any{"tool": "link"})
		Expect(linked.Delegation).NotTo(BeEmpty())
		// The add-on is told which tools each agent has now: ticked, and not
		// refused by the act policy of the run.
		orders := contract.DelegationTool{Name: ordersTool, Source: contract.ToolSourceAddon, ReadOnly: true}
		mark := contract.DelegationTool{Name: markTool, Source: contract.ToolSourceAddon}
		Expect(linked.Agents).To(Equal([]contract.DelegationAgentRef{
			{ID: full, Name: "Clerk", Tools: []contract.DelegationTool{mark, orders}},
			{ID: noGrant, Name: "Reader", Tools: []contract.DelegationTool{orders}},
			{ID: unticked, Name: "Careful", Tools: []contract.DelegationTool{orders}},
		}))

		By("an agent with the act.addons grant and both tools ticked")
		s, offered, answers := run(full)
		Expect(s.Refusals).To(BeEmpty())
		Expect(s.Run).NotTo(BeNil())
		Expect(s.Run.Status).To(Equal(contract.AgentRunDone), "%+v", s.Run)
		Expect(offered).To(ContainElements(ordersTool, markTool))
		Expect(answers).To(HaveLen(2))
		Expect(answers[0]).To(ContainSubstring("A-2"), "the read tool answered")
		Expect(s.Marked).To(Equal([]string{"A-1"}), "the action ran")

		By("an agent without the grant: the read tool runs, the action is refused")
		s, _, answers = run(noGrant)
		Expect(s.Run.Status).To(Equal(contract.AgentRunDone), "%+v", s.Run)
		Expect(answers).To(HaveLen(2))
		Expect(answers[0]).To(ContainSubstring("A-2"))
		Expect(strings.ToLower(answers[1])).To(ContainSubstring("act.addons"), "the refusal names the missing grant")
		Expect(s.Marked).To(Equal([]string{"A-1"}), "nothing more was marked")

		By("an agent whose action the person did not tick: it is not offered")
		s, offered, _ = run(unticked)
		Expect(offered).To(ContainElement(ordersTool))
		Expect(offered).NotTo(ContainElement(markTool))
		Expect(s.Marked).To(Equal([]string{"A-1"}))
	})

	It("reads with a ticked tool and writes back into the person's chat", func() {
		clerk := agent("Watcher", "act.addons")
		code, out := send(http.MethodPut, "/api/addons/"+addonID+"/delegation", map[string]any{"delegatedAgents": []any{
			choice(clerk, ordersTool, markTool),
		}, "showToolNames": true, "toolCalls": true, "conversations": true})
		Expect(code).To(Equal(200), "%v", out)

		By("tool.call: the reading tool answers with no model run")
		model.mu.Lock()
		model.offered = nil
		model.mu.Unlock()
		got := peek(ordersTool)
		Expect(got).To(ContainSubstring("A-2"))
		offered, _ := model.seen()
		Expect(offered).To(BeEmpty())

		By("tool.call: the action is refused even though it is ticked")
		marked := use(map[string]any{"tool": "status"}).Marked
		Expect(peek(markTool)).To(ContainSubstring("tool.call: " + contract.HostConflict))
		Expect(use(map[string]any{"tool": "status"}).Marked).To(Equal(marked), "nothing was marked")

		By("conversation.post: the person uses a tool of the add-on in a chat")
		code, out = send(http.MethodPost, "/api/chats", map[string]any{"agent_id": clerk})
		Expect(code).To(BeNumerically("<", 300), "%v", out)
		chat := out["id"].(string)
		code, out = send(http.MethodPost, "/api/chats/"+chat+"/messages", map[string]any{"text": "watch my order"})
		Expect(code).To(Equal(200), "%v", out)
		var line map[string]any
		Eventually(func() map[string]any {
			_, out := send(http.MethodGet, "/api/chats/"+chat+"/messages", nil)
			line = nil
			list, _ := out["messages"].([]any)
			for _, m := range list {
				if m := m.(map[string]any); m["role"] == "addon" {
					line = m
				}
			}
			return line
		}, 20*time.Second, 200*time.Millisecond).ShouldNot(BeNil(), func() string {
			o, a := model.seen()
			_, msgs := send(http.MethodGet, "/api/chats/"+chat+"/messages", nil)
			return fmt.Sprintf("offered %v answers %v messages %v", o, a, msgs)
		})
		Expect(line["text"]).To(Equal("Order A-2 has shipped."))
		Expect(line["addon"]).To(HaveKeyWithValue("id", addonID))
		Expect(line["addon"]).To(HaveKeyWithValue("open", true))
	})

	It("hands a file of the run's chat to the add-on, which sends it and shows it", func() {
		courier := agent("Courier", "act.addons", "act.files", "act.spend")
		code, out := send(http.MethodPost, "/api/chats/connectors", map[string]any{
			"kind": "telegram", "name": "Phone", "token": botToken, "agent_id": courier, "enabled": true, "reply_mode": "off", "allow": []string{"11"},
		})
		Expect(code).To(BeNumerically("<", 300), "%v", out)
		phone := out["id"].(string)
		code, out = send(http.MethodPut, "/api/chats/connectors/"+phone+"/notify", map[string]any{"chat": "11"})
		Expect(code).To(Equal(200), "%v", out)
		// The add-on sends the file with no purpose, which goes to a default
		// connection. A new choice is not one until the person turns it on.
		code, out = send(http.MethodPut, "/api/addons/"+addonID+"/delegation", map[string]any{"connections": []any{
			map[string]any{"binding": phone, "default": true, "purposes": []string{"questions", "results"}},
		}, "delegatedAgents": []any{
			choice(courier, attachTool, "write_file"),
		}, "showToolNames": true})
		Expect(code).To(Equal(200), "%v", out)
		use(map[string]any{"tool": "link"})
		model.mu.Lock()
		model.files = true
		model.mu.Unlock()

		s, offered, answers := run(courier)
		Expect(s.Refusals).To(BeEmpty())
		Expect(s.Run.Status).To(Equal(contract.AgentRunDone), "%+v", s.Run)
		Expect(offered).To(ContainElements(attachTool, "write_file"))
		Expect(answers).To(HaveLen(4), "%q", answers)

		By("a file of the chat folder: the add-on has the bytes")
		Expect(answers[1]).To(ContainSubstring(`report.txt`), "%q", answers)
		Expect(answers[1]).NotTo(ContainSubstring("refused"), "%q", answers)
		var kept []string
		Expect(filepath.WalkDir(filepath.Join(root, "data", addonID), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				kept = append(kept, p)
			}
			return err
		})).To(Succeed())
		Expect(kept).To(HaveLen(1), "only the file of the chat")
		Expect(os.ReadFile(kept[0])).To(Equal([]byte("the report of the day")))

		By("and the notification carries them")
		Eventually(func() []botUpload { _, files := bot.sent(); return files }, 20*time.Second, 100*time.Millisecond).Should(Equal([]botUpload{
			{Chat: "11", Name: "report.txt", Data: []byte("the report of the day")},
		}))

		By("a file of the home: refused, and nothing is sent")
		Expect(answers[3]).To(ContainSubstring(outside), "%q", answers)
		Consistently(func() int { _, files := bot.sent(); return len(files) }, time.Second, 100*time.Millisecond).Should(Equal(1))
		texts, _ := bot.sent()
		Expect(texts).To(HaveLen(1), "one message, of the first file: %q", texts)
		Expect(strings.Join(texts, " ")).NotTo(ContainSubstring("private"))

		By("the person downloads the file that the page reads")
		code, out = send(http.MethodPost, "/api/addons/dispatch", map[string]any{
			"operationId": "op-file-1", "addonId": addonID, "generation": 1, "action": "read",
			"arguments": map[string]any{"tool": "file", "name": "report.txt"},
		})
		Expect(code).To(Equal(200), "%v", out)
		outputs, _ := out["outputs"].([]any)
		Expect(outputs).To(HaveLen(1), "%v", out)
		id := outputs[0].(map[string]any)["handle"].(string)
		Eventually(func() any {
			_, info := send(http.MethodGet, "/api/addons/artifacts/"+id, nil)
			return info["state"]
		}, 20*time.Second, 100*time.Millisecond).Should(Equal("complete"))
		code, body := download(id)
		Expect(code).To(Equal(200), "%s", body)
		Expect(body).To(Equal([]byte("the report of the day")))
	})
})
