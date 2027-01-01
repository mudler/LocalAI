// SPDX-License-Identifier: MIT
package scripted

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// Severity of a finding. An error stops the build; a warning is shown.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Finding is one result of a check.
type Finding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

// Errors reports whether any finding stops the build.
func Errors(fs []Finding) bool {
	for _, f := range fs {
		if f.Severity == SeverityError {
			return true
		}
	}
	return false
}

// The policy is an allow-list, so a field that a later contract adds is
// refused until someone decides it is fine for code that a chat wrote.
var (
	allowedTop = map[string]bool{
		"schemaVersion": true, "id": true, "version": true, "executable": true, "os": true, "arch": true,
		"host": true, "api": true, "protocol": true, "dataFormat": true, "capabilities": true,
	}
	// allowedCapabilities has no hostOperations, network, events, credentials,
	// provides or connector: the MVP asks for no access beyond read tools.
	allowedCapabilities = map[string]bool{"tools": true, "toolDefinitions": true}
)

// Lint judges a derived manifest against the policy for a script add-on, and
// reports what it would ask of the administrator. It is the authoritative
// check on the server; what the model saw is advisory. The manifest must
// parse as an add-on manifest too.
func Lint(manifest []byte) []Finding {
	var out []Finding
	add := func(sev, code, format string, a ...any) {
		out = append(out, Finding{Severity: sev, Code: code, Message: fmt.Sprintf(format, a...)})
	}
	var top map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(manifest)).Decode(&top); err != nil {
		add(SeverityError, "manifest_invalid", "the derived manifest is not a JSON object")
		return out
	}
	// The policy reads the JSON itself, so that it judges a manifest that
	// the contract refuses for another reason too.
	for _, k := range sortedKeys(top) {
		if !allowedTop[k] {
			add(SeverityError, "field_not_allowed", "the manifest field %q is not allowed in a script add-on", k)
		}
	}
	var caps map[string]json.RawMessage
	_ = json.Unmarshal(top["capabilities"], &caps)
	for _, k := range sortedKeys(caps) {
		if !allowedCapabilities[k] {
			add(SeverityError, "capability_not_allowed", "the capability %q is not allowed in a script add-on: only read tools", k)
		}
	}
	var id, exe string
	_ = json.Unmarshal(top["id"], &id)
	_ = json.Unmarshal(top["executable"], &exe)
	if contract.ReservedAddonID(id) {
		add(SeverityError, "id_reserved", "the id %q is reserved", id)
	}
	if exe != HostName && exe != HostName+".exe" {
		add(SeverityError, "executable", "the executable is %q: a script add-on runs with %s", exe, HostName)
	}
	var tools []string
	_ = json.Unmarshal(caps["tools"], &tools)
	if len(tools) == 0 {
		add(SeverityError, "no_tools", "the script registered no tool")
	}
	var defs []struct{ Name, Kind string }
	_ = json.Unmarshal(caps["toolDefinitions"], &defs)
	for _, d := range defs {
		if d.Kind != "read" {
			add(SeverityError, "tool_kind", "the tool %q has kind %q: a script add-on has read tools only", d.Name, d.Kind)
		}
	}
	if _, err := contract.ParseManifest(manifest); err != nil {
		add(SeverityError, "manifest_invalid", "the derived manifest is not valid: %v", err)
	}
	return out
}

func sortedKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
