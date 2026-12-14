package studio_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing/iotest"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/mudler/LocalAI/addons/telegram/transport"
	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/delegations"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/session"
	"github.com/mudler/LocalAI/core/services/studio/store"
	"github.com/mudler/LocalAI/core/services/studio/workspace"
	"github.com/mudler/LocalAI/core/services/studio/workspace/blob"
	"github.com/mudler/LocalAI/core/services/studio/workspace/jsonstore"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/tests/studiobot"
)

// callLog records the sends of a connector manager in order, and can hold the
// file sends back.
type callLog struct {
	studio.ConnectorTransport
	mu    sync.Mutex
	calls []contract.ConnectorRequest
	hold  chan struct{}
}

func (l *callLog) Call(ctx context.Context, s studio.ConnectorCallScope, r contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	if r.Op == contract.ConnectorOpSend || r.Op == contract.ConnectorOpSendFile {
		l.mu.Lock()
		l.calls = append(l.calls, r)
		hold := l.hold
		l.mu.Unlock()
		if hold != nil && r.Op == contract.ConnectorOpSendFile {
			<-hold
		}
	}
	return l.ConnectorTransport.Call(ctx, s, r)
}

// sends are the texts and file names, in the order they went to the add-on.
func (l *callLog) sends() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, r := range l.calls {
		if r.Op == contract.ConnectorOpSendFile {
			out = append(out, "file "+r.Transfer.Name+" "+r.Transfer.MIME+" to "+r.Chat)
			continue
		}
		out = append(out, "text "+r.Text)
	}
	return out
}

// flakyBindings cannot read a binding while broken.
type flakyBindings struct {
	connectors.Store
	broken atomic.Bool
}

func (f *flakyBindings) GetBinding(ctx context.Context, id string) (connectors.Binding, error) {
	if f.broken.Load() {
		return connectors.Binding{}, errors.New("the database is away")
	}
	return f.Store.GetBinding(ctx, id)
}

// badToken gives bindings with a token that cannot be read while broken. Only
// the manager that holds it sees the bad token.
type badToken struct {
	connectors.Store
	broken atomic.Bool
}

func (f *badToken) GetBinding(ctx context.Context, id string) (connectors.Binding, error) {
	b, err := f.Store.GetBinding(ctx, id)
	if f.broken.Load() {
		b.Token = []byte("not a sealed token")
	}
	return b, err
}

// failingAppend refuses to keep the line of an add-on.
type failingAppend struct{ store.Store }

func (f failingAppend) AppendEntry(ctx context.Context, conv string, e session.Entry) (int64, error) {
	if e.Role == session.RoleAddon {
		return 0, errors.New("the disk is full")
	}
	return f.Store.AppendEntry(ctx, conv, e)
}

// brokenSpool gives copies whose reading stops with an error.
type brokenSpool struct{ blob.Spool }

func (b brokenSpool) Stream(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := b.Spool.Stream(ctx, key)
	if err != nil {
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(r, iotest.ErrReader(errors.New("the storage is away"))), r}, nil
}

var _ = Describe("files of add-on messages on a connection", func() {
	ctx := context.Background()

	type rig struct {
		r   *connRig
		bot *scriptedBot
		log *callLog
		b   connectors.Binding
		st  *delegations.FileStore
	}
	setupWith := func(in studio.ConnectorInput, kind func(*studiobot.Addon), deps func(*studio.Deps), options ...func(*studio.ConnectorOptions)) rig {
		sh, bot := newShared(), newScriptedBot()
		st, err := delegations.NewFileStore("")
		Expect(err).NotTo(HaveOccurred())
		sh.deps = func(d *studio.Deps) {
			d.AddonDelegations = st
			if deps != nil {
				deps(d)
			}
		}
		addon := studiobot.Telegram(&transport.API{BaseURL: bot.srv.URL, Client: bot.srv.Client()})
		if kind != nil {
			kind(&addon)
		}
		log := &callLog{}
		r := newConnRigOpts(sh, connStore(), studiobot.NewTransport(addon), connSay("Hello."), nil, func(o *studio.ConnectorOptions) {
			o.AddonActions, o.OutboxPoll = st, 10*time.Millisecond
			for _, opt := range options {
				opt(o)
			}
			log.ConnectorTransport = o.Transport
			o.Transport = log
		})
		r.bot = bot
		in.Allow, in.NotifyChat = []string{"11"}, "11"
		return rig{r: r, bot: bot, log: log, b: r.bind(in), st: st}
	}
	setup := func() rig { return setupWith(studio.ConnectorInput{}, nil, nil) }
	// stage makes the copy that the host makes before it posts.
	stage := func(x rig, name string, body []byte) connectors.OutboundFile {
		key, size, err := x.r.sh.files.StageFile(ctx, strings.NewReader(string(body)), 1<<30)
		Expect(err).NotTo(HaveOccurred())
		return connectors.OutboundFile{Name: name, MIME: "application/octet-stream", Key: key, Size: size}
	}
	gone := func(x rig, f connectors.OutboundFile) func() bool {
		return func() bool {
			rd, err := x.r.sh.files.OpenStaged(ctx, f.Key)
			if err == nil {
				_ = rd.Close()
				return false
			}
			return errors.Is(err, workspace.ErrNotFound)
		}
	}
	there := func(x rig, f connectors.OutboundFile) {
		rd, err := x.r.sh.files.OpenStaged(ctx, f.Key)
		Expect(err).NotTo(HaveOccurred())
		got, err := io.ReadAll(rd)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).NotTo(BeEmpty())
		_ = rd.Close()
	}
	notify := func(x rig, text string, files ...connectors.OutboundFile) (bool, []contract.MessageFileResult, error) {
		return x.r.conns.PostAddonMessage(ctx, x.b.ID, text, nil, "", files, nil)
	}
	fill := func(x rig, n int) {
		for range n {
			_, _, err := notify(x, "m")
			Expect(err).NotTo(HaveOccurred())
		}
	}
	sending := func(name string) contract.MessageFileResult {
		return contract.MessageFileResult{Name: name, State: contract.MessageFileSending}
	}
	named := func(name, reason string) contract.MessageFileResult {
		return contract.MessageFileResult{Name: name, State: contract.MessageFileNamed, Reason: reason}
	}

	DescribeTable("drops a targeted notification after the connection is revoked", func(n int) {
		x := setup()
		fill(x, n)
		f := stage(x, "a.txt", []byte("a"))
		var revoked atomic.Bool
		check := func(context.Context) bool { return !revoked.Load() }
		queued, _, err := x.r.conns.PostCheckedAddonMessage(ctx, x.b.ID, "update", nil, "", []connectors.OutboundFile{f}, nil, "11", check)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(Equal(n == 20))
		revoked.Store(true)
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the copy to go", gone(x, f))
		Expect(x.log.sends()).To(HaveLen(20))
		Expect(x.bot.sentFiles()).To(BeEmpty())
	}, Entry("while the text waits", 20), Entry("while only the file waits", 19))

	It("sends the text, then each file in order with its name, type and bytes", func() {
		x := setup()
		big := strings.Repeat("0123456789abcdef", (6<<20)/16)
		a, b := stage(x, "build.log", []byte(big)), stage(x, "shot.png", []byte("\x89PNG\r\n\x1a\npixels"))
		queued, results, err := notify(x, "The build is done.", a, b)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeFalse())
		Expect(results).To(Equal([]contract.MessageFileResult{sending("build.log"), sending("shot.png")}))
		waitFor("the files", func() bool { return len(x.bot.sentFiles()) == 2 })
		Expect(x.log.sends()).To(Equal([]string{"text The build is done.",
			"file build.log text/plain to 11", "file shot.png image/png to 11"}))
		Expect(x.bot.sentFiles()[0].Name).To(Equal("build.log"))
		Expect(string(x.bot.sentFiles()[0].Data)).To(Equal(big))
		Expect(string(x.bot.sentFiles()[1].Data)).To(Equal("\x89PNG\r\n\x1a\npixels"))
		waitFor("the copies to go", func() bool { return gone(x, a)() && gone(x, b)() })
		Expect(x.r.sh.transfers.Live()).To(BeZero())
		Expect(x.r.logs.String()).NotTo(ContainSubstring("build.log"), "the audit holds no name")
	})

	It("delivers two messages with the same bytes", func() {
		x := setup()
		a, b := stage(x, "a.txt", []byte("same")), stage(x, "a.txt", []byte("same"))
		_, _, err := notify(x, "one", a)
		Expect(err).NotTo(HaveOccurred())
		_, _, err = notify(x, "two", b)
		Expect(err).NotTo(HaveOccurred())
		waitFor("both files", func() bool { return len(x.bot.sentFiles()) == 2 })
		Expect(string(x.bot.sentFiles()[1].Data)).To(Equal("same"))
	})

	It("names a file for the first reason that holds", func() {
		page := []byte("<!DOCTYPE html><html><script></script></html>")
		x := setup()
		off := x.b
		off.FilesOff = true
		send, res := x.r.conns.PlanFilesForTest(ctx, off, []connectors.OutboundFile{stage(x, "x.html", page)})
		Expect(send).To(BeEmpty())
		Expect(res).To(Equal([]contract.MessageFileResult{named("x.html", contract.FileReasonTurnedOff)}))

		small := x.b
		small.FileSendMax = 100
		ok := stage(x, "ok.log", []byte(strings.Repeat("a", 90)))
		send, res = x.r.conns.PlanFilesForTest(ctx, small, []connectors.OutboundFile{
			stage(x, "page.html", page),
			stage(x, "fix.diff", []byte("diff")),
			stage(x, "notes.txt", page),
			stage(x, "big.html", []byte(strings.Repeat("a", 101))),
			stage(x, "big.txt", []byte(strings.Repeat("a", 101))),
			ok,
			stage(x, "b.txt", []byte(strings.Repeat("b", 100))),
			stage(x, "c.txt", []byte(strings.Repeat("c", 100))),
			stage(x, "d.txt", []byte(strings.Repeat("d", 11))),
			{Name: "lost.txt", Key: strings.Repeat("0", 32), Size: 3},
		})
		Expect(res).To(Equal([]contract.MessageFileResult{
			named("page.html", contract.FileReasonType),
			named("fix.diff", contract.FileReasonType),
			named("notes.txt", contract.FileReasonType),
			named("big.html", contract.FileReasonType),
			named("big.txt", contract.FileReasonTooLarge),
			sending("ok.log"), sending("b.txt"), sending("c.txt"),
			named("d.txt", contract.FileReasonLimit),
			named("lost.txt", contract.FileReasonUnavailable),
		}))
		Expect(send).To(HaveLen(3))
		Expect(send[0].Key).To(Equal(ok.Key))
		Expect(send[0].MIME).To(Equal("text/plain"))
	})

	It("judges a copy that is too large by its size, without reading it", func() {
		x := setup()
		small := x.b
		small.FileSendMax = 100
		// A key with no copy: reading it would make the file unavailable.
		missing := func(name string, size int64) connectors.OutboundFile {
			return connectors.OutboundFile{Name: name, Key: strings.Repeat("0", 32), Size: size}
		}
		_, res := x.r.conns.PlanFilesForTest(ctx, small, []connectors.OutboundFile{
			missing("big.txt", 101),
			stage(x, "a.txt", []byte(strings.Repeat("a", 100))),
			stage(x, "b.txt", []byte(strings.Repeat("b", 100))),
			stage(x, "c.txt", []byte(strings.Repeat("c", 100))),
			missing("over.txt", 1),
			missing("empty.txt", 0),
		})
		Expect(res).To(Equal([]contract.MessageFileResult{
			named("big.txt", contract.FileReasonTooLarge),
			sending("a.txt"), sending("b.txt"), sending("c.txt"),
			named("over.txt", contract.FileReasonLimit),
			named("empty.txt", contract.FileReasonUnavailable),
		}))
	})

	It("sends no file that it could not read to the end of its start", func() {
		blobs, err := blob.NewFS(filepath.Join(GinkgoT().TempDir(), "blobs"))
		Expect(err).NotTo(HaveOccurred())
		ws, err := jsonstore.New(filepath.Join(GinkgoT().TempDir(), "workspace"), blobs, jsonstore.Options{Admin: files.AdminPrincipal})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _ = ws.Close() })
		spool := brokenSpool{blob.NewFSSpool(filepath.Join(GinkgoT().TempDir(), "spool"))}
		broken := files.New(ws, files.WithBlobs(blobs), files.WithSpool(spool))
		x := setupWith(studio.ConnectorInput{}, nil, func(d *studio.Deps) { d.Files = broken })
		key, size, err := broken.StageFile(ctx, strings.NewReader("   "), 100)
		Expect(err).NotTo(HaveOccurred())
		_, res := x.r.conns.PlanFilesForTest(ctx, x.b, []connectors.OutboundFile{{Name: "a.txt", Key: key, Size: size}})
		Expect(res).To(Equal([]contract.MessageFileResult{named("a.txt", contract.FileReasonUnavailable)}))
	})

	utf16 := func(text string, big bool) []byte {
		out := []byte{0xff, 0xfe}
		if big {
			out = []byte{0xfe, 0xff}
		}
		for _, r := range text {
			lo, hi := byte(r), byte(r>>8)
			if big {
				lo, hi = hi, lo
			}
			out = append(out, lo, hi)
		}
		return out
	}
	const script = "<script>alert(1)</script>"
	DescribeTable("sends no page, however it starts",
		func(body []byte) {
			x := setup()
			_, res := x.r.conns.PlanFilesForTest(ctx, x.b, []connectors.OutboundFile{stage(x, "a.txt", body)})
			Expect(res).To(Equal([]contract.MessageFileResult{named("a.txt", contract.FileReasonType)}))
		},
		Entry("a UTF-8 BOM and a doctype", []byte("\xef\xbb\xbf<!DOCTYPE html>"+script)),
		Entry("a meta tag", []byte(`<meta charset="utf-8">`+script)),
		Entry("an image with a handler", []byte(`<img src=x onerror=alert(1)>`)),
		Entry("XHTML", []byte(`<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml">`+script+`</html>`)),
		Entry("XHTML under a prefix", []byte(`<?xml version="1.0"?><h:p xmlns:h="http://www.w3.org/1999/xhtml"/>`)),
		Entry("UTF-16, little endian", utf16("<img src=x onerror=alert(1)>", false)),
		Entry("UTF-16, big endian", utf16("  <script>x</script>", true)),
		Entry("whitespace and comments first", []byte("\n\t <!-- a --> <!----> <IMG src=x onerror=alert(1)>")),
		Entry("a long comment first", []byte("<!--"+strings.Repeat("a", 9000)+"--><svg onload=alert(1)>")),
		Entry("much whitespace first", []byte(strings.Repeat(" ", 9000)+"<iframe src=x>")),
		Entry("a comment that only a browser would end here", []byte("<!--!>x --><img src=x onerror=alert(1)>")),
		Entry("a comment ended with a bang", []byte("<!-- a --!><img src=x onerror=alert(1)>")),
		Entry("a doctype of an SVG picture", []byte(`<!DOCTYPE svg><svg onload="alert(1)"/>`)),
		Entry("another tag before a script", []byte("<p>hi</p>"+script)),
	)

	DescribeTable("sends text that only quotes markup",
		func(body []byte) {
			x := setup()
			_, res := x.r.conns.PlanFilesForTest(ctx, x.b, []connectors.OutboundFile{stage(x, "a.log", body)})
			Expect(res).To(Equal([]contract.MessageFileResult{sending("a.log")}))
		},
		Entry("a log with a script on a later line", []byte("GET / 200\n"+script+"\n<html>\n")),
		Entry("a log with a BOM", []byte("\xef\xbb\xbfGET /\n"+script)),
		Entry("a log with a priority", []byte("<13>Dec 10 host app: started")),
		Entry("XML data", []byte(`<?xml version="1.0"?><address><street>a</street></address>`)),
		Entry("UTF-16 text", utf16("GET / 200\n<script>", false)),
	)

	It("names every file on a kind that sends none", func() {
		x := setupWith(studio.ConnectorInput{}, func(a *studiobot.Addon) { a.Files = &contract.ConnectorFiles{Receive: a.Files.Receive} }, nil)
		f := stage(x, "a.txt", []byte("a"))
		_, res, err := notify(x, "hi", f)
		Expect(err).NotTo(HaveOccurred())
		Expect(res).To(Equal([]contract.MessageFileResult{named("a.txt", contract.FileReasonNoAbility)}))
		waitFor("the message", func() bool { return len(x.bot.answers()) == 1 })
		Expect(x.bot.answers()[0]).To(Equal("hi\nNot sent here: a.txt"))
		there(x, f) // the host deletes what nothing took
	})

	It("keeps to the types that the kind declares", func() {
		x := setupWith(studio.ConnectorInput{}, func(a *studiobot.Addon) {
			a.Files = &contract.ConnectorFiles{Send: &contract.FileAbility{MaxBytes: 1 << 20, Types: []string{"image/*"}}}
		}, nil)
		_, res := x.r.conns.PlanFilesForTest(ctx, x.b, []connectors.OutboundFile{stage(x, "a.txt", []byte("a")), stage(x, "a.png", []byte("\x89PNG\r\n\x1a\n"))})
		Expect(res).To(Equal([]contract.MessageFileResult{named("a.txt", contract.FileReasonType), sending("a.png")}))
	})

	It("names the files that do not go in one line, in a second message when the text is full", func() {
		x := setup()
		_, _, err := notify(x, "short", stage(x, "a.html", []byte("a")), stage(x, "b.patch", []byte("b")))
		Expect(err).NotTo(HaveOccurred())
		Expect(x.log.sends()).To(Equal([]string{"text short\nNot sent here: a.html, b.patch"}))
		long := strings.Repeat("é", contract.MaxNotifyText-5)
		Expect(utf8.RuneCountInString(long)).To(BeNumerically("<=", contract.MaxNotifyText))
		_, _, err = notify(x, long, stage(x, "c.html", []byte("c")), stage(x, "ok.txt", []byte("ok")))
		Expect(err).NotTo(HaveOccurred())
		waitFor("the file", func() bool { return len(x.log.sends()) == 4 })
		Expect(x.log.sends()[1:]).To(Equal([]string{"text " + long, "text Not sent here: c.html", "file ok.txt text/plain to 11"}))
	})

	It("returns before a transfer", func() {
		x := setup()
		hold := make(chan struct{})
		x.log.hold = hold
		release := sync.OnceFunc(func() { close(hold) })
		DeferCleanup(release)
		done := make(chan struct{})
		f := stage(x, "a.txt", []byte("a"))
		go func() {
			defer GinkgoRecover()
			defer close(done)
			_, _, err := notify(x, "hi", f)
			Expect(err).NotTo(HaveOccurred())
		}()
		Eventually(done).Should(BeClosed())
		Expect(x.bot.sentFiles()).To(BeEmpty())
		release()
		waitFor("the file", func() bool { return len(x.bot.sentFiles()) == 1 })
	})

	It("keeps a file in the queue while the minute is full and sends it later", func() {
		x := setup()
		fill(x, 19)
		f := stage(x, "a.txt", []byte("a"))
		queued, res, err := notify(x, "the twentieth", f)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeFalse())
		Expect(res).To(Equal([]contract.MessageFileResult{sending("a.txt")}))
		Consistently(x.bot.sentFiles, "200ms").Should(BeEmpty())
		Expect(x.r.conns.Queued(x.b.ID)).To(Equal(1))
		there(x, f)
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the file", func() bool { return len(x.bot.sentFiles()) == 1 })
		waitFor("the copy to go", gone(x, f))
	})

	It("says in the chat that a file was refused", func() {
		x := setup()
		x.bot.setFail("sendDocument", func() (int, string) {
			return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: no rights to send"}`
		})
		f := stage(x, "a.txt", []byte("a"))
		_, _, err := notify(x, "hi", f)
		Expect(err).NotTo(HaveOccurred())
		waitFor("the note", func() bool { return len(x.bot.answers()) == 2 })
		Expect(x.bot.answers()[1]).To(ContainSubstring("a.txt"))
		Expect(x.bot.answers()[1]).To(ContainSubstring("no rights to send"))
		waitFor("the copy to go", gone(x, f))
	})

	It("sends no file after a text that failed, at once or from the queue", func() {
		x := setup()
		fail := func() {
			x.bot.setFail("sendMessage", func() (int, string) {
				return http.StatusBadRequest, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`
			})
		}
		fail()
		f := stage(x, "a.txt", []byte("a"))
		_, res, err := notify(x, "hi", f)
		Expect(err).To(HaveOccurred())
		Expect(res).To(BeNil())
		Expect(gone(x, f)()).To(BeTrue())

		x.bot.setFail("sendMessage", nil)
		fill(x, 19)
		g := stage(x, "b.txt", []byte("b"))
		queued, _, err := notify(x, "later", g)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeTrue())
		fail()
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the copy to go", gone(x, g))
		Expect(x.r.conns.Queued(x.b.ID)).To(BeZero())
		Expect(x.log.sends()).NotTo(ContainElement(HavePrefix("file ")))
	})

	It("releases the copies when the queue is full", func() {
		x := setup()
		fill(x, 20+100-1)
		f := stage(x, "a.txt", []byte("a"))
		_, _, err := notify(x, "hi", f)
		Expect(err).To(MatchError(studio.ErrOutboxFull))
		Expect(gone(x, f)()).To(BeTrue())
		Expect(x.r.conns.Queued(x.b.ID)).To(Equal(99))
	})

	DescribeTable("sends no queued file once the connection no longer takes it, and releases it",
		func(change func(*connectors.Binding)) {
			x := setup()
			fill(x, 19)
			f := stage(x, "a.txt", []byte("a"))
			_, _, err := notify(x, "hi", f)
			Expect(err).NotTo(HaveOccurred())
			b, err := x.r.store.GetBinding(ctx, x.b.ID)
			Expect(err).NotTo(HaveOccurred())
			change(&b)
			Expect(x.r.store.PutBinding(ctx, b)).To(Succeed())
			x.r.sh.clock.Advance(61 * time.Second)
			waitFor("the copy to go", gone(x, f))
			Expect(x.log.sends()).NotTo(ContainElement(HavePrefix("file ")))
			Expect(x.log.sends()).NotTo(ContainElement(ContainSubstring("a.txt")), "no note")
		},
		Entry("it is turned off", func(b *connectors.Binding) { b.Enabled = false }),
		Entry("the person turned files off", func(b *connectors.Binding) { b.FilesOff = true }),
		Entry("it is someone else's", func(b *connectors.Binding) { b.Owner = "bob" }),
	)

	It("says in the chat that a file was not sent when the connection cannot be read", func() {
		x := setup()
		flaky := &flakyBindings{Store: x.r.store}
		m, err := studio.NewConnectors(x.r.svc, studio.ConnectorOptions{Store: flaky, Transport: x.log, Clock: x.r.sh.clock.Now, OutboxPoll: 10 * time.Millisecond})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		for range 19 {
			_, _, err := m.PostAddonMessage(ctx, x.b.ID, "m", nil, "", nil, nil)
			Expect(err).NotTo(HaveOccurred())
		}
		f := stage(x, "a.txt", []byte("a"))
		_, _, err = m.PostAddonMessage(ctx, x.b.ID, "hi", nil, "", []connectors.OutboundFile{f}, nil)
		Expect(err).NotTo(HaveOccurred())
		flaky.broken.Store(true)
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the copy to go", gone(x, f))
		waitFor("the note", func() bool { return len(x.bot.answers()) == 21 })
		Expect(x.bot.answers()[20]).To(ContainSubstring("a.txt"))
		Expect(x.bot.sentFiles()).To(BeEmpty())
	})

	// The host puts the stored token in every call, so with one it cannot read
	// nothing reaches the platform: the note can only be tried. The bad token is
	// not stored: the poll loop of the connection would switch the binding off,
	// and a queued file of a binding that is off is dropped with no note.
	It("tries to say that a file was not sent when the token cannot be read", func() {
		x := setup()
		bad := &badToken{Store: x.r.store}
		m, err := studio.NewConnectors(x.r.svc, studio.ConnectorOptions{Store: bad, Transport: x.log, Clock: x.r.sh.clock.Now, OutboxPoll: 10 * time.Millisecond})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(m.Close)
		for range 19 {
			_, _, err := m.PostAddonMessage(ctx, x.b.ID, "m", nil, "", nil, nil)
			Expect(err).NotTo(HaveOccurred())
		}
		f := stage(x, "a.txt", []byte("a"))
		_, _, err = m.PostAddonMessage(ctx, x.b.ID, "hi", nil, "", []connectors.OutboundFile{f}, nil)
		Expect(err).NotTo(HaveOccurred())
		bad.broken.Store(true)
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the copy to go", gone(x, f))
		waitFor("the note", func() bool { return len(x.log.sends()) == 21 })
		Expect(x.log.sends()[20]).To(ContainSubstring("a.txt"))
		Expect(x.bot.sentFiles()).To(BeEmpty())
	})

	It("drains the queued files without the loops of the connections, as an add-on owner does", func() {
		x := setup()
		o := studio.ConnectorOptions{Store: x.r.store, Transport: x.log, Clock: x.r.sh.clock.Now, OutboxPoll: 10 * time.Millisecond}
		owner, err := studio.NewConnectors(x.r.svc, o)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(owner.Close)
		for range 20 {
			_, _, err := owner.PostAddonMessage(ctx, x.b.ID, "m", nil, "", nil, nil)
			Expect(err).NotTo(HaveOccurred())
		}
		f := stage(x, "a.txt", []byte("a"))
		queued, _, err := owner.PostAddonMessage(ctx, x.b.ID, "hi", nil, "", []connectors.OutboundFile{f}, nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(queued).To(BeTrue())
		x.r.sh.clock.Advance(61 * time.Second)
		waitFor("the file", func() bool { return len(x.bot.sentFiles()) == 1 })
		waitFor("the copy to go", gone(x, f))
	})

	Describe("in a conversation", func() {
		chatOf := func(x rig) (studio.AddonPlace, string) {
			x.bot.say(1, 11, "Ada", "ada", "hi")
			waitFor("the answer", func() bool { return len(x.bot.answers()) >= 1 })
			var id string
			waitFor("the idle chat", func() bool {
				chats, err := x.r.svc.List(ctx, alice, 10)
				Expect(err).NotTo(HaveOccurred())
				if len(chats) == 0 {
					return false
				}
				id = chats[0].ID
				return !turn(x.r.svc, alice, id).Running
			})
			p, err := x.r.svc.AddonConversationPlace(ctx, alice, id)
			Expect(err).NotTo(HaveOccurred())
			Expect(p.Binding).NotTo(BeNil())
			return p, id
		}
		post := func(p studio.AddonPlace, f ...connectors.OutboundFile) studio.AddonPost {
			return studio.AddonPost{Place: p, AddonID: "notes", Notification: delegations.NewToken(), Text: "Here.", Files: f}
		}

		It("sends to the chat of the conversation, and to nobody else", func() {
			x := setup()
			p, _ := chatOf(x)
			f := stage(x, "a.txt", []byte("a"))
			_, res, err := x.r.svc.PostAddonConversation(ctx, "bob", post(p, f))
			Expect(err).To(HaveOccurred())
			Expect(res).To(BeNil())
			Expect(x.log.sends()).To(HaveLen(1), "only the answer of the agent")

			_, res, err = x.r.svc.PostAddonConversation(ctx, alice, post(p, f))
			Expect(err).NotTo(HaveOccurred())
			Expect(res).To(Equal([]contract.MessageFileResult{sending("a.txt")}))
			waitFor("the file", func() bool { return len(x.bot.sentFiles()) == 1 })
			Expect(x.log.sends()[2]).To(Equal("file a.txt text/plain to 11"))
		})

		DescribeTable("drops a queued conversation post when access ends", func(n int, revoked string) {
			var denied atomic.Bool
			x := setupWith(studio.ConnectorInput{}, nil, func(d *studio.Deps) {
				d.Users = func(_ context.Context, id string) (*auth.User, error) { return &auth.User{ID: id}, nil }
				d.Allowed = func(_ *auth.User, feature string) bool { return !denied.Load() || feature != revoked }
			}, func(o *studio.ConnectorOptions) {
				o.Access = func(_ context.Context, _, addonID string) error {
					if denied.Load() && addonID == revoked {
						return connectors.ErrForbidden
					}
					return nil
				}
			})
			p, id := chatOf(x)
			now := x.r.sh.clock.Now()
			d, err := x.st.SetAgents(ctx, alice, "notes", nil, now, delegations.AllowConversations())
			Expect(err).NotTo(HaveOccurred())
			rec, err := x.st.Conversation(ctx, d, id, now)
			Expect(err).NotTo(HaveOccurred())
			fill(x, n)
			f := stage(x, "a.txt", []byte("a"))
			msg := post(p, f)
			msg.Handle = rec.Handle
			queued, _, err := x.r.svc.PostAddonConversation(ctx, alice, msg)
			Expect(err).NotTo(HaveOccurred())
			Expect(queued).To(Equal(n == 20))
			if revoked == "consent" {
				_, err = x.st.SetAgents(ctx, alice, "notes", nil, now.Add(time.Second))
				Expect(err).NotTo(HaveOccurred())
			} else {
				denied.Store(true)
			}
			x.r.sh.clock.Advance(61 * time.Second)
			waitFor("the copy to go", gone(x, f))
			Expect(x.log.sends()).To(HaveLen(21))
			Expect(x.bot.sentFiles()).To(BeEmpty())
		},
			Entry("consent revoked while the text waits", 20, "consent"),
			Entry("consent revoked while only the file waits", 19, "consent"),
			Entry("the add-on is denied", 19, "notes"),
			Entry("chats are denied", 19, auth.FeatureChats),
			Entry("connectors are denied", 19, auth.FeatureConnectors),
		)

		It("keeps the queued files when the line cannot be written", func() {
			x := setupWith(studio.ConnectorInput{}, nil, func(d *studio.Deps) { d.Store = failingAppend{d.Store} })
			p, _ := chatOf(x)
			fill(x, 20)
			f := stage(x, "a.txt", []byte("a"))
			_, res, err := x.r.svc.PostAddonConversation(ctx, alice, post(p, f))
			Expect(err).To(MatchError(studio.ErrAddonSentNotKept))
			Expect(res).To(BeNil())
			there(x, f)
			x.r.sh.clock.Advance(61 * time.Second)
			waitFor("the file", func() bool { return len(x.bot.sentFiles()) == 1 })
		})
	})
})
