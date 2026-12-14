// SPDX-License-Identifier: MIT

// Package sharedbase lets sandboxes whose views hold the same files share one
// materialized tree, the base, instead of each copying every file.
//
// A base is built with the store's Materialize and filed under the key that
// the host computed for the view (see sandbox.ViewKeyer). It is never written
// again. What a sandbox has that the base has not is its own: under gVisor a
// delta layer with whiteouts above the base (BuildDelta), on macOS a clone of
// the base that is brought up to date in place.
//
// A base lives as long as something references it. A reference is a file in
// the base that names a folder of its holder, a sandbox: a reference whose
// folder is gone counts for nothing, so a destroyed sandbox, a sweep after a
// crash and a restart of the add-on need no bookkeeping of their own.
package sharedbase
