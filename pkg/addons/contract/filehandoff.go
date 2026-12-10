// SPDX-License-Identifier: MIT
package contract

// WorkspaceExportChatOp copies one file of the folder of the calling chat, or
// one that a tool published to that chat, into the data directory of the
// add-on. It reads no other file. Grants match by prefix, so a grant of
// workspace.export covers it, and a grant of it does not cover
// workspace.export.
const WorkspaceExportChatOp = "workspace.export.chat"

// FileHandoffFeatureLevel is the feature level of WorkspaceExportChatOp, with
// DelegationView.ChatExport. It adds no manifest field. An add-on that cannot
// work without it declares the level, so an older host refuses to install it.
// An add-on that works with both asks DelegationView.SupportsChatExport.
const FileHandoffFeatureLevel uint64 = 29

// ChatExportRequest is the argument object of WorkspaceExportChatOp.
type ChatExportRequest struct {
	// Path names the source as the chat's file tools do.
	Path string `json:"path"`
	// To is a relative file path in the data directory of the add-on.
	To string `json:"to"`
}

// ChatExportResult is the result of WorkspaceExportChatOp.
type ChatExportResult struct {
	// Name is the base name of the source.
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Version is 0 for a file that a tool published to the chat.
	Version int64 `json:"version"`
}
