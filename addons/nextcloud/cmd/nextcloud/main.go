// SPDX-License-Identifier: MIT

// Command nextcloud is the executable of the Nextcloud add-on. In this stage
// it connects a Nextcloud account with Login Flow v2: the person approves the
// add-on in their browser and Nextcloud issues an app password, which the host
// seals as the credential of the connection. The add-on stores no password and
// talks to no server but the one the person typed.
package main

import (
	"context"
	"os"

	"github.com/mudler/LocalAI/addons/internal/connector"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/ncapi"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/platform"
	"github.com/mudler/LocalAI/addons/nextcloud/internal/tools"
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
		return runtime{Runtime: tools.New(ncapi.New())}
	}))
}
