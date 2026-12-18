// Package p2pgroups keeps sharing groups: named sets of paired peers (and of
// local accounts) to which resources are shared. A group is defined on the hub
// instance; every member instance sees the resources that are assigned to the
// groups it belongs to.
//
// A sharing group is not a federation group. A federation group (package
// remotes) is one model name served by several instances; a sharing group says
// who may see which resources. A federation group, like a remote, is a
// resource that can be assigned to sharing groups, and a remote over P2P can
// be a member through its peer ID.
//
// What can be shared is open: each kind of resource registers a Resolver
// (RegisterKind). Remotes and federation groups are wired by the application;
// folder and agent shares plug in the same way and need no change here.
package p2pgroups
