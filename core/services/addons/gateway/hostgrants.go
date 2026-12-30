// SPDX-License-Identifier: MIT
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/mudler/LocalAI/core/services/addons"
	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// The operations of a host grants call. Each one is a carrier verb with the
// action "hostgrants-<op>". Read, preview and deny-preview change nothing
// durable, so a reply lost on the way is plainly unavailable. Every other
// verb is a mutation: a lost reply is an unknown outcome with its operation ID.
const (
	HostGrantsRead        = "read"
	HostGrantsPreview     = "preview"
	HostGrantsInstall     = "install"
	HostGrantsEdit        = "edit"
	HostGrantsRevoke      = "revoke"
	HostGrantsBlanket     = "blanket"
	HostGrantsDeny        = "deny"
	HostGrantsDenyPreview = "deny-preview"
	// HostGrantsQueue records an approved install for the host's operation
	// queue. It is a write of the administrator's own browser session, like
	// HostGrantsInstall, and consumes the preview nonce at once.
	HostGrantsQueue = "queue"
	// HostGrantsRunQueued and HostGrantsDropQueued run and drop an install
	// that HostGrantsQueue recorded. The host's queue calls them, not a
	// person: they carry no approval of their own and can only act on the
	// one a browser session recorded, for the same administrator.
	HostGrantsRunQueued  = "run-queued"
	HostGrantsDropQueued = "drop-queued"
)

// UnpinnedDigest is the digest of a preview whose index entry names no digest
// (a mutable entry reviewed from the index hint). The approval is then bound
// to the reviewed operations; see addons.HostApproval.
const UnpinnedDigest = "unpinned"

// CallHostGrants is the capability of an owner that serves the host grants
// calls. A frontend asks for it before it forwards, so an older owner is
// reported as unsupported and not as an unknown outcome.
const CallHostGrants = "host-grants"

// ReasonHostGrantsUnsupported is the 503 text for an owner without the calls.
const ReasonHostGrantsUnsupported = "the add-on owner does not support host access grants; upgrade the owner"

// HostGrantsCall is one host grants request to the owner. Body is the typed
// request of the operation; the owner decodes it again, strictly.
type HostGrantsCall struct {
	Op string `json:"op"`
	// OperationID is the idempotency key of a write. A read has none.
	OperationID string          `json:"operationId,omitempty"`
	AddonID     string          `json:"addonId,omitempty"`
	Body        json.RawMessage `json:"body,omitempty"`
}

func (c HostGrantsCall) wireAction() string { return "hostgrants-" + c.Op }

func (c HostGrantsCall) write() bool {
	switch c.Op {
	case HostGrantsInstall, HostGrantsEdit, HostGrantsRevoke, HostGrantsBlanket, HostGrantsDeny, HostGrantsQueue:
		return true
	}
	return false
}

func (c HostGrantsCall) valid() bool {
	if isFileOp(c.Op) {
		return c.OperationID == ""
	}
	switch c.Op {
	case HostGrantsRead, HostGrantsPreview, HostGrantsDenyPreview:
		return c.OperationID == ""
	case HostGrantsInstall, HostGrantsEdit, HostGrantsRevoke, HostGrantsBlanket, HostGrantsDeny,
		HostGrantsQueue, HostGrantsRunQueued, HostGrantsDropQueued:
		return c.OperationID != "" && len(c.OperationID) <= 128
	}
	return false
}

// hostGrantsRead are the host grants actions that change nothing durable.
func init() {
	markRead("hostgrants-"+HostGrantsRead, "hostgrants-"+HostGrantsPreview, "hostgrants-"+HostGrantsDenyPreview)
}

// The error types of a HostGrantsError. They are the wire types, so every
// frontend gives the answer of the owner.
const (
	HostGrantsNotHumanSurface   = "not_human_surface"
	HostGrantsLocked            = "locked_by_deployment"
	HostGrantsBlockedByPolicy   = "blocked_by_policy"
	HostGrantsApprovalRequired  = "approval_required"
	HostGrantsApprovalStale     = "approval_stale"
	HostGrantsUnavailable       = "operation_unavailable"
	HostGrantsRevisionConflict  = "revision_conflict"
	HostGrantsOperationConflict = "operation_conflict"
	HostGrantsInvalidRequest    = "invalid_request"
	HostGrantsNotFound          = "not_found"
	HostGrantsConfirmation      = "confirmation_mismatch"
	HostGrantsUnsigned          = addons.CauseUnsignedNotAcknowledged
)

// HostGrantsError is a refusal the owner decided. It travels in the reply
// envelope with status 200, because typedError would map several of these
// to other statuses than the routes answer.
type HostGrantsError struct {
	LockedReason string `json:"lockedReason,omitempty"`
	Operation    string `json:"operation,omitempty"`
	Type         string `json:"type"`
	Message      string `json:"message"`
	Status       int    `json:"status"`
}

func (e *HostGrantsError) Error() string { return e.Message }

// Errors a HostAccessManager returns for a decision of the lifecycle. The
// owner service types them for the routes.
var (
	// ErrApprovalStale means the package staged for the install is not the
	// one that was approved.
	ErrApprovalStale = errors.New("host access approval is stale")
	// ErrBlockedByPolicy means a required operation is denied by a policy.
	ErrBlockedByPolicy = errors.New("host access blocked by policy")
	// ErrApprovalRequired means an operation that is required is neither
	// held nor approved.
	ErrApprovalRequired = errors.New("host access approval required")
)

func hgErr(status int, kind, msg string) *HostGrantsError {
	return &HostGrantsError{Type: kind, Message: msg, Status: status}
}

type hostGrantsReply struct {
	Data  json.RawMessage  `json:"data,omitempty"`
	Error *HostGrantsError `json:"error,omitempty"`
}

func (r *hostGrantsReply) open() (json.RawMessage, bool, error) {
	if r.Error != nil {
		return nil, true, r.Error
	}
	return r.Data, true, nil
}

type humanSurfaceKey struct{}

// WithHumanSurface marks a context as that of a request the HTTP layer found
// to come from the administrator's own browser tab. Only the HTTP layer of
// the process that received the request may set it. A frontend carries it to
// the owner as a signed field of the forwarded request; the owner sets it
// from the verified field. Without it every host grants write is refused.
func WithHumanSurface(ctx context.Context) context.Context {
	return context.WithValue(ctx, humanSurfaceKey{}, true)
}

// HumanSurfaceOf reports whether the context carries the mark.
func HumanSurfaceOf(ctx context.Context) bool {
	v, _ := ctx.Value(humanSurfaceKey{}).(bool)
	return v
}

// HostGrants runs one host grants call: on the owner itself, or through the
// carrier. A frontend never answers from its own flags or files.
func (g *Gateway) HostGrants(ctx context.Context, a contract.Actor, call HostGrantsCall) (json.RawMessage, error) {
	if err := g.admit(mutation(call.wireAction()) || call.Op == HostGrantsFileBegin || call.Op == HostGrantsFileDrop); err != nil {
		return nil, err
	}
	if !call.valid() {
		return nil, ErrForbidden
	}
	if e := g.revalidate(ctx, a); e != nil {
		return nil, e
	}
	if g.Forward != nil {
		return g.Forward.HostGrants(ctx, a, call)
	}
	return g.hostGrantsLocal(ctx, a, call)
}

func (g *Gateway) hostGrantsLocal(ctx context.Context, a contract.Actor, call HostGrantsCall) (json.RawMessage, error) {
	if g.HostGrantsOwner == nil {
		return nil, ErrUnavailable
	}
	return g.HostGrantsOwner.Serve(ctx, a, call)
}

// strictBody decodes a body that must hold exactly one JSON object of the
// type of dst, with no unknown field.
func strictBody(raw json.RawMessage, dst any) bool {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

// HostApproval is what the administrator approved in the install dialog. The
// owner recomputes everything it names; the manager grants only
// approved, declared by the verified manifest and registered operations.
type HostApproval struct {
	PublisherDecision     string
	ApproveLibrarySources bool `json:"approveLibrarySources,omitempty"`
	Digest                string
	Ops                   []string
	Revision              uint64
	Nonce                 string
	// These fields come from the owner's record of the
	// preview, never from the request: see addons.HostApproval.
	ReviewedSourceID, ReviewedSourceFingerprint, ReviewedSigner string
	ReviewedOfficial                                            bool
	SandboxDefaults                                             bool
	AcknowledgeUnsigned                                         bool
	FromIndex                                                   bool
	Reviewed                                                    []string
	Unpinned                                                    bool
}

// ReleaseAccess is what the verified, staged package of a release asks for.
type ReleaseAccess struct {
	PublisherDecision       string
	LibrarySources          json.RawMessage `json:"librarySources,omitempty"`
	SourceFingerprint       string
	AddonID, Title, Version string
	// Digest is the digest of the staged package.
	Digest string
	// Official is true only when the package comes from the built-in official
	// library and its receipt shows the official signer.
	Official bool
	// Signer is the identity that signed the package, when its library is not
	// official and pins one.
	Signer             string
	Required, Optional []string
	// CredentialHosts are the registry hosts the package asks to set
	// credentials for.
	CredentialHosts []string
	// AcknowledgeUnsignedRequired: see addons.HostAccessRelease.
	AcknowledgeUnsignedRequired bool
	// Package is the library identity of the staged package.
	Package string `json:"-"`
	// Key is its grant key.
	Key string `json:"-"`
	// Installed is true when the add-on is installed already, so the release
	// would be an upgrade.
	Installed       bool
	InstallDefaults []string
	// FromIndex says the answer is the index hint, with no download;
	// Unpinned says the index names no digest. See addons.HostAccessRelease.
	FromIndex, Unpinned bool
	// SignedSourceID is the library a signed file names, empty otherwise.
	SignedSourceID string `json:"-"`
	// Move is set by PreviewMove only.
	Move *addons.MovePreview
}

// PendingUpgrade is a candidate release that waits for approval.
type PendingUpgrade struct {
	Version string   `json:"version"`
	Delta   []string `json:"delta"`
}

// InstalledAccess is an installed add-on as the host access page needs it.
type InstalledAccess struct {
	AddonID, Title, Version string
	// State is the state the Apps list shows.
	State string
	// Identity is the trusted identity of the installed package.
	Identity string
	// Package is its library identity; see hostgrants.Context.Package.
	Package string
	// Key is its grant key; see hostgrants.Context.Key.
	Key string
	// Generation and OperationID name the installed generation and the
	// lifecycle operation that completed it. A new UI entry of an add-on
	// that has none takes them, so the entry counts at once.
	Generation         uint64
	OperationID        string
	Official           bool
	Required, Optional []string
	PendingUpgrade     *PendingUpgrade
	// SourceID is the library the add-on came from.
	SourceID string
	// NewOptional are optional operations the installed version asks for
	// that an upgrade added and that nothing grants yet.
	NewOptional []string
}

// HostAccessManager is what the owner service needs from the add-on manager.
// The manager implements it; the install and upgrade approval runs inside the
// manager, between the real Stage and the admission, so the package it checks
// is the package it installs.
type HostAccessManager interface {
	// HostAccess lists the installed add-ons with their verified requests.
	// It answers ErrRecoveryRequired while the owner recovers.
	HostAccess(ctx context.Context) ([]InstalledAccess, error)
	// PreviewHostAccess resolves and stages a release, reads its verified
	// manifest and discards the stage. It changes no state.
	PreviewHostAccess(ctx context.Context, sourceID, addonID, version string) (ReleaseAccess, error)
	// SubmitWithApproval runs the install (or the pinned upgrade, for
	// cmd.Action upgrade) with the approval attached.
	SubmitWithApproval(ctx context.Context, actor contract.Actor, cmd addons.LifecycleCommand, approval HostApproval) (addons.OperationStatus, error)
}

// HostAccessQueue is what the owner service needs from the add-on manager for
// the installs of the host's operation queue. A manager without it refuses
// HostGrantsQueue as unavailable.
type HostAccessQueue interface {
	// AcceptWithApproval records the install with the approval for a later
	// run. It changes no add-on.
	AcceptWithApproval(ctx context.Context, actor contract.Actor, cmd addons.LifecycleCommand, approval HostApproval) (addons.OperationStatus, error)
	// RunAccepted runs a recorded install; DropAccepted drops one that has not
	// started.
	RunAccepted(ctx context.Context, actor contract.Actor, operationID string) (addons.OperationStatus, error)
	DropAccepted(ctx context.Context, actor contract.Actor, operationID string) (addons.OperationStatus, error)
}

// HostAccessMover is what the owner service needs from the add-on manager to
// move the data of an uploaded add-on to a library. A manager without it
// refuses a move as unavailable. The install itself is SubmitWithApproval with
// cmd.MoveFrom set.
type HostAccessMover interface {
	// PreviewMove is PreviewHostAccess for a move: it also checks that the
	// data may move and returns what it moves from in ReleaseAccess.Move.
	PreviewMove(ctx context.Context, sourceID, addonID, version string) (ReleaseAccess, error)
}

// Wire shapes. Field names are the API of the routes.

// HostGrantsPreviewRequest is the body of POST /api/addons/host-grants/preview.
type HostGrantsPreviewRequest struct {
	SourceID string `json:"sourceId"`
	AddonID  string `json:"addonId"`
	Version  string `json:"version"`
	// Move previews the move of the data of an add-on installed from an
	// unsigned file upload to this library release.
	Move bool `json:"move,omitempty"`
}

// HostGrantsMove is the confirmation of a move.
type HostGrantsMove struct {
	// PreviousReceipt is move.previousReceipt of the preview: it names the
	// package the person saw as the one that wrote the data.
	PreviousReceipt string `json:"previousReceipt"`
	// Confirm says the person was told that the new publisher gets all the
	// data of the add-on.
	Confirm bool `json:"confirm"`
}

// HostGrantsApprove is what the administrator saw and approved.
type HostGrantsApprove struct {
	ApproveLibrarySources bool     `json:"approveLibrarySources,omitempty"`
	Digest                string   `json:"digest"`
	Ops                   []string `json:"ops"`
	Revision              uint64   `json:"revision"`
	Nonce                 string   `json:"nonce"`
	// AcknowledgeUnsigned confirms trust in an unsigned package that asks
	// for control of the instance. Without it such a package is refused with
	// unsigned_not_acknowledged.
	AcknowledgeUnsigned bool `json:"acknowledgeUnsigned,omitempty"`
}

// HostGrantsInstallRequest is the body of POST /api/addons/host-grants/install.
type HostGrantsInstallRequest struct {
	OperationID string `json:"operationId"`
	// Action is install or upgrade.
	Action   string `json:"action"`
	SourceID string `json:"sourceId"`
	AddonID  string `json:"addonId"`
	Version  string `json:"version"`
	// ExpectedDigest and CandidateDigest pin an upgrade; both or neither.
	ExpectedDigest  string `json:"expectedDigest,omitempty"`
	CandidateDigest string `json:"candidateDigest,omitempty"`
	// Downgrade confirms that a local file may install an older version than
	// the installed one. Only a sourceId of local-file reads it.
	Downgrade bool              `json:"downgrade,omitempty"`
	Approve   HostGrantsApprove `json:"approve"`
	// Move makes this the move of the data of an unsigned file upload to the
	// library release sourceId names. Action is upgrade for an installed
	// add-on and install for retained data.
	Move *HostGrantsMove `json:"move,omitempty"`
}

// HostGrantsQueueRequest is one install of the body of
// POST /api/addons/host-grants/queue: what HostGrantsInstallRequest carries
// for an install or an upgrade. It only takes a release from a library, never
// a local file.
type HostGrantsQueueRequest struct {
	OperationID string `json:"operationId"`
	// Action is install (the default) or upgrade.
	Action   string `json:"action,omitempty"`
	SourceID string `json:"sourceId"`
	AddonID  string `json:"addonId"`
	Version  string `json:"version"`
	// ExpectedDigest and CandidateDigest pin an upgrade; both or neither.
	ExpectedDigest  string            `json:"expectedDigest,omitempty"`
	CandidateDigest string            `json:"candidateDigest,omitempty"`
	Approve         HostGrantsApprove `json:"approve"`
}

// HostGrantsQueuedRequest is the body of HostGrantsRunQueued and
// HostGrantsDropQueued.
type HostGrantsQueuedRequest struct {
	OperationID string `json:"operationId"`
}

// HostGrantsEditRequest is the body of PUT /api/addons/host-grants/{addonId}.
type HostGrantsEditRequest struct {
	OperationID string   `json:"operationId"`
	Revision    uint64   `json:"revision"`
	Ops         []string `json:"ops"`
	// Keep names held blanket grants to relabel as the administrator's own,
	// so revoking the blanket grants leaves them.
	Keep []string `json:"keep,omitempty"`
}

// HostGrantsRevokeRequest is the body the route builds from the query of
// DELETE /api/addons/host-grants/{addonId}.
type HostGrantsRevokeRequest struct {
	OperationID string `json:"operationId"`
	Revision    uint64 `json:"revision"`
}

// HostGrantsBlanketRequest is the body of PUT /api/addons/host-grants/blanket.
type HostGrantsBlanketRequest struct {
	OperationID      string `json:"operationId"`
	Revision         uint64 `json:"revision"`
	Mode             string `json:"mode"`
	IncludeOptional  bool   `json:"includeOptional"`
	ApplyToInstalled bool   `json:"applyToInstalled"`
	// RevokeOnOff, with mode off, also revokes the grants the blanket made.
	RevokeOnOff bool `json:"revokeOnOff"`
	// Confirm is the typed confirmation text, required to turn the switch
	// on or widen it.
	Confirm string `json:"confirm"`
}

// HostGrantsDenyRequest is the body of PUT /api/addons/host-grants/deny.
type HostGrantsDenyRequest struct {
	OperationID string              `json:"operationId"`
	Revision    uint64              `json:"revision"`
	Deny        map[string][]string `json:"deny"`
	// DryRun answers what the rules would do and changes nothing.
	DryRun bool `json:"dryRun,omitempty"`
}

// BlanketConfirmOfficial and BlanketConfirmAny are the texts the administrator
// types to turn the blanket approval on.
const (
	BlanketConfirmOfficial = "grant official add-ons what they declare"
	BlanketConfirmAny      = "grant any library add-on what it declares"
)

// HostOpView is one operation of an add-on as the pages show it.
type HostOpView struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	Risk  string `json:"risk,omitempty"`
	// Status is allowed, not_allowed, blocked or unsupported, in the page and
	// in a preview alike. In a preview not_allowed means the dialog may grant it.
	Status   string `json:"status"`
	Source   string `json:"source,omitempty"`
	Reason   string `json:"reason,omitempty"`
	At       string `json:"at,omitempty"`
	By       string `json:"by,omitempty"`
	Required bool   `json:"required,omitempty"`
	// Hint preselects a first-install default or a grant held before uninstall.
	// It grants nothing; the administrator can untick the operation.
	Hint bool `json:"hint,omitempty"`
}

// HostRequested lists what a manifest asks for.
type HostRequested struct {
	Required []string `json:"required"`
	Optional []string `json:"optional"`
}

// HostGrantsAddon is the entry of one installed add-on.
type HostGrantsAddon struct {
	ID                string          `json:"id"`
	Title             string          `json:"title"`
	Version           string          `json:"version"`
	State             string          `json:"state"`
	Requested         HostRequested   `json:"requested"`
	Ops               []HostOpView    `json:"ops"`
	NoLongerRequested []HostOpView    `json:"noLongerRequested"`
	IdentityMismatch  bool            `json:"identityMismatch"`
	PendingUpgrade    *PendingUpgrade `json:"pendingUpgrade,omitempty"`
	SourceID          string          `json:"sourceId,omitempty"`
	NewOptional       []string        `json:"newOptional"`
	// Stopped lists the required operations the add-on lacks, which keep it
	// from running ("stopped: needs X").
	Stopped            string `json:"stopped,omitempty"`
	BlanketGrantsCount int    `json:"blanketGrants"`
}

// HostBlanketView is the blanket switch as the page shows it.
type HostBlanketView struct {
	Mode            string `json:"mode"`
	IncludeOptional bool   `json:"includeOptional"`
	// SetBy is ui, or deployment when a flag fixes the mode.
	SetBy    string `json:"setBy"`
	Revision uint64 `json:"revision"`
}

// HostFloorAddon is the deployment grant of one add-on.
type HostFloorAddon struct {
	ID       string   `json:"id"`
	Prefixes []string `json:"prefixes"`
}

// HostGrantsFloor is the read-only policy of the file and flags.
type HostGrantsFloor struct {
	Source string           `json:"source"`
	Addons []HostFloorAddon `json:"addons"`
}

// HostGrantsDenyView holds the deny rules by where they come from.
type HostGrantsDenyView struct {
	File map[string][]string `json:"file"`
	UI   map[string][]string `json:"ui"`
}

// HostGrantsView is the response of GET /api/addons/host-grants.
type HostGrantsView struct {
	Revision uint64 `json:"revision"`
	Locked   bool   `json:"locked"`
	// LockedReason is LockedByDeployment or LockedNoAuth when Locked.
	LockedReason string             `json:"lockedReason,omitempty"`
	Blanket      HostBlanketView    `json:"blanket"`
	Floor        HostGrantsFloor    `json:"floor"`
	Deny         HostGrantsDenyView `json:"deny"`
	Addons       []HostGrantsAddon  `json:"addons"`
}

// HostBlanketPreview says whether the blanket switch would grant on install.
type HostBlanketPreview struct {
	Applies  bool   `json:"applies"`
	Revision uint64 `json:"revision,omitempty"`
}

// HostOpUnavailable is a declared operation this deployment cannot run, with
// the reason the host gives.
type HostOpUnavailable struct {
	Op     string `json:"op"`
	Reason string `json:"reason"`
}

// HostGrantsPreviewView is the response of the preview.
type HostGrantsPreviewView struct {
	LibrarySources json.RawMessage `json:"librarySources,omitempty" swaggertype:"array,object"`
	AddonID        string          `json:"addonId"`
	Title          string          `json:"title"`
	Digest         string          `json:"digest"`
	Version        string          `json:"version"`
	Installed      bool            `json:"installed"`
	Official       bool            `json:"official"`
	Signer         string          `json:"signer,omitempty"`
	// Added are the operations this version asks for that the installed
	// version did not. Empty on an install.
	Added     []string      `json:"added"`
	Requested HostRequested `json:"requested"`
	Ops       []HostOpView  `json:"ops"`
	// Unavailable lists the declared operations, required and optional, that
	// this deployment cannot run. They are not in Ops and cannot be approved.
	// An unavailable required operation makes CanInstall false.
	Unavailable  []HostOpUnavailable `json:"unavailable"`
	CanInstall   bool                `json:"canInstall"`
	BlockedReq   []string            `json:"blockedRequired"`
	Revision     uint64              `json:"revision"`
	Nonce        string              `json:"nonce"`
	Locked       bool                `json:"locked"`
	LockedReason string              `json:"lockedReason,omitempty"`
	Blanket      HostBlanketPreview  `json:"blanket"`
	NonceExpiry  string              `json:"nonceExpiresAt"`
	// FromIndex is true when the requested operations come from the library
	// index, with no download. The install then holds the add-on, and asks
	// again, when its verified manifest requests anything not listed here.
	FromIndex bool `json:"fromIndex,omitempty"`
	// CredentialHosts are the hosts an approval of credentials.set or
	// p2p.relays.credential.set covers.
	CredentialHosts []string `json:"credentialHosts,omitempty"`
	// AcknowledgeUnsignedRequired is true when the approval of this unsigned
	// package must carry acknowledgeUnsigned.
	AcknowledgeUnsignedRequired bool `json:"acknowledgeUnsignedRequired,omitempty"`
	// Move is present on the preview of a move.
	Move *addons.MovePreview `json:"move,omitempty"`
}

// HostGrantsAddonResult is the response of an edit.
type HostGrantsAddonResult struct {
	Revision uint64           `json:"revision"`
	Addon    *HostGrantsAddon `json:"addon,omitempty"`
}

// HostBlanketChange is one add-on a blanket change granted operations to.
type HostBlanketChange struct {
	ID  string   `json:"id"`
	Ops []string `json:"ops"`
}

// HostBlanketSkip is one add-on a blanket change could not grant.
type HostBlanketSkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// HostGrantsBlanketResult is the response of the blanket change.
type HostGrantsBlanketResult struct {
	Revision uint64              `json:"revision"`
	Blanket  HostBlanketView     `json:"blanket"`
	Changed  []HostBlanketChange `json:"changed"`
	Skipped  []HostBlanketSkip   `json:"skipped"`
	Revoked  []string            `json:"revoked"`
}

// HostDenyAffect says what a deny rule set takes from one add-on.
type HostDenyAffect struct {
	ID       string   `json:"id"`
	Loses    []string `json:"loses"`
	WillStop bool     `json:"willStop"`
}

// HostGrantsDenyResult is the response of the deny change and its dry run.
type HostGrantsDenyResult struct {
	Revision uint64              `json:"revision"`
	Deny     map[string][]string `json:"deny"`
	Affects  []HostDenyAffect    `json:"affects"`
	DryRun   bool                `json:"dryRun,omitempty"`
}

// HostGrantsRevision is the response of a revoke.
type HostGrantsRevision struct {
	Revision uint64 `json:"revision"`
	Changed  bool   `json:"changed"`
}

// hostGrantsLocalReply runs a call on the owner and writes the reply envelope.
func (g *Gateway) hostGrantsLocalReply(ctx context.Context, w http.ResponseWriter, a contract.Actor, call HostGrantsCall) {
	raw, e := g.hostGrantsLocal(ctx, a, call)
	writeReply(w, e, hostGrantsReply{Data: raw}, decided(func(he *HostGrantsError) any { return hostGrantsReply{Error: he} }))
}

// HostGrants forwards one host access call to the owner and returns the data
// of its reply. A refusal the owner decided is a *HostGrantsError. An owner
// without the calls is reported as unavailable with its reason, never as an
// unknown outcome.
func (c *Carrier) HostGrants(ctx context.Context, a contract.Actor, call HostGrantsCall) (json.RawMessage, error) {
	if !call.valid() {
		return nil, ErrForbidden
	}
	oc := ownerCall{need: CallHostGrants, reason: ReasonHostGrantsUnsupported, id: call.OperationID, action: call.wireAction(), limit: 2 << 20}
	return forward[json.RawMessage, hostGrantsReply](ctx, c, a, oc, wireRequest{HostGrants: &call})
}

// Reasons the UI grants are locked.
const (
	// LockedByDeployment: the policy file and flags are the only source.
	LockedByDeployment = "deployment"
	// LockedNoAuth: sign-in is off, so anyone who can reach the server could
	// change the grants.
	LockedNoAuth = "no_auth"
	// LockedNoAuthText is the sentence shown with the refusal.
	LockedNoAuthText = "Sign-in is off, so anyone who can reach this server could change these; they are set by the administrator in the policy file"
)
