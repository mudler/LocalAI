package gallery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mudler/LocalAI/pkg/downloader"
	"github.com/mudler/LocalAI/pkg/httpclient"
	"github.com/mudler/LocalAI/pkg/system"
	"github.com/mudler/LocalAI/pkg/utils"
	"gopkg.in/yaml.v3"
)

// The gallery simulator lets a contributor check a gallery entry before it is
// published. The entry (and optionally its shared base config) is handed over as
// text, so the server never reads a path chosen by the caller and the SSRF guard
// of the gallery fetch stays as it is: a loopback gallery URL is still refused,
// and what the caller would have served from it is passed in the request.
//
// The simulation runs the same steps as an install up to the point where bytes
// would be written: buildGalleryInstall merges the entry with its base config,
// PlanInstall validates the resulting model config. The files are then checked
// without downloading them.

const (
	// MaxSimulateEntries bounds how many entries of a pasted list are checked.
	MaxSimulateEntries = 20
	// maxSimulateFiles bounds the reachability probes made for one entry.
	maxSimulateFiles = 64
	// maxSimulateInput bounds the pasted entry and base config, in bytes.
	MaxSimulateInput = 1 << 20

	simulateProbeTimeout = 15 * time.Second
)

var sha256Re = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// SimulateIssue is one finding. Level is "error" or "warning".
type SimulateIssue struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

// SimulatedFile is a file an install would download.
type SimulatedFile struct {
	Filename string `json:"filename"`
	URI      string `json:"uri"`
	SHA256   string `json:"sha256,omitempty"`
	// Probe is "reachable", "unreachable", "blocked" or "skipped".
	Probe  string          `json:"probe"`
	Detail string          `json:"detail,omitempty"`
	Issues []SimulateIssue `json:"issues,omitempty"`
}

// SimulatedEntry is the result for one gallery entry.
type SimulatedEntry struct {
	Name       string          `json:"name"`
	OK         bool            `json:"ok"`
	Issues     []SimulateIssue `json:"issues,omitempty"`
	BaseConfig string          `json:"base_config,omitempty"`
	Backend    string          `json:"backend,omitempty"`
	Files      []SimulatedFile `json:"files,omitempty"`
	ConfigYAML string          `json:"config_yaml,omitempty"`
}

// SimulateReport is the result of a simulation.
type SimulateReport struct {
	OK      bool             `json:"ok"`
	Entries []SimulatedEntry `json:"entries"`
	Errors  []string         `json:"errors,omitempty"`
}

// SimulateOptions tunes a simulation.
type SimulateOptions struct {
	// BaseConfig is the content of the shared config that the entry's url:
	// points at. When set it is used in place of fetching that url.
	BaseConfig string
	// Probe makes the simulation ask each http(s) file whether it answers.
	Probe bool
	// ProbeClient overrides the client of the probes. Tests only.
	ProbeClient *http.Client
}

type simulatedBaseKey struct{}

// fetchBaseConfig returns the base config of an entry: the one a simulation
// supplied, or the one at url.
func fetchBaseConfig(ctx context.Context, url, basePath string) (ModelConfig, string, error) {
	if body, ok := ctx.Value(simulatedBaseKey{}).(string); ok {
		var config ModelConfig
		if err := yaml.Unmarshal([]byte(body), &config); err != nil {
			return config, "", fmt.Errorf("parse the supplied base config: %w", err)
		}
		return config, SHA256Hex([]byte(body)), nil
	}
	return galleryConfigWithHash(ctx, url, basePath)
}

// parseSimulatedEntries reads text as a list of gallery entries, or as a single
// one.
func parseSimulatedEntries(text string) ([]*GalleryModel, error) {
	var list []*GalleryModel
	listErr := yaml.Unmarshal([]byte(text), &list)
	if listErr == nil && len(list) > 0 {
		return list, nil
	}
	var one GalleryModel
	if err := yaml.Unmarshal([]byte(text), &one); err != nil {
		if listErr != nil {
			return nil, fmt.Errorf("not a gallery entry or a list of entries: %w", err)
		}
		return nil, fmt.Errorf("not a gallery entry: %w", err)
	}
	return []*GalleryModel{&one}, nil
}

// SimulateGalleryEntries checks the entries in text without installing them.
// Nothing is written under the models path and no model file is downloaded.
func SimulateGalleryEntries(ctx context.Context, systemState *system.SystemState, text string, opts SimulateOptions) *SimulateReport {
	report := &SimulateReport{Entries: []SimulatedEntry{}}
	if strings.TrimSpace(text) == "" {
		report.Errors = append(report.Errors, "the entry is empty")
		return report
	}
	if len(text) > MaxSimulateInput || len(opts.BaseConfig) > MaxSimulateInput {
		report.Errors = append(report.Errors, fmt.Sprintf("the input is larger than %d bytes", MaxSimulateInput))
		return report
	}
	entries, err := parseSimulatedEntries(text)
	if err != nil {
		report.Errors = append(report.Errors, err.Error())
		return report
	}
	if len(entries) > MaxSimulateEntries {
		report.Errors = append(report.Errors, fmt.Sprintf("the list has %d entries, the simulator checks at most %d at a time", len(entries), MaxSimulateEntries))
		return report
	}
	if opts.BaseConfig != "" {
		ctx = context.WithValue(ctx, simulatedBaseKey{}, opts.BaseConfig)
	}
	report.OK = true
	for _, entry := range entries {
		res := simulateEntry(ctx, systemState, entry, opts)
		if !res.OK {
			report.OK = false
		}
		report.Entries = append(report.Entries, res)
	}
	return report
}

func simulateEntry(ctx context.Context, systemState *system.SystemState, entry *GalleryModel, opts SimulateOptions) SimulatedEntry {
	res := SimulatedEntry{Name: entry.Name}
	fail := func(format string, args ...any) {
		res.Issues = append(res.Issues, SimulateIssue{Level: "error", Message: fmt.Sprintf(format, args...)})
	}
	warn := func(format string, args ...any) {
		res.Issues = append(res.Issues, SimulateIssue{Level: "warning", Message: fmt.Sprintf(format, args...)})
	}
	finish := func() SimulatedEntry {
		res.OK = true
		for _, i := range res.Issues {
			if i.Level == "error" {
				res.OK = false
			}
		}
		return res
	}

	if entry.Name == "" {
		fail("the entry has no name")
		return finish()
	}
	if err := utils.VerifyPath(entry.Name+".yaml", systemState.Model.ModelsPath); err != nil {
		fail("the name %q cannot be used as a file name: %v", entry.Name, err)
		return finish()
	}
	if entry.Description == "" {
		warn("the entry has no description")
	}
	if entry.License == "" {
		warn("the entry has no license")
	}
	if len(entry.Tags) == 0 {
		warn("the entry has no tags")
	}
	if entry.HasVariants() {
		warn("the entry declares %d variants; only the entry itself is simulated, variants are resolved against a gallery at install time", len(entry.Variants))
	}

	switch {
	case entry.URL != "":
		if opts.BaseConfig != "" {
			res.BaseConfig = "supplied with the request (replaces " + entry.URL + ")"
		} else {
			res.BaseConfig = entry.URL
			if err := validateGalleryConfigURL(entry.URL); err != nil {
				fail("the base config url %q is refused: %v. A local or private address is not fetched; paste the content of the shared config into the simulator instead", entry.URL, err)
				return finish()
			}
		}
	case len(entry.ConfigFile) > 0:
		res.BaseConfig = "inline config_file"
	default:
		res.BaseConfig = "none (the entry is described by overrides and files)"
	}

	// buildGalleryInstall merges into the entry it is given.
	work := *entry
	work.Overrides = deepCopyStringMap(entry.Overrides)
	inst, err := buildGalleryInstall(ctx, systemState.Model.ModelsPath, &work, &work, nil, GalleryModel{})
	if err != nil {
		fail("the base config cannot be resolved: %v", err)
		return finish()
	}

	plan, err := PlanInstall(ctx, systemState, inst.Name, &inst.Config, inst.Overrides, false, WithoutArtifactBinding())
	if err != nil {
		fail("the model config is not valid: %v", err)
		return finish()
	}
	res.Backend = plan.Model.Backend
	if plan.WriteConfig {
		res.ConfigYAML = string(plan.ConfigYAML)
	} else {
		warn("the install would write no model config")
	}
	if plan.Model.Backend == "" && plan.WriteConfig {
		warn("the model config names no backend")
	}

	files := plan.Gallery.Files
	if len(files) > maxSimulateFiles {
		warn("the entry has %d files, only the first %d are probed", len(files), maxSimulateFiles)
	}
	seen := map[string]bool{}
	for i, f := range files {
		sf := SimulatedFile{Filename: f.Filename, URI: f.URI, SHA256: f.SHA256, Probe: "skipped"}
		addIssue := func(level, format string, args ...any) {
			sf.Issues = append(sf.Issues, SimulateIssue{Level: level, Message: fmt.Sprintf(format, args...)})
			if level == "error" {
				fail("file %q: %s", f.Filename, fmt.Sprintf(format, args...))
			}
		}
		if f.Filename == "" {
			addIssue("error", "no filename")
		} else if err := utils.VerifyPath(f.Filename, systemState.Model.ModelsPath); err != nil {
			addIssue("error", "the filename escapes the models directory: %v", err)
		} else if seen[f.Filename] {
			addIssue("error", "the filename is used twice in the entry")
		}
		seen[f.Filename] = true
		if f.URI == "" {
			addIssue("error", "no uri")
		}
		if f.SHA256 == "" {
			addIssue("warning", "no sha256: the download is not verified")
		} else if !sha256Re.MatchString(f.SHA256) {
			addIssue("error", "the sha256 is not 64 hexadecimal characters")
		}
		if f.URI != "" && i < maxSimulateFiles {
			probeFile(ctx, &sf, opts)
		}
		res.Files = append(res.Files, sf)
	}
	for _, sf := range res.Files {
		if sf.Probe == "unreachable" || sf.Probe == "blocked" {
			fail("file %q: %s", sf.Filename, sf.Detail)
		}
	}
	return finish()
}

// probeFile asks whether the file answers, without downloading it. Only
// http(s) addresses (a huggingface:// or github: uri resolves to one) are
// asked, through the client of the external URL policy: a loopback or private
// address is refused here exactly as it is by the download.
func probeFile(ctx context.Context, sf *SimulatedFile, opts SimulateOptions) {
	uri := downloader.URI(sf.URI)
	if !opts.Probe {
		sf.Detail = "not probed"
		return
	}
	if !uri.LooksLikeURL() {
		sf.Detail = "not an http address, not probed"
		return
	}
	target := uri.ResolveURL()
	if !isPlainHTTPURL(target) {
		sf.Detail = "not an http address, not probed"
		return
	}
	client := opts.ProbeClient
	if client == nil {
		if err := httpclient.ValidateExternalURLWithProxy(target); err != nil {
			sf.Probe, sf.Detail = "blocked", fmt.Sprintf("the address is refused by the download policy: %v", err)
			return
		}
		client = httpclient.New(httpclient.WithTimeout(simulateProbeTimeout), httpclient.WithFollowRedirects(), httpclient.WithExternalOnly(), httpclient.WithEnvironmentProxy())
	}
	pctx, cancel := context.WithTimeout(ctx, simulateProbeTimeout)
	defer cancel()
	// A ranged GET: some hosts refuse HEAD, and asking for one byte keeps the
	// body out of the probe.
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, target, nil)
	if err != nil {
		sf.Probe, sf.Detail = "unreachable", err.Error()
		return
	}
	req.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, httpclient.ErrNonPublicAddress) || errors.Is(err, httpclient.ErrRedirectBlocked) {
			sf.Probe, sf.Detail = "blocked", fmt.Sprintf("the address is refused by the download policy: %v", err)
			return
		}
		sf.Probe, sf.Detail = "unreachable", err.Error()
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		sf.Probe, sf.Detail = "unreachable", fmt.Sprintf("the server answered %s", resp.Status)
		return
	}
	sf.Probe, sf.Detail = "reachable", resp.Status
}
