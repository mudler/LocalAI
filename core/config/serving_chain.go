// SPDX-License-Identifier: MIT

package config

import "net/url"

// ServingHop is one model that a request to a model can reach: the model
// itself, or a model it hands the request to.
type ServingHop struct {
	// Model is the name of the model.
	Model string
	// Via says how the walk reached the model: "" for the model that was
	// asked, else alias, vision_alias, failover, router, router_fallback,
	// router_classifier or pipeline.
	Via string
	// Found is false when no configuration has this name.
	Found bool
	// Backend is the backend of the configuration as written. It is empty
	// when the model has no backend of its own (an alias, a failover chain, a
	// router) or the backend is detected when the model loads.
	Backend string
	// Remote is true when Backend is a proxy backend that forwards the
	// request to another server (see IsRemoteBackend).
	Remote bool
	// Upstream is the host name of the proxy's upstream_url, when the backend
	// is remote and the address parses. It never carries a path, a port or
	// credentials.
	Upstream string
	// Tools lists what the configuration attaches on the server side (see
	// AttachedTools): a request to the model can run these tools.
	Tools []string
	// TooDeep is true when the walk stopped at this model because the chain
	// is longer than it follows. What lies beyond is not known.
	TooDeep bool
}

// ServingChain lists every model a request to name can reach: the model, the
// target of an alias, the vision alias, every failover target, the router's
// candidates, fallback and classifier model, and the stages of a pipeline,
// each once, in the order the walk meets them. Any of them can receive the
// request, so a caller that asks where the data of a request goes must look at
// all of them. A name without a configuration is a hop with Found false. The
// walk stops after maxClientModelDepth levels and marks the hop TooDeep.
func (bcl *ModelConfigLoader) ServingChain(name string) []ServingHop {
	if bcl == nil || name == "" {
		return []ServingHop{{Model: name}}
	}
	var out []ServingHop
	seen := map[string]bool{}
	var walk func(name, via string, depth int)
	walk = func(name, via string, depth int) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		hop := ServingHop{Model: name, Via: via}
		cfg, ok := bcl.GetModelConfig(name)
		if !ok {
			out = append(out, hop)
			return
		}
		hop.Found = true
		hop.Backend = cfg.Backend
		hop.Remote = IsRemoteBackend(cfg.Backend)
		if hop.Remote && cfg.Proxy.UpstreamURL != "" {
			if u, err := url.Parse(cfg.Proxy.UpstreamURL); err == nil {
				hop.Upstream = u.Hostname()
			}
		}
		hop.Tools = cfg.AttachedTools()
		if depth >= maxClientModelDepth {
			hop.TooDeep = true
			out = append(out, hop)
			return
		}
		out = append(out, hop)
		type next struct{ model, via string }
		var nexts []next
		nexts = append(nexts, next{cfg.Alias, "alias"}, next{cfg.VisionAlias, "vision_alias"})
		if cfg.Failover != nil {
			for _, t := range cfg.Failover.Targets {
				nexts = append(nexts, next{t.Model, "failover"})
			}
		}
		for _, c := range cfg.Router.Candidates {
			nexts = append(nexts, next{c.Model, "router"})
		}
		nexts = append(nexts, next{cfg.Router.Fallback, "router_fallback"}, next{cfg.Router.ClassifierModel, "router_classifier"})
		for _, m := range []string{cfg.Pipeline.LLM, cfg.Pipeline.TTS, cfg.Pipeline.Transcription, cfg.Pipeline.VAD, cfg.Pipeline.SoundDetection} {
			nexts = append(nexts, next{m, "pipeline"})
		}
		for _, n := range nexts {
			walk(n.model, n.via, depth+1)
		}
	}
	walk(name, "", 0)
	return out
}
