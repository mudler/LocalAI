package application

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/promptcache"
	"github.com/mudler/LocalAI/core/services/cluster"
	"github.com/mudler/LocalAI/core/services/promptcachesvc"
	pccluster "github.com/mudler/LocalAI/core/services/promptcachesvc/cluster"
	"github.com/mudler/LocalAI/core/services/storage"
	"github.com/mudler/xlog"
	"gorm.io/gorm"
)

// ErrPromptCacheCluster refuses to turn the cluster copy of the disk prompt
// cache on. The text carries the reason: disk_cache_off or no_common_store.
var ErrPromptCacheCluster = errors.New("the cluster copy of the prompt cache cannot be turned on")

var promptCacheClusterWhy = map[string]string{
	pccluster.OffDiskCache:     "the disk prompt cache is off",
	pccluster.OffNoCommonStore: "the frontends do not all use one object store: configure S3 or give them one shared data path",
}

// startPromptCacheCluster builds the central store of the cluster copy on this
// frontend and connects it to dist. Only distributed mode has one: the
// pool of workers of a single instance has no shared database for the index
// and the purge log. The tables are made here, also while the switch is off;
// no row is written then. A failure leaves the disk prompt cache as it is,
// without the cluster copy.
func (a *Application) startPromptCacheCluster(ctx context.Context, db *gorm.DB, ledger promptcachesvc.Ledger, dist *promptcachesvc.Distributed) {
	d := a.distributed
	objects, err := promptCacheObjects(ctx, a.ApplicationConfig().Distributed, d.Store)
	if err != nil {
		xlog.Error("the cluster copy of the prompt cache is not available", "error", err)
		return
	}
	if a.ApplicationConfig().PromptCache.Cluster && a.ApplicationConfig().Distributed.PromptCacheOpenToWorkers() {
		xlog.Warn("the workers have credentials that open the bucket of the prompt cache copies, so one compromised worker can read the cached prompts of every user; set --prompt-cache-storage-bucket with an access key of its own to prevent it")
	}
	if a.ApplicationConfig().PromptCache.Cluster && d.NATS != nil {
		// The address can come from the cluster settings, not only from the flag.
		if url, err := d.NATS.natsURL(ctx); err != nil {
			xlog.Warn("could not read the NATS address of the cluster", "error", err)
		} else if a.ApplicationConfig().Distributed.WorkersShareNATS(url) {
			xlog.Warn("the workers have no NATS credentials of their own, so one compromised worker can read the download links of the prompt cache copies of every user and send false pulls to other workers; set --nats-account-seed and refuse anonymous clients on the NATS server to prevent it")
		}
	}
	store, err := pccluster.New(pccluster.Service{
		DB: db, Objects: objects, Ledger: ledger,
		Settings:   func() config.PromptCacheConfig { return a.ApplicationConfig().PromptCache },
		ModelTTLs:  a.promptCacheModelTTLs,
		InstanceID: a.ApplicationConfig().Distributed.InstanceID,
		Live: func(ctx context.Context) ([]string, error) {
			live, err := d.Instances.ListLive(ctx, cluster.InstanceLiveness)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(live))
			for _, i := range live {
				ids = append(ids, i.ID)
			}
			return ids, nil
		},
	})
	if err != nil {
		xlog.Error("the cluster copy of the prompt cache is not available", "error", err)
		return
	}
	d.Registry.SetNewHolderHook(store.ForgetNode)
	runner := pccluster.NewRunner(store, d.Broadcaster, promptcachesvc.SweepInterval)
	dist.Store = store
	dist.StoreStatus = func(ctx context.Context) *promptcachesvc.ClusterStatus {
		return promptCacheClusterStatus(ctx, store)
	}
	a.promptCacheMu.Lock()
	a.promptCacheStore, a.promptCacheRunner = store, runner
	a.promptCacheMu.Unlock()

	if sender, ok := d.Unloader.(promptcachesvc.PullSender); ok && d.ModelAdapter != nil {
		puller := promptcachesvc.NewPuller(store, sender, a.promptCacheClusterOn, ledger.LastSeq)
		puller.NodeName = dist.NodeName
		d.ModelAdapter.SetPromptCachePuller(puller)
	}
	if err := dist.RegisterClusterMetrics(otel.Meter("github.com/mudler/LocalAI"), runner.StoredBytes); err != nil {
		xlog.Warn("The metrics of the prompt cache cluster copy are not available", "error", err)
	}
	if err := runner.Start(ctx); err != nil {
		// The store works, but other frontends cannot turn the switch on.
		xlog.Error("the cluster copy of the prompt cache does not run its background work", "error", err)
	}
}

// promptCacheObjects returns the object store of the cluster copy: the bucket
// configured for it, else the store of the file staging.
func promptCacheObjects(ctx context.Context, cfg config.DistributedConfig, staging storage.ObjectStore) (storage.ObjectStore, error) {
	s, ok := cfg.PromptCacheBucket()
	if !ok {
		return staging, nil
	}
	store, err := storage.NewS3Store(ctx, storage.S3Config{
		Endpoint: s.URL, Region: s.Region, Bucket: s.Bucket,
		AccessKeyID: s.AccessKey, SecretAccessKey: s.SecretKey,
		ForcePathStyle: true, // required for MinIO
	})
	if err != nil {
		return nil, fmt.Errorf("initializing the S3 storage of the prompt cache: %w", err)
	}
	return store, nil
}

func promptCacheClusterStatus(ctx context.Context, s *pccluster.Service) *promptcachesvc.ClusterStatus {
	st := &promptcachesvc.ClusterStatus{}
	if !s.Settings().Cluster {
		return st
	}
	st.OffReason = s.OffReason(ctx)
	st.Enabled = st.OffReason == ""
	u, err := s.Usage(ctx)
	if err != nil {
		xlog.Warn("could not read the central prompt cache store", "error", err)
		return st
	}
	st.Store = &promptcachesvc.StoreStatus{Kind: u.Kind, Files: u.Files, Bytes: u.Bytes, MaxBytes: u.MaxBytes}
	return st
}

func (a *Application) promptCacheClusterOn() bool {
	c := a.ApplicationConfig().PromptCache
	return c.Cluster && !c.DiskDisabled
}

// PromptCacheStore is the central store of the cluster copy, nil when this
// frontend has none.
func (a *Application) PromptCacheStore() *pccluster.Service {
	a.promptCacheMu.RLock()
	defer a.promptCacheMu.RUnlock()
	return a.promptCacheStore
}

// CheckPromptCacheCluster refuses a patch that turns the cluster copy on while
// it cannot run, with ErrPromptCacheCluster. Call it before the patch is
// stored. It asks every live frontend which object store it uses, so it can
// take a few seconds. A patch that leaves the switch alone, and a server that
// is not distributed, where the switch does nothing, pass.
func (a *Application) CheckPromptCacheCluster(ctx context.Context, patch config.RuntimeSettings) error {
	now := a.ApplicationConfig().PromptCache
	distributed := a.distributed != nil || a.ClusterSettings() != nil
	if !distributed || patch.PromptCacheCluster == nil || !*patch.PromptCacheCluster || now.Cluster {
		return nil
	}
	diskOn := !now.DiskDisabled
	if patch.PromptCacheDisk != nil {
		diskOn = *patch.PromptCacheDisk
	}
	a.promptCacheMu.RLock()
	runner := a.promptCacheRunner
	a.promptCacheMu.RUnlock()
	why := ""
	switch {
	case !diskOn:
		why = pccluster.OffDiskCache
	case runner == nil || !runner.ConfirmCommonStore(ctx):
		why = pccluster.OffNoCommonStore
	default:
		return nil
	}
	return fmt.Errorf("%w (%s): %s", ErrPromptCacheCluster, why, promptCacheClusterWhy[why])
}

// promptCacheOptOut lists the models (model16) kept out of the cluster copy.
// A model whose configurations disagree stays out.
func (a *Application) promptCacheOptOut() []string {
	cl := a.ModelConfigLoader()
	if cl == nil {
		return nil
	}
	var out []string
	for _, c := range cl.GetAllModelsConfigs() {
		if c.Model != "" && !config.PromptCacheModelCluster(c.Options) {
			out = append(out, promptcache.ModelID(c.Model))
		}
	}
	return out
}
