// SPDX-License-Identifier: MIT
package runtime

import (
	"encoding/json"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// chatApplyReceipt separates the execution acknowledgement from its optional
// descriptors. The ordinary receipt decoder rejects the whole acknowledgement
// if an export is malformed; keep that behavior for non-opted-in tools.
type chatApplyReceipt struct {
	OperationID string                `json:"operationId"`
	State       contract.ReceiptState `json:"state"`
	Revision    contract.Revision     `json:"revision"`
	Result      struct {
		Payload json.RawMessage `json:"payload"`
		Status  json.RawMessage `json:"status"`
		Outputs json.RawMessage `json:"outputs"`
	} `json:"result"`
}

func (w chatApplyReceipt) receipt(l contract.Limits) (contract.Receipt, error) {
	rc := contract.Receipt{OperationID: w.OperationID, State: w.State, Revision: w.Revision, Result: contract.Result{Payload: w.Result.Payload, Status: w.Result.Status}}
	if err := rc.Validate(l); err != nil {
		return rc, err
	}
	if len(w.Result.Outputs) == 0 {
		return rc, nil
	}
	var outputs []contract.OutputDescription
	if json.Unmarshal(w.Result.Outputs, &outputs) != nil || len(outputs) > contract.MaxChatOutputs || (contract.Result{Outputs: outputs}).Validate(l) != nil {
		// A deliberately invalid descriptor becomes an unavailable file; never
		// forward a malformed handle to OpenOutput or to a frontend.
		rc.Result.Outputs = []contract.OutputDescription{{}}
		return rc, nil
	}
	rc.Result.Outputs = outputs
	return rc, nil
}
func (c *Client) chatOutputTool(args json.RawMessage) bool {
	var a struct{ Tool string }
	if json.Unmarshal(args, &a) != nil {
		return false
	}
	for _, d := range c.registration.Capabilities.ToolDefinitions {
		if d.Name == a.Tool {
			return d.ChatOutputs && d.Kind == contract.ToolKindWrite
		}
	}
	return false
}
