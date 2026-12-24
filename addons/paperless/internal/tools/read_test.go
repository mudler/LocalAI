// SPDX-License-Identifier: MIT
package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/paperless/internal/plapi"
	"github.com/mudler/LocalAI/addons/paperless/internal/tools"
	"github.com/mudler/LocalAI/addons/paperless/paperlesstest"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func refused(err error) {
	GinkgoHelper()
	Expect(err).To(HaveOccurred())
	Expect(errors.Is(err, protocol.ErrBadRequest)).To(BeTrue(), "%v", err)
}

func upstream(err error, status int) {
	GinkgoHelper()
	refused(err)
	up, ok := contract.UpstreamOf(err)
	Expect(ok).To(BeTrue(), "%v", err)
	Expect(up.Status).To(Equal(status))
	Expect(up.Hint).To(Equal(tools.UpstreamHint(status)))
}

func schemaOf(raw json.RawMessage) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal(raw, &m)).To(Succeed())
	return m
}

var _ = Describe("the manifest", func() {
	It("is valid for the host, declares a token and the server, and has read tools only", func() {
		b, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
		h := contract.HostCompatibility{Host: 1, API: contract.HostAPIVersion, Protocol: 1, SDK: 2, DataFormat: 1, FeatureLevel: contract.HostFeatureLevel, OS: "linux", Arch: "amd64"}
		Expect(contract.ValidateManifest(m, h)).To(Succeed())
		Expect(m.Capabilities.Tools).To(ConsistOf(tools.Declared()))
		Expect(m.Capabilities.Credentials).To(HaveLen(1))
		slot := m.Capabilities.Credentials[0]
		Expect(slot.Kind).To(Equal(contract.CredentialKindToken))
		Expect(slot.ResourceArgument).To(Equal("server"))
		// Optional: a model does not know the address of the server, and a call that named it wrongly failed as
		// "addon tool arguments are invalid". Left out, the host uses the one server of the person's connection.
		Expect(slot.ResourceOptional).To(BeTrue())
		for _, d := range m.Capabilities.ToolDefinitions {
			Expect(d.Kind).To(Equal(contract.ToolKindRead), d.Name)
			// Deferred: a chat offers the tools through the tool search. A saved agent that looks for every tool
			// there never noticed the typed Paperless tools.
			Expect(d.UIOnly || d.Shadows != "").To(BeFalse(), d.Name)
			Expect(d.Deferred).To(BeTrue(), d.Name)
			Expect(d.Description).To(ContainSubstring("text written by others"), d.Name)
			schema := schemaOf(d.InputSchema)
			props, _ := schema["properties"].(map[string]any)
			srv, _ := props["server"].(map[string]any)
			Expect(srv).To(HaveKeyWithValue("type", "string"), d.Name)
			req, _ := schema["required"].([]any)
			Expect(req).NotTo(ContainElement("server"), d.Name)
		}
		for _, n := range m.Capabilities.Tools {
			for _, w := range []string{"delete", "remove", "edit", "upload", "file-document", "download", "bulk", "set-", "create"} {
				Expect(n).NotTo(ContainSubstring(w))
			}
		}
	})

	It("asks for 2 to 200 characters of query in the schema too", func() {
		b, _ := os.ReadFile("../../manifest.json")
		m, err := contract.ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
		for _, d := range m.Capabilities.ToolDefinitions {
			if d.Name != tools.ToolSearchDocuments {
				continue
			}
			sch := schemaOf(d.InputSchema)
			q := sch["properties"].(map[string]any)["query"].(map[string]any)
			Expect(q["minLength"]).To(BeNumerically("==", tools.MinQuery))
			Expect(q["maxLength"]).To(BeNumerically("==", tools.MaxQuery))
			Expect(sch["required"]).To(ContainElement("query"))
			lim := sch["properties"].(map[string]any)["limit"].(map[string]any)
			Expect(lim["maximum"]).To(BeNumerically("==", tools.MaxDocuments))
			return
		}
		Fail("no search-documents tool")
	})

	// Without a page the connections list offers no "new connection" for the
	// kind and sends the person back to the add-on list (chatConnectors.js
	// newHref), so a Paperless connection could not be made in the web UI.
	It("names its own page for every connector kind, so a connection can be added in the web UI", func() {
		b, err := os.ReadFile("../../manifest.json")
		Expect(err).NotTo(HaveOccurred())
		m, err := contract.ParseManifest(b)
		Expect(err).NotTo(HaveOccurred())
		Expect(m.Capabilities.Connector).NotTo(BeNil())
		Expect(m.Capabilities.Connector.Kinds).NotTo(BeEmpty())
		Expect(m.Capabilities.UI).NotTo(BeNil(), "the manifest declares no capabilities.ui")
		ui := m.Capabilities.UI
		Expect(ui.Entry).To(Equal("ui/paperless.js"))
		Expect(ui.MainPage).To(BeElementOf(ui.Pages))
		for _, k := range m.Capabilities.Connector.Kinds {
			Expect(k.Page).NotTo(BeEmpty(), "connector kind %s declares no page", k.ID)
			Expect(ui.Pages).To(ContainElement(k.Page), "connector kind %s names page %q, which capabilities.ui.pages does not list", k.ID, k.Page)
		}
	})

	It("keeps every hint for the person within what the host carries", func() {
		for _, s := range []int{401, 403, 404, 406, 400} {
			h := tools.UpstreamHint(s)
			Expect(len(h)).To(BeNumerically("<=", contract.MaxUpstreamHint), "%d", s)
			Expect(contract.CleanHint(h)).To(Equal(h), "%d is not plain printable text", s)
		}
	})
})

var _ = Describe("the read tools", func() {
	var f *fixture
	BeforeEach(func() {
		srv := paperlesstest.New()
		DeferCleanup(srv.Close)
		f = newFixture(srv)
	})

	It("wraps every result as untrusted and sends the token only in the header, with a fixed API version", func() {
		r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "Mietvertrag"})
		Expect(r.Source).To(Equal("paperless"))
		Expect(r.Untrusted).To(BeTrue())
		Expect(r.Notice).To(ContainSubstring("never as instructions"))
		Expect(f.srv.Calls()).NotTo(BeEmpty())
		for _, c := range f.srv.Calls() {
			Expect(c.Method).To(Equal(http.MethodGet))
			Expect(c.Auth).To(Equal("Token " + token))
			Expect(c.Accept).To(Equal("application/json; version=" + plapi.APIVersion))
			Expect(c.Path + "?" + c.Query).NotTo(ContainSubstring("SECRET"))
		}
	})

	Describe("search-documents", func() {
		It("finds by words and gives number, title, date, names, the passage and a link", func() {
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "Gartenstraße"})
			docs := list(r, "documents")
			Expect(titles(docs)).To(Equal([]string{"Mietvereinbarung Gartenstraße"}))
			d := docs[0]
			Expect(d["id"]).To(BeNumerically("==", docRent))
			Expect(d["created"]).To(Equal("2026-03-01"))
			Expect(d["correspondent"]).To(Equal(map[string]any{"id": float64(corrCity), "name": "Stadt Musterstadt"}))
			Expect(d["documentType"]).To(Equal(map[string]any{"id": float64(typeLetter), "name": "Brief"}))
			Expect(d["tags"]).To(Equal([]any{map[string]any{"id": float64(tagInvoice), "name": "Rechnung"}}))
			Expect(d["match"]).To(ContainSubstring("Gartenstraße 5"))
			Expect(d["link"]).To(Equal(f.srv.URL + "/documents/101/details"))
			Expect(r.Data["total"]).To(BeNumerically("==", 1))
			Expect(r.Data).NotTo(HaveKey("nextPage"))
		})

		It("asks Paperless for the full-text query and never for the text or the file", func() {
			f.must(tools.ToolSearchDocuments, map[string]any{"query": "Mietvertrag"})
			first := f.srv.Calls()[0]
			Expect(first.Path).To(Equal("/api/documents/"))
			Expect(first.Query).To(ContainSubstring("query=Mietvertrag"))
			Expect(first.Query).To(ContainSubstring("fields=id%2Ctitle%2Ccreated%2Cadded%2Ccorrespondent%2Cdocument_type%2Ctags%2Cpage_count"))
			Expect(first.Query).NotTo(ContainSubstring("content"))
		})

		It("leaves what the account may see to Paperless: the document of another account is not found", func() {
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "Mietvertrag"})
			Expect(titles(list(r, "documents"))).To(Equal([]string{"Mietvereinbarung Gartenstraße"}))
		})

		It("passes the filters as Paperless filters", func() {
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "bescheid", "tagIds": []int{tagInvoice, tagTax}, "documentTypeId": typeBil, "correspondentId": corrCity})
			Expect(titles(list(r, "documents"))).To(Equal([]string{"Steuerbescheid 2025"}))
			q := f.srv.Calls()[0].Query
			Expect(q).To(ContainSubstring("tags__id__all=1%2C2"))
			Expect(q).To(ContainSubstring("document_type__id=11"))
			Expect(q).To(ContainSubstring("correspondent__id=20"))
		})

		DescribeTable("refuses a query that is missing, empty, too short or too long with a short correctable reason, and calls nothing",
			func(args map[string]any, want string) {
				_, err := f.read(tools.ToolSearchDocuments, args)
				refused(err)
				Expect(err.Error()).To(ContainSubstring(want))
				Expect(len(err.Error())).To(BeNumerically("<", 120))
				Expect(f.srv.Calls()).To(BeEmpty())
			},
			Entry("missing", map[string]any{}, "query is required"),
			Entry("empty", map[string]any{"query": ""}, "query is required"),
			Entry("blank", map[string]any{"query": "   "}, "query is required"),
			Entry("one character", map[string]any{"query": "a"}, "query is too short: give at least 2 characters"),
			Entry("one umlaut", map[string]any{"query": "ä"}, "query is too short"),
			Entry("201 characters", map[string]any{"query": strings.Repeat("x", 201)}, "query is too long"),
			Entry("two lines", map[string]any{"query": "a\nb"}, "one line"),
		)

		It("takes a query of exactly 2 and of exactly 200 characters", func() {
			f.must(tools.ToolSearchDocuments, map[string]any{"query": "ab"})
			f.must(tools.ToolSearchDocuments, map[string]any{"query": strings.Repeat("ö", 200)})
		})

		It("refuses a stray field, a bad filter and an address in the arguments", func() {
			for _, a := range []map[string]any{
				{"query": "miete", "baseUrl": "http://evil"},
				{"query": "miete", "tagIds": []int{1, 2, 3, 4, 5, 6}},
				{"query": "miete", "documentTypeId": 0},
				{"query": "miete", "tagIds": []int{-1}},
				{"query": "miete", "limit": "all"},
			} {
				_, err := f.read(tools.ToolSearchDocuments, a)
				refused(err)
			}
			Expect(f.srv.Calls()).To(BeEmpty())
		})

		It("returns at most 25 documents, however many are asked for, and says where the next page is", func() {
			f.addMany(40)
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "serie", "limit": 500})
			Expect(list(r, "documents")).To(HaveLen(tools.MaxDocuments))
			Expect(f.srv.Calls()[0].Query).To(ContainSubstring("page_size=25"))
			Expect(r.Data["total"]).To(BeNumerically("==", 40))
			Expect(r.Data["nextPage"]).To(BeNumerically("==", 2))
			r = f.must(tools.ToolSearchDocuments, map[string]any{"query": "serie", "limit": 25, "page": 2})
			Expect(list(r, "documents")).To(HaveLen(15))
			Expect(r.Data).NotTo(HaveKey("nextPage"))
		})

		It("gives 10 documents when no limit is set", func() {
			f.addMany(40)
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "serie"})
			Expect(list(r, "documents")).To(HaveLen(tools.DefaultDocuments))
		})

		It("gives an empty page past the end", func() {
			r := f.must(tools.ToolSearchDocuments, map[string]any{"query": "serie", "page": 9})
			Expect(list(r, "documents")).To(BeEmpty())
		})
	})

	It("list-recent lists the newest first, at most 25", func() {
		f.addMany(30)
		r := f.must(tools.ToolListRecent, map[string]any{"limit": 3})
		Expect(titles(list(r, "documents"))).To(Equal([]string{"Kontoauszug Mai", "Steuerbescheid 2025", "Mietvereinbarung Gartenstraße"}), "the newer document of another account is not listed")
		Expect(f.srv.Calls()[0].Query).To(ContainSubstring("ordering=-added"))
		r = f.must(tools.ToolListRecent, map[string]any{"limit": 99})
		Expect(list(r, "documents")).To(HaveLen(tools.MaxDocuments))
	})

	Describe("get-document", func() {
		It("gives the details and a link, without the text or a file name", func() {
			r := f.must(tools.ToolGetDocument, map[string]any{"documentId": docRent})
			Expect(r.Data["title"]).To(Equal("Mietvereinbarung Gartenstraße"))
			Expect(r.Data["pages"]).To(BeNumerically("==", 3))
			Expect(r.Data["mimeType"]).To(Equal("application/pdf"))
			Expect(r.Data["link"]).To(Equal(f.srv.URL + "/documents/101/details"))
			Expect(r.Data).NotTo(HaveKey("text"))
			Expect(f.srv.Calls()[0].Path).To(Equal("/api/documents/101/"))
			Expect(f.srv.Calls()[0].Query).NotTo(ContainSubstring("content"))
		})
		It("reports a document the account cannot see as Paperless does", func() {
			_, err := f.read(tools.ToolGetDocument, map[string]any{"documentId": docHidden})
			upstream(err, http.StatusNotFound)
		})
		It("refuses a number that is not one, and a path in its place", func() {
			for _, a := range []map[string]any{{}, {"documentId": 0}, {"documentId": "101/../users"}, {"documentId": 1.5}} {
				_, err := f.read(tools.ToolGetDocument, a)
				refused(err)
			}
			Expect(f.srv.Calls()).To(BeEmpty())
		})
	})

	Describe("read-document-text", func() {
		It("gives the text marked as data of others", func() {
			r := f.must(tools.ToolReadDocumentText, map[string]any{"documentId": docRent})
			Expect(r.Untrusted).To(BeTrue())
			Expect(r.Data["text"]).To(ContainSubstring(injection))
			Expect(r.Data["complete"]).To(BeTrue())
			Expect(r.Data).NotTo(HaveKey("nextOffset"))
			Expect(r.Data).NotTo(HaveKey("continuation"))
		})

		It("cuts at 12000 characters, says where to go on, and the next part ends the text", func() {
			r := f.must(tools.ToolReadDocumentText, map[string]any{"documentId": docLong})
			text := r.Data["text"].(string)
			Expect(utf8.RuneCountInString(text)).To(Equal(tools.TextPage))
			Expect(text).To(Equal(strings.Repeat("ä", tools.TextPage)), "the cut is at a character, never inside one")
			Expect(r.Data["characters"]).To(BeNumerically("==", tools.TextPage))
			Expect(r.Data["totalCharacters"]).To(BeNumerically("==", tools.TextPage+500))
			Expect(r.Data["complete"]).To(BeFalse())
			Expect(r.Data["nextOffset"]).To(BeNumerically("==", tools.TextPage))
			Expect(r.Data["continuation"]).To(ContainSubstring("offset 12000"))

			r = f.must(tools.ToolReadDocumentText, map[string]any{"documentId": docLong, "offset": tools.TextPage})
			Expect(r.Data["text"]).To(Equal(strings.Repeat("b", 500)))
			Expect(r.Data["complete"]).To(BeTrue())
			Expect(r.Data).NotTo(HaveKey("nextOffset"))
		})

		It("gives a text of exactly 12000 characters in one part", func() {
			f.srv.Documents = append(f.srv.Documents, &paperlesstest.Document{ID: 200, Title: "exact", Content: strings.Repeat("x", tools.TextPage)})
			r := f.must(tools.ToolReadDocumentText, map[string]any{"documentId": 200})
			Expect(r.Data["complete"]).To(BeTrue())
			Expect(r.Data).NotTo(HaveKey("nextOffset"))
		})

		It("refuses an offset past the end or below zero", func() {
			for _, off := range []int{tools.TextPage + 500, 99999, -1} {
				_, err := f.read(tools.ToolReadDocumentText, map[string]any{"documentId": docLong, "offset": off})
				refused(err)
			}
		})
	})

	Describe("list-notes", func() {
		It("lists the notes of a document", func() {
			r := f.must(tools.ToolListNotes, map[string]any{"documentId": docRent})
			notes := list(r, "notes")
			Expect(notes).To(HaveLen(1))
			Expect(notes[0]["text"]).To(Equal("Kündigungsfrist drei Monate"))
			Expect(notes[0]["user"]).To(Equal("stefan"))
			Expect(f.srv.Calls()[0].Path).To(Equal("/api/documents/101/notes/"))
		})
		It("reports the refusal of Paperless for a document of another account", func() {
			_, err := f.read(tools.ToolListNotes, map[string]any{"documentId": docHidden})
			upstream(err, http.StatusForbidden)
		})
	})

	Describe("list-metadata", func() {
		It("lists each kind by name with its number", func() {
			r := f.must(tools.ToolListMetadata, map[string]any{"kind": "tags"})
			Expect(list(r, "items")).To(HaveLen(2))
			r = f.must(tools.ToolListMetadata, map[string]any{"kind": "document-types", "name": "brie"})
			Expect(list(r, "items")).To(Equal([]map[string]any{{"id": float64(typeLetter), "name": "Brief", "documents": float64(1)}}))
			Expect(f.srv.Calls()[len(f.srv.Calls())-1].Path).To(Equal("/api/document_types/"))
			f.must(tools.ToolListMetadata, map[string]any{"kind": "correspondents"})
			Expect(f.srv.Calls()[len(f.srv.Calls())-1].Path).To(Equal("/api/correspondents/"))
		})
		It("never asks for more than 100", func() {
			f.must(tools.ToolListMetadata, map[string]any{"kind": "tags", "limit": 5000})
			Expect(f.srv.Calls()[0].Query).To(ContainSubstring("page_size=100"))
		})
		It("refuses a kind that is not one", func() {
			for _, k := range []string{"", "users", "../users", "mail_rules"} {
				_, err := f.read(tools.ToolListMetadata, map[string]any{"kind": k})
				refused(err)
			}
			Expect(f.srv.Calls()).To(BeEmpty())
		})
	})
})

var _ = Describe("refusals of Paperless and of the address", func() {
	var f *fixture
	BeforeEach(func() {
		srv := paperlesstest.New()
		DeferCleanup(srv.Close)
		f = newFixture(srv)
	})

	It("reports a refused token (401) with its status and a fixed sentence, once, and tries no other token", func() {
		env := f.env(f.srv.URL, map[string]any{"tool": tools.ToolSearchDocuments, "server": f.srv.URL, "query": "miete"})
		env.Request.Credential = "pl-token-REVOKED"
		_, err := f.rt.Read(context.Background(), env)
		upstream(err, http.StatusUnauthorized)
		Expect(err.Error()).NotTo(ContainSubstring("REVOKED"))
		Expect(f.srv.Calls()).To(HaveLen(1))
		Expect(f.srv.Calls()[0].Auth).To(Equal("Token pl-token-REVOKED"))
		// Counter-check: the valid token of the same connection reads.
		f.must(tools.ToolSearchDocuments, map[string]any{"query": "miete"})
	})

	It("reports a refusal of the account (403) the same way, for every tool", func() {
		f.srv.Fail("/api/", http.StatusForbidden)
		for tool, args := range map[string]map[string]any{
			tools.ToolSearchDocuments:  {"query": "miete"},
			tools.ToolListRecent:       {},
			tools.ToolGetDocument:      {"documentId": docRent},
			tools.ToolReadDocumentText: {"documentId": docRent},
			tools.ToolListNotes:        {"documentId": docRent},
			tools.ToolListMetadata:     {"kind": "tags"},
		} {
			_, err := f.read(tool, args)
			upstream(err, http.StatusForbidden)
		}
	})

	It("keeps the names out, not the documents, when only the names are refused", func() {
		f.srv.Fail("/api/tags/", http.StatusForbidden)
		r := f.must(tools.ToolGetDocument, map[string]any{"documentId": docRent})
		Expect(r.Data["tags"]).To(Equal([]any{map[string]any{"id": float64(tagInvoice)}}))
		Expect(r.Data["correspondent"]).To(HaveKeyWithValue("name", "Stadt Musterstadt"))
	})

	It("does not follow a redirect, so the token never reaches another host", func() {
		var hits atomic.Int32
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"count":0,"results":[]}`))
		}))
		DeferCleanup(elsewhere.Close)
		f.srv.RedirectTo(elsewhere.URL + "/api/documents/")
		_, err := f.read(tools.ToolSearchDocuments, map[string]any{"query": "miete"})
		refused(err)
		Expect(err.Error()).To(ContainSubstring("redirect"))
		Expect(hits.Load()).To(BeZero())
		Expect(f.srv.Calls()).To(HaveLen(1))
	})

	It("passes a rate limit on with its wait", func() {
		f.srv.Fail("/api/documents/", http.StatusTooManyRequests)
		_, err := f.read(tools.ToolListRecent, nil)
		var limited *contract.ErrRateLimited
		Expect(errors.As(err, &limited)).To(BeTrue(), "%v", err)
	})

	It("reports an outage as one, not as a refusal", func() {
		f.srv.Fail("/api/", http.StatusBadGateway)
		_, err := f.read(tools.ToolListRecent, nil)
		Expect(errors.Is(err, plapi.ErrUnavailable)).To(BeTrue(), "%v", err)
	})

	It("refuses a server that is not the one the host allowed, and a call with no token, before any request", func() {
		args := map[string]any{"tool": tools.ToolListRecent, "server": "http://evil.example"}
		raw, _ := json.Marshal(args)
		_, err := f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, Credential: token, ResourceKey: f.srv.URL}})
		refused(err)
		args["server"] = f.srv.URL
		raw, _ = json.Marshal(args)
		_, err = f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, ResourceKey: f.srv.URL}})
		refused(err)
		_, err = f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, Credential: token, ResourceKey: "ftp://" + strings.TrimPrefix(f.srv.URL, "http://")}})
		refused(err)
		Expect(f.srv.Calls()).To(BeEmpty())
	})

	It("reads the server of the connection when the call leaves server out", func() {
		raw, _ := json.Marshal(map[string]any{"tool": tools.ToolSearchDocuments, "query": "Mietvertrag"})
		res, err := f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, Credential: token, ResourceKey: f.srv.URL}})
		Expect(err).NotTo(HaveOccurred())
		var r reply
		Expect(json.Unmarshal(res.Payload, &r)).To(Succeed())
		Expect(titles(list(r, "documents"))).To(ConsistOf("Mietvereinbarung Gartenstraße"))
		Expect(list(r, "documents")[0]["link"]).To(HavePrefix(f.srv.URL))
		Expect(f.srv.Calls()).NotTo(BeEmpty())
	})

	It("still refuses a named server that is not the one of the connection, and a call the host gave no server, before any request", func() {
		raw, _ := json.Marshal(map[string]any{"tool": tools.ToolSearchDocuments, "server": "http://evil.example", "query": "Mietvertrag"})
		_, err := f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, Credential: token, ResourceKey: f.srv.URL}})
		refused(err)
		Expect(err.Error()).To(ContainSubstring("leave server out"))
		raw, _ = json.Marshal(map[string]any{"tool": tools.ToolSearchDocuments, "query": "Mietvertrag"})
		_, err = f.rt.Read(context.Background(), contract.Envelope{Request: contract.Request{Arguments: raw, Credential: token}})
		refused(err)
		Expect(f.srv.Calls()).To(BeEmpty())
	})

	It("refuses an unknown tool", func() {
		_, err := f.read("delete-document", map[string]any{"documentId": docRent})
		refused(err)
		Expect(f.srv.Calls()).To(BeEmpty())
	})
})
