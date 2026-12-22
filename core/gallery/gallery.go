package gallery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lithammer/fuzzysearch/fuzzy"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/vram"
	"github.com/mudler/LocalAI/pkg/xsync"
	"github.com/mudler/xlog"
	"golang.org/x/sync/singleflight"

	"gopkg.in/yaml.v3"
)

// validateGalleryConfigURL guards the gallery config fetch against SSRF. A
// gallery config URL can be attacker-controlled (e.g. POST /models/apply with
// an empty id fetches it directly), so a plain http(s) URL must not be allowed
// to reach private, loopback, link-local or cloud-metadata addresses. Other
// schemes (huggingface://, github:, oci://, ollama://, file://) resolve to
// fixed public services or local files and are not a network-SSRF vector, so
// they are left untouched.
// See https://github.com/mudler/LocalAI/issues/10665
func validateGalleryConfigURL(rawURL string) error {
	if isPlainHTTPURL(rawURL) {
		// The read goes through the environment proxy when one applies, and
		// then a name that only the proxy can resolve is fine.
		return httpclient.ValidateExternalURLWithProxy(rawURL)
	}
	return nil
}

// readGalleryConfig reads a gallery config url after validateGalleryConfigURL
// passed it. A plain http(s) url goes through the external-only client, which
// checks every redirect hop and the dialled address too: checking only the
// first URL lets a public host redirect the read to a loopback, private or
// metadata address. Other schemes keep the shared download client, because
// they resolve to fixed services or to a mirror the operator configured (for
// example HF_ENDPOINT on the local network).
func readGalleryConfig(ctx context.Context, url, basePath string, f func(url string, d []byte) error) error {
	uri := downloader.URI(url)
	root := galleryConfigReadRoot(url, basePath)
	if isPlainHTTPURL(url) {
		return uri.ReadExternalWithCallback(ctx, root, f)
	}
	return uri.ReadWithAuthorizationAndCallback(ctx, root, "", f)
}

func isPlainHTTPURL(rawURL string) bool {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func GetGalleryConfigFromURL[T any](url string, basePath string) (T, error) {
	var config T
	if err := validateGalleryConfigURL(url); err != nil {
		xlog.Error("refusing to fetch gallery config", "error", err, "url", url)
		return config, err
	}
	err := readGalleryConfig(context.Background(), url, basePath, func(url string, d []byte) error {
		return yaml.Unmarshal(d, &config)
	})
	if err != nil {
		xlog.Error("failed to get gallery config for url", "error", err, "url", url)
		return config, err
	}
	return config, nil
}

func GetGalleryConfigFromURLWithContext[T any](ctx context.Context, url string, basePath string) (T, error) {
	var config T
	if err := validateGalleryConfigURL(url); err != nil {
		xlog.Error("refusing to fetch gallery config", "error", err, "url", url)
		return config, err
	}
	err := readGalleryConfig(ctx, url, basePath, func(url string, d []byte) error {
		return yaml.Unmarshal(d, &config)
	})
	if err != nil {
		xlog.Error("failed to get gallery config for url", "error", err, "url", url)
		return config, err
	}
	return config, nil
}

func ReadConfigFile[T any](filePath string) (*T, error) {
	// Read the YAML file
	yamlFile, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read YAML file: %v", err)
	}

	// Unmarshal YAML data into a Config struct
	var config T
	err = yaml.Unmarshal(yamlFile, &config)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal YAML: %v", err)
	}

	return &config, nil
}

type GalleryElement interface {
	SetGallery(gallery config.Gallery)
	SetInstalled(installed bool)
	GetName() string
	GetDescription() string
	GetTags() []string
	GetInstalled() bool
	GetLicense() string
	GetGallery() config.Gallery
}

type GalleryElements[T GalleryElement] []T

func (gm GalleryElements[T]) Search(term string) GalleryElements[T] {
	var filteredModels GalleryElements[T]
	term = strings.ToLower(term)
	for _, m := range gm {
		if fuzzy.Match(term, strings.ToLower(m.GetName())) ||
			fuzzy.Match(term, strings.ToLower(m.GetGallery().Name)) ||
			strings.Contains(strings.ToLower(m.GetName()), term) ||
			strings.Contains(strings.ToLower(m.GetDescription()), term) ||
			strings.Contains(strings.ToLower(m.GetGallery().Name), term) ||
			strings.Contains(strings.ToLower(strings.Join(m.GetTags(), ",")), term) {
			filteredModels = append(filteredModels, m)
		}
	}

	return filteredModels
}

// FilterGalleryModelsByUsecase returns models whose known_usecases include all
// the bits set in usecase. For example, passing FLAG_CHAT matches any model
// with the chat usecase; passing FLAG_CHAT|FLAG_VISION matches only models
// that have both.
func FilterGalleryModelsByUsecase(models GalleryElements[*GalleryModel], usecase config.ModelConfigUsecase) GalleryElements[*GalleryModel] {
	var filtered GalleryElements[*GalleryModel]
	for _, m := range models {
		u := m.GetKnownUsecases()
		if u != nil && (*u&usecase) == usecase {
			filtered = append(filtered, m)
		}
	}
	return filtered
}

// FilterGalleryModelsByMultimodal returns models whose known_usecases span two
// or more orthogonal modality groups (e.g. chat+vision, tts+transcript).
func FilterGalleryModelsByMultimodal(models GalleryElements[*GalleryModel]) GalleryElements[*GalleryModel] {
	var filtered GalleryElements[*GalleryModel]
	for _, m := range models {
		u := m.GetKnownUsecases()
		if u != nil && config.IsMultimodal(*u) {
			filtered = append(filtered, m)
		}
	}
	return filtered
}

func (gm GalleryElements[T]) FilterByTag(tag string) GalleryElements[T] {
	var filtered GalleryElements[T]
	for _, m := range gm {
		for _, t := range m.GetTags() {
			if strings.EqualFold(t, tag) {
				filtered = append(filtered, m)
				break
			}
		}
	}
	return filtered
}

// SortByName returns a sorted copy and leaves gm as it was, like the other Sort
// methods. The listing handlers sort the cached gallery, which every request
// shares: sorting it in place reordered the listing for every later request
// and raced with concurrent ones.
func (gm GalleryElements[T]) SortByName(sortOrder string) GalleryElements[T] {
	gm = slices.Clone(gm)
	slices.SortFunc(gm, func(a, b T) int {
		r := strings.Compare(strings.ToLower(a.GetName()), strings.ToLower(b.GetName()))
		if sortOrder == "desc" {
			return -r
		}
		return r
	})
	return gm
}

func (gm GalleryElements[T]) SortByRepository(sortOrder string) GalleryElements[T] {
	gm = slices.Clone(gm)
	slices.SortFunc(gm, func(a, b T) int {
		r := strings.Compare(strings.ToLower(a.GetGallery().Name), strings.ToLower(b.GetGallery().Name))
		if sortOrder == "desc" {
			return -r
		}
		return r
	})
	return gm
}

func (gm GalleryElements[T]) SortByLicense(sortOrder string) GalleryElements[T] {
	gm = slices.Clone(gm)
	slices.SortFunc(gm, func(a, b T) int {
		licenseA := a.GetLicense()
		licenseB := b.GetLicense()
		var r int
		if licenseA == "" && licenseB != "" {
			r = 1
		} else if licenseA != "" && licenseB == "" {
			r = -1
		} else {
			r = strings.Compare(strings.ToLower(licenseA), strings.ToLower(licenseB))
		}
		if sortOrder == "desc" {
			return -r
		}
		return r
	})
	return gm
}

func (gm GalleryElements[T]) SortByInstalled(sortOrder string) GalleryElements[T] {
	gm = slices.Clone(gm)
	slices.SortFunc(gm, func(a, b T) int {
		var r int
		// Sort by installed status: installed items first (true > false)
		if a.GetInstalled() != b.GetInstalled() {
			if a.GetInstalled() {
				r = -1
			} else {
				r = 1
			}
		} else {
			r = strings.Compare(strings.ToLower(a.GetName()), strings.ToLower(b.GetName()))
		}
		if sortOrder == "desc" {
			return -r
		}
		return r
	})
	return gm
}

func (gm GalleryElements[T]) FindByName(name string) T {
	for _, m := range gm {
		if strings.EqualFold(m.GetName(), name) {
			return m
		}
	}
	var zero T
	return zero
}

func (gm GalleryElements[T]) Paginate(pageNum int, itemsNum int) GalleryElements[T] {
	start := (pageNum - 1) * itemsNum
	end := start + itemsNum
	if start > len(gm) {
		start = len(gm)
	}
	if end > len(gm) {
		end = len(gm)
	}
	return gm[start:end]
}

func FindGalleryElement[T GalleryElement](models []T, name string) T {
	var model T
	name = strings.ReplaceAll(name, string(os.PathSeparator), "__")

	if !strings.Contains(name, "@") {
		for _, m := range models {
			if strings.EqualFold(strings.ToLower(m.GetName()), strings.ToLower(name)) {
				model = m
				break
			}
		}

	} else {
		for _, m := range models {
			if strings.EqualFold(strings.ToLower(name), strings.ToLower(fmt.Sprintf("%s@%s", m.GetGallery().Name, m.GetName()))) {
				model = m
				break
			}
		}
	}

	return model
}

// List available models
// Models galleries are a list of yaml files that are hosted on a remote server (for example github).
// Each yaml file contains a list of models that can be downloaded and optionally overrides to define a new model setting.
//
// A gallery that cannot be read is skipped and reported in the returned
// failures, so one broken source does not hide the others. The error is set
// only when every source failed and nothing was found.
func AvailableGalleryModels(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryModel], []SourceFailure, error) {
	var models []*GalleryModel
	var failures []SourceFailure

	isInstalled := installedConfigs(systemState.Model.ModelsPath)

	// Get models from galleries
	for _, gallery := range galleries {
		unlock := lockOCIGallery(gallery)
		galleryModels, err := getGalleryElements(gallery, systemState.Model.ModelsPath, systemState.RequireBackendIntegrity, func(model *GalleryModel) bool {
			return isInstalled(model.GetName())
		})
		if err != nil {
			unlock()
			failures = append(failures, skipSource(gallery, err))
			continue
		}

		// Resolve model URLs locally (for local galleries) and collect unique
		// URLs that need fetching for backend resolution.
		uniqueURLs := map[string]struct{}{}
		usable := make([]*GalleryModel, 0, len(galleryModels))
		for _, m := range galleryModels {
			if m.URL != "" {
				m.URL = resolveModelURLLocally(m.URL, gallery.URL)
				// The gallery carried on the entry is the one the index was
				// really read from, with a .ref indirection already followed,
				// so it is the root an entry path is relative to.
				resolved, err := resolveGalleryEntryURL(m.URL, m.GetGallery(), systemState.Model.ModelsPath)
				if err != nil {
					// One unusable entry must not cost the user the rest of
					// the gallery, so it is dropped and named rather than
					// failing the listing. It is left out entirely because an
					// entry whose url does not resolve cannot be installed,
					// and offering it would only fail later and further away.
					xlog.Error("dropping a gallery entry whose url does not resolve",
						"gallery", gallery.Name, "model", m.Name, "url", m.URL, "error", err)
					continue
				}
				m.URL = resolved
			}
			usable = append(usable, m)
			if m.Backend == "" && m.URL != "" {
				uniqueURLs[m.URL] = struct{}{}
			}
		}
		galleryModels = usable
		unlock()

		// Pre-warm cache with parallel fetches to avoid sequential HTTP
		// requests on cold start (~50 unique gallery config files).
		if len(uniqueURLs) > 0 {
			urls := make([]string, 0, len(uniqueURLs))
			for u := range uniqueURLs {
				urls = append(urls, u)
			}
			prefetchModelConfigs(urls, systemState.Model.ModelsPath)
		}

		// Resolve backends from warm cache.
		for _, m := range galleryModels {
			if m.Backend == "" {
				m.Backend = resolveBackend(m, systemState.Model.ModelsPath)
			}
		}

		models = append(models, galleryModels...)
	}

	if err := allSourcesFailed(len(galleries), len(models), failures); err != nil {
		return nil, failures, err
	}
	return models, failures, nil
}

// SourceFailure names a gallery that could not be read. Reason is short and
// safe to show: it never carries the URL, credentials or the raw error.
type SourceFailure struct {
	Name   string `json:"source"`
	Reason string `json:"reason"`
}

// skipSource logs a gallery that could not be read and returns its failure.
// Only the gallery name is logged: the URL may carry credentials or a token.
func skipSource(g config.Gallery, err error) SourceFailure {
	f := SourceFailure{Name: g.Name, Reason: safeFailureReason(err)}
	if f.Name == "" {
		f.Name = "unnamed gallery"
	}
	xlog.Warn("skipping a gallery that could not be read", "gallery", f.Name, "reason", f.Reason)
	return f
}

// safeFailureReason maps an error to a short fixed phrase. The raw text of a
// fetch error usually holds the URL, so it is never passed on.
func safeFailureReason(err error) string {
	msg := strings.ToLower(err.Error())
	hasStatus := func(codes ...string) bool {
		for _, c := range codes {
			if statusCodeRe(c).MatchString(msg) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "timed out"
	case errors.Is(err, os.ErrNotExist) || hasStatus("404") || strings.Contains(msg, "not found") || strings.Contains(msg, "no such file"):
		return "not found"
	case hasStatus("401", "403") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "forbidden"):
		return "access denied"
	case strings.Contains(msg, "yaml") || strings.Contains(msg, "unmarshal"):
		return "invalid content"
	default:
		return "could not be fetched"
	}
}

// statusCodeRe matches an HTTP status as a whole number, so 14043 is not a 404.
func statusCodeRe(code string) *regexp.Regexp {
	return regexp.MustCompile(`(^|\D)` + code + `(\D|$)`)
}

// allSourcesFailed returns an error only when there was at least one source,
// every one failed and no element was found.
func allSourcesFailed(sources, found int, failures []SourceFailure) error {
	if sources == 0 || found > 0 || len(failures) < sources {
		return nil
	}
	names := make([]string, 0, len(failures))
	for _, f := range failures {
		names = append(names, f.Name+" ("+f.Reason+")")
	}
	return fmt.Errorf("could not read any gallery: %s", strings.Join(names, ", "))
}

var (
	availableModelsMu    sync.RWMutex
	availableModelsCache GalleryElements[*GalleryModel]
	// The sources the last load could not read, served next to the cache.
	availableModelsFailures []SourceFailure
	// Whether a load has happened, tracked apart from the slice itself. A
	// gallery that legitimately holds nothing caches as an empty (often nil)
	// slice, and testing the slice for nil read that as "never loaded": every
	// call then took the blocking path and bumped the generation, which is the
	// same cache-defeating loop the refresh interval exists to stop.
	availableModelsLoaded bool
	refreshing            atomic.Bool
	coldLoad              singleflight.Group
	galleryGeneration     atomic.Uint64
	lastRefreshUnixNano   atomic.Int64
)

// How often the cached model list may be refreshed from upstream.
//
// This is a floor on refresh frequency, not a TTL: the cache is served
// regardless, and this only decides how often a background re-fetch is worth
// starting. It matters far more than it looks, because a refresh bumps
// galleryGeneration, and that invalidates every VRAM estimate cache in
// pkg/vram. Refreshing on every call therefore kept those caches permanently
// cold: the gallery listing is one request but the UI asks for one VRAM
// estimate per row, so a single page view triggered dozens of refreshes and
// every estimate paid full price for a remote probe it had already made.
//
// A package variable rather than a constant so tests can drive refreshes
// without waiting.
var GalleryRefreshInterval = 5 * time.Minute

// GalleryGeneration returns a counter that increments each time the gallery
// model list is refreshed from upstream. VRAM estimation caches use this to
// invalidate entries when the gallery data changes.
func GalleryGeneration() uint64 { return galleryGeneration.Load() }

// ResetGalleryModelCache drops the cached model list, once any background
// refresh already in flight has finished writing to it.
//
// The cache is a package global keyed by nothing, which is right for a process
// serving one gallery configuration and wrong once that configuration changes:
// see ResetGalleryModelCacheIfChanged. Suites use it too, because each spec
// stands up its own configuration, and a refresh one spec triggered can land in
// the middle of the next and answer it with the previous spec's entries.
//
// Waiting for the in-flight refresh rather than only clearing is the point. The
// refresh publishes its result after this call would otherwise have returned,
// so clearing without waiting just narrows the window.
func ResetGalleryModelCache() {
	for refreshing.Load() {
		time.Sleep(time.Millisecond)
	}
	availableModelsMu.Lock()
	availableModelsCache = nil
	availableModelsLoaded = false
	availableModelsMu.Unlock()
	// Also clear the refresh stamp, or a suite that reset the cache would find
	// the next refresh throttled by the previous spec's clock.
	lastRefreshUnixNano.Store(0)
}

// ResetGalleryModelCacheIfChanged drops the cached model list when the model or
// backend gallery configuration differs from what it was before a settings
// change.
//
// The UI lists from that cache, and a gallery edit at runtime (a tightened
// verification policy, a new mirror, another URL) must show at once. Kept
// until the next background refresh, the old list would point relative entries
// into a tree the new policy has not produced; and when the new policy refuses
// the gallery, no refresh ever replaces it.
func ResetGalleryModelCacheIfChanged(prevGalleries, prevBackendGalleries []config.Gallery, cfg *config.ApplicationConfig) {
	if config.GalleriesEqual(prevGalleries, cfg.Galleries) &&
		config.GalleriesEqual(prevBackendGalleries, cfg.BackendGalleries) {
		return
	}
	ResetGalleryModelCache()
}

// AvailableGalleryModelsCached returns gallery models from an in-memory cache.
// Local-only fields (installed status) are refreshed on every call. A background
// goroutine is triggered to re-fetch the full model list (including network
// calls) so subsequent requests pick up changes without blocking the caller.
// The first call with an empty cache blocks until the initial load completes.
//
// The failed sources of the last load are cached with the list and returned
// with it.
func AvailableGalleryModelsCached(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryModel], []SourceFailure, error) {
	availableModelsMu.RLock()
	cached := availableModelsCache
	cachedFailures := availableModelsFailures
	loaded := availableModelsLoaded
	availableModelsMu.RUnlock()

	if loaded {
		// The directory is read before taking the lock. Held across the
		// filesystem work, the lock serialized every caller behind it, and a
		// page view is dozens of concurrent callers.
		isInstalled := installedConfigs(systemState.Model.ModelsPath)
		// Refresh installed status under write lock to avoid races with
		// concurrent readers and the background refresh goroutine.
		availableModelsMu.Lock()
		for _, m := range cached {
			m.SetInstalled(isInstalled(m.GetName()))
		}
		availableModelsMu.Unlock()
		// Trigger a background refresh if one is not already running.
		triggerGalleryRefresh(galleries, systemState)
		return cached, cachedFailures, nil
	}

	// No cache yet, so the load blocks. Callers arriving while it runs wait
	// for it instead of each starting their own: a page view on a fresh
	// server is the listing plus one estimate per row at once, and each load
	// fetches the gallery index and every config it references.
	type loadResult struct {
		models   GalleryElements[*GalleryModel]
		failures []SourceFailure
	}
	v, err, _ := coldLoad.Do("gallery", func() (any, error) {
		models, failures, err := AvailableGalleryModels(galleries, systemState)
		if err != nil {
			return nil, err
		}

		availableModelsMu.Lock()
		availableModelsCache = models
		availableModelsFailures = failures
		availableModelsLoaded = true
		galleryGeneration.Add(1)
		availableModelsMu.Unlock()
		lastRefreshUnixNano.Store(time.Now().UnixNano())

		return loadResult{models, failures}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	r := v.(loadResult)
	return r.models, r.failures, nil
}

// triggerGalleryRefresh starts a background goroutine that refreshes the
// gallery model cache. Only one refresh runs at a time; concurrent calls
// are no-ops.
func triggerGalleryRefresh(galleries []config.Gallery, systemState *system.SystemState) {
	if GalleryRefreshInterval > 0 {
		last := lastRefreshUnixNano.Load()
		if last != 0 && time.Since(time.Unix(0, last)) < GalleryRefreshInterval {
			return
		}
	}
	if !refreshing.CompareAndSwap(false, true) {
		return
	}
	// Stamped before the fetch rather than after, so a slow upstream cannot
	// let a queue of callers each start their own refresh behind this one.
	lastRefreshUnixNano.Store(time.Now().UnixNano())
	go func() {
		defer refreshing.Store(false)
		models, failures, err := AvailableGalleryModels(galleries, systemState)
		if err != nil {
			xlog.Error("background gallery refresh failed", "error", err)
			return
		}
		availableModelsMu.Lock()
		// A source that failed this time keeps the models it had: dropping
		// them for a blip would hide them until the next refresh and throw
		// away the estimate caches.
		models = keepFailedSources(availableModelsCache, models, failures)
		changed := !sameModelSet(availableModelsCache, models)
		availableModelsCache = models
		availableModelsFailures = failures
		availableModelsLoaded = true
		// Only a real change invalidates the VRAM caches. An unchanged gallery
		// re-fetched on schedule must not throw away work that is still valid,
		// which is the difference between an estimate costing nothing and
		// costing a network round trip.
		if changed {
			galleryGeneration.Add(1)
		}
		availableModelsMu.Unlock()
		if changed {
			vram.InvalidatePersistentCache()
		}
	}()
}

// keepFailedSources adds back the previous models of every gallery that failed
// in the new listing, so a partial refresh never shrinks the cache.
func keepFailedSources(prev, next GalleryElements[*GalleryModel], failures []SourceFailure) GalleryElements[*GalleryModel] {
	if len(failures) == 0 {
		return next
	}
	failed := make(map[string]struct{}, len(failures))
	for _, f := range failures {
		failed[f.Name] = struct{}{}
	}
	// Rebuilt in the order of the previous list, so a source that failed
	// keeps its place and an unchanged gallery still compares as unchanged.
	byGallery := map[string][]*GalleryModel{}
	var order []string
	add := func(m *GalleryModel, fromPrev bool) {
		name := m.GetGallery().Name
		_, isFailed := failed[name]
		if isFailed != fromPrev {
			return
		}
		if _, seen := byGallery[name]; !seen {
			order = append(order, name)
		}
		byGallery[name] = append(byGallery[name], m)
	}
	for _, m := range prev {
		add(m, true)
	}
	for _, m := range next {
		add(m, false)
	}
	out := GalleryElements[*GalleryModel]{}
	for _, name := range order {
		out = append(out, byGallery[name]...)
	}
	return out
}

// sameModelSet reports whether two model lists describe the same gallery, for
// the purpose of deciding whether derived caches are still valid. Names and
// order are enough: a change to an entry's files or size arrives with a new
// gallery index, and comparing every field on every entry would cost more than
// the caches save.
func sameModelSet(a, b GalleryElements[*GalleryModel]) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].GetName() != b[i].GetName() {
			return false
		}
	}
	return true
}

// List available backends
func AvailableBackends(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryBackend], []SourceFailure, error) {
	return availableBackendsWithFilter(galleries, systemState, func(backend *GalleryBackend) bool {
		return backend.IsCompatibleWith(systemState)
	})
}

// AvailableBackendsUnfiltered returns all available backends without filtering by system capability.
func AvailableBackendsUnfiltered(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryBackend], []SourceFailure, error) {
	return availableBackendsWithFilter(galleries, systemState, nil)
}

// AvailableBackendsForCapabilities lists backends runnable on the local system
// OR on any remote host reporting one of the supplied capabilities.
//
// In a distributed deployment the host serving this listing (the controller)
// is usually a GPU-less pod while the GPUs live on worker nodes. Filtering
// only against the controller hid every GPU-only meta backend from admins even
// though installing it by name on a worker worked fine, so compatibility is
// evaluated as a union over the cluster. An empty capabilities slice reproduces
// AvailableBackends exactly, keeping single-node behavior untouched.
func AvailableBackendsForCapabilities(galleries []config.Gallery, systemState *system.SystemState, capabilities []string) (GalleryElements[*GalleryBackend], []SourceFailure, error) {
	if len(capabilities) == 0 {
		return AvailableBackends(galleries, systemState)
	}

	// Each remote capability is evaluated through a state pinned to that exact
	// capability, so the controller's own detection (and any forced capability
	// on the controller image) cannot leak into the worker's verdict. Backend
	// paths still come from the controller's state because that is where the
	// gallery metadata is read from.
	nodeStates := make([]*system.SystemState, 0, len(capabilities))
	for _, capability := range capabilities {
		nodeStates = append(nodeStates, system.NewCapabilityState(capability,
			system.WithBackendPath(systemState.Backend.BackendsPath)))
	}

	return availableBackendsWithFilter(galleries, systemState, func(backend *GalleryBackend) bool {
		if backend.IsCompatibleWith(systemState) {
			return true
		}
		for _, nodeState := range nodeStates {
			if backend.IsCompatibleWith(nodeState) {
				return true
			}
		}
		return false
	})
}

// availableBackendsWithFilter lists available backends, keeping only those
// accepted by compatible. A nil compatible keeps everything.
func availableBackendsWithFilter(galleries []config.Gallery, systemState *system.SystemState, compatible func(*GalleryBackend) bool) (GalleryElements[*GalleryBackend], []SourceFailure, error) {
	var backends []*GalleryBackend
	var failures []SourceFailure

	systemBackends, err := ListSystemBackends(systemState)
	if err != nil {
		return nil, nil, err
	}

	// Get backends from galleries
	for _, gallery := range galleries {
		galleryBackends, err := getGalleryElements(gallery, systemState.Backend.BackendsPath, systemState.RequireBackendIntegrity, func(backend *GalleryBackend) bool {
			return systemBackends.Exists(backend.GetName())
		})
		if err != nil {
			failures = append(failures, skipSource(gallery, err))
			continue
		}

		if compatible == nil {
			backends = append(backends, galleryBackends...)
			continue
		}

		for _, backend := range galleryBackends {
			if compatible(backend) {
				backends = append(backends, backend)
			}
		}
	}

	if err := allSourcesFailed(len(galleries), len(backends), failures); err != nil {
		return nil, failures, err
	}
	return backends, failures, nil
}

func findGalleryURLFromReferenceURL(url string, basePath string) (string, error) {
	var refFile string
	uri := downloader.URI(url)
	err := uri.ReadWithCallback(basePath, func(url string, d []byte) error {
		// Editors and curl commonly leave a trailing newline in .ref files.
		// Concatenating that byte into the index URL makes the later fetch
		// fail with "invalid control character in URL".
		refFile = strings.TrimSpace(string(d))
		if len(refFile) == 0 {
			return fmt.Errorf("invalid reference file at url %s: %s", url, d)
		}
		cutPoint := strings.LastIndex(url, "/")
		refFile = url[:cutPoint+1] + refFile
		return nil
	})
	return refFile, err
}

type galleryCacheEntry struct {
	yamlEntry   []byte
	lastUpdated time.Time
}

func (entry galleryCacheEntry) hasExpired() bool {
	return entry.lastUpdated.Before(time.Now().Add(-1 * time.Hour))
}

var galleryCache = xsync.NewSyncedMap[string, galleryCacheEntry]()

// galleryIndexCacheKey names a gallery's entry in the in-memory index cache.
//
// The verification policy is part of it for the same reason it is part of the
// on-disk name: the gallery settings can change at runtime, and a listing that
// an older policy admitted must not keep being served under a new one. It
// would also point relative entry urls at an unpacked tree the new policy has
// not produced yet, so they could not be installed.
func galleryIndexCacheKey(g config.Gallery) string {
	return g.Name + "-" + galleryCacheName(g.URL, galleryArtifactPolicy(g))
}

func getGalleryElements[T GalleryElement](gallery config.Gallery, basePath string, requireIntegrity bool, isInstalledCallback func(T) bool) ([]T, error) {
	var models []T = []T{}

	if strings.HasSuffix(gallery.URL, ".ref") {
		var err error
		gallery.URL, err = findGalleryURLFromReferenceURL(gallery.URL, basePath)
		if err != nil {
			return models, err
		}
	}

	// The model and backend libraries replace the index of the official gallery
	// when the owner selects them.
	if lib, ok := modelLibraryFor(gallery); ok {
		if installed, isModel := any(isInstalledCallback).(func(*GalleryModel) bool); isModel {
			found, err := getModelLibraryElements(gallery, lib, basePath, requireIntegrity, installed)
			if err != nil {
				return models, err
			}
			return any(found).([]T), nil
		}
	}
	if lib, ok := backendLibraryFor(gallery); ok {
		if installed, isBackend := any(isInstalledCallback).(func(*GalleryBackend) bool); isBackend {
			found, err := getBackendLibraryElements(gallery, lib, basePath, requireIntegrity, installed)
			if err != nil {
				return models, err
			}
			return any(found).([]T), nil
		}
	}

	cacheKey := galleryIndexCacheKey(gallery)
	if galleryCache.Exists(cacheKey) {
		entry := galleryCache.Get(cacheKey)
		// refresh if last updated is more than 1 hour ago
		if !entry.hasExpired() {
			err := yaml.Unmarshal(entry.yamlEntry, &models)
			if err != nil {
				return models, err
			}
		} else {
			galleryCache.Delete(cacheKey)
		}
	}

	if len(models) == 0 {
		// The cache key stays the gallery's identity rather than the URL that
		// answered: a mirror serves the same index, so a mirror-served fetch
		// must populate the entry the primary would have filled.
		body, servedBy, err := fetchGalleryIndex(context.Background(), gallery, basePath, requireIntegrity)
		if err != nil {
			return models, fmt.Errorf("failed to read gallery elements: %w", err)
		}
		if servedBy != gallery.URL {
			// A mirror's URL, or the path of the last known good copy on disk
			// when nothing was reachable at all — either way, not the primary.
			xlog.Info("gallery served by a fallback source", "gallery", gallery.Name, "source", servedBy)
		}
		galleryCache.Set(cacheKey, galleryCacheEntry{
			yamlEntry:   body,
			lastUpdated: time.Now(),
		})
		if err := yaml.Unmarshal(body, &models); err != nil {
			if yamlErr, ok := err.(*yaml.TypeError); ok {
				xlog.Debug("YAML errors", "errors", strings.Join(yamlErr.Errors, "\n"), "models", models)
			}
			return models, fmt.Errorf("failed to read gallery elements: %w", err)
		}
	}

	// Add gallery to models
	for _, model := range models {
		model.SetGallery(gallery)
		model.SetInstalled(isInstalledCallback(model))
	}
	return models, nil
}

// AvailableGalleryModelsComplete is AvailableGalleryModels for callers that
// decide something from what is missing, such as an update check that marks a
// model as no longer listed. A listing that lost a source is not evidence of
// anything, so any failed source is an error that names it.
func AvailableGalleryModelsComplete(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryModel], error) {
	models, failures, err := AvailableGalleryModels(galleries, systemState)
	if err != nil {
		return nil, err
	}
	if err := incompleteListing(failures); err != nil {
		return nil, err
	}
	return models, nil
}

// AvailableBackendsUnfilteredComplete is AvailableBackendsUnfiltered with the
// same rule as AvailableGalleryModelsComplete.
func AvailableBackendsUnfilteredComplete(galleries []config.Gallery, systemState *system.SystemState) (GalleryElements[*GalleryBackend], error) {
	backends, failures, err := AvailableBackendsUnfiltered(galleries, systemState)
	if err != nil {
		return nil, err
	}
	if err := incompleteListing(failures); err != nil {
		return nil, err
	}
	return backends, nil
}

func incompleteListing(failures []SourceFailure) error {
	if len(failures) == 0 {
		return nil
	}
	names := make([]string, 0, len(failures))
	for _, f := range failures {
		names = append(names, f.Name+" ("+f.Reason+")")
	}
	return fmt.Errorf("the gallery listing is incomplete, could not read: %s", strings.Join(names, ", "))
}
