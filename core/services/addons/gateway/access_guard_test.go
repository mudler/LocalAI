// SPDX-License-Identifier: MIT
package gateway

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// actorMethods names every *Gateway method, exported or not, that takes an
// actor or a struct of this package that carries one, and says where the
// per-user add-on check holds for it:
//
//	H1  the manager filters by the check (Manager.SetAccess)
//	H2  the owner's policy checks it (policy.Options.Access, currentAddon)
//	H3  the gateway checks it on the owner (Gateway.Access, allowAddon)
//
// or names the task that adds it, or says why the method needs none. A new
// method fails the guard until it is added here, so no door to an add-on can
// skip the check by accident.
var actorMethods = map[string]string{
	"Publishers":     "exempt: host policy only; the owner checks the named administrator",
	"publisherLocal": "exempt: the owner checks the named administrator and human surface",
	"checkPublisher": "exempt: the publisher administration check itself",
	"Dispatch":       "H3: allowAddon before dispatchLocal (read, progress, preparation, act behind it)",
	"Act":            "H3: allowAddon before actLocal",
	"Relay":          "H3: allowAddon on the owner for status, json, asset, icon and glyph (status and json also pass Dispatch; asset, icon and glyph also H1); file: the request names no add-on, Artifacts asks with the record's add-on",
	"Apps":           "H1: Manager.Apps; the setup page (Manager.AppSetup) only to an administrator, who may use every add-on",
	"AppsWithShares": "H1: as Apps; the owner adds only the shares of the add-ons the actor is refused",

	"ExecutionStatusRead":      "H2: AdmitAddon of the binding's add-on",
	"BindingForActor":          "H1: resolveExecutionBinding binds only tools the manager offers the actor",
	"ValidateExecutionBinding": "H1: compares against BindingForActor",
	"ArtifactStatus":           "Artifacts.Status asks with the record's add-on",

	"Propose":             "H2: Broker.Propose checks the add-on first, then Resolve/Admit or AdmitAddon",
	"ConfirmProposal":     "policy: ConfirmBound asks with the proposal's add-on before its state; the apply also runs under H2",
	"CancelProposal":      "policy: asks with the proposal's add-on, since the answer carries the proposal",
	"WithdrawProposal":    "exempt: the host takes back the proposal it just stored; owner match only, returns nothing, nothing reaches the add-on",
	"GetProposal":         "policy: Broker.Get asks with the proposal's add-on",
	"ReconcileProposal":   "policy: asks with the proposal's add-on before the receipt lookup",
	"ResolveProposal":     "policy: an action resolves under H2 (Admit or AdmitAddon); a creation asks with the proposal's add-on",
	"UnresolvedProposals": "policy: Broker.Unresolved asks with the resource's add-on",
	"PendingProposals":    "policy: Broker.Pending omits the refused add-ons",

	"ListResources":              "H3 and H2: allowAddon in resourceLocal, then Listing",
	"CreateResource":             "H3 and H2: allowAddon in resourceLocal, then CreateWithID",
	"ResourceGrants":             "H2: Authorize of the resource's add-on kind",
	"SetResourceGrant":           "H2: Authorize of the resource's add-on kind",
	"RevokeResourceGrant":        "H2: Authorize of the resource's add-on kind",
	"SearchResourceUsers":        "H2: Authorize of the resource's add-on kind; the owner also filters the picker",
	"RenameResource":             "H2: Authorize, then Admit",
	"DeleteResource":             "H2: Authorize, then BeginDelete",
	"ApplyResource":              "H2: Authorize, then Admit",
	"UndoResource":               "H2: Authorize, then Admit",
	"ResourceOperation":          "H2: Authorize for a live resource; before it, deletingByActor answers Pending for the actor's own pending delete only, and a finished deletion (DeletedBy) answers only to its owner",
	"ConversationSelection":      "H3 and H2: allowAddon in resourceLocal, then RoleOf",
	"SelectResource":             "H3 and H2: allowAddon in resourceLocal, then RoleOf",
	"ResolveSelection":           "H3 and H2: allowAddon in resourceLocal, then RoleOf",
	"ClearConversationSelection": "exempt: only forgets a selection, as for an unknown add-on",

	"Shares":           "H2: currentKind; add-on kinds get the add-on check, other kinds are not add-ons",
	"ShareGrants":      "H2: currentKind",
	"SetShare":         "H2: currentKind",
	"RevokeShare":      "H2: currentKind",
	"SearchShareUsers": "H2: currentKind; account kinds, so no add-on filter on the people found",
	"ShareViews":       "H2: currentKind",
	"CreateShare":      "exempt: CreateRef refuses every add-on kind",
	"EnsureShare":      "H2: currentKind",
	"ForgetShare":      "H2: currentKind",
	"RunShared":        "H2: currentKind",

	"ReadHostSettings":     "exempt: host-wide policy, names no add-on (Dispatch with no add-on ID)",
	"HostSettingsSnapshot": "exempt: ReadHostSettings",
	"UpdateHostSettings":   "exempt: administrators only (HostSettingsAdmin), who use every add-on",
	"HostGrants":           "exempt: administrators only (HostGrantsOwner.Serve)",
	"UploadFile":           "exempt: package upload for installation, administrators only (host grants)",
	"DescribeFile":         "exempt: package upload for installation, administrators only (host grants)",
	"DropFile":             "exempt: package upload for installation, administrators only (host grants)",
	"AccessRemoved":        "exempt: administrators only (HostSettingsAdmin on the owner); it stops a user's work and reaches no add-on",
	"OAuth":                "H3: allowAddon in oauthLocal for a call that names an add-on; the connector service checks the add-on of a binding or login",
	"TestReminder":         "H3: allowAddon in reminderTestLocal on the owner",

	// Unexported. The owner's wire handler calls the *Local methods
	// directly for a forwarded call, so each needs its own answer.
	"revalidate":              "the account check itself, asks no add-on",
	"revalidateAccount":       "the account check of the kinds that are not add-ons",
	"allowAddon":              "H3: the check itself",
	"dispatchLocal":           "H3: only called by Dispatch, after allowAddon",
	"actLocal":                "H3: called by Act after allowAddon, and by prepareSelectedResource behind Dispatch",
	"read":                    "H3: reached only through dispatchLocal; then H2 (Resolve/Admit or AdmitAddon)",
	"credentialize":           "H3: reached only through read",
	"toolProgress":            "H3: reached only through dispatchLocal",
	"prepareSelectedResource": "H3: reached only through dispatchLocal",
	"hostSettingsAction":      "exempt: host-wide policy through dispatchLocal; updates need an administrator",
	"management":              "exempt: catalog, installed list and preinstall failures through dispatchLocal, administrators only (Manager)",
	"updateAction":            "exempt: update status and upgrades through dispatchLocal; UpdateStatus is H1 (visibleTo), the rest administrators only",
	"recoveryAction":          "exempt: backups and restores through dispatchLocal, administrators only",
	"asset":                   "H3 and H1: reached only through Relay after allowAddon; Manager.AppAsset",
	"icon":                    "H3 and H1: reached only through Relay after allowAddon; Manager.AppIcon",
	"glyph":                   "H3 and H1: reached only through Relay after allowAddon; Manager.AppGlyph",
	"image":                   "H3 and H1: called by icon and glyph",
	"file":                    "Relay kind file names no add-on; Artifacts.Serve asks with the record's add-on",
	"copy":                    "exempt: copies bytes that file or asset already admitted",
	"appsLocal":               "H1: Manager.Apps, then Manager.AppSetup for an administrator only; also called by the owner's wire handler",
	"appList":                 "H1: forwards, or appsLocal",
	"artifactStatusLocal":     "Artifacts.Status asks with the record's add-on; also called by the owner's wire handler",
	"executionStatusLocal":    "H2: AdmitAddon of the binding's add-on",
	"proposal":                "H2 for propose and confirm (see Propose, ConfirmProposal); forwards or calls proposalLocal",
	"proposalLocal":           "propose, confirm, get, reconcile, cancel and resolve as their exported rows; also called by the owner's wire handler",
	"listLocal":               "as UnresolvedProposals; also called by the owner's wire handler",
	"pendingLocal":            "as PendingProposals; also called by the owner's wire handler",
	"resourceCall":            "forwards, or calls resourceLocal",
	"resourceLocal":           "H3 for the calls that name an add-on, H2 for the calls that name a resource; also called by the owner's wire handler",
	"shareLocal":              "H2: currentKind of the share kind; reached through resourceLocal",
	"hostGrantsLocal":         "exempt: administrators only (HostGrantsOwner.Serve)",
	"hostGrantsLocalReply":    "exempt: administrators only; also called by the owner's wire handler",
	"fileDo":                  "exempt: package upload through host grants, administrators only",
	"oauthLocal":              "H3: as OAuth",
	"accessRemovedLocal":      "exempt: as AccessRemoved",
	"accessRemovedLocalReply": "exempt: as AccessRemoved; called by the owner's wire handler",
	"oauthLocalReply":         "H3: as OAuth; also called by the owner's wire handler",
	"reminderTestLocal":       "H3: allowAddon, then the actor's own saved setting; a named person on a local-owner host is checked by the reminders",
	"reminderTestReply":       "H3: as reminderTestLocal; called by the owner's wire handler",
	"reminderPerson":          "exempt: reads the actor's mode only, to pick its account check",
	"checkReminderPerson":     "exempt: account check; the add-on list is the reminders' access check before a send",
	"libraryLocal":            "exempt: backend library, not an add-on; also called by the owner's wire handler",
}

// capabilityCallers names every function of this package that asks the
// actor-less DeclaredTools or DeclaredCapabilities, and why no user who may
// not use the add-on reaches it with an answer.
var capabilityCallers = map[string]string{
	"AuthorizeTool":           "called by read and actLocal after the H3 check, and by the broker after its add-on check",
	"toolProgress":            "reached only through dispatchLocal, after the H3 check in Dispatch",
	"prepareSelectedResource": "reached only through dispatchLocal, after the H3 check in Dispatch",
	"resourceless":            "reached only through read in dispatchLocal, after the H3 check in Dispatch",
	"credentialize":           "reached only through read in dispatchLocal, after the H3 check in Dispatch",
	"actLocal":                "reached through Act and prepareSelectedResource, both after the H3 check",
	"executionStatusLocal":    "the call runs inside AdmitAddon (H2)",
}

// gatewaySources parses the non-test files of this package.
func gatewaySources() []*ast.File {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	Expect(err).NotTo(HaveOccurred())
	pkg, ok := pkgs["gateway"]
	Expect(ok).To(BeTrue())
	var files []*ast.File
	for _, f := range pkg.Files {
		files = append(files, f)
	}
	return files
}

// isGatewayReceiver reports a method of *Gateway.
func isGatewayReceiver(fn *ast.FuncDecl) bool {
	if fn.Recv == nil || len(fn.Recv.List) != 1 {
		return false
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "Gateway"
}

// isContractActor reports the type contract.Actor.
func isContractActor(t ast.Expr) bool {
	sel, ok := t.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "contract" && sel.Sel.Name == "Actor"
}

// structTypes maps the struct types declared in the package by name.
func structTypes(files []*ast.File) map[string]*ast.StructType {
	out := map[string]*ast.StructType{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				ts := spec.(*ast.TypeSpec)
				if st, ok := ts.Type.(*ast.StructType); ok {
					out[ts.Name.Name] = st
				}
			}
		}
	}
	return out
}

// carriesActor reports a type that is contract.Actor, or a pointer, slice or
// struct of this package that holds one at any depth. A struct of another
// package is not followed.
func carriesActor(t ast.Expr, structs map[string]*ast.StructType, seen map[string]bool) bool {
	switch v := t.(type) {
	case *ast.StarExpr:
		return carriesActor(v.X, structs, seen)
	case *ast.ArrayType:
		return carriesActor(v.Elt, structs, seen)
	case *ast.SelectorExpr:
		return isContractActor(v)
	case *ast.StructType:
		for _, f := range v.Fields.List {
			if carriesActor(f.Type, structs, seen) {
				return true
			}
		}
	case *ast.Ident:
		st, ok := structs[v.Name]
		if !ok || seen[v.Name] {
			return false
		}
		seen[v.Name] = true
		return carriesActor(st, structs, seen)
	}
	return false
}

// takesActor reports a parameter that is or carries a contract.Actor.
func takesActor(fn *ast.FuncDecl, structs map[string]*ast.StructType) bool {
	for _, p := range fn.Type.Params.List {
		if carriesActor(p.Type, structs, map[string]bool{}) {
			return true
		}
	}
	return false
}

// actorDoors lists every *Gateway method, exported or not, with a parameter
// that is or carries an actor. The unexported ones matter too: the owner's
// wire handler calls the *Local methods directly.
func actorDoors(files []*ast.File) map[string]bool {
	structs := structTypes(files)
	found := map[string]bool{}
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if ok && isGatewayReceiver(fn) && takesActor(fn, structs) {
				found[fn.Name.Name] = true
			}
		}
	}
	return found
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var _ = Describe("the per-user add-on access guard", func() {
	It("names every gateway method that takes or carries an actor", func() {
		found := actorDoors(gatewaySources())
		var missing, stale []string
		for name := range found {
			if strings.TrimSpace(actorMethods[name]) == "" {
				missing = append(missing, name)
			}
		}
		for _, name := range sortedKeys(actorMethods) {
			if !found[name] {
				stale = append(stale, name)
			}
		}
		sort.Strings(missing)
		Expect(missing).To(BeEmpty(), "add each method to actorMethods with H1, H2, H3, the task that covers it, or a written exemption")
		Expect(stale).To(BeEmpty(), "these methods are gone: remove them from actorMethods")
	})

	It("names every function that asks the actor-less capability source", func() {
		found := map[string]bool{}
		for _, f := range gatewaySources() {
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (sel.Sel.Name == "DeclaredTools" || sel.Sel.Name == "DeclaredCapabilities") {
						found[fn.Name.Name] = true
					}
					return true
				})
			}
		}
		var missing, stale []string
		for name := range found {
			if strings.TrimSpace(capabilityCallers[name]) == "" {
				missing = append(missing, name)
			}
		}
		for _, name := range sortedKeys(capabilityCallers) {
			if !found[name] {
				stale = append(stale, name)
			}
		}
		sort.Strings(missing)
		Expect(missing).To(BeEmpty(), "add each caller to capabilityCallers with the check that runs before it")
		Expect(stale).To(BeEmpty(), "these functions no longer ask the capability source: remove them")
	})
})
