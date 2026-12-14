// Package collectors holds the reclaim.Collector implementations for files
// on disk: the generated outputs of the frontend and the temporary files a
// distributed worker stages.
//
// Both collectors list regular files only. They never follow a symlink and
// they refuse to delete a path outside the directories they were built with.
// A file that was modified within a short grace period is protected, so a
// response that is still being written or served is never removed.
package collectors
