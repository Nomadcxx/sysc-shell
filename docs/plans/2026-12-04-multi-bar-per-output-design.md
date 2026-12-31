# Multiple bars on one output — design

Issue #312 · audit GAP-22 · beads sysc-1323.
Builds on the owner-approved `2026-08-29-stable-multi-output-bar-design.md`
(one stable layer-shell bar per ready output) and the Bar Displays inheritance
seam (`2026-11-12-bar-displays-and-display-settings-design.md`, sysc-734).

This document defines the layout model the issue asks for: stable bar
identities, independent placement, per-bar exclusive-zone and surface
semantics, and the supported configuration. Implementation is gated on owner
approval of these decisions and the open questions at the end. The companion
plan `2026-12-04-multi-bar-per-output.md` carries the test-first task order.

## Scope

Supported: several persistent bars on one output, each with its own edge,
geometry, style and widget items; each contributing its own exclusive zone;
distinct across configuration reloads and output hotplug.

Not in scope (deferred, with reasons in D10 and the plan): a settings UI for
extra bars, tray icons on extra bars, corner-overlap resolution between
perpendicular bars, more than one compositor, any new UI primitive.

## Rung ladder — what already exists

The platform already runs several layer surfaces per output. Panels, toasts,
the OSD and the media strip are auxiliary surfaces with per-surface identity,
invalidation routing, configure handling, close recovery and frame scheduling:

- `internal/platform/wayland/host.go`: `OutputHost` owns one `bar` surface
  unit plus an `aux` map of surface units; `units()` returns bar + aux.
  `surfaceUnit` carries configure/scale state, buffers, frame callback,
  scheduler and bounded close-recovery (`closeRetryLimit`).
- `internal/platform/wayland/aux_surface.go`: `AuxSpec`/`AuxRequest`/
  `AuxUpdate` open, update and close named surfaces per output, with
  callbacks supplied per surface.
- `internal/platform/wayland/client.go`: `Invalidation{Global, SurfaceID}`
  already routes to one named unit instead of the bar; the render loop
  already iterates `h.units()` and picks the first unit whose scheduler says
  render; `PreparedConfig{Hosts, Commit, Rollback}` is the reload seam that
  builds replacement callbacks before touching live state.
- `internal/config`: `applyBar` (load.go) is the single validation seam;
  `OutputOverride{Connector, Bar, Set}` carries per-connector partial
  overrides with a presence map; `BarFor` resolves auto-density sizing per
  output; `write.go` emits stated fields only.
- `internal/shell/registry.go`: `bars map[uint32]*Bar` keyed by wl_output
  global, per-bar service leases, `publishSurface(global, surfaceID)`,
  prepared reload with per-bar geometry/disabled handling.

What does not exist: a bar list or instance id in config, a second bar unit
per host, margin/zone composition for same-edge bars, and per-instance shell
storage. Everything below reuses the machinery above; no new protocol
binding, no new scheduling mechanism, no new UI primitive.

Rejected alternative (Route A): make extra bars aux surfaces. Aux is
shell-driven and on-demand (open/close by request); bars are config-driven
and persistent, with automatic close recovery, retier on scale/density
change and prepared-reload replacement. Route B — generalize the host's
single bar unit into an ordered set of bar units — keeps those lifecycle
properties for every bar instead of re-implementing them on the aux path.

## D1 — Configuration shape

The existing schema is untouched: top-level `bar` stays the global default,
`outputs[].connector` + `outputs[].bar` stay the per-connector primary
override. A new optional `bars` array inside an output entry declares extra
bar instances:

```json
{
  "bar": {
    "height": 48,
    "gap": 4,
    "items": {
      "left": ["launcher", "workspace"],
      "center": [{"id": "clock"}],
      "right": [{"id": "window-title", "max-width": 200}]
    }
  },
  "outputs": [
    {
      "connector": "DP-3",
      "bar": { "height": 44 },
      "bars": [
        {
          "id": "status",
          "edge": "top",
          "height": 32,
          "gap": 2,
          "style": "solid",
          "items": {
            "right": [{"id": "sysmon", "display": "radial"}, "volume", "tray"]
          }
        },
        {
          "id": "dock",
          "edge": "bottom",
          "shape": "floating",
          "items": { "center": ["workspace"] }
        }
      ]
    }
  ]
}
```

(The `tray` item above is illustrative of the schema only; D6 restricts tray
to the primary bar in v1 and validation rejects it on an extra instance.)

Rules:

- Each instance requires a unique `id` (see D2/D7). All other fields are
  optional and use the existing `wireBar` pointer/omitempty convention.
- Inheritance chain per instance: global `bar` → `outputs[i].bar` (resolved
  primary) → `outputs[i].bars[j]` partial. Unset fields keep the resolved
  primary value, exactly like the primary keeps the global value today.
  `applyBar` and the `outputFields` presence map are reused per instance;
  `BarFor` auto-density sizing applies per instance unless that instance
  explicitly states height/padding/spacing.
- Array order is stacking order (D3). The primary bar is implicitly first
  on its edge; it is never an element of `bars`.
- No `bars` key (or an empty array) means exactly one bar per output, with
  byte-identical parse, write and runtime behavior to today. This is the
  default and the migration path: nothing existing changes.
- An instance is a full `config.Bar` after resolution: every geometry
  derivation (`Body`, `Extent`, `SurfaceExtent`, `ExclusiveZone`,
  `Overhang`, `Attached`, `BodyIn`) applies per instance unchanged,
  including the `Reserve *int` semantics (nil = follow extent, stated 0 =
  windows tile beneath).

## D2 — Stable identity

- Config identity is `(connector, bar id)`. The primary bar's implicit id
  is `primary`; it is reserved and rejected as an explicit instance id.
  Extra ids are lowercase slugs: `[a-z0-9][a-z0-9-]{0,31}`. The same id on
  two outputs is allowed and means two independent bars — identity is
  scoped per connector, mirroring how widget item ids are per-placement.
- Runtime identity is `(wl_output global, bar id)`. The connector selects
  configuration but never identifies a host (foundational design); a
  reconnecting output gets a new global and its bars are rebuilt from the
  connector-keyed config, so `(connector, id)` survives hotplug while the
  global changes.
- Surface identity: the primary keeps unit id `bar` and the empty
  `SurfaceID` invalidation route, unchanged. Extra instances get unit id
  `bar/<id>`, addressed through the existing
  `Invalidation{Global, SurfaceID}` field. The `bar/` prefix cannot collide
  with aux ids (`panel:…`, toast, OSD, media strip).
- Reload matches instances by id, never by array index: an id present
  before and after is the same bar (reconfigure in place); a removed id is
  torn down with its leases; a new id is created. Reordering the array
  restacks (D3) without changing identity.
- Settings writes (`SetOutputBar`, `ResetOutputBar`) address the primary
  per-connector bar only in v1 (D10); they never renumber or rewrite
  instance ids.

## D3 — Placement and same-edge stacking

Layer-shell facts, from the vendored protocol
(`protocols/wlr-layer-shell-unstable-v1.xml`, authoritative):

- `set_margin`: distance from the anchor point, surface-local; margins on
  unanchored edges have no effect; **the exclusive zone includes the
  margin** — the zone is measured from the output edge, not the surface.
- `set_exclusive_zone`: a positive zone is meaningful for one-edge or
  one-edge-plus-both-perpendicular anchors (the existing `barAnchor`
  shapes); zone 0 asks to be moved to avoid occluding positive-zone
  surfaces; how a compositor combines several zones on one edge is
  implementation-dependent.
- Today `applyGeometryRequests` sets `SetMargin(0,0,0,0)` for the single
  bar: the gap lives inside the surface so the screen edge stays clickable.

Composition rule (pure function of the resolved instance list, table-tested
without a compositor, like `barAnchor`/`barSize` in `edge.go`):

For each edge, take the enabled instances anchored to that edge in config
order (primary first, then `bars` array order). For instance k:

- cross-axis margin `M_k = Σ SurfaceExtent_j` over preceding enabled
  same-edge instances j (surface extent, including attached overhang, so
  painted surfaces never overlap);
- exclusive-zone request `Z_k = M_k + ExclusiveZone_k` (cumulative from the
  output edge, per "the exclusive zone includes the margin");
- anchors and size stay exactly what `barAnchor`/`barSize` produce today;
  only the cross-axis margin and the zone value change. The primary
  (k = 0) keeps margin 0 and its current zone — single-bar behavior is
  bit-identical.

Opposite edges (top + bottom) are independent stacks. A disabled instance
(`enabled: false`) contributes no surface, no margin and no zone; the stack
closes up as if it were absent.

**Unverified compositor behavior (live gate, not a claim):** whether Niri
combines same-edge positive zones by max or by sum, and whether it places
same-edge top-layer surfaces by their margins, is not established by the
protocol text. Under a max-per-edge rule the cumulative `Z_k` yields the
correct total reservation (the last bar's zone covers the whole stack).
If the live gate shows Niri sums zones, the fallback is a one-line policy
change: request `Z_k = ExclusiveZone_k` (own zone only) and keep the
margins. The design does not pick between these from memory; the plan's
live gate measures `niri msg -j layers` plus focused-window geometry on the
two real outputs and records which rule Niri applies. OQ1 asks the owner to
accept this measure-then-fix fallback.

Perpendicular edges (e.g. a full-width top bar and a full-height left bar):
v1 keeps the existing full-span anchors, so the corner region is claimed by
both surfaces and they overlap there. This is a documented v1 limitation;
insetting perpendicular spans by the other edge's stack extent is a
follow-up (OQ3). No new anchor shape is introduced.

## D4 — Exclusive-zone contribution per bar

- Every bar surface requests its own zone; there is no shared
  output-level zone object. The total reservation on an edge is the
  composition of D3, and each instance's `Reserve` override works exactly
  as it does for the single bar today (nil follows extent, 0 reserves
  nothing so windows tile beneath that bar while its margin still places
  it).
- `exclusiveBarZone(bar)` consumers (toast placement, OSD edge avoidance,
  plugin triggers) currently read one bar's geometry. v1 rule: they read
  the **primary** bar of the output, unchanged, plus a new edge-sum helper
  for consumers that must avoid every bar on an edge (OSD/toast avoidance
  uses the sum of enabled same-edge zones on the edge they place against).
  The precise consumer list is in D6 and the plan; OQ2 covers the panel
  attachment rule that interacts with this.
- Surface size and zone remain bounds-checked apart in
  `applyGeometryRequests` ("wayland: exclusive zone %d is unusable"),
  per instance.

## D5 — Platform route (Route B)

- `OutputHost` grows an ordered map of extra bar units keyed by instance
  id, alongside the existing `bar` unit. `units()` returns primary +
  extras + aux, so the existing render loop, configure dispatch,
  preferred-scale handling and close recovery apply per bar with no new
  mechanism. Each unit owns its buffers, frame callback and scheduler.
- `createBar`/`applyGeometryRequests`/`onLayerClosed`/`retier` generalize
  from `h.bar` to a unit parameter. Close recovery stays per unit with the
  existing bounded retry budget; one bar being closed by the compositor
  does not take down its siblings. The host's ready/idle/closed state
  machine is unchanged; a host is ready when its connector metadata is
  complete, and each enabled instance creates its surface independently.
- The margin/zone composition of D3 is computed platform-side from the
  resolved instance policies (the platform already resolves `BarFor` per
  host in `barPolicy`), as a pure function next to `barAnchor`/`barSize`.
- Invalidation: `owner.invalidate` extends the `SurfaceID` lookup from
  `h.aux` to the extra bar units. Empty `SurfaceID` keeps routing to the
  primary bar; global 0 keeps broadcasting to every primary. A new
  `SurfaceID` of `bar/<id>` routes to that instance only.
- Reload: `PreparedConfig` carries replacement callbacks per instance;
  the owner applies every unit's policy, then `Commit` publishes the
  matching shell models, `Rollback` releases acquired leases — the
  existing seam, widened from one bar per host to the instance list.
  Precommit refusal leaves the current config live (fail-closed), as
  today.
- Wayland types stay inside `internal/platform/wayland`; the shell sees
  only ids, policies and callbacks.

## D6 — Shell route (minimal diff to existing consumers)

- `r.bars[global]` keeps holding the **primary** bar, so every existing
  consumer (panelhost, toasthost, OSD, media strip, depth clocks, settings,
  onboarding) keeps working untouched. Extra instances live in a new
  per-output ordered structure keyed `(global, id)` with a `barAt(global,
  id)` helper; `barListLocked` and shutdown enumeration include them.
- `buildBar`/`adoptBar` run per instance: each acquires its own service
  leases (clock, metrics, weather, audio, media) scoped `(global, id)`;
  failure releases that instance's leases only. `r.leases` widens from
  per-global to per-instance. The lock-keys claim transfer and
  `lockKeysBars` counting iterate all instances.
- Panels: a trigger-driven panel attaches to its **originating bar** — the
  panel host carries the bar id, and placement resolves through `barAt`
  instead of `r.bars[output]`. Panels opened by IPC, global shortcut or
  without a bar trigger attach to the primary bar. `exclusiveBarZone`
  reads the originating bar's geometry. (OQ2 asks the owner to confirm
  this rule; the alternative is primary-only attachment in v1.)
- Toasts and the OSD avoid the summed enabled zones on their placement
  edge (D4 helper), not just the primary's.
- Tray: the tray host is a per-output singleton bound to one bar; v1 binds
  it to the primary only, and validation rejects a `tray` item on an extra
  instance with a clear field path. Reason: per-instance tray binding
  needs a tray-host redesign that is not required by the issue's
  acceptance criteria. Deferred (OQ4).
- Plugins: `bindBarPluginLocked` and `plugins.syncBars` enumerate
  instances; plugin triggers carry the originating bar's zone.
- A disabled primary with enabled extras is legal: the primary behaves
  exactly as a disabled bar today (no surface), extras keep theirs.
  Output-level consumers fall back to the primary's resolved policy for
  geometry even while its surface is down.
- Locking discipline is unchanged: extra-bar configure/render/handle take
  `Registry.mu`; relays run off the Wayland owner; `publishSurface` runs
  after unlock, with the existing blocking-send guarantee (a dropped
  invalidation means a bar never repaints).

## D7 — Validation

All through the existing `applyBar` seam and path-error convention:

- `outputs[i].bars[j].id`: required; slug charset
  `[a-z0-9][a-z0-9-]{0,31}`; unique within the output; `primary` reserved.
- Instance count bounded per output (proposal: at most 4 bars including
  the primary — OQ4); error names the output path.
- Every other field validates exactly as the primary's does today (edge
  enum — all four edges are already accepted by `supportedEdges`; style,
  shape, opacity ranges, font, item ids and item options), at path
  `outputs[i].bars[j].<field>`.
- `enabled: false` is valid and means no surface/leases/zone (D3).
- `tray` item on an extra instance: rejected in v1 (D6).
- Duplicate connector rejection, strict decode (`DisallowUnknownFields`)
  and the preset/theme/derive precedence chain are unchanged; unknown
  fields inside an instance fail the whole candidate, as everywhere else.

## D8 — Write round-trip, migration, back-compat

- `OutputOverride` gains the resolved instance list (Bar + presence Set +
  id per instance). `write.go` emits `bars` with the same stated/diff
  convention as the primary: presence map → stated fields only; legacy
  in-process literals → diff against the output's resolved primary.
  Array order is preserved. `Clone`, `RebaseDerivedBar` and the settings
  draft-rebase logic cover instances.
- Configs without `bars` parse, write and run byte-identically to today.
  No migration step exists or is needed.
- Downgrade is not transparent: `parseCandidate` uses
  `DisallowUnknownFields`, so an old binary reading a config with `bars`
  fails to parse. On reload the refusal is fail-closed (the live config
  stays); at startup it is a clear parse error. Configs using `bars`
  require the new binary. This is documented, not worked around.

## D9 — Frame budget and rendering

Each bar unit owns its scheduler, frame callback and buffer generation,
exactly like the primary and like every aux surface today. The owner's
render loop already picks the first ready unit per dispatch iteration; N
bars mean N independent frame-callback cadences, not one shared budget.
Draw-only-after-invalidation and buffer-release discipline are unchanged.
Software-render cost scales linearly with painted bar area; no new
throttling mechanism is introduced. The owner's triage question "what the
frame budget per bar is" is answered by: the same per-surface budget every
layer surface already has, enforced by the existing scheduler.

## D10 — Settings scope (v1)

The Bar Displays page and `SetOutputBar`/`ResetOutputBar` edit the primary
per-connector bar only, unchanged. Extra instances are config-file-only in
v1. Reason: the settings write seam is per-connector single-bar today;
instance editing needs a new write seam plus UI, which is a component of
its own size (the issue itself says implementation follows the design).
A follow-up issue should carry the settings surface once this layout model
is approved and shipped.

## Acceptance-criteria mapping (issue #312)

1. *Stable identities and independent placement* — D1 (per-instance
   config), D2 (`(connector, id)` / `(global, id)`), D3 (per-edge stack
   composition), D5 (per-unit surfaces).
2. *Distinct across output changes and reloads* — D2 (reload matches by
   id; hotplug rebuilds from connector config), D5 (prepared reload per
   instance, per-unit close recovery), D6 (per-instance shell storage and
   leases).
3. *Each bar's exclusive-zone and surface placement contribution* — D3
   (margin + cumulative zone, protocol-grounded), D4 (per-bar zone,
   Reserve semantics, consumer rules), live gate for Niri's combining
   rule.
4. *Supported configuration documented before implementation* — D1, D7,
   D8 plus this registered design; the companion plan is test-first and
   no code lands before owner approval.

## Open questions for the owner (block implementation)

- **OQ1 — Niri zone combining.** Accept the measure-then-fix fallback in
  D3 (cumulative zones now; switch to own-zone-only if the live gate shows
  Niri sums same-edge zones)? The margins are unaffected either way.
- **OQ2 — Panel attachment.** Confirm originating-bar attachment for
  trigger-driven panels (primary for IPC/shortcut panels), or require
  primary-only attachment in v1?
- **OQ3 — Perpendicular corners.** Accept the documented v1 corner
  overlap between full-span bars on perpendicular edges, or fund span
  insetting now?
- **OQ4 — Bounds.** Max 4 bars per output including the primary, and
  tray-on-primary-only in v1 — acceptable?
- **OQ5 — Settings deferral.** Accept config-file-only extra bars in v1
  (D10), with a follow-up issue for the settings surface?

## Live verification gate (deferred; requires approved implementation)

On the two real outputs (DP-1 3440×1440, DP-3 2560×1440, scale 1.0), with
the session unlocked by the owner:

1. DP-3 primary top + extra top `status`: `niri msg -j layers` shows two
   bar surfaces with the composed margins/zones; a focused window's
   geometry respects the combined reservation (measures Niri's max-vs-sum
   rule, OQ1).
2. Reload with reordered `bars`: restack without identity change; reload
   removing an id: teardown + lease release; adding an id: new surface.
3. Unplug/replug DP-3: new global, same `(connector, id)` bars rebuilt.
4. Two bars on opposite edges and on perpendicular edges: placement and
   corner behavior recorded as measured.

Nothing in this design claims these outcomes in advance; the plan records
them in the milestone handoff when run.

## Deferred work (named, not silently dropped)

- Settings UI + write seam for extra instances (D10, OQ5).
- Tray on extra bars (D6, OQ4).
- Perpendicular-span insetting (D3, OQ3).
- Per-instance auto-density overrides beyond the existing
  height/padding/spacing presence convention.
- Any compositor other than Niri.
