# Multiple bars on one output — implementation plan

Issue #312 · audit GAP-22 · beads sysc-1323.
Companion to `2026-12-04-multi-bar-per-output-design.md` (decisions D1–D10,
open questions OQ1–OQ5). Execution gate: owner approval of the design and
answers to OQ1–OQ5. Until then this plan is not executed and no Go code
changes. Tracking lives in bd (sysc-1323 and children); this document
states the task order and gates, not status.

Every task is test-first: write the smallest failing check, watch it fail,
implement, watch it pass. Pure layout/protocol logic gets table tests;
shell behavior runs headless against the existing fakes — never a fake
result. Per-package gates after each task:

```
gofmt -w . && test -z "$(gofmt -l .)"
GOMAXPROCS=2 go vet -p 1 ./...
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./<package>
git diff --exit-code -- go.mod go.sum
```

`internal/shell` runs with `-timeout 20m`. Race tests are serial per
package, never an aggregate `./...` run. `go.mod`/`go.sum` stay unchanged;
no new dependency is expected at any rung.

## Task A — config: instance wire shape, identity, validation (D1, D2, D7)

Failing checks first, in `internal/config` (new `bars_test.go` plus
additions to `load_test.go`):

- Table: parse `outputs[i].bars[j]` partial instances; unset fields
  inherit the resolved primary (global `bar` → output `bar` → instance);
  stated fields win; presence map records exactly the stated keys.
- Table: id validation — missing, empty, uppercase, underscore, leading
  dash, over 32 chars, duplicate within one output, reserved `primary`;
  each error carries path `outputs[i].bars[j].id`. Same id on two outputs
  parses.
- Count bound per output (design proposal: 4 including primary) with the
  output path in the error.
- Every `applyBar` field rule fires per instance at
  `outputs[i].bars[j].<field>` (edge enum incl. left/right, style, shape,
  opacity ranges, font, items); `tray` item on an extra instance rejected.
- `enabled: false` instance parses and resolves.
- Strict decode: unknown field inside an instance fails the candidate.
- No `bars` key / empty array: parse result deep-equals today's for the
  same document (back-compat guard).

Implementation: `wireOutput.Bars []wireBarInstance` (id + embedded
wireBar fields) in `load.go`; instance resolution through `applyBar` +
`outputFields`; `OutputOverride.Bars []BarInstance` (id, resolved Bar,
Set) in `config.go`; validation in the existing outputs loop.

Gate: `./internal/config` race package run. Commit boundary: A alone
(`feat(config): per-output bar instances`).

## Task B — config: sizing, clone, rebase, write round-trip (D1, D8)

Failing checks first:

- `BarFor` auto-density applies per instance; explicit
  height/padding/spacing on an instance suppresses it for that instance
  only (`OutputBarOverridden` extended to instance keys).
- `Clone` deep-copies instances; mutating a clone never touches the
  original.
- `RebaseDerivedBar` rebases only theme-following fields per instance.
- Write round-trip: stated-fields emission per instance (presence map),
  legacy-literal diff fallback against the output's resolved primary,
  array order preserved; a config without `bars` writes byte-identically
  to today.
- Settings seam guard: `SetOutputBar`/`ResetOutputBar` on the primary
  leave instances untouched; instance ids never renumbered.

Implementation: `output_override.go`, `write.go`, `config.go`.

Gate: `./internal/config`. Commit boundary: B alone
(`feat(config): bar instance sizing and write round-trip`).

## Task C — platform: bar units, stack composition, routing (D3, D4, D5, D9)

Failing checks first, in `internal/platform/wayland`:

- Table (pure function, next to `barAnchor`/`barSize` in `edge.go`):
  stack composition — primary margin 0 + own zone (single-bar
  bit-identical guard); k-th same-edge instance margin = Σ preceding
  `SurfaceExtent`, zone = margin + own `ExclusiveZone`; disabled
  instances skipped; opposite edges independent; `Reserve` 0 and stated
  values honored per instance; all four edges.
- `units()` includes extra bar units; render-loop selection iterates them
  (headless dispatch fake, existing `dispatch_test.go` patterns).
- `Invalidation{Global, SurfaceID: "bar/<id>"}` routes to that unit only;
  empty SurfaceID still routes to the primary; global 0 broadcasts to
  primaries (extend `invalidate_test.go`).
- Per-unit close recovery: one unit's `closed` event recreates only that
  unit within the existing budget; siblings untouched
  (`closebudget_test.go` patterns).
- `applyGeometryRequests` per unit: bounds checks apart for size/zone,
  margin set on the cross axis only; `retier` and the prepared reload
  path carry every instance (`PreparedConfig` Commit/Rollback).

Implementation: `host.go` (extra bar unit map), `client.go`
(createBar/applyGeometryRequests/onLayerClosed/retier/invalidate/
reload generalization), `edge.go` (composition function).

Gate: `./internal/platform/wayland`. Commit boundary: C alone
(`feat(wayland): multiple bar units per output host`).

## Task D — shell: per-instance storage, leases, reload, hotplug (D2, D6)

Failing checks first, headless in `internal/shell` (existing registry
fakes; `-timeout 20m`):

- Two bars on one output: distinct models, distinct leases scoped
  `(global, id)`; `r.bars[global]` still the primary; `barAt` resolves
  extras; `barListLocked`/shutdown enumerate all.
- Reload by id: surviving id reconfigured in place (same model identity
  where the prepared path allows), removed id torn down with lease
  release, added id created; reordered array restacks without identity
  change; prepared-path Rollback releases instance leases.
- Hotplug: output lost → all its units' models and leases removed,
  panels closed per existing rules; new global for the same connector →
  bars rebuilt from config with the same ids.
- Disabled primary + enabled extra: extra keeps its surface; output-level
  consumers fall back to the primary's resolved policy.
- `publishSurface` after unlock for extra-bar invalidations; locking
  discipline assertions where the existing tests already probe them.
- lock-keys claim transfer and counting across instances.

Implementation: `registry.go` (extra-bar structure, buildBar/adoptBar per
instance, leases widening, reload loop, bindHost wrappers per instance).

Gate: `./internal/shell`. Commit boundary: D alone
(`feat(shell): per-instance bar storage and lifecycle`).

## Task E — shell: placement consumers (D4, D6)

Failing checks first, headless:

- Trigger-driven panel attaches to its originating bar (panel host bar
  id; placement via `barAt`); IPC/shortcut panel attaches to the primary;
  `exclusiveBarZone` reads the originating bar.
- Toast/OSD avoidance uses the summed enabled zones on the placement
  edge (new helper), not just the primary's.
- Tray binds to the primary only; plugin triggers carry the originating
  bar's zone; `plugins.syncBars` enumerates instances.
- Panel reposition on instance geometry change and on restack (reload
  path), mirroring the existing `geometryOutputs` handling per instance.

Implementation: `panelhost.go`, `panel.go`, `toasthost.go`, `osd.go`,
`pluginhost.go`, tray/plugin binding in `registry.go`.

Gate: `./internal/shell`. Commit boundary: E alone
(`feat(shell): panel, toast and OSD placement across bars`).

## Task F — end-to-end headless scenario (acceptance 1–3)

One focused runnable check tying the layers together against the fakes:
config with primary + two extras on one connector → startup surfaces and
zones composed → reload reorder/remove/add → hotplug rebuild → distinct
identities and lease accounting at every step. This is the regression
guard for the issue's acceptance criteria; it asserts observable state,
never a canned result.

Gate: `./internal/shell` (and re-run A–E package gates). Commit boundary:
F alone (`test(shell): multi-bar reload and hotplug scenario`).

## Task G — live Niri gate (deferred; owner unlock required)

Not runnable until implementation is approved, built and deployed via
`scripts/deploy` from a clean worktree of the feature branch, and the
owner has unlocked the session. Steps and assertions are the design's
"Live verification gate" section: two-output `niri msg -j layers`
inspection, focused-window geometry under combined zones (settles OQ1's
max-vs-sum fallback), reload restack/identity, hotplug rebuild,
perpendicular-corner measurement. Record every measurement and any
unresolved hardware behavior in the milestone handoff; if Niri sums
zones, apply the D3 fallback (own-zone-only request) as its own
test-first change and re-run the gate.

## Cross-cutting rules

- Wayland types stay in `internal/platform/wayland`; Niri wire types in
  `internal/platform/niri`; no `dankgo` import from shell code.
- One Wayland dispatch goroutine; everything else submits commands and
  receives immutable state through channels.
- No new UI primitive; no general toolkit; one repository.
- bd is the tracker: claim sysc-1323 children with
  `bd update <id> --status in_progress`, close with reasons, record
  discovered work with `--deps discovered-from:<id>`. No status in
  document headers.
- Deploy only with `scripts/deploy`; after live testing, restore
  `origin/main` on the machine from a clean worktree.
