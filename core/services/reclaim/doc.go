// Package reclaim decides which stored items LocalAI deletes when a storage
// category grows past a limit.
//
// LocalAI only adds to disk: models are installed, generated files are
// written, and distributed workers stage temporary files. A category is a
// group of such items with one policy and one set of limits. This package
// holds the pure part: given the items of one category and the limits, it
// computes an ordered plan of deletions. It never reads the disk and never
// deletes anything. The caller (the enforcer) collects the items, runs
// BuildPlan, and deletes.
//
// Only the "lru" policy exists: the item that was used longest ago goes
// first. The policy is a setting so that other policies can be added later.
package reclaim
