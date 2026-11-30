package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/p2pnet"
)

func WithP2PRelayOverrides(addrs []string) AppOption {
	return func(o *ApplicationConfig) { o.P2PRelayOverrides = slices.Clone(addrs) }
}

// ParseP2PRelayOverrides checks one source without resolving names or dialing.
func ParseP2PRelayOverrides(entries []string) ([]string, error) {
	if entries == nil {
		return nil, nil
	}
	if len(entries) == 0 {
		return nil, errors.New("empty relay list")
	}
	out := make([]string, len(entries))
	for i, raw := range entries {
		addr := strings.TrimSpace(raw)
		switch addr {
		case "":
			return nil, fmt.Errorf("empty relay at position %d", i+1)
		case "none":
			if len(entries) != 1 {
				return nil, errors.New("none must be the only relay entry")
			}
		default:
			if err := p2pnet.ValidateRelayAddr(addr); err != nil {
				return nil, err
			}
		}
		out[i] = addr
	}
	return out, nil
}
