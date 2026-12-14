// SPDX-License-Identifier: MIT
package contract

import (
	"errors"
	"regexp"
	"strings"
)

const PortableFeatureLevel uint64 = 39

// PortableData declares references inside a package's data directory.
// The host applies only the installed package's selectors, never archive code.
type PortableData struct {
	Dependencies []DataDependency `json:"dependencies,omitempty"`
	References   []DataReference  `json:"references,omitempty"`
	Requires     []string         `json:"requires,omitempty"`
	Unsupported  string           `json:"unsupported,omitempty"`
}
type DataDependency struct {
	ID       string `json:"id"`
	Optional bool   `json:"optional,omitempty"`
}
type DataReference struct {
	Sentinel string `json:"sentinel,omitempty"`
	File     string `json:"file"`
	Table    string `json:"table,omitempty"`
	Column   string `json:"column,omitempty"`
	Path     string `json:"path,omitempty"`
	Kind     string `json:"kind"`
	Optional bool   `json:"optional,omitempty"`
	Hashed   bool   `json:"hashed,omitempty"`
}

var sqlName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,62}$")

func (p PortableData) Validate() error {
	invalid := errors.New("invalid data.portable declaration")
	if len(p.Dependencies) > 64 || len(p.References) > 128 || len(p.Requires) > 8 || len(p.Unsupported) > 256 {
		return invalid
	}
	for _, d := range p.Dependencies {
		if !ValidAddonID(d.ID) {
			return invalid
		}
	}
	for _, c := range p.Requires {
		switch c {
		case "json", "sqlite", "hashed":
		default:
			return errors.New("unknown required portable capability")
		}
	}
	for _, r := range p.References {
		if !ValidDataPath(strings.ReplaceAll(r.File, "*", "x")) || (r.Hashed && r.Kind != "user") {
			return invalid
		}
		switch r.Kind {
		case "agent", "user", "resource", "host":
		case "drop":
			if r.Path == "" || r.Table != "" || r.Column != "" {
				return invalid
			}
		default:
			return invalid
		}
		if len(r.Path) > 256 {
			return invalid
		}
		if r.Path != "" && r.Table == "" && r.Column == "" {
			continue
		}
		if !sqlName.MatchString(r.Table) || !sqlName.MatchString(r.Column) || strings.HasPrefix(strings.ToLower(r.Table), "sqlite_") {
			return invalid
		}
	}
	return nil
}
