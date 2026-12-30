// SPDX-License-Identifier: MIT
package mcpconns

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/pkg/mcpauth"
	"github.com/mudler/LocalAI/pkg/mcptransport"
)

// Discovery contains only public settings. Never forward server instructions,
// raw challenges or endpoint URLs that could contain credentials.
type Discovery struct {
	Anonymous    bool            `json:"anonymous"`
	Name         string          `json:"name,omitempty"`
	Version      string          `json:"version,omitempty"`
	Protocol     string          `json:"protocol_version,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	OAuth        *OAuthDiscovery `json:"oauth,omitempty"`
}

type OAuthDiscovery struct {
	Issuer     string   `json:"issuer"`
	DCR        bool     `json:"dcr"`
	CIMD       bool     `json:"cimd"`
	PKCES256   bool     `json:"pkce_s256"`
	Refresh    bool     `json:"refresh_token"`
	Revocation bool     `json:"revocation"`
	Supported  []string `json:"scopes_supported"`
	Defaults   []string `json:"default_scopes"`
}

// DiscoverSettings uses an isolated anonymous session. A successful initialize
// is enough to inspect capabilities without listing or invoking any tools.
func (s *Service) DiscoverSettings(ctx context.Context, user, address string) (Discovery, error) {
	var result Discovery
	if err := s.permit(ctx, user); err != nil {
		return result, err
	}
	address = strings.TrimSpace(address)
	if err := CheckURL(address, !s.o.AllowPrivate()); err != nil {
		return result, err
	}
	if len(address) > MaxValueBytes || strings.ContainsAny(address, "?#\\ ") {
		return result, bad("use an MCP address without a query or fragment for discovery")
	}
	ctx, cancel := context.WithTimeout(ctx, s.o.ConnectTimeout)
	defer cancel()
	hc := s.oauthHTTP()
	defer hc.CloseIdleConnections()
	session, err := mcptransport.Connect(ctx, mcpClient, address, hc, s.o.ConnectTimeout)
	var challenge *mcptransport.AuthError
	var params map[string]string
	switch {
	case err == nil:
		defer session.Close()
		init := session.InitializeResult()
		result.Anonymous = true
		result.Protocol = init.ProtocolVersion
		if info := init.ServerInfo; info != nil {
			result.Name = info.Name
			result.Version = info.Version
		}
		if caps := init.Capabilities; caps != nil {
			if caps.Tools != nil {
				result.Capabilities = append(result.Capabilities, "tools")
			}
			if caps.Resources != nil {
				result.Capabilities = append(result.Capabilities, "resources")
			}
			if caps.Prompts != nil {
				result.Capabilities = append(result.Capabilities, "prompts")
			}
		}
	case errors.As(err, &challenge):
		params = mcpauth.Challenge(challenge.Challenge)
	default:
		return result, bad("could not initialize the MCP server for discovery")
	}
	// Public initialization does not rule out OAuth for additional permissions.
	if !secureEndpoint(address) {
		if result.Anonymous {
			return result, nil
		}
		return result, bad("OAuth discovery requires HTTPS or loopback")
	}
	u, _ := url.Parse(address)
	meta, scope, err := lookupResource(ctx, hc, address, u, params)
	if err != nil {
		if result.Anonymous {
			return result, nil
		}
		return result, err
	}
	if result.Name == "" {
		result.Name = meta.ResourceName
	}
	m, err := discoverIssuer(ctx, hc, meta.AuthorizationServers[0])
	if err != nil {
		return result, err
	}
	defaults := defaultScopes(meta, scope)
	if !validScopes(meta.ScopesSupported) || !validScopes(defaults) {
		return result, bad("invalid OAuth scopes")
	}
	settings := &OAuthDiscovery{
		Issuer: m.Issuer, DCR: secureEndpoint(m.RegistrationEndpoint), CIMD: m.ClientIDMetadataDocumentSupported,
		PKCES256: slices.Contains(m.CodeChallengeMethodsSupported, "S256"),
		Refresh:  slices.Contains(m.GrantTypesSupported, "refresh_token"), Revocation: m.RevocationEndpoint != "",
		Supported: []string{}, Defaults: append([]string{}, defaults...),
	}
	for _, scope := range slices.Concat(meta.ScopesSupported, defaults) {
		if !slices.Contains(settings.Supported, scope) {
			settings.Supported = append(settings.Supported, scope)
		}
	}
	result.OAuth = settings
	return result, nil
}
