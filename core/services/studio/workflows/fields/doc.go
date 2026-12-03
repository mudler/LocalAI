// Package fields holds the typed data of automations: the field types that a
// start or a step declares, the lookup of a dot path in received data, and
// the conditions of "Only when…" and of Paths.
//
// Every start delivers one JSON object (Object turns any webhook body into
// one). Conditions read it by dot path with Lookup, and compare the value as
// the declared type of its field says, or, for a path that no declaration
// names, as the JSON kind of the value says.
//
// The package imports the standard library only, so the triggers package and
// the node kinds can both use it.
package fields
