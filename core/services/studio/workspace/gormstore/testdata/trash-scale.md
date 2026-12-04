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
| Indexed count | 0.62 / 0.88 | 0.46 / 1.20 |
| Indexed first 50 entries | 1.08 / 1.72 | 1.27 / 5.50 |
| Legacy first 50 entries, including sizes | 4,378 / 14,295 | 5,845 / 7,361 |
| Read-only whole-home preview | 76.52 / 115.42 | 78.85 / 109.44 |

The extended run took 1,241 seconds on one disposable PG16 fixture. It used
one warm-up followed by 100 sequential calls per operation and condition;
p50 and p95 are sorted samples 50 and 95. Idle means no fixture writer,
not exclusive host use. The legacy call was the pre-index
`files.Service.Trash(ctx,"alice",50)` from the store lane, including per-entry
sizing but excluding the HTTP handler's additional home total. There was no
independent legacy exact-count endpoint. Preview used the separate preview
lane's read-only `preview(ctx,actor,home,nil,true)` at `a17069c00b`; all calls
returned 10,999 files. These are service/store timings, not browser timings.
The checked-in scale test exercises the indexed operations; to repeat the
extended comparison, time the legacy and preview implementations above in
its `run` callback, outside the indexed operations' 100 ms p95 assertion.

For this two-component home, each indexed call makes five SELECTs (two path
lookups, one inherited grant check, one watermark check, one count/page),
plus transaction start/end. No per-entry round trips. The fixture prints the
actual EXPLAIN ANALYZE BUFFERS plans. Representative plan: count aggregates
an index-only scan of `studio_ws_trash_pkey` (1,000 scope rows); page takes
50 distinct revisions from a backward index-only scan and joins change set
metadata by its primary key. PostgreSQL may scan the small derived membership
table for the member side of that join. Neither path scans journal history,
walks deleted descendants, or updates a row. Preview is a separate path.
