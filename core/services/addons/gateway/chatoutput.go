package gateway

import (
	"encoding/json"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// ChatOutputResult is constructed by the owner after Apply. Its Files are
// never decoded from an add-on payload. Payload and previews are untrusted.
type ChatOutputResult struct {
	Undo             *contract.UndoNote `json:"undo,omitempty"`
	Untrusted        bool               `json:"untrusted"`
	Status           json.RawMessage    `json:"status,omitempty"`
	Payload          json.RawMessage    `json:"payload,omitempty"`
	PayloadOmitted   bool               `json:"payloadOmitted,omitempty"`
	Files            []PublishedFile    `json:"files,omitempty"`
	PublicationError string             `json:"publicationError,omitempty"`
}
type PublishedFile struct {
	Name             string `json:"name"`
	MediaType        string `json:"mediaType,omitempty"`
	Path             string `json:"path,omitempty"`
	SavedBytes       int64  `json:"savedBytes"`
	State            string `json:"state"`
	Reason           string `json:"reason,omitempty"`
	Preview          string `json:"preview,omitempty"`
	PreviewTruncated bool   `json:"previewTruncated,omitempty"`
}

// NewChatOutputResult runs on the owner, before the proposal crosses the carrier.
// A payload that could never fit a tool card must not inflate the wire receipt.
// Extract the validated undo note before omitting opaque data.
func NewChatOutputResult(r contract.Result) ChatOutputResult {
	doc := ChatOutputResult{Untrusted: true}
	if n, ok := contract.ParseUndoNote(r.Payload); ok {
		doc.Undo = &n
	}
	if len(r.Payload) > 2048 {
		doc.PayloadOmitted = true
	} else {
		doc.Payload = r.Payload
	}
	if raw, err := json.Marshal(r.Status); len(r.Status) > 0 && err == nil && len(raw) <= 256 {
		doc.Status = raw
	}
	return doc
}
