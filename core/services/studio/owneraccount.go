package studio

import (
	"slices"
	"time"

	"github.com/mudler/LocalAI/core/services/studio/connectors"
)

// ownerAccount says whether a sender is the owner of the connection. The "This
// is me" mark says so. A connection where no account ever got the mark, an
// expired pairing included, has one other sign: the private chat that the
// owner named to receive the notices of the connection, unless another paired
// account writes from that chat.
func ownerAccount(b connectors.Binding, sender, chat string, direct bool, now time.Time) bool {
	if b.IsMe(sender, now) {
		return true
	}
	if !direct || chat == "" || chat != b.NotifyChat {
		return false
	}
	return !slices.ContainsFunc(b.Paired, func(p connectors.PairedSender) bool {
		return p.Me || p.SenderID != sender && p.Chat == chat
	})
}
