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
	retire := func(successor string, hardware []string, backends ...string) {
		for _, h := range hardware {
			for _, b := range backends {
				names[h+b] = successor
				names[h+b+"-development"] = successor
			}
		}
	}
	// Bonsai, a llama.cpp fork for 1-bit and ternary weights.
	retire(LLamaCPP, []string{
		"", "cpu-", "cuda12-", "cuda13-", "rocm-", "vulkan-",
		"intel-sycl-f16-", "intel-sycl-f32-",
		"nvidia-l4t-arm64-", "cuda13-nvidia-l4t-arm64-",
	}, "bonsai")
	// The Python builds of backends that have a native replacement. The
	// names resolve to the native backend, but the weights do not carry
	// over: the native backends load GGUF or ONNX files, so a model that
	// pointed at a PyTorch or NeMo checkpoint has to be installed again.
	pythonHardware := []string{
		"", "cpu-", "cuda12-", "cuda13-", "rocm-", "intel-", "metal-",
		"nvidia-l4t-", "nvidia-l4t-arm64-", "cuda13-nvidia-l4t-arm64-",
	}
	retire("rfdetr-cpp", pythonHardware, "rfdetr")
	retire("parakeet-cpp", pythonHardware, "nemo")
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
