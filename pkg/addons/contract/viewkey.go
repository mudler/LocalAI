// SPDX-License-Identifier: MIT
package contract

// ViewKeyFeatureLevel is the feature level of the key argument of
// workspace.materialize. With it the host names the content that the access of
// a call resolves to, and an add-on may give one materialized tree to several
// holders with the same name. It adds no manifest field and no operation. An
// add-on that works without it asks and takes the refusal of an older host,
// which does not know the argument, as "build a tree of your own".
const ViewKeyFeatureLevel uint64 = 35
