package application

import (
	"net"
	"sort"
	"strings"

	"github.com/mudler/LocalAI/core/services/studio/datareach"
	"github.com/mudler/LocalAI/core/services/studio/media"
)

// studioModelReach is the serving chain of a chat's model, with the external
// gRPC backends that live at a network address marked: LocalAI does not know
// where such a backend runs.
func (a *Application) studioModelReach(model string) []datareach.ModelHop {
	hops := a.ModelConfigLoader().ServingChain(model)
	out := make([]datareach.ModelHop, 0, len(hops))
	for _, h := range hops {
		out = append(out, datareach.ModelHop{
			Model: h.Model, Via: h.Via, Found: h.Found, Backend: h.Backend, Remote: h.Remote, Upstream: h.Upstream,
			External: h.Backend != "" && externalAtNetwork(a.applicationConfig.ExternalGRPCBackends[h.Backend]),
			Tools:    h.Tools, TooDeep: h.TooDeep,
		})
	}
	return out
}

// externalAtNetwork reports whether the address of an external gRPC backend
// is a host and port that is not this machine. A path to a program, or an
// address on the loopback, runs here.
func externalAtNetwork(uri string) bool {
	if uri == "" {
		return false
	}
	addr := uri
	if _, rest, ok := strings.Cut(uri, "://"); ok {
		addr = rest
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

// studioHelperModels names the models that the media tools and the
// collection tools of a chat on chatModel call, as they pick them when they
// run.
func (a *Application) studioHelperModels(chatModel string) map[string][]string {
	vision, _ := a.studioVisionModel(chatModel)
	out := map[string][]string{"media": {vision, a.studioHelperModel(media.Transcription)}}
	if c := a.applicationConfig; c != nil && c.Collections.EmbeddingModel != "" {
		out["collections"] = []string{c.Collections.EmbeddingModel}
	}
	return out
}

// studioRemoteModels names the models of this instance on a proxy backend.
func (a *Application) studioRemoteModels() []string {
	var out []string
	for _, c := range a.ModelConfigLoader().GetAllModelsConfigs() {
		if c.ServesRemotely() {
			out = append(out, c.Name)
		}
	}
	sort.Strings(out)
	return out
}
