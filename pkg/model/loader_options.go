package model

import (
	"context"
	"maps"

	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"google.golang.org/protobuf/proto"
)

type Options struct {
	backendString  string
	model          string
	modelFile      string
	modelID        string
	configRevision string
	context        context.Context

	gRPCOptions *pb.ModelOptions

	// gRPCOptionsFinalizer runs on a copy of gRPCOptions right before a real
	// load in this process, never on a cache hit and never in distributed
	// mode (the router completes the options when it sends a load). It lets
	// the caller add a value that is costly to fetch or must not sit in the
	// options for long, such as a credential.
	gRPCOptionsFinalizer func(context.Context, *pb.ModelOptions) error

	externalBackends map[string]string

	grpcAttempts      int
	grpcAttemptsDelay int
	parallelRequests  bool

	// localPlacement marks a load that a distributed frontend runs on this
	// machine because the router said that no worker can serve the model.
	// Only Load sets it.
	localPlacement bool

	// modelSize returns the estimated total weight size in bytes, computed by
	// the caller with the vram estimation scaffolding. The loader calls it only
	// after it loads a model, and registers a non-zero size with the watchdog
	// so size-aware eviction can rank models. Requests for a model that is
	// already loaded do not pay for the estimate.
	modelSize func() int64

	// vramRequirement specifies the minimum free VRAM required before this
	// model is loaded. A zero value leaves the vram_requirement_eviction policy idle.
	vramRequirement VRAMRequirement

	// envVars contains model-specific environment variables to pass to the backend process
	envVars map[string]string
}

// WithConfigRevision binds a load to the semantic revision of the resolved
// model configuration. The value is copied into Options and therefore remains
// stable even if the configuration loader refreshes while a load is running.
func WithConfigRevision(revision string) Option {
	return func(o *Options) { o.configRevision = revision }
}

type Option func(*Options)

var EnableParallelRequests = func(o *Options) {
	o.parallelRequests = true
}

func withLocalPlacement() Option {
	return func(o *Options) {
		o.localPlacement = true
	}
}

func WithExternalBackend(name string, uri string) Option {
	return func(o *Options) {
		if o.externalBackends == nil {
			o.externalBackends = make(map[string]string)
		}
		o.externalBackends[name] = uri
	}
}

func WithGRPCAttempts(attempts int) Option {
	return func(o *Options) {
		o.grpcAttempts = attempts
	}
}

func WithGRPCAttemptsDelay(delay int) Option {
	return func(o *Options) {
		o.grpcAttemptsDelay = delay
	}
}

func WithBackendString(backend string) Option {
	return func(o *Options) {
		o.backendString = backend
	}
}

func WithDefaultBackendString(backend string) Option {
	return func(o *Options) {
		if o.backendString == "" {
			o.backendString = backend
		}
	}
}

func WithModel(modelFile string) Option {
	return func(o *Options) {
		o.model = modelFile
	}
}

func WithModelFile(modelFile string) Option {
	return func(o *Options) {
		o.modelFile = modelFile
	}
}

func WithLoadGRPCLoadModelOpts(opts *pb.ModelOptions) Option {
	return func(o *Options) {
		o.gRPCOptions = opts
	}
}

// WithLoadGRPCOptionsFinalizer sets a function that completes the load options
// just before a real load. If it fails, the load fails with its error.
func WithLoadGRPCOptionsFinalizer(fn func(context.Context, *pb.ModelOptions) error) Option {
	return func(o *Options) {
		o.gRPCOptionsFinalizer = fn
	}
}

// finalized returns the options to use for one real load: o itself when there
// is no finalizer, else a copy that holds a finalized clone of the load
// options.
func (o *Options) finalized() (*Options, error) {
	if o.gRPCOptionsFinalizer == nil || o.gRPCOptions == nil {
		return o, nil
	}
	cp := *o
	cp.gRPCOptions = proto.Clone(o.gRPCOptions).(*pb.ModelOptions)
	if err := o.gRPCOptionsFinalizer(o.context, cp.gRPCOptions); err != nil {
		return nil, err
	}
	return &cp, nil
}

// detachedLoadContext preserves values from ctx while detaching cancellation
// and deadlines so a local cold load outlives the initiating client request.
func detachedLoadContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

// withoutCancel returns a shallow copy of o whose context preserves values
// without propagating cancellation or deadlines from the caller's request.
func (o *Options) withoutCancel() *Options {
	cp := *o
	cp.context = detachedLoadContext(o.context)
	return &cp
}

func WithContext(ctx context.Context) Option {
	return func(o *Options) {
		o.context = ctx
	}
}

func WithModelID(id string) Option {
	return func(o *Options) {
		o.modelID = id
	}
}

func WithModelSizeBytes(bytes int64) Option {
	return WithModelSizeEstimate(func() int64 { return bytes })
}

// WithModelSizeEstimate sets the function that estimates the weight size of
// the model. The loader calls it only when it loads the model.
func WithModelSizeEstimate(estimate func() int64) Option {
	return func(o *Options) {
		o.modelSize = estimate
	}
}

// VRAMRequirement specifies the minimum free GPU memory required before a cold
// load proceeds when vram_requirement_eviction is enabled.
type VRAMRequirement struct {
	// PerGPU is the minimum free memory (bytes) on each required GPU.
	PerGPU uint64
	// Total is the minimum combined free memory (bytes) across the k best
	// eligible GPUs.
	Total uint64
	// GPUs is the number of eligible GPUs required. Zero means all eligible
	// GPUs when Total > 0 (or 1 when only PerGPU > 0).
	GPUs int
}

// IsZero reports whether no VRAM requirement is configured.
func (r VRAMRequirement) IsZero() bool {
	return r.PerGPU == 0 && r.Total == 0
}

// WithVRAMRequirement sets the minimum free VRAM requirement that eligible
// GPUs must satisfy before a cold load may proceed. The watchdog only acts
// on it when the vram_requirement_eviction policy is enabled.
func WithVRAMRequirement(req VRAMRequirement) Option {
	return func(o *Options) {
		o.vramRequirement = req
	}
}

func WithEnvVars(envVars map[string]string) Option {
	snapshot := maps.Clone(envVars)
	return func(o *Options) {
		o.envVars = maps.Clone(snapshot)
	}
}

func NewOptions(opts ...Option) *Options {
	o := &Options{
		gRPCOptions:       &pb.ModelOptions{},
		context:           context.Background(),
		grpcAttempts:      20,
		grpcAttemptsDelay: 2,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}
