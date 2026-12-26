package model

import "strings"

// The llama.cpp backend is branded oh-my-llama.cpp. The brand names are what a
// user may type; "llama-cpp" stays the only id that is stored, installed,
// matched against or sent to a worker, so that older releases keep working.
const (
	OhMyLlamaCPP = "oh-my-llama.cpp"
	ohMyLlamaCPP = "oh-my-llama-cpp"
)

// ResolveBrandName turns a brand name of a backend, in any case and with or
// without a "gallery@" prefix, into the backend id. Every other name is
// returned as it is: this is not CanonicalBackend, which also lower-cases and
// resolves the older aliases. Call it where a name enters the program, before
// anything compares it with a literal id.
func ResolveBrandName(name string) string {
	at := strings.LastIndex(name, "@") + 1
	switch strings.ToLower(name[at:]) {
	case OhMyLlamaCPP, ohMyLlamaCPP:
		return name[:at] + LLamaCPP
	}
	return name
}

// retiredBackends maps the names of removed backends to the backend that runs
// their models now. It has one entry per name the backend library had: the
// backend, its development channel and the hardware builds.
var retiredBackends = func() map[string]string {
	names := map[string]string{}
	// Bonsai, a llama.cpp fork for 1-bit and ternary weights.
	for _, hardware := range []string{
		"", "cpu-", "cuda12-", "cuda13-", "rocm-", "vulkan-",
		"intel-sycl-f16-", "intel-sycl-f32-",
		"nvidia-l4t-arm64-", "cuda13-nvidia-l4t-arm64-",
	} {
		names[hardware+"bonsai"] = LLamaCPP
		names[hardware+"bonsai-development"] = LLamaCPP
	}
	return names
}()

// ResolveModelBackend turns the backend name of a model config or of an install
// request into the backend id. It resolves the brand names, and the name of a
// removed backend becomes the backend that replaced it, so old configs keep
// working. Do not use it to delete, upgrade or list an installed backend: the
// removed backend can still be on disk, and only ResolveBrandName keeps its
// name.
func ResolveModelBackend(name string) string {
	name = ResolveBrandName(name)
	at := strings.LastIndex(name, "@") + 1
	if successor, ok := retiredBackends[strings.ToLower(name[at:])]; ok {
		return name[:at] + successor
	}
	return name
}

// BackendDisplayName is the name shown to people next to a backend id, empty
// for a backend that is shown by its id alone.
func BackendDisplayName(id string) string {
	if id == LLamaCPP || id == LLamaCPP+"-development" {
		return OhMyLlamaCPP
	}
	return ""
}
