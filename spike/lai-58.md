# LAI-58 spike: fuse single and distributed mode into a worker-based UX

Status: spike / draft, not for merge.

## Today

- Distributed mode is one flag, `Distributed.Enabled` (`--distributed` / `LOCALAI_DISTRIBUTED`). It requires auth and a PostgreSQL auth DB (`initDistributed`).
- When on, `startup.go` installs `SmartRouter` as the ModelLoader router. `grpcModel()` always routes to workers, `loadModel()` skips the cache, and there is no local fallback (`ErrNoAvailableNodes`).
- About 30 places branch on the flag.
- Workers register via `POST /api/node/register` into a DB-backed registry (join tokens, heartbeats, health monitor; NATS/WS/P2P).
- UI settings live in `RuntimeSettings` via `/api/settings`. Fields need a scope in `setting_scopes.go`. The page is `react-ui` `Settings.jsx`.

## Design

Drop the user-visible mode. Add a setting `local_inference`:

- `auto` (default): workers first, local only if no worker is eligible. With no workers this equals today's single mode.
- `disabled`: pure distributed. Return 503 if the request cannot be served.
- `preferred`: local first, workers take overflow.

Other decisions:

- The registry is the source of truth for remote capacity. The local host is a separate placement pool, not a fake worker row.
- `--distributed` is deprecated and equals `local_inference=disabled`. Existing distributed instances are pinned to `disabled` on upgrade.
- Prototype `NewFusedRouter` reads the mode per call, so the UI toggle needs no restart. Only "no eligible worker" falls back locally. Worker load failures surface to the caller and are not retried locally.

## UI

- "Inference placement" radio group in Settings, showing the healthy-worker count.
- Workers pages always shown, with an empty state.
- Read-only "This machine" row.

## Plumbing

`RuntimeSettings` field, scope entry, flag/env, and an `explicit_settings.go` entry.

## Risks

- Open registration when auth is off. Mitigation: join token on first use.
- Upgrade pin for existing distributed instances.
- PostgreSQL advisory-lock coupling. A no-DB node needs a lock abstraction and an in-process bus.
- The ~30 gates each need a per-case decision.

## Open questions

- Cluster-wide or per-frontend setting?
- Should the local host be a registry node?
- Is PostgreSQL still required?

## Effort

About 8-11 weeks total.

- Stages A+B: about 4-5 weeks.
- Stage C (no-DB registry and bus): 3-5 weeks, the biggest unknown.
