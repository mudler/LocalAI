// Package p2psharing is the sharing center: one model of what an instance
// shares with its paired peers, and what its peers share with it.
//
// A Share is an entity (id, kind, resource, audience, access, state). Each
// kind of resource (folder, collection, agent, worker) is a ShareKind that
// validates the resource, says whether it can still be offered, describes it
// for the catalog and serves the peer that opens it. The Center keeps the
// shares in one store, decides every operation with one Authorize, serves the
// one stream /localai/share/1 (catalog, open, cancel) and ends the streams of
// a share, a peer or an audience that lost its right through the revocation
// bus.
//
// Pairing is the root of trust: a peer that is not paired is refused before
// the audience is read. The audience (all paired peers, listed peers, sharing
// groups, or the devices of local people) narrows who of the paired peers may
// see a share. No API key crosses the wire: the identity of a call is the
// peer ID the connection authenticated.
package p2psharing
