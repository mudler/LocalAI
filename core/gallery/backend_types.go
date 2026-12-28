package gallery

import (
	"fmt"
	"strings"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/xlog"
)

// BackendMetadata represents the metadata stored in a JSON file for each installed backend
type BackendMetadata struct {
	// Alias is an optional alternative name for the backend
	Alias string `json:"alias,omitempty"`
	// MetaBackendFor points to the concrete backend if this is a meta backend
	MetaBackendFor string `json:"meta_backend_for,omitempty"`
	// Name is the original name from the gallery
	Name string `json:"name,omitempty"`
	// GalleryURL is the URL of the gallery this backend came from
	GalleryURL string `json:"gallery_url,omitempty"`
	// InstalledAt is the timestamp when the backend was installed
	InstalledAt string `json:"installed_at,omitempty"`
	// Version is the version of the backend at install time
	Version string `json:"version,omitempty"`
	// URI is the original URI used to install the backend
	URI string `json:"uri,omitempty"`
	// Digest is the OCI image digest at install time (for upgrade detection)
	Digest string `json:"digest,omitempty"`
	// Library is the id of the library the backend was installed from. It is
	// empty for a backend installed from a gallery.
	Library string `json:"library,omitempty"`
	// LocalAIVersion is the version of the LocalAI build that installed the
	// backend. The loader compares it with the running version to explain a
	// load failure after an image upgrade (see model.InstalledLocalAIVersion).
	// Empty for source builds and for backends installed before it existed.
	LocalAIVersion string `json:"localai_version,omitempty"`
	// Held is set by a roll back: the automatic updates leave this build alone.
	// An update or a reinstall writes new metadata, which ends the hold.
	Held bool `json:"held,omitempty"`
	// Kept is set in a build that is kept for a roll back, never in the
	// installed one.
	Kept *KeptBuild `json:"kept,omitempty"`
}

type GalleryBackend struct {
	Metadata        `json:",inline" yaml:",inline"`
	Alias           string            `json:"alias,omitempty" yaml:"alias,omitempty"`
	URI             string            `json:"uri,omitempty" yaml:"uri,omitempty"`
	Version         string            `json:"version,omitempty" yaml:"version,omitempty"`
	Mirrors         []string          `json:"mirrors,omitempty" yaml:"mirrors,omitempty"`
	CapabilitiesMap map[string]string `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
	// SHA256 is the expected sha256 of the backend tarball at URI / Mirrors.
	// Empty disables the integrity check; OCI URIs carry their own digest.
	SHA256 string `json:"sha256,omitempty" yaml:"sha256,omitempty"`

	// Library and MaxBytes are set by the install from a library, never read
	// from a gallery file. Library records the origin in the metadata of the
	// installed backend; MaxBytes bounds the compressed size of the image.
	Library  string `json:"-" yaml:"-"`
	MaxBytes int64  `json:"-" yaml:"-"`
	// Stage, when set, receives the name of each install stage as it starts:
	// the downloader stages (verifying, size, fetching) and StageWriting. A
	// caller that shows progress sets it; the gallery never does.
	Stage func(stage string) `json:"-" yaml:"-"`
}

// StageWriting is the install stage that writes the metadata of the backend
// and swaps it into place. It follows the download stages.
const StageWriting = "writing"

func (backend *GalleryBackend) FindBestBackendFromMeta(systemState *system.SystemState, backends GalleryElements[*GalleryBackend]) *GalleryBackend {
	if systemState == nil {
		return nil
	}

	realBackend := backend.CapabilitiesMap[systemState.Capability(backend.CapabilitiesMap)]
	if realBackend == "" {
		xlog.Debug("No backend found for reported capability", "backend", backend.Name, "reportedCapability", systemState.Capability(backend.CapabilitiesMap))
		return nil
	}

	xlog.Debug("Found backend for reported capability", "backend", backend.Name, "reportedCapability", systemState.Capability(backend.CapabilitiesMap))
	return backends.FindByName(realBackend)
}

func (m *GalleryBackend) GetInstalled() bool {
	return m.Installed
}

func (m *GalleryBackend) GetLicense() string {
	return m.License
}

type GalleryBackends []*GalleryBackend

func (m *GalleryBackend) SetGallery(gallery config.Gallery) {
	m.Gallery = gallery
}

func (m *GalleryBackend) IsMeta() bool {
	return len(m.CapabilitiesMap) > 0 && m.URI == ""
}

func (m *GalleryBackend) IsDevelopment(devSuffix string) bool {
	if devSuffix == "" {
		devSuffix = defaultDevSuffix
	}
	return strings.HasSuffix(m.Name, "-"+devSuffix)
}

// IsCompatibleWith checks if the backend is compatible with the current system capability.
// For meta backends, it checks if any of the capabilities in the map match the system capability.
// For concrete backends, it delegates to SystemState.IsBackendCompatible.
func (m *GalleryBackend) IsCompatibleWith(systemState *system.SystemState) bool {
	if systemState == nil {
		return true
	}

	if systemState.CapabilityFilterDisabled() {
		return true
	}

	// Meta backends are compatible if the system capability matches one of the keys
	if m.IsMeta() {
		capability := systemState.Capability(m.CapabilitiesMap)
		_, exists := m.CapabilitiesMap[capability]
		return exists
	}

	// For concrete backends, delegate to the system package
	return systemState.IsBackendCompatible(m.Name, m.URI)
}

func (m *GalleryBackend) SetInstalled(installed bool) {
	m.Installed = installed
}

func (m *GalleryBackend) GetName() string {
	return m.Name
}

func (m *GalleryBackend) GetGallery() config.Gallery {
	return m.Gallery
}

func (m *GalleryBackend) GetDescription() string {
	return m.Description
}

func (m *GalleryBackend) GetTags() []string {
	return m.Tags
}

func (m GalleryBackend) ID() string {
	return fmt.Sprintf("%s@%s", m.Gallery.Name, m.Name)
}
