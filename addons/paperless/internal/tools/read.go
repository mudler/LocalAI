// SPDX-License-Identifier: MIT
package tools

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mudler/LocalAI/addons/paperless/internal/plapi"
)

// The fields the add-on asks Paperless for. File names, storage paths,
// owners, permissions and custom fields are never asked for, so they cannot
// reach a result.
const (
	listFields   = "id,title,created,added,correspondent,document_type,tags,page_count"
	detailFields = "id,title,created,added,modified,correspondent,document_type,tags,archive_serial_number,page_count,mime_type"
	textFields   = "id,title,content"
)

// rawDocument is the part of a Paperless document that the add-on reads.
type rawDocument struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Content       string `json:"content"`
	Created       string `json:"created"`
	Added         string `json:"added"`
	Modified      string `json:"modified"`
	Correspondent *int   `json:"correspondent"`
	DocumentType  *int   `json:"document_type"`
	Tags          []int  `json:"tags"`
	ASN           *int   `json:"archive_serial_number"`
	PageCount     *int   `json:"page_count"`
	MimeType      string `json:"mime_type"`
	SearchHit     *struct {
		Highlights string  `json:"highlights"`
		Score      float64 `json:"score"`
	} `json:"__search_hit__"`
}

type rawPage[T any] struct {
	Count   int     `json:"count"`
	Next    *string `json:"next"`
	Results []T     `json:"results"`
}

type rawNamed struct {
	ID            int    `json:"id"`
	Name          string `json:"name"`
	DocumentCount int    `json:"document_count"`
}

type rawNote struct {
	ID      int    `json:"id"`
	Note    string `json:"note"`
	Created string `json:"created"`
	User    *struct {
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
	} `json:"user"`
}

// ref is a tag, a type or a correspondent as the model sees it.
type ref struct {
	ID   int    `json:"id"`
	Name string `json:"name,omitempty"`
}

// documentOut is one document as the model sees it.
type documentOut struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Created       string `json:"created,omitempty"`
	Added         string `json:"added,omitempty"`
	Modified      string `json:"modified,omitempty"`
	Correspondent *ref   `json:"correspondent,omitempty"`
	DocumentType  *ref   `json:"documentType,omitempty"`
	Tags          []ref  `json:"tags,omitempty"`
	ASN           *int   `json:"archiveSerialNumber,omitempty"`
	Pages         *int   `json:"pages,omitempty"`
	MimeType      string `json:"mimeType,omitempty"`
	Match         string `json:"match,omitempty"`
	Link          string `json:"link"`
}

// names holds the names of the tags, types and correspondents a page refers
// to, read with one request per kind.
type names struct {
	correspondents, types, tags map[int]string
}

// filters are the optional filters of a search and of the recent list.
type filters struct {
	DocumentTypeID  *int  `json:"documentTypeId"`
	CorrespondentID *int  `json:"correspondentId"`
	TagIDs          []int `json:"tagIds"`
}

func (f filters) apply(q url.Values) error {
	if err := checkID("documentTypeId", f.DocumentTypeID, false); err != nil {
		return err
	}
	if err := checkID("correspondentId", f.CorrespondentID, false); err != nil {
		return err
	}
	if len(f.TagIDs) > 5 {
		return bad("tagIds has at most 5 numbers")
	}
	if f.DocumentTypeID != nil {
		q.Set("document_type__id", strconv.Itoa(*f.DocumentTypeID))
	}
	if f.CorrespondentID != nil {
		q.Set("correspondent__id", strconv.Itoa(*f.CorrespondentID))
	}
	if len(f.TagIDs) > 0 {
		parts := make([]string, 0, len(f.TagIDs))
		for _, id := range f.TagIDs {
			if err := checkID("tagIds", &id, true); err != nil {
				return err
			}
			parts = append(parts, strconv.Itoa(id))
		}
		q.Set("tags__id__all", strings.Join(parts, ","))
	}
	return nil
}

func (c call) get(path []string, q url.Values, v any) error {
	return c.r.API.GetJSON(c.ctx, c.server, c.token, path, q, v)
}

// lookup reads the names of ids of one kind. A failure leaves the names out:
// the result still names each one by its number.
func (c call) lookup(kind string, ids []int) map[int]string {
	out := map[int]string{}
	if len(ids) == 0 {
		return out
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > MaxMetadata {
		ids = ids[:MaxMetadata]
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	q := url.Values{"id__in": {strings.Join(parts, ",")}, "page_size": {strconv.Itoa(MaxMetadata)}}
	var page rawPage[rawNamed]
	if c.get([]string{kind}, q, &page) != nil {
		return out
	}
	for _, n := range page.Results {
		out[n.ID] = oneLine(n.Name, 128)
	}
	return out
}

func (c call) names(docs []rawDocument) names {
	var cs, ts, tags []int
	for _, d := range docs {
		if d.Correspondent != nil {
			cs = append(cs, *d.Correspondent)
		}
		if d.DocumentType != nil {
			ts = append(ts, *d.DocumentType)
		}
		tags = append(tags, d.Tags...)
	}
	return names{correspondents: c.lookup("correspondents", cs), types: c.lookup("document_types", ts), tags: c.lookup("tags", tags)}
}

func refOf(id *int, m map[int]string) *ref {
	if id == nil {
		return nil
	}
	return &ref{ID: *id, Name: m[*id]}
}

func (c call) out(d rawDocument, n names) documentOut {
	o := documentOut{ID: d.ID, Title: oneLine(d.Title, 300), Created: oneLine(d.Created, 40), Added: oneLine(d.Added, 40),
		Modified: oneLine(d.Modified, 40), Correspondent: refOf(d.Correspondent, n.correspondents),
		DocumentType: refOf(d.DocumentType, n.types), ASN: d.ASN, Pages: d.PageCount, MimeType: oneLine(d.MimeType, 100),
		Link: c.server.DocumentLink(d.ID)}
	for i, t := range d.Tags {
		if i >= 20 {
			break
		}
		o.Tags = append(o.Tags, ref{ID: t, Name: n.tags[t]})
	}
	if d.SearchHit != nil {
		o.Match = excerpt(d.SearchHit.Highlights)
	}
	return o
}

type listArgs struct {
	filters
	Limit int `json:"limit"`
	Page  int `json:"page"`
}

type searchArgs struct {
	listArgs
	Query string `json:"query"`
}

type listOut struct {
	Query     string        `json:"query,omitempty"`
	Total     int           `json:"total"`
	Page      int           `json:"page"`
	Next      int           `json:"nextPage,omitempty"`
	Documents []documentOut `json:"documents"`
}

func (c call) documents(q url.Values, a listArgs, query string) (any, error) {
	size := pageSize(a.Limit, DefaultDocuments, MaxDocuments)
	p := max(a.Page, 1)
	if err := a.filters.apply(q); err != nil {
		return nil, err
	}
	q.Set("page", strconv.Itoa(p))
	q.Set("page_size", strconv.Itoa(size))
	q.Set("fields", listFields)
	var page rawPage[rawDocument]
	if err := c.get([]string{"documents"}, q, &page); err != nil {
		// Paperless answers 404 for a page past the end.
		if errors.Is(err, plapi.ErrNotFound) && p > 1 {
			return listOut{Query: query, Page: p, Documents: []documentOut{}}, nil
		}
		return nil, err
	}
	docs := page.Results
	if len(docs) > size {
		docs = docs[:size]
	}
	n := c.names(docs)
	out := listOut{Query: query, Total: page.Count, Page: p, Documents: make([]documentOut, 0, len(docs))}
	for _, d := range docs {
		out.Documents = append(out.Documents, c.out(d, n))
	}
	if page.Next != nil && *page.Next != "" {
		out.Next = p + 1
	}
	return out, nil
}

func (c call) searchDocuments(raw map[string]json.RawMessage) (any, error) {
	var a searchArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	query, err := checkQuery(a.Query)
	if err != nil {
		return nil, err
	}
	return c.documents(url.Values{"query": {query}}, a.listArgs, query)
}

func (c call) listRecent(raw map[string]json.RawMessage) (any, error) {
	var a listArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return c.documents(url.Values{"ordering": {"-added"}}, a, "")
}

type docArgs struct {
	DocumentID *int `json:"documentId"`
}

func (c call) document(id int, fields string) (rawDocument, error) {
	var d rawDocument
	err := c.get([]string{"documents", strconv.Itoa(id)}, url.Values{"fields": {fields}}, &d)
	return d, err
}

func (c call) getDocument(raw map[string]json.RawMessage) (any, error) {
	var a docArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := checkID("documentId", a.DocumentID, true); err != nil {
		return nil, err
	}
	d, err := c.document(*a.DocumentID, detailFields)
	if err != nil {
		return nil, err
	}
	return c.out(d, c.names([]rawDocument{d})), nil
}

type textArgs struct {
	docArgs
	Offset int `json:"offset"`
}

type textOut struct {
	ID           int    `json:"id"`
	Title        string `json:"title"`
	Link         string `json:"link"`
	Offset       int    `json:"offset"`
	Characters   int    `json:"characters"`
	Total        int    `json:"totalCharacters"`
	Complete     bool   `json:"complete"`
	Next         *int   `json:"nextOffset,omitempty"`
	Continuation string `json:"continuation,omitempty"`
	Text         string `json:"text"`
}

func (c call) readText(raw map[string]json.RawMessage) (any, error) {
	var a textArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := checkID("documentId", a.DocumentID, true); err != nil {
		return nil, err
	}
	if a.Offset < 0 {
		return nil, bad("offset is a number of characters from 0, from nextOffset of the last part")
	}
	d, err := c.document(*a.DocumentID, textFields)
	if err != nil {
		return nil, err
	}
	text := []rune(clean(d.Content))
	total := len(text)
	if a.Offset > 0 && a.Offset >= total {
		return nil, bad("offset is past the end: the text has %d characters", total)
	}
	end := min(a.Offset+TextPage, total)
	part := string(text[a.Offset:end])
	out := textOut{ID: d.ID, Title: oneLine(d.Title, 300), Link: c.server.DocumentLink(d.ID), Offset: a.Offset,
		Characters: utf8.RuneCountInString(part), Total: total, Complete: end == total, Text: part}
	if end < total {
		next := end
		out.Next = &next
		out.Continuation = "The text goes on: call read-document-text with documentId " + strconv.Itoa(d.ID) +
			" and offset " + strconv.Itoa(next) + " for the next part."
	}
	return out, nil
}

type noteOut struct {
	ID      int    `json:"id"`
	Text    string `json:"text"`
	Cut     bool   `json:"textCut,omitempty"`
	Created string `json:"created,omitempty"`
	User    string `json:"user,omitempty"`
}

func (c call) listNotes(raw map[string]json.RawMessage) (any, error) {
	var a docArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := checkID("documentId", a.DocumentID, true); err != nil {
		return nil, err
	}
	var notes []rawNote
	if err := c.get([]string{"documents", strconv.Itoa(*a.DocumentID), "notes"}, nil, &notes); err != nil {
		return nil, err
	}
	out := make([]noteOut, 0, min(len(notes), MaxNotes))
	for i, n := range notes {
		if i >= MaxNotes {
			break
		}
		text := []rune(strings.TrimSpace(clean(n.Note)))
		o := noteOut{ID: n.ID, Created: oneLine(n.Created, 40)}
		if len(text) > NoteLength {
			text, o.Cut = text[:NoteLength], true
		}
		o.Text = string(text)
		if n.User != nil {
			o.User = oneLine(strings.TrimSpace(n.User.FirstName+" "+n.User.LastName), 100)
			if o.User == "" {
				o.User = oneLine(n.User.Username, 100)
			}
		}
		out = append(out, o)
	}
	return map[string]any{"documentId": *a.DocumentID, "link": c.server.DocumentLink(*a.DocumentID), "total": len(notes), "notes": out}, nil
}

// metadataKinds maps the kind of list-metadata to the path of the API.
var metadataKinds = map[string]string{"tags": "tags", "document-types": "document_types", "correspondents": "correspondents"}

type metadataArgs struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Limit int    `json:"limit"`
	Page  int    `json:"page"`
}

type namedOut struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Documents int    `json:"documents"`
}

func (c call) listMetadata(raw map[string]json.RawMessage) (any, error) {
	var a metadataArgs
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	path, ok := metadataKinds[a.Kind]
	if !ok {
		return nil, bad("kind is one of tags, document-types, correspondents")
	}
	name, err := checkName("name", a.Name, 100)
	if err != nil {
		return nil, err
	}
	size := pageSize(a.Limit, MaxMetadata, MaxMetadata)
	p := max(a.Page, 1)
	q := url.Values{"page": {strconv.Itoa(p)}, "page_size": {strconv.Itoa(size)}, "ordering": {"name"}}
	if name != "" {
		q.Set("name__icontains", name)
	}
	var page rawPage[rawNamed]
	if err := c.get([]string{path}, q, &page); err != nil {
		if errors.Is(err, plapi.ErrNotFound) && p > 1 {
			return map[string]any{"kind": a.Kind, "total": 0, "page": p, "items": []namedOut{}}, nil
		}
		return nil, err
	}
	items := make([]namedOut, 0, min(len(page.Results), size))
	for i, n := range page.Results {
		if i >= size {
			break
		}
		items = append(items, namedOut{ID: n.ID, Name: oneLine(n.Name, 128), Documents: n.DocumentCount})
	}
	out := map[string]any{"kind": a.Kind, "total": page.Count, "page": p, "items": items}
	if page.Next != nil && *page.Next != "" {
		out["nextPage"] = p + 1
	}
	return out, nil
}
