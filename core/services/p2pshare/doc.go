// Package p2pshare shares folders between paired LocalAI instances, read-only.
//
// The owner publishes shares: a folder under its data path with a name and
// the access it gives (v1: read). A paired peer lists the shares offered to it,
// lists a folder and pulls a file, in chunks, over the stream
// /localai/fileshare/1 of the P2P host. The host's gate lets only paired
// peers open that stream; the Manager decides, for every request, whether a
// share still exists and is offered to the peer, so deleting a share ends the
// access at once and closes the streams that are using it.
//
// The package does not depend on libp2p: the server takes a net.Conn and the
// peer ID that the connection authenticated, and the client takes a function
// that dials a peer. The application connects both to the P2P host.
//
// Extension points: Share.Groups and Options.Audience are where sharing
// groups plug in later; v1 offers a share to the peers in Share.Peers, or to
// every paired peer when that list is empty.
package p2pshare
