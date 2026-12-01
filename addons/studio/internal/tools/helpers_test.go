// SPDX-License-Identifier: MIT
package tools_test

import (
	"encoding/json"
	"time"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

func env(user string, args map[string]any) contract.Envelope {
	raw, _ := json.Marshal(args)
	return contract.Envelope{
		Request:   contract.Request{AddonID: "studio", OperationID: "op-1", Generation: 1, Action: "read", Arguments: raw},
		Authority: contract.Authority{Actor: contract.Actor{UserID: user, CredentialID: "c1", Mode: "named-user"}, Scope: "read", ExpiresAt: time.Now().Add(time.Hour)},
	}
}
