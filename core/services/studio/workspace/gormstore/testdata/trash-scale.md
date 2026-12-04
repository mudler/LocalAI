# Trash store reference run

PostgreSQL 16 over loopback, AMD Ryzen 7 7735U, Linux. Reproduce in a
scratch database with `LOCALAI_TRASH_SCALE=1 LOCALAI_TEST_POSTGRES_URL=... go
test ./core/services/studio/workspace/gormstore -run TestGormstore -v
-ginkgo.focus='Trash reference fixture' -ginkgo.v` (one command).

The fixture backfills from 100,000 unrelated journal revisions, 999 individual
tombstones and a deleted folder with 10,000 children. The caller has a grant
on `/users/alice`, not administrator rights. Warm samples, 100 calls per cell;
active writer continuously overwrites `/writer` through the other store.

| Operation | Idle p50 / p95 (ms) | Active p50 / p95 (ms) |
| --- | ---: | ---: |
| Count | 0.73 / 1.28 | 0.67 / 0.86 |
| First 50 entries | 1.11 / 1.76 | 1.23 / 9.58 |

On the same fixture the pre-index `files.Service.Trash(ctx,"alice",50)` took
4.46 s idle and 6.82 s with the writer (one sample each, **not percentiles**).
This included per-entry sizing, not the HTTP handler's additional home total.
There was no old independent exact-count endpoint.

For this two-component home, each indexed call makes five SELECTs (two path
lookups, one inherited grant check, one watermark check, one count/page),
plus transaction start/end. No per-entry round trips. The fixture prints the
actual EXPLAIN ANALYZE BUFFERS plans. Representative plan: count aggregates
an index-only scan of `studio_ws_trash_pkey` (1,000 scope rows); page takes
50 distinct revisions from a backward index-only scan and joins change set
metadata by its primary key. PostgreSQL may scan the small derived membership
table for the member side of that join. Neither path scans journal history,
walks deleted descendants, or updates a row. Preview is a separate path.
