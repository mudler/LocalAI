package promptcachesvc

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/mudler/LocalAI"

var (
	pullsOnce sync.Once
	pulls     metric.Int64Counter
)

// recordPull counts one promptcache.pull that this frontend sent.
func recordPull(ctx context.Context, node, outcome string) {
	pullsOnce.Do(func() {
		pulls, _ = otel.Meter(meterName).Int64Counter("localai_prompt_cache_cluster_pulls_total",
			metric.WithDescription("Pull requests this frontend sent to a node for the cluster copy of the prompt cache"))
	})
	if pulls != nil {
		pulls.Add(ctx, 1, metric.WithAttributes(attribute.String("node", node), attribute.String("outcome", outcome)))
	}
}

// RegisterClusterMetrics exports the counters that the workers last reported,
// and the size of the central store. storeBytes reports false when it is not
// known. Every frontend exports the same workers, so a query over several
// frontends takes the maximum of a node, not the sum. It reads nothing from
// the database or the workers: a scrape costs no call.
func (d *Distributed) RegisterClusterMetrics(meter metric.Meter, storeBytes func() (int64, bool)) error {
	uploads, err1 := meter.Int64ObservableCounter("localai_prompt_cache_cluster_uploads_total",
		metric.WithDescription("Prompt cache entries a node uploaded to the central store"))
	uploadBytes, err2 := meter.Int64ObservableCounter("localai_prompt_cache_cluster_upload_bytes_total",
		metric.WithDescription("Bytes a node uploaded to the central prompt cache store"))
	hits, err3 := meter.Int64ObservableCounter("localai_prompt_cache_cluster_pull_hits_total",
		metric.WithDescription("Pulled prompt cache entries that a backend of the node read"))
	misses, err4 := meter.Int64ObservableCounter("localai_prompt_cache_cluster_pull_misses_total",
		metric.WithDescription("Pulled prompt cache entries that no backend of the node read in time"))
	backlog, err5 := meter.Int64ObservableGauge("localai_prompt_cache_cluster_backlog_bytes",
		metric.WithDescription("Bytes that wait on a node for their upload to the central prompt cache store"))
	stored, err6 := meter.Int64ObservableGauge("localai_prompt_cache_cluster_store_bytes",
		metric.WithDescription("Bytes in the central prompt cache store"))
	for _, err := range []error{err1, err2, err3, err4, err5, err6} {
		if err != nil {
			return err
		}
	}
	_, err := meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		for name, u := range d.lastCluster() {
			at := metric.WithAttributes(attribute.String("node", name))
			o.ObserveInt64(uploads, u.Uploaded, at)
			o.ObserveInt64(uploadBytes, u.UploadedBytes, at)
			o.ObserveInt64(hits, u.PullHits, at)
			o.ObserveInt64(misses, u.PullMisses, at)
			o.ObserveInt64(backlog, u.BacklogBytes, at)
		}
		if n, ok := storeBytes(); ok {
			o.ObserveInt64(stored, n)
		}
		return nil
	}, uploads, uploadBytes, hits, misses, backlog, stored)
	return err
}
