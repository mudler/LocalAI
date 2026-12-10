package connectors

// OutboundFile is a file that waits to be sent on a connection: a staged copy
// of its own (files.Service.OpenStaged and DeleteStaged take Key). Whoever
// takes it deletes the copy once it is sent or given up.
type OutboundFile struct {
	// Name is already safe for every platform.
	Name string `json:"name"`
	MIME string `json:"mime"`
	Key  string `json:"key"`
	Size int64  `json:"size"`
}
