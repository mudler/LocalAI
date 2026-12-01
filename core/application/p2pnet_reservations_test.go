package application

import (
	"testing"
	"time"

	"github.com/mudler/LocalAI/core/services/p2pnet"
	"github.com/mudler/LocalAI/core/services/p2ppair"
)

func TestRestoreHintOnlyReservation(t *testing.T) {
	now := time.Now()
	id, err := p2pnet.DecodePeerID(publicRelayID)
	if err != nil {
		t.Fatal(err)
	}
	candidates := []p2pnet.AddrInfo{{ID: id}}
	inv := p2ppair.Invite{ID: "invite", ExpiresAt: now.Add(time.Hour), HintPeerIDs: []string{id.String()}}
	check := func(want int, active bool) {
		t.Helper()
		got := inviteReservationPeers(candidates, []p2ppair.Invite{inv}, map[string]bool{inv.ID: active}, now)
		if len(got) != want {
			t.Fatalf("restored %v, want %d", got, want)
		}
	}
	check(1, false)
	inv.UsedAt = &now
	check(1, true)
	check(0, false)
	inv.UsedAt = nil
	inv.HintPeerIDs = nil
	inv.RelayIDs = []string{id.String()}
	check(0, false) // Pre-migration carrier metadata is not evidence of hint consent.
}
