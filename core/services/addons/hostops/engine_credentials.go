// SPDX-License-Identifier: MIT
package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mudler/LocalAI/core/services/addons/managedcreds"
	"github.com/mudler/xlog"
)

// The registry credential operations.
const (
	OpCredentialsSet    = "credentials.set"
	OpCredentialsDelete = "credentials.delete"
	OpCredentialsStatus = "credentials.status"
)

// CredentialStore is the managed credential file; see managedcreds.Manager.
type CredentialStore interface {
	SetFor(addonID, key, host, username, password string) error
	Delete(addonID, host string) error
	StatusFor(addonID, key string) []managedcreds.HostStatus
}

// CredentialAudit records a change twice: before it is made, with outcome
// "requested", and after, with "done", "refused" or "failed". It gets no actor
// and no secret.
type CredentialAudit func(op, addonID, host, operationID, outcome string) error

type LibraryProbe func(context.Context, string, string, []string) (json.RawMessage, error)

type credentialOps struct {
	probe LibraryProbe
	store CredentialStore
	audit CredentialAudit
}

// RegisterCredentials registers the credential operations. They are System
// operations: their answers hold hosts, presence and times, never a user name
// or password. None is idempotent, so the broker keeps no argument and no
// result of them; each is safe to repeat. A nil store, in a process that
// downloads for no add-on, answers unavailable.
func RegisterCredentials(b *Broker, store CredentialStore, audit CredentialAudit) error {
	return RegisterCredentialsWithProbe(b, store, audit, nil)
}

func RegisterCredentialsWithProbe(b *Broker, store CredentialStore, audit CredentialAudit, probe LibraryProbe) error {
	c := credentialOps{store: store, audit: audit, probe: probe}
	for _, s := range []Spec{
		{Op: OpCredentialsSet, Scope: "apply", System: true, Handler: c.set},
		{Op: OpCredentialsDelete, Scope: "apply", System: true, Handler: c.delete},
		{Op: OpCredentialsStatus, Scope: "read", System: true, Handler: c.status},
	} {
		if err := b.Register(s); err != nil {
			return err
		}
	}
	return nil
}

func credentialError(err error) error {
	switch {
	case errors.Is(err, managedcreds.ErrInvalid):
		return fmt.Errorf("%w: host, username or password", ErrBadRequest)
	case errors.Is(err, managedcreds.ErrConflict):
		return ErrConflict
	case errors.Is(err, managedcreds.ErrForbidden):
		return errNotAllowed
	}
	// The cause stays on the host: it can name a path.
	xlog.Warn("Could not change a managed registry credential", "error", err)
	return err
}

// change records the request, makes the change and records how it ended, so
// that no line of the audit reads as done for a change that was not.
func (c credentialOps) change(op string, call Call, host string, apply func() error) error {
	record := func(outcome string) error {
		if c.audit == nil {
			return nil
		}
		return c.audit(op, call.AddonID, host, call.OperationID, outcome)
	}
	if err := record("requested"); err != nil {
		// Nothing changes that cannot be recorded.
		xlog.Warn("Could not audit a registry credential change; it is refused", "addon", call.AddonID, "error", err)
		return errors.New("audit unavailable")
	}
	err := apply()
	outcome := "done"
	switch {
	case errors.Is(err, managedcreds.ErrForbidden), errors.Is(err, managedcreds.ErrConflict), errors.Is(err, managedcreds.ErrInvalid):
		outcome = "refused"
	case err != nil:
		outcome = "failed"
	}
	if auditErr := record(outcome); auditErr != nil {
		xlog.Warn("Could not audit how a registry credential change ended", "addon", call.AddonID, "outcome", outcome, "error", auditErr)
	}
	if err != nil {
		return credentialError(err)
	}
	return nil
}

func (c credentialOps) set(_ context.Context, call Call) (json.RawMessage, error) {
	var a struct {
		Host     string `json:"host"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeArguments(call.Arguments, &a); err != nil {
		return nil, err
	}
	host, err := managedcreds.NormalizeHost(a.Host)
	if err != nil {
		return nil, fmt.Errorf("%w: host", ErrBadRequest)
	}
	if call.Credential.Key == "" || !slices.Contains(call.Credential.Hosts, host) {
		return nil, errNotAllowed
	}
	if c.store == nil {
		return nil, managedcreds.ErrUnavailable
	}
	// The running package's rules stay as they are until the commit.
	if call.Uncommitted {
		return nil, errNotCommitted
	}
	if err := c.change(OpCredentialsSet, call, host, func() error {
		return c.store.SetFor(call.AddonID, call.Credential.Key, host, a.Username, a.Password)
	}); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"host": host, "present": managedcreds.Sendable(host)})
}

// delete removes the add-on's own rule. It needs no allowed host: taking a
// credential away is never refused for a host that stopped being allowed. An
// uncommitted package is the exception: it removes nothing, and is told to
// retry only for a host it will be allowed.
func (c credentialOps) delete(_ context.Context, call Call) (json.RawMessage, error) {
	var a struct {
		Host string `json:"host"`
	}
	if err := decodeArguments(call.Arguments, &a); err != nil {
		return nil, err
	}
	host, err := managedcreds.NormalizeHost(a.Host)
	if err != nil {
		return nil, fmt.Errorf("%w: host", ErrBadRequest)
	}
	if c.store == nil {
		return nil, managedcreds.ErrUnavailable
	}
	if call.Uncommitted {
		if !slices.Contains(call.Credential.Hosts, host) {
			return nil, errNotAllowed
		}
		return nil, errNotCommitted
	}
	if err := c.change(OpCredentialsDelete, call, host, func() error {
		return c.store.Delete(call.AddonID, host)
	}); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"host": host, "present": false})
}

// status lists the allowed hosts and those the package holds a credential for.
func (c credentialOps) status(ctx context.Context, call Call) (json.RawMessage, error) {
	var request struct {
		Verify bool `json:"verifyLibrarySources,omitempty"`
	}
	if err := decodeArguments(call.Arguments, &request); err != nil {
		return nil, err
	}
	if c.store == nil {
		return nil, managedcreds.ErrUnavailable
	}
	hosts := c.store.StatusFor(call.AddonID, call.Credential.Key)
	for _, h := range call.Credential.Hosts {
		if !slices.ContainsFunc(hosts, func(s managedcreds.HostStatus) bool { return s.Host == h }) {
			hosts = append(hosts, managedcreds.HostStatus{Host: h})
		}
	}
	slices.SortFunc(hosts, func(a, b managedcreds.HostStatus) int { return strings.Compare(a.Host, b.Host) })
	if hosts == nil {
		hosts = []managedcreds.HostStatus{}
	}
	out := map[string]any{"hosts": hosts}
	if request.Verify {
		if call.Uncommitted {
			return nil, errNotCommitted
		}
		if c.probe == nil || call.Credential.Key == "" {
			return nil, managedcreds.ErrUnavailable
		}
		var allowed []string
		for _, h := range hosts {
			if h.Present && slices.Contains(call.Credential.Hosts, h.Host) {
				allowed = append(allowed, h.Host)
			}
		}
		result, err := c.probe(ctx, call.AddonID, call.Credential.Key, allowed)
		if err != nil {
			return nil, err
		}
		out["libraryReadiness"] = result
	}
	return json.Marshal(out)
}
