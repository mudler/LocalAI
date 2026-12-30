// SPDX-License-Identifier: MIT

package http

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/replication"
	"github.com/mudler/LocalAI/pkg/httpclient"
)

// ReplicaHandler keeps the receiver free of jobs, migrations and application
// sessions. The primary owns authentication and all side effects, including
// on GET routes. Only content-hashed UI assets and an opt-in scoped catalog
// can be served locally to application clients.
func ReplicaHandler(store *replication.Store, pair, catalog, primary string) (http.Handler, error) {
	if store == nil || len(pair) < 32 || (catalog != "" && len(catalog) < 32) {
		return nil, errors.New("invalid replica store or credentials")
	}
	if catalog != "" && catalog == pair {
		return nil, errors.New("the catalog token must differ from the pairing token")
	}
	peer := store.Handler(pair)
	var proxy *httputil.ReverseProxy
	if primary != "" {
		if err := replication.CheckURL(primary); err != nil {
			return nil, err
		}
		upstream, err := url.Parse(primary)
		if err != nil {
			return nil, err
		}
		proxy = &httputil.ReverseProxy{
			Transport: httpclient.HardenedTransport(),
			Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(upstream)
				// Never relay a client-chosen trusted proxy chain or prefix.
				for k := range r.Out.Header {
					if strings.HasPrefix(strings.ToLower(k), "x-forwarded-") {
						r.Out.Header.Del(k)
					}
				}
				r.Out.Header.Del("X-Real-IP")
				r.SetXForwarded()
				r.Out.Header.Set("LocalAI-Replica-Hop", "1")
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
				http.Error(w, "primary unavailable", http.StatusBadGateway)
			},
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("LocalAI-Replica-Hop") != "" {
			http.Error(w, "replica forwarding loop", http.StatusLoopDetected)
			return
		}
		if strings.HasPrefix(r.URL.Path, replication.PeerPath) {
			peer.ServeHTTP(w, r)
			return
		}
		local, deny := receiverCredentials(r, pair, catalog)
		if deny {
			http.Error(w, "receiver credential", http.StatusForbidden)
			return
		}
		if local {
			if r.Method != http.MethodGet || (r.URL.Path != "/v1/models" && r.URL.Path != "/models") {
				http.Error(w, "catalog is read-only", http.StatusForbidden)
				return
			}
			if r.URL.RawQuery != "" {
				http.Error(w, "catalog filters are unavailable", http.StatusBadRequest)
				return
			}
			p, names, err := store.ModelNames(r.Context())
			if err != nil {
				http.Error(w, "model catalog unavailable", http.StatusServiceUnavailable)
				return
			}
			data := make([]schema.OpenAIModel, 0, len(names))
			for _, name := range names {
				data = append(data, schema.OpenAIModel{ID: name, Object: "model", Created: p.Created.Unix(), OwnedBy: "localai"})
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("LocalAI-Replica-Point", p.ID)
			_ = json.NewEncoder(w).Encode(schema.ModelsDataResponse{Object: "list", Data: data})
			return
		}
		if proxy == nil {
			http.NotFound(w, r)
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/assets/") && fs.ValidPath(r.URL.Path[1:]) {
			name := "react-ui/dist" + r.URL.Path
			// Unknown hashes may belong to a newer primary. Fall through.
			if entry, err := fs.Stat(reactUI, name); err == nil && entry.Mode().IsRegular() {
				w.Header().Set("Cache-Control", immutableAssetCacheControl)
				http.ServeFileFS(w, r, reactUI, name)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}), nil
}

// Pairing and catalog keys have no application authority. Catch accidental
// use through any of LocalAI's normal authentication headers, and refuse
// ambiguous bearer lists before forwarding a request to the primary.
func receiverCredentials(r *http.Request, pair, catalog string) (local, deny bool) {
	matches := func(value, secret string) bool {
		return secret != "" && subtle.ConstantTimeCompare([]byte(value), []byte(secret)) == 1
	}
	auth := r.Header.Values("Authorization")
	if len(auth) > 1 {
		return false, true
	}
	for _, h := range []string{"Authorization", "X-Api-Key", "Xi-Api-Key", "Api-Key", "X-Auth-Token"} {
		for _, value := range r.Header.Values(h) {
			fields := strings.Fields(value)
			for _, field := range fields {
				key := strings.TrimRight(field, ",")
				if matches(key, pair) {
					return false, true
				}
				if matches(key, catalog) {
					if h != "Authorization" || len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") || fields[1] != key {
						return false, true
					}
					local = true
				}
			}
		}
	}
	for _, cookie := range r.Cookies() {
		if matches(cookie.Value, pair) || matches(cookie.Value, catalog) {
			return false, true
		}
	}
	return local, false
}
