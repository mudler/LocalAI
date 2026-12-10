// SPDX-License-Identifier: MIT

package hostclient

import (
	"context"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// ExportChatFile copies one file of the chat of a tool call into the data
// directory of the add-on (workspace.export.chat). operationID is the one of
// that call. Ask DelegationView.SupportsChatExport to learn whether the host
// has it; an older host, or one that did not grant it, answers unknown_op.
func ExportChatFile(ctx context.Context, h Doer, operationID string, req contract.ChatExportRequest) (contract.ChatExportResult, error) {
	var r contract.ChatExportResult
	err := h.Do(ctx, operationID, contract.WorkspaceExportChatOp, req, &r)
	return r, err
}
