package upgraderun

import (
	"context"
	"encoding/json"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// runActor is the actor of a run as it is stored in the run (Run.Actor).
type runActor struct {
	User       string `json:"user"`
	Credential string `json:"credential,omitempty"`
	Mode       string `json:"mode,omitempty"`
	// Human is set when the request came from the administrator's own
	// browser session with the confirmation header.
	Human bool `json:"human,omitempty"`
}

// EncodeRunActor writes the actor of a run. The credential is the reference
// the add-on owner checks (a session or key id, never a secret).
func EncodeRunActor(a contract.Actor, human bool) string {
	b, _ := json.Marshal(runActor{User: a.UserID, Credential: a.CredentialID, Mode: a.Mode, Human: human})
	return string(b)
}

// DecodeRunActor reads an actor written by EncodeRunActor. ok is false for an
// actor that carries no add-on identity (a plain user id).
func DecodeRunActor(s string) (a contract.Actor, human bool, ok bool) {
	var r runActor
	if s == "" || s[0] != '{' || json.Unmarshal([]byte(s), &r) != nil || r.User == "" || r.Mode == "" {
		return contract.Actor{}, false, false
	}
	return contract.Actor{UserID: r.User, CredentialID: r.Credential, Mode: r.Mode}, r.Human, true
}

type actorKey struct{}

// WithActor returns ctx carrying the actor of a run. The service puts it in
// the context of every check it makes (a preview, a start, a retry, the
// check before an item starts and the check after it ended), so a check that
// reaches the owner of the items acts for the person who asked, never as a
// system identity.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor WithActor stored, or "".
func ActorFrom(ctx context.Context) string {
	a, _ := ctx.Value(actorKey{}).(string)
	return a
}

type sourceKey struct{}

// WithSource returns ctx carrying the source of a run. The runner puts it in
// the context of every start, so a starter that handles automatic runs on
// their own path can refuse a manual one.
func WithSource(ctx context.Context, src Source) context.Context {
	return context.WithValue(ctx, sourceKey{}, src)
}

// SourceFrom returns the source WithSource stored, or "".
func SourceFrom(ctx context.Context) Source {
	src, _ := ctx.Value(sourceKey{}).(Source)
	return src
}
