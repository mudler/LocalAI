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

// BackendDisplayName is the name shown to people next to a backend id, empty
// for a backend that is shown by its id alone.
func BackendDisplayName(id string) string {
	if id == LLamaCPP || id == LLamaCPP+"-development" {
		return OhMyLlamaCPP
	}
	return ""
}
