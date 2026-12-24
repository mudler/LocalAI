package mcp

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/mcpauth"
	"golang.org/x/oauth2/clientcredentials"
)

// newRemoteServerTransport returns the RoundTripper that authenticates
// requests to one remote MCP server. Because it sits below the http.Client,
// every MCP transport built on that client (streamable HTTP, SSE) inherits it.
func newRemoteServerTransport(server config.MCPRemoteServer, base http.RoundTripper) (http.RoundTripper, error) {
	if err := server.Validate(); err != nil {
		return nil, err
	}
	if base == nil {
		base = httpclient.HardenedTransport()
	}
	cfg := mcpauth.Config{Endpoint: server.URL}
	if server.OAuth2 != nil {
		provider, err := newClientCredentials(*server.OAuth2, base, time.Now)
		if err != nil {
			return nil, err
		}
		cfg.Provider = provider
	} else if server.Token != "" {
		cfg.Provider = mcpauth.Static(server.Token)
	}
	return mcpauth.NewTransport(base, cfg)
}

func newClientCredentials(cfg config.MCPOAuth2Config, base http.RoundTripper, now func() time.Time) (*mcpauth.ClientCredentials, error) {
	clientID, err := resolveCredential("client_id", cfg.ClientID, cfg.ClientIDEnv)
	if err != nil {
		return nil, err
	}
	clientSecret, err := resolveCredential("client_secret", cfg.ClientSecret, cfg.ClientSecretEnv)
	if err != nil {
		return nil, err
	}
	if base == nil {
		base = httpclient.HardenedTransport()
	}
	var params url.Values
	if len(cfg.EndpointParams) > 0 {
		params = url.Values{}
		for k, v := range cfg.EndpointParams {
			params.Set(k, v)
		}
	}
	conf := &clientcredentials.Config{
		ClientID:       clientID,
		ClientSecret:   clientSecret,
		TokenURL:       cfg.TokenURL,
		Scopes:         cfg.Scopes,
		EndpointParams: params,
	}
	return mcpauth.NewClientCredentials(conf, httpclient.NewWithTimeout(mcpauth.TokenRequestTimeout, httpclient.WithTransport(base)), now), nil
}

func resolveCredential(field, literal, envName string) (string, error) {
	if envName == "" {
		return literal, nil
	}
	// The variable name comes from the model YAML, so this is operator-chosen
	// secret indirection (like stdio "env"), not LocalAI process config.
	v, ok := os.LookupEnv(envName) //nolint:forbidigo // secret indirection named in the model YAML
	if !ok || v == "" {
		return "", fmt.Errorf("oauth2.%s_env: environment variable %q is not set", field, envName)
	}
	return v, nil
}
