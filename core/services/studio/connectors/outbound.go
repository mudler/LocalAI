package connectors

// OutboundFile is a file that waits to be sent on a connection: its bytes are
// in the blob store under SHA, and the sender holds them there until then.
type OutboundFile struct {
	// Name is already safe for every platform.
	Name string `json:"name"`
	MIME string `json:"mime"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}
