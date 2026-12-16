// SPDX-License-Identifier: MIT
package hostops

import (
	"context"

	"github.com/mudler/LocalAI/pkg/addons/contract"
)

// maxBindingField bounds each field of a binding, as the forwarded request
// bounds the actor's.
const maxBindingField = 256

// Binding names the chat an add-on call was made for. The host keeps it next
// to the envelope of the live request (InFlight) and, between frontends, in the
// signed forwarded request. It is never part of the envelope the add-on
// receives: installed add-ons decode the envelope with unknown fields refused.
// The workspace operations of a bound call act with the chat's access, so a
// chat whose agent has a folder reaches only that folder through an add-on.
type Binding struct {
	// Principal is the owner of the chat's files, as the chats service names
	// the user. It must be the user the add-on actor maps to.
	Principal string `json:"principal"`
	ChatID    string `json:"chatId"`
}

// Valid reports whether both fields are set and bounded.
func (b Binding) Valid() bool {
	return b.Principal != "" && b.ChatID != "" && len(b.Principal) <= maxBindingField && len(b.ChatID) <= maxBindingField
}

type bindingKey struct{}

// WithBinding returns a context that carries the chat binding of a call. Only
// host code sets it: the chat turn that runs an add-on tool, and the owner when
// it serves a forwarded request whose signature covers the binding.
func WithBinding(ctx context.Context, b Binding) context.Context {
	return context.WithValue(ctx, bindingKey{}, b)
}

type pageCallKey struct{}

// WithPageCall marks a context as that of a request a person made on an add-on
// page, from their own browser. Only the HTTP layer sets it. A System operation
// runs for a person only under it, so every other way to call an add-on, a
// model's tool call above all, is refused without having to mark itself.
func WithPageCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, pageCallKey{}, true)
}

// PageCallOf reports whether the context carries the mark.
func PageCallOf(ctx context.Context) bool {
	v, _ := ctx.Value(pageCallKey{}).(bool)
	return v
}

// BindingOf returns the chat binding a context carries. An incomplete binding
// is no binding.
func BindingOf(ctx context.Context) (Binding, bool) {
	b, ok := ctx.Value(bindingKey{}).(Binding)
	if !ok || !b.Valid() {
		return Binding{}, false
	}
	return b, true
}

type deliveryActorKey struct{}

// WithDeliveryActor returns a context that carries the actor of the call that
// emitted an event, for the delivery of that event to a subscriber
// (InFlight.BeginDelivery). Only host code sets it.
func WithDeliveryActor(ctx context.Context, a contract.Actor) context.Context {
	return context.WithValue(ctx, deliveryActorKey{}, a)
}

// DeliveryActorOf returns the actor that WithDeliveryActor put in ctx.
func DeliveryActorOf(ctx context.Context) (contract.Actor, bool) {
	a, ok := ctx.Value(deliveryActorKey{}).(contract.Actor)
	return a, ok && a.UserID != "" && a.CredentialID != ""
}

type chatFilesKey struct{}

// WithChatFiles marks the apply of a write tool that declares chatFiles
// (contract.ToolDefinition.ChatFiles), for the chat the context is bound to.
// Only the proposal broker sets it, on the owner, from the record of a
// proposal that a chat made: the mark lets that one apply request call the
// operations registered with ChatFiles. It does nothing without a binding.
func WithChatFiles(ctx context.Context) context.Context {
	return context.WithValue(ctx, chatFilesKey{}, true)
}

// ChatFilesOf reports whether the context carries the mark of WithChatFiles
// and a valid binding.
func ChatFilesOf(ctx context.Context) bool {
	marked, _ := ctx.Value(chatFilesKey{}).(bool)
	_, bound := BindingOf(ctx)
	return marked && bound
}
