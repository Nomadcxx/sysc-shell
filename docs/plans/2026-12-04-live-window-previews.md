# Live per-window previews — test-first implementation plan

- Date: 2026-12-04
- Kind: plan (gated on approval of `2026-12-04-live-window-previews-design.md`)
- Issue: Nomadcxx/sysc-shell#299 · beads `sysc-787` (mirror `sysc-1663`)
- **Not executed until the design is approved and OQ1–OQ7 are answered.** This
  plan accompanies a design-only PR; no task below has been run.

## Ground rules

- Work in a dedicated worktree based on `origin/main`; claim `sysc-787` with
  `bd update sysc-787 --status in_progress` from `/home/nomadx/sysc-shell`.
- Smallest failing check before each implementation step; table tests for pure
  layout/protocol code; one focused runnable check per non-trivial state machine.
- Wayland types stay in `internal/platform/wayland`; niri wire types stay in
  `internal/platform/niri`. One Wayland dispatch goroutine; relays run off the
  owner; `configure/render/handle` take `Registry.mu`.
- Commit gate for every code-touching commit:
  `gofmt -w . && test -z "$(gofmt -l .)"`, `GOMAXPROCS=2 go vet -p 1 ./...`,
  then **one package per invocation**:
  `go test -race -p 1 -parallel 1 -count=1 <pkg>` (never aggregate `./...` with
  `-race`); `internal/shell` needs `-timeout 20m`;
  `git diff --exit-code -- go.mod go.sum`.
- Deploy only via `scripts/deploy` for any on-machine live test; restore
  `origin/main` afterwards from a clean worktree.

## Task A — Reconcile and vendor the protocol surface

Verify sysc-compositor main's advertised globals/versions against the approved
proposal (foreign list identifier = decimal IPC ID; source manager; copy-capture
manager; SHM-only; 64 MiB ceiling). Vendor the three staging XMLs into
`protocols/` from `/usr/share/wayland-protocols/staging/`, recording upstream URL
and SHA-256 in each `generate.go` header (screencopy precedent). Generate
bindings with the pinned scanner
`github.com/Nomadcxx/sysc-wayland/cmd/sysc-wayland-scanner@v0.3.3` (already in
`go.mod`) into `internal/platform/wayland/{foreigntoplevel,imagecapturesource,imagecopycapture}/`.

- Check first: a compile/test assertion that generated interface versions and
  event/request sets match the vendored XML (table test over the three packages).
- Gate: generated packages compile; `go.mod`/`go.sum` unchanged.
- Commit boundary: `protocols/` + generated packages only.

## Task B — Optional globals and the WindowPreviews capability

Add the three globals to `registry.go` `interfaceMaximum` with version caps;
never to `requiredSingletons`. Extend `Capabilities` with `WindowPreviews bool`,
reported through `capabilityState.update` only when all three are bound; the
existing `SetCapabilities` relay carries it to the Registry.

- Check first: table test over every missing-global combination (each single
  absence, each pair, all absent → false; all present → true; repeated identical
  reports deduped).
- Commit boundary: platform capability code + tests.

## Task C — Decimal identifier join (pure)

Parse `identifier` strings to `uint64`; maintain the identifier→handle map from
foreign-list events on the owner goroutine; reject non-decimal, zero, and
overflowing values; retired/unknown IDs yield no preview.

- Check first: table tests (valid decimal, leading zeros policy, empty,
  non-numeric, negative, overflow, zero; join hit/miss; retired ID after remap).
- Commit boundary: platform pure join code + tests.

## Task D — Constraints validation and size generations (pure)

Validate `buffer_size`/`shm_format`: non-zero, overflow-safe `width*height*4 ≤
64 MiB`, `stride == width*4`, format in {ARGB8888, XRGB8888}; transform
acceptance (normal, flipped; others degrade). Size-generation counter per
session; staleness predicate `(windowID, generation)`.

- Check first: table tests (zero dims, overflow dims, 64 MiB boundary ±1 byte,
  bad stride, unsupported formats, each transform; generation bump on
  constraints change; stale-frame discard predicate).
- Commit boundary: platform validation code + tests.

## Task E — Session state machine (focused runnable check)

`internal/platform/wayland/previews.go`: one session per visible row (≤8), lazy
creation, constraints-done before first frame, one outstanding frame
(`duplicate_frame` is a protocol error), rearm on ready, bounded retry (3) on
`failed(buffer_constraints)`, drop on `stopped`/`failed(stopped)`, teardown order
frame → session → source → handle on close/unmap/stop. Fake seam for
source/session/frame objects, mirroring the `o.capture` test seam.

- Check first: focused runnable check driving the fake through: initial full
  frame; ready→destroy→rearm; constraints change mid-flight (stale frame
  discarded, reallocation); failed(buffer_constraints) retry then unavailable;
  stopped session produces no further frame; close with a frame in flight
  destroys in order; second create_frame before destroy is never issued.
- Commit boundary: platform session manager + tests.

## Task F — Frame → thumbnail (pixel-exact, memory-bounded)

Direct sampling from the mapped capture buffer into the fixed contain-fit box
(OQ4 geometry; proposed 64×36), bilinear via the existing `cropSample` math,
applying stride, y-invert, and force-opaque alpha inline. No full-frame
intermediate copy; the only owned raster is the thumbnail.

- Check first: pixel-exact table tests on synthetic buffers (solid color,
  gradient, 1-px features, y-invert, x-format alpha, odd source aspects,
  letterbox placement); an allocation assertion that no full-frame copy is
  retained after processing.
- Commit boundary: platform sampling code + tests.

## Task G — Registry relay and switcher row integration

Bounded relay channel (depth 8, drop-on-full, latest-wins) off the owner
goroutine; Registry stores previews per window ID; host attaches `Node.Image`
during `rebuild` under `Registry.mu`; label keeps full identity content with
reduced `MaxWidth`; no-preview rows render exactly as today; `publishSurface`
invalidation; `closeLocked` tears down all sessions.

- Check first: extend `window_switcher_test.go` seams — preview delivered for a
  visible row; protected/uncapturable row keeps identity and activation;
  stale-generation frame never shown; relay-full drop keeps latest; close
  destroys sessions; refresh/output-change/overview paths unchanged; pointer and
  keyboard navigation unaffected by preview presence.
- Commit boundary: shell relay + host + tests.

## Task H — Configuration

`switcher.previews` bool, default true, effective only when
`Capabilities.WindowPreviews`; absent section → defaults; unknown keys rejected;
load/write round-trip.

- Check first: config table tests (default, explicit false, unknown key
  rejection, round-trip) and a shell gating test (config true + capability false
  → no sessions).
- Commit boundary: config + shell gating read + tests.

## Task I — Privacy and degradation suite

Fake-driven suite: refused source (protected window) → row kept, no retry loop;
rule-change stop mid-session → no further frame, row kept; no persistence
assertion (no disk writes, sessions destroyed on close); activation still
revalidates against a fresh snapshot with previews present.

- Check first: the suite above, failing before the Task E/G wiring is complete.
- Commit boundary: tests (plus any minimal fixes they reveal).

## Task J — Serial gates and tracker hygiene

Run the full commit gate (gofmt, vet, per-package serial race tests with
`internal/shell -timeout 20m`, `go.mod`/`go.sum` diff empty). Update `sysc-787`
from the primary checkout; record discovered work with
`bd create ... --deps discovered-from:sysc-787`.

## Task K — Live and cross-repo qualification (owner hardware)

1. **Live Niri degradation check** (two-output machine): with no capture globals,
   the switcher opens, lists identity rows, navigates, focuses, and closes
   exactly as today; `niri msg -j layers` shows the mapped surface; no protocol
   errors in the shell log. Record output in the handoff.
2. **sysc-compositor preview-contract gate** (M12 Task 8 step 3, bench/VM, owner
   consent rules apply): protocol client joins a foreign identifier to Windows
   IPC, captures distinct pixels per window, resizes (constraints before
   new-size frame), remaps (retired ID unaddressable), reloads privacy (session
   stops before next frame), and stops cleanly. Shell implementation is not
   accepted until this passes.
3. **Measurements** (stop-and-re-review gate, blur precedent): owner-goroutine
   per-frame processing time; idle capture count with static windows (must be
   zero); resize allocation churn; worst-case transient allocation across 8
   sessions. If measured cost defeats the design, stop and re-review with the
   owner before proceeding.
4. Completion handoff registered in `docs/plans/README.md` with gate output and
   live observations; `bd close sysc-787` only after every gate above passes.

## Out of scope (deferred by design)

- DMA-BUF buffers (until a measured requirement; OQ7).
- Damage-region narrowing of `damage_buffer` (measured optimization; OQ7).
- Settings entry (OQ5), client-side denylist (OQ3), any Niri fallback (OQ1).
- Cursor capture sessions (`create_pointer_cursor_session`) — not window content.
- Any change to the one-shot screenshot paths (`ScreenshotWindow`, M11).
