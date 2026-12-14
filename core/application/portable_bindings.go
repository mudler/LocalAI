// SPDX-License-Identifier: MIT
package application

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/http/auth"
	"github.com/mudler/LocalAI/core/services/addons/recovery"
	"github.com/mudler/LocalAI/core/services/studio"
	"github.com/mudler/LocalAI/core/services/studio/connectors"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

var errPortableBinding = errors.New("connector recovery requires valid bindings, permissions and mappings")

// PortableBindings runs on the add-on owner only. Only export returns
// plaintext credentials, in memory, directly to the archive encryptor.
func (a *Application) PortableBindings(ctx context.Context, action string, ids []string, data json.RawMessage, users, agents map[string]string, restoreID string) (recovery.BindingResult, error) {
	var result recovery.BindingResult
	st, c := a.studioConnStore, a.studioConnectors
	switch action {
	case "hold":
		if c != nil {
			return result, c.HoldBindings(ctx, ids)
		}
		return result, nil
	case "release":
		if c != nil {
			c.ReleaseBindings()
		}
		return result, nil
	case "export":
		return a.exportBindings(ctx, ids)
	case "preview":
		if len(data) == 0 || bytes.Equal(data, []byte("null")) {
			return result, nil
		}
	case "restore", "handoff", "committed":
	default:
		return result, errPortableBinding
	}
	if action != "preview" && restoreID == "" {
		return result, errPortableBinding
	}
	if st == nil {
		if action == "preview" {
			result.Blockers = []string{"Enable the connector store on the destination."}
			return result, nil
		}
		return result, errPortableBinding
	}
	if action != "preview" {
		batch, found, err := st.PendingRestore(ctx, restoreID)
		if err != nil {
			return result, err
		}
		if action == "committed" {
			if found {
				result.Data = json.RawMessage("true")
			}
			return result, nil
		}
		if found {
			if action == "restore" {
				result.Paused = pausedAddons(batch)
				return result, nil
			}
			if len(batch) == 0 {
				return result, nil
			}
			if c == nil {
				return result, errPortableBinding
			}
			err = c.PublishBindings(ctx, restoreID, func() error {
				for i := range batch {
					b := &batch[i].Binding
					plain, err := openPortableToken(ctx, st, *b)
					if err != nil {
						return err
					}
					b.Token = plain
				}
				return a.validateBindings(ctx, ids, batch, &result)
			})
			return result, err
		}
		if action == "handoff" {
			return result, errPortableBinding
		}
	}
	var batch []connectors.RestoredBinding
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !json.Valid(data) || dec.Decode(&batch) != nil || len(batch) == 0 {
		return result, errPortableBinding
	}
	for i := range batch {
		b := &batch[i].Binding
		if b.Owner == "" || !slices.Contains(ids, b.AddonID) {
			return result, errPortableBinding
		}
		result.Users = appendUnique(result.Users, b.Owner)
		b.Owner = users[b.Owner]
		if a.authDB == nil && b.Owner == auth.AddonLocalOwnerID {
			b.Owner = studio.AnonymousPrincipal
		}
		if b.Owner == "" {
			result.Blockers = appendUnique(result.Blockers, "Map every connector owner.")
		}
		if b.AgentID != "" {
			result.Agents = appendUnique(result.Agents, b.AgentID)
			b.AgentID = agents[b.AgentID]
			if b.AgentID == "" {
				result.Blockers = appendUnique(result.Blockers, "Map or import every connector agent.")
			}
		}
	}
	result.Paused = pausedAddons(batch)
	err := a.validateBindings(ctx, ids, batch, &result)
	if action == "preview" && errors.Is(err, errPortableBinding) {
		return result, nil
	}
	if action == "preview" || err != nil {
		return result, err
	}
	key, err := st.EnsureKey(ctx, connectors.NewKey)
	if err != nil {
		return result, err
	}
	seal, err := connectors.NewSealer(key)
	if err != nil {
		return result, err
	}
	for i := range batch {
		b := &batch[i].Binding
		var id [12]byte
		if _, err := rand.Read(id[:]); err != nil {
			return result, err
		}
		b.ID = hex.EncodeToString(id[:])
		b.Token, err = seal.Seal(connectors.AAD(b.ID, b.Owner), b.Token)
		if err != nil {
			return result, err
		}
	}
	return result, st.StageRestore(ctx, restoreID, batch)
}

func appendUnique(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

func pausedAddons(batch []connectors.RestoredBinding) []string {
	var ids []string
	for _, item := range batch {
		ids = appendUnique(ids, item.Binding.AddonID)
	}
	return ids
}

func openPortableToken(ctx context.Context, st connectors.Store, b connectors.Binding) ([]byte, error) {
	// A read must never generate a replacement for a missing key.
	key, err := st.EnsureKey(ctx, func() ([]byte, error) { return nil, errPortableBinding })
	if err != nil {
		return nil, err
	}
	seal, err := connectors.NewSealer(key)
	if err != nil {
		return nil, err
	}
	return seal.Open(connectors.AAD(b.ID, b.Owner), b.Token)
}

func (a *Application) exportBindings(ctx context.Context, ids []string) (recovery.BindingResult, error) {
	var result recovery.BindingResult
	st := a.studioConnStore
	for _, id := range ids {
		if a.addonCredentials != nil && a.addonCredentials.RequiresReauthorization(id) {
			result.Omissions = append(result.Omissions, id+" requires new registry or relay credentials.")
		}
		if st != nil {
			if _, err := st.GetOAuthClient(ctx, id); err == nil {
				result.Omissions = append(result.Omissions, id+" requires a new OAuth client and login.")
			} else if !errors.Is(err, connectors.ErrNotFound) {
				return result, err
			}
		}
	}
	if st == nil {
		result.Omissions = append(result.Omissions, "The connector store is offline. Connector bindings are excluded.")
		return result, nil
	}
	bindings, err := st.SnapshotBindings(ctx, ids)
	if err != nil {
		return result, err
	}
	var batch []connectors.RestoredBinding
	for _, item := range bindings {
		b := &item.Binding
		if b.UsesOAuth() {
			result.Omissions = appendUnique(result.Omissions, b.AddonID+" requires a new OAuth login.")
			continue
		}
		b.Token, err = openPortableToken(ctx, st, *b)
		if err != nil {
			return result, err
		}
		if b.Owner == studio.AnonymousPrincipal {
			b.Owner = auth.AddonLocalOwnerID
		}
		batch = append(batch, item)
	}
	if len(batch) > 0 {
		result.Omissions = append(result.Omissions, "Chat history, sharing grants, sender logs and pending pairing codes stay on the source.")
		result.Data, err = json.Marshal(batch)
	}
	return result, err
}

func (a *Application) canRestoreBinding(ctx context.Context, b connectors.Binding) bool {
	if a.authDB == nil {
		if b.Owner != studio.AnonymousPrincipal && b.Owner != legacyAPIKeyUserID {
			return false
		}
	} else {
		allowed, err := auth.AddonFeatureAccessOf(ctx, a.authDB, b.Owner)
		if err != nil || allowed(b.AddonID) != nil {
			return false
		}
		user, err := a.loadStudioUser(ctx, b.Owner)
		if err != nil || !a.studioFeatureAllowed(user, auth.FeatureConnectors) {
			return false
		}
	}
	if b.AgentID == "" {
		return true
	}
	if a.studioAgents == nil {
		return false
	}
	agent, err := a.studioAgents.Get(ctx, b.Owner, b.AgentID)
	return err == nil && strings.TrimSpace(agent.Model) != ""
}

func validRestoredKind(b connectors.Binding, kinds []studio.ConnectorKind) bool {
	for _, k := range kinds {
		if k.ID != b.Kind || k.AddonID != b.AddonID {
			continue
		}
		if k.AuthKind == contract.CredentialKindOAuth2 || b.UsesOAuth() || len(bytes.TrimSpace(b.Token)) == 0 || connectors.ValidateKind(b, k.NoAgentAllowed()) != nil {
			return false
		}
		if k.ToolOnly && (connectors.ValidateToolOnly(b) != nil || b.AgentID != "") {
			return false
		}
		if _, err := k.ResolveOptions(b.Options); err != nil {
			return false
		}
		if connectors.ValidateWildcards(b.Resources, k.WildcardResources) != nil || connectors.HasAnyResource(b.Resources) {
			return false
		}
		for _, guard := range k.TokenGuards {
			if b.Options[guard.Option] == guard.Allow || bytes.HasPrefix(bytes.TrimSpace(b.Token), []byte(guard.Prefix)) {
				return false
			}
		}
		for _, grant := range b.Grants {
			if _, ok := k.Role(grant.Role); !ok {
				return false
			}
			for _, capability := range grant.Caps {
				if !k.Grantable(capability) {
					return false
				}
			}
		}
		return true
	}
	return false
}

func (a *Application) validateBindings(ctx context.Context, ids []string, batch []connectors.RestoredBinding, out *recovery.BindingResult) error {
	if a.studioConnectors == nil {
		out.Blockers = append(out.Blockers, "Enable connectors on the destination.")
		return errPortableBinding
	}
	kinds, err := a.studioConnectors.RecoveryKinds(ctx)
	if err != nil {
		return err
	}
	current, err := a.studioConnStore.AllBindings(ctx)
	if err != nil {
		return err
	}
	counts := map[string]int{}
	type bot struct {
		addon, kind string
		digest      [32]byte
	}
	seen := map[bot]bool{}
	remember := func(b connectors.Binding) bool {
		duplicate := false
		for i, key := range [][]byte{b.Token, []byte(b.AccountID)} {
			if len(key) == 0 {
				continue
			}
			id := bot{b.AddonID, b.Kind, sha256.Sum256(append([]byte{byte(i)}, key...))}
			duplicate = duplicate || seen[id]
			seen[id] = true
		}
		return duplicate
	}
	for _, b := range current {
		counts[b.Owner]++
		if !slices.Contains(ids, b.AddonID) || !b.HasTokenCredential() {
			continue
		}
		b.Token, err = openPortableToken(ctx, a.studioConnStore, b)
		if err != nil {
			return err
		}
		remember(b)
	}
	for _, item := range batch {
		b := item.Binding
		if !slices.Contains(ids, b.AddonID) || !validRestoredKind(b, kinds) {
			out.Blockers = appendUnique(out.Blockers, "A connector kind, option, permission or credential is unavailable on the destination.")
		}
		if !a.canRestoreBinding(ctx, b) {
			out.Blockers = appendUnique(out.Blockers, "Check the mapped owner's connector access and agent model.")
		}
		counts[b.Owner]++
		if counts[b.Owner] > connectors.MaxPerUser {
			out.Blockers = appendUnique(out.Blockers, "A mapped user would exceed the connector limit.")
		}
		if remember(b) {
			out.Blockers = appendUnique(out.Blockers, "A connector account or token already has a binding.")
		}
	}
	if len(out.Blockers) > 0 {
		return errPortableBinding
	}
	return nil
}
