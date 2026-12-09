package collectors

import (
	"github.com/mudler/LocalAI/core/services/nodes"
	"github.com/mudler/LocalAI/core/services/reclaim"
)

// NewStaging returns the collector of the "staging" category: the output
// files a distributed worker allocates for one inference, named
// "localai-output-*.tmp" (HTTP file transfer) or "localai-staging-*.tmp"
// (object storage cache). The frontend releases them once it has fetched
// them, so what is left is what no one released.
//
// dirs must be the directories the worker's own output sweep covers (its
// staging directory and its object storage staging-tmp directory), and the
// collector looks only at files directly in them. The file name rule is
// nodes.IsOutputTempName, the same rule the sweep uses, so staged model
// files and request inputs in the same directories are never listed.
//
// An item is one file. Its LastUsed is the modification time. A file
// modified within the grace period is protected. Pass WithInUse to protect
// files the worker knows are in use.
func NewStaging(dirs []string, opts ...Option) reclaim.Collector {
	l := newLister(reclaim.CategoryStaging, dirs, opts)
	l.accept = nodes.IsOutputTempName
	return l
}
