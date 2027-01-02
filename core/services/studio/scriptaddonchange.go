package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/files"
	"github.com/mudler/LocalAI/core/services/studio/proposals"
	"github.com/mudler/LocalAI/pkg/addons/contract"
	"github.com/mudler/LocalAI/pkg/addons/scripted"
)

// Script add-ons through a confirmation card.
//
// A script add-on is the source of an add-on that runs in the scriptrt host
// (pkg/addons/scripted). The proposal holds {"files": {path: text}}. When the
// owner confirms, the host keeps the source in the home (scripts/<id>), runs
// scriptrt --check and --describe in a child, lints the derived manifest,
// assembles the zip of this server's platform and stages it where the install
// dialog of the Add-ons page reads it. Nothing is installed: an administrator
// installs from that dialog, with its own session, its preview and its trust
// step for a file that nothing signs.
//
// The kind is internal: a dedicated tool proposes it, not a model through
// propose_change. It needs Deps.ScriptAddons, which the host leaves empty
// while script add-ons are off.

const (
	// scriptAddonDir is the folder of the home that holds the sources.
	scriptAddonDir = "scripts"
	// scriptBuildFile is the result of the last build, next to the source.
	scriptBuildFile = "build.json"
	// scriptInstallPath is the page of the install dialog for a staged file.
	scriptInstallPath = "/app/addons?file="
	// scriptWriteLimit bounds the bytes written to the home: the source and the
	// result of the build.
	scriptWriteLimit = int64(scripted.MaxSourceBytes) + 64<<10
)

// ScriptAddons is what the host gives the script_addon kind. The host keeps
// it nil, or Enabled false, until the server runs script add-ons
// (addons.scripts.enabled).
type ScriptAddons interface {
	// Enabled says whether this server builds script add-ons now.
	Enabled() bool
	// Host is the scriptrt of this server.
	Host() scripted.Host
	// Platform returns the scriptrt binary for the platform of this server.
	// It fails with a plain sentence when the release has none.
	Platform() (goos, goarch string, binary []byte, err error)
	// Stage puts the zip in the staging of the install dialog, for the owner.
	// It fails when the owner is not an administrator.
	Stage(ctx context.Context, owner string, zip scripted.Assembled) (ScriptStaged, error)
}

// ScriptStaged is a file waiting in the install dialog.
type ScriptStaged struct {
	ID     string
	SHA256 string
}

// scriptBuild is build.json: what the last confirmation made.
type scriptBuild struct {
	Addon      string             `json:"addon"`
	Version    string             `json:"version"`
	FileID     string             `json:"fileId"`
	SHA256     string             `json:"sha256"`
	Platform   string             `json:"platform"`
	Tools      []string           `json:"tools"`
	InstallURL string             `json:"installUrl"`
	Findings   []scripted.Finding `json:"findings,omitempty"`
	Built      time.Time          `json:"built"`
	Note       string             `json:"note"`
}

func scriptAddonRel(id string) string { return scriptAddonDir + "/" + id }

func (c *Changes) scriptAddonKind() proposals.Kind {
	s := c.s
	return proposals.Kind{
		Name:      contract.ChangeScriptAddon,
		Sensitive: true,
		Internal:  true,
		MaxBytes:  contract.MaxPageChangeBytes,
		Path: func(a proposals.Aim) (string, error) {
			switch {
			case a.Scope != contract.ScopeUser:
				return "", fmt.Errorf("%w: a script add-on is a folder of the user's home: use scope user", proposals.ErrBadTarget)
			case !scripted.ValidID(a.Target):
				return "", fmt.Errorf("%w: a script add-on target is its id: lowercase letters, digits and dashes, 2 to 40, starting with a letter", proposals.ErrBadTarget)
			case contract.ReservedAddonID(a.Target):
				return "", fmt.Errorf("%w: %q is reserved", proposals.ErrBadTarget, a.Target)
			}
			return scriptAddonRel(a.Target), nil
		},
		Check: func(in proposals.CheckInput) error {
			src, err := scripted.ParseContent(in.Content)
			if err != nil {
				return err
			}
			meta, _ := scripted.ParseMeta(src)
			if meta.ID != in.Aim.Target {
				return fmt.Errorf("the id in addon.json is %q but the target is %q", meta.ID, in.Aim.Target)
			}
			return nil
		},
		Dest: &proposals.Destination{
			Prepare: func(context.Context, proposals.ApplyInput) error {
				if s.d.ScriptAddons == nil || !s.d.ScriptAddons.Enabled() {
					return errors.New("script add-ons are not turned on on this server")
				}
				return nil
			},
			Apply: func(ctx context.Context, in proposals.ApplyInput) error {
				return s.applyScriptAddon(ctx, in)
			},
			Undo: func(context.Context, proposals.ApplyInput) error {
				return errors.New("remove the add-on on the Add-ons page; the source stays in your home folder scripts")
			},
		},
	}
}

// applyScriptAddon runs after the owner confirmed. Any failure comes back as
// an error, which reopens the proposal: nothing is written and nothing is
// staged unless the whole build passed.
func (s *Service) applyScriptAddon(ctx context.Context, in proposals.ApplyInput) error {
	sa := s.d.ScriptAddons
	if sa == nil || !sa.Enabled() || s.d.Files == nil {
		return errors.New("script add-ons are not turned on on this server")
	}
	src, err := scripted.ParseContent(in.Proposal.Content)
	if err != nil {
		return err
	}
	derived, err := sa.Host().Derive(ctx, src)
	if err != nil {
		return err
	}
	if scripted.Errors(derived.Findings) {
		return errors.New(scriptFindingsText(derived.Findings))
	}
	goos, goarch, bin, err := sa.Platform()
	if err != nil {
		return err
	}
	zip, err := scripted.Assemble(src, derived.Manifest, bin, goos, goarch)
	if err != nil {
		return err
	}
	staged, err := sa.Stage(ctx, in.Owner, zip)
	if err != nil {
		return fmt.Errorf("the file could not be staged for the install dialog: %w", err)
	}
	b := scriptBuild{Addon: zip.ID, Version: zip.Version, FileID: staged.ID, SHA256: staged.SHA256,
		Platform: goos + "/" + goarch, Tools: toolNames(derived.Manifest), InstallURL: scriptInstallPath + staged.ID,
		Findings: derived.Findings, Built: s.now().UTC(),
		Note: "Staged for one hour. An administrator installs it from InstallURL; nothing runs before that."}
	raw, _ := json.MarshalIndent(b, "", "  ")
	rel := scriptAddonRel(zip.ID)
	hf := []files.HomeFile{{Path: rel + "/" + scriptBuildFile, Content: string(raw) + "\n"}}
	for p, t := range src {
		hf = append(hf, files.HomeFile{Path: rel + "/" + p, Content: t})
	}
	sort.Slice(hf, func(i, j int) bool { return hf[i].Path < hf[j].Path })
	title := string(contract.ChangeScriptAddon) + ": " + in.Proposal.Summary
	if _, err := s.d.Files.WriteHomeFiles(ctx, in.Owner, hf, title, scriptWriteLimit); err != nil {
		// The staged file expires by itself; the proposal reopens.
		return fmt.Errorf("could not write the source: %w", err)
	}
	s.log.Info("studio: script add-on staged after a confirmation", "owner", in.Owner, "proposal", in.Proposal.ID, "addon", zip.ID, "sha256", staged.SHA256)
	return nil
}

// scriptFindingsText words the findings for the card that refuses.
func scriptFindingsText(fs []scripted.Finding) string {
	var parts []string
	for _, f := range fs {
		if f.Severity == scripted.SeverityError {
			parts = append(parts, f.Message)
		}
	}
	return "the script add-on was not built: " + strings.Join(parts, "; ")
}

// toolNames reads the tool names of a derived manifest.
func toolNames(manifest []byte) []string {
	var m struct {
		Capabilities struct {
			Tools []string `json:"tools"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(manifest, &m)
	return m.Capabilities.Tools
}
