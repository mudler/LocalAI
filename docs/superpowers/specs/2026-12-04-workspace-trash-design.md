# Browse Files independently and make Trash counts cheap

Status: proposed for review. Scope: the workspace Files page, its API, and workspace stores. No change to retention or automatic deletion.

## Why two fixes are necessary

On Argus, `GET /api/chats/files` returned in 3.6–9.2 ms during active chat completions. Three Trash requests took 29–60 seconds. `useWorkspace.refresh` waited for both before rendering the folder. PostgreSQL canceled a recursive tree query and two revision-row updates in the same interval. These observations do not identify which request held the lock.

The tab badge uses the number of entries returned. Today `files.Service.Trash` reconstructs entries from up to 1,000 revisions and sizes them with a dry-run purge. The HTTP handler then requests a second dry run for whole-home totals. The SQL store locks the writer revision row and walks deleted trees even in dry-run mode. Loading Trash later would hide this work from Files, not eliminate it.

## Contract

| User action | Data required | Work excluded |
|---|---|---|
| Open, navigate, or refresh Files | Directory entries; render as soon as the list returns | No dependency on a badge, Trash list, or preview |
| Show the Trash badge | Independent exact count of visible deletion entries | No history replay, subtree walk, content reads, per-entry queries, or purge |
| Open Trash | One page of visible deletion entries, newest first | No whole-home totals or size calculations |
| Confirm permanent deletion | Exact files, folders, and logical bytes for the selected revision or whole home | No writer lock or mutation to calculate the preview |
| Execute purge | Revalidate current scope and permissions, then perform the existing serialized mutation | Never use a preview to authorize deletion |

A badge unit is one deletion revision with at least one remaining Trash path visible to this principal, not one descendant file. A folder containing 10,000 files adds one entry. A single revision that deletes several paths also adds one. Count across all pages; neither the page limit nor 1,000 subsequent edits can make an entry disappear. A zero-byte file is still an entry.

## UI and HTTP

- Give folder, badge, Trash list, and preview independent request state. An unknown count has no badge; it is not zero. A count failure never replaces a directory or an already-visible Trash page with an error.
- Fetch the badge once per workspace session and revalidate after relevant changes. Coalesce change-feed bursts; do not refetch on every folder navigation or token streamed by a chat. Drop late replies after navigation, a newer request, or a principal change.
- Add lightweight reads under `/api/chats/files/trash`: `GET /count` returns `{count}`; `GET /entries` returns `{entries, next_cursor}`; `GET /preview` returns `{files, folders, bytes}` for the whole home or a specified deletion revision. Authenticate and authorize each route as workspace Files. Use a descending revision cursor for entries. Return an empty page at the end.
- Switch the UI to the new reads. Keep the existing `GET /api/chats/files/trash` response compatible for older clients, including its totals, using the new listing and read-only sizing paths. Keep restore and actual DELETE contracts unchanged.
- A preview failure offers retry without enabling confirmation. Restore and permanent deletion invalidate affected entries and the badge. No new automatic purge, expiry schedule, or cleanup on read.

## Store design and rollout

Maintain an indexed record of outstanding deletion entries, scoped to the workspace home and keyed by deletion revision. Track member paths or node identifiers so a partial purge removes only affected members. Update membership in the same transaction as delete, undo/restore, and purge, including non-UI writers. Preserve visibility and permission rules at read time; never expose another user's count. JSON and SQL stores must return equivalent results. SQL count and page queries use the scoped index; their cost must not grow with unrelated revisions or descendants.

Backfill existing stores from authoritative deletions and undo/purge state, not the current 1,000-revision view. Use a resumable checkpoint and idempotent writes. Coordinate concurrent mutations with a revision watermark and catch-up before advertising the index as ready. Until ready, omit the badge and report the lightweight reads as temporarily unavailable; do not report an empty Trash or run the old scan during Files navigation. Preserve the legacy read during migration. Test restart, retry, and mixed-version writers before enabling indexed reads; if an older writer cannot maintain the index, gate activation until all writers support it. The index is derived data: disabling it must not alter files or lose recovery history.

Calculate preview totals in a consistent read snapshot. Aggregate metadata in the store rather than loading file bodies or issuing a query per descendant. Preserve scope checks, nested-root deduplication, and the existing definition of purgeable items. The preview may change before confirmation. Actual purge still takes the revision lock and checks current state. Do not add a per-home counter unless measurements show the indexed count misses the budget.

## Acceptance and verification

1. Browser: stall or fail count, list, and preview independently. Files renders and navigates; it never requests Trash entries or totals. Opening Trash requests one page; only confirmation requests a preview. Cover rapid tab switches and a response from a previous principal.
2. Store contract: run fixtures against JSON, SQLite, and PostgreSQL. Cover nested folders, multiple deletes in one revision, restore, purge, repeat purge, zero bytes, pagination, inaccessible paths, and two principals. Count equals the number of distinct visible entries across all pages. Compare preview totals with a real purge on a disposable copy.
3. PostgreSQL concurrency: hold the revision writer lock in session A. In session B, count, list, and preview finish **before** A releases it and see only committed data. A real purge still waits. Use synchronization barriers rather than sleeps.
4. Scale: seed at least 100,000 unrelated revisions, 1,000 outstanding deletions, and a deleted folder with 10,000 descendants. Report before/after warm p50 and p95 over 100 count and first-page requests on the same host, both idle and with an active workspace writer. Target p95 below 100 ms for count and first page on the documented reference fixture. Record query plans and query counts; no history scan, recursive query, revision-row update, or per-entry database round trip on either path. Preview timing is reported separately.
5. Migration: seed deletions older than the old history window. Interrupt backfill, restore one entry, delete another, and resume. Verify count and pagination against a clean rebuild, with no duplicates, omissions, or cross-home leakage.
6. After an approved rollout, check Files timings and the requests issued by the browser during normal chat activity on Argus. Deployment and destructive production tests are not part of this spec.
