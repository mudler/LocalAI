// SPDX-License-Identifier: MIT

// Command forgejo is the executable of the Forgejo add-on. It reads and, as far
// as the host allows, writes repositories, issues and pull requests of a
// Forgejo instance that the person connected, with a token that the host keeps
// and hands over with each call. The add-on stores no token and hosts no
// Forgejo server.
package main

import (
	"context"
	"os"

	"github.com/mudler/LocalAI/addons/forgejo/internal/fgapi"
	"github.com/mudler/LocalAI/addons/forgejo/internal/platform"
	"github.com/mudler/LocalAI/addons/forgejo/internal/tools"
	"github.com/mudler/LocalAI/addons/internal/connector"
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
	os.Exit(protocol.Run(os.Args, func(st protocol.Startup) contract.Runtime {
		return runtime{Runtime: tools.New(fgapi.New()).WithDataDir(st.DataDir), platform: platform.Platform{}}
	}))
}
