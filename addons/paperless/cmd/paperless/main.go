// SPDX-License-Identifier: MIT

// Command paperless is the executable of the Paperless add-on. It reads a
// Paperless-ngx document server for the chats and the agents, with an API
// token that the host keeps for the person and hands over with each call. The
// add-on stores no token, changes nothing in Paperless and talks to no server
// but the one of the connection.
package main

import (
	"context"
	"os"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/paperless/internal/plapi"
	"github.com/mudler/LocalAI/addons/paperless/internal/platform"
	"github.com/mudler/LocalAI/addons/paperless/internal/tools"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/sdk/protocol"
)

type runtime struct {
	*tools.Runtime
	platform platform.Platform
}

func (r runtime) Connector(ctx context.Context, req contract.ConnectorRequest) (contract.ConnectorResponse, error) {
	return connector.Serve(ctx, r.platform, req)
}

func main() {
	os.Exit(protocol.Run(os.Args, func(protocol.Startup) contract.Runtime {
		return runtime{Runtime: tools.New(plapi.New())}
	}))
}
