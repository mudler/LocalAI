// SPDX-License-Identifier: MIT
package contract

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WorkspaceExportChatOp copies one file of the folder of the calling chat, or
// one that a tool published to that chat, into the data directory of the
// add-on. It reads no other file. Grants match by prefix, so a grant of
// workspace.export covers it, and a grant of it does not cover
// workspace.export.
const WorkspaceExportChatOp = "workspace.export.chat"

// FileHandoffFeatureLevel is the feature level of WorkspaceExportChatOp, with
// DelegationView.ChatExport, and of the files of a message, with
// DelegationView.MessageFiles. It adds no manifest field. An add-on that
// cannot work without them declares the level, so an older host refuses to
// install it. An add-on that works with both asks
// DelegationView.SupportsChatExport or SupportsMessageFiles; it sends no Files
// to an older host, which refuses the whole request.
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

// Limits of the files of one message.
const (
	MaxMessageFiles     = 10
	MaxMessageFileBytes = 64 << 20
	maxMessageFileName  = 255
	maxMessageFilePath  = 1024
)

// MessageFile names a file of a message of ConnectorNotifyOp or
// ConversationPostOp. The host copies it before the call returns.
type MessageFile struct {
	// From is a relative path of a regular file in the data directory of the
	// add-on, with no symbolic link on the way.
	From string `json:"from"`
	// Name is the name the person sees; the default is the base of From. The
	// extension picks the type.
	Name string `json:"name,omitempty"`
}

// The states of a file of a message.
const (
	// MessageFileSending: queued for at least one connection. It is not a
	// delivery receipt.
	MessageFileSending = "sending"
	// MessageFileNamed: not sent; the message names it. While a cluster is
	// upgraded, an older frontend can send the text without that name, and the
	// file is then reported with FileReasonUnavailable.
	MessageFileNamed = "named"
)

// Why a file is MessageFileNamed.
const (
	// FileReasonNoAbility: the connector kind sends no files.
	FileReasonNoAbility = "no_ability"
	// FileReasonTurnedOff: the person turned files off on the connection.
	FileReasonTurnedOff = "turned_off"
	// FileReasonType: files of this type are not sent.
	FileReasonType     = "type"
	FileReasonTooLarge = "too_large"
	// FileReasonLimit: the files of the message are too large together.
	FileReasonLimit = "message_limit"
	// FileReasonNoConnection: the message goes to a chat of the web interface
	// or to the LocalAI inbox.
	FileReasonNoConnection = "no_connection"
	// FileReasonPrivate: the conversation keeps nothing (incognito).
	FileReasonPrivate = "private"
	// FileReasonUnavailable: the host cannot take files now.
	FileReasonUnavailable = "unavailable"
)

// MessageFileResult is what became of one file of a request, in the order of
// the request.
type MessageFileResult struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// validateMessageFiles checks the shape of the files of a request. Where From
// leads is checked by the host, which opens it.
func validateMessageFiles(files []MessageFile) error {
	if len(files) > MaxMessageFiles {
		return fmt.Errorf("files: at most %d", MaxMessageFiles)
	}
	for _, f := range files {
		if f.From == "" || len(f.From) > maxMessageFilePath {
			return errors.New("files: each needs a from, a file in the add-on data directory")
		}
		if f.Name != "" && !messageFileName(f.Name) {
			return fmt.Errorf("files: a name is at most %d bytes, without '/', '\\' or control characters", maxMessageFileName)
		}
	}
	return nil
}

func messageFileName(s string) bool {
	if len(s) > maxMessageFileName || !utf8.ValidString(s) || s == "." || s == ".." || strings.ContainsAny(s, `/\`) {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}
