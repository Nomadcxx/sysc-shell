# Live per-window previews in the window switcher — design

- Date: 2026-12-04
- Kind: design (owner-decision gated; no implementation approval found)
- Issue: Nomadcxx/sysc-shell#299 · beads `sysc-787` (mirror `sysc-1663`) · audit S-10, Tier 3
- Companion plan: `2026-12-04-live-window-previews.md` (test-first tasks, not executed until this design is approved)
- Precedent: design-only PR #653 (#310), #655 (#291), #656 (#312)

## Problem

The window switcher (`internal/shell/window_switcher_host.go`) lists windows on the
focused output as text rows: title, app id, and `#ID`. Issue #299 asks for a live
preview per eligible window, refreshed while the switcher is open, with title/app
identity always available and clean degradation for protected or uncapturable
windows. The issue's acceptance criteria require a **safe per-toplevel capture
contract before implementation**, and the owner's triage left the contract pending:
Niri exposes no per-window capture, so the contract decides the design.

## Evidence gathered (read-only, this session)

### What the compositors actually support

| Capability | Niri v26.04 (pin `8ed0da44`) | sysc-compositor main (M12) |
|---|---|---|
| `ext_foreign_toplevel_list_v1` with decimal window-ID identifier | yes (`src/protocols/foreign_toplevel.rs`, `identifier: MappedId`) | yes (M12 Task 2, merged; fresh ID per remap, Task 1) |
| `ext_foreign_toplevel_image_capture_source_manager_v1` | **no** (grep of `src/` empty) | yes (M12 Task 3, merged via PR #60) |
| `ext_image_copy_capture_manager_v1` | **no** | yes (M12 Task 3, merged; SHM-only, 64 MiB ceiling, damage-driven) |
| `zwlr_screencopy_unstable_v1` (output/region only) | yes (shell binds v3) | yes |
| One-shot window screenshot via IPC | yes (`niri/action.go` `ScreenshotWindow`, 5 s timeout, clipboard/disk) | yes (M11, stays one-shot) |

The owner **approved the capture contract** on 2026-10-27 (beads `sysc-787` comment,
carried from `sysc-1414`): the staging trio
`ext-foreign-toplevel-list-v1` + `ext-image-capture-source-v1` (foreign-toplevel
source manager) + `ext-image-copy-capture-v1`, joined by the decimal Niri window ID.
The proposal is registered in sysc-compositor
`docs/plans/2026-10-18-window-preview-capture-proposal.md` (worktree
`proposal/window-preview-capture-20261018`). sysc-compositor M12 Task 3 implements
the compositor side (capture-only per-window scene tree, privacy on all capture
paths, damage-driven frames, one outstanding frame, constraints before resized
frames, SHM-only formats, 64 MiB allocation/stride ceiling), bench-validated.
**M12 is still open**; Task 8 step 3 (protocol-client verification of the preview
contract) explicitly leaves the shell consumer to this repository (`sysc-787`).

Staging XMLs are present on this machine at
`/usr/share/wayland-protocols/staging/{ext-foreign-toplevel-list,ext-image-capture-source,ext-image-copy-capture}/`.
`ext_image_capture_source_v1` is frozen at version 1.

### Live machine status

No Niri socket was reachable from this session
(`ls /run/user/1000/niri.wayland-*.sock` empty; `wayland-info` exit 1;
`niri msg -j version` no output). Live capture and degradation checks are
**unverifiable this session** and are recorded as pending owner hardware.

### Existing shell plumbing this design reuses

- `internal/platform/wayland/capture.go`: `captureBuffer` (memfd + exact-size SHM
  pool + mmap; Niri rejects larger pools with a connection-killing
  `invalid_buffer` error, measured 2026-09-12), `maxCaptureBytes = 64 MiB`,
  `captureBufferFits` (stride == width*4, ARGB8888/XRGB8888), `normaliseCapture`
  (row copy, y-invert, alpha force-opaque), `captureFrame` returning an owned
  `*ui.Image`, nil on every failure.
- Optional-global binding: `registry.go` `interfaceMaximum` caps, absent from
  `requiredSingletons` — a missing optional global degrades, never fails.
- `capabilities.go`: compositor-wide `Capabilities{Blur bool}` reported through
  `capabilityState.update` → `Registry.SetCapabilities` (`registry.go:3566`).
  Precedent for a `WindowPreviews` capability.
- Protocol generation: pinned scanner
  `github.com/Nomadcxx/sysc-wayland/cmd/sysc-wayland-scanner@v0.3.3` (already in
  `go.mod`), vendored XML in `protocols/` with upstream URL + SHA-256 recorded in
  each `generate.go` header.
- `ui.KindImage`, `ui.Image`, `Node.Image`, `Node.ImageSize`, `imageBox`
  (`internal/ui/tree.go`); bilinear samplers `blendMaskImage`,
  `blendBackgroundImage`, `cropSample` (`internal/render/image.go`). No new UI
  primitive is needed.
- Switcher host: `RowHeight=44`, `MaxRows=8`, `CardWidth=720`; rows are
  `KindCapsule` with one `KindText` child (`switcherWindowLabel`: title → app id →
  "Untitled window", ` · AppID`, ` · #ID`); `rebuild`/`publishSurface`
  invalidation; `configure/render/handle` take `Registry.mu`; activation
  revalidates against a fresh snapshot. No switcher config section exists today.
- Niri wire types (`internal/platform/niri/events.go`): `Window.TileX/Y/W/H` are
  workspace-view coordinates and Niri 26.04 sends **no position for tiled
  windows**; `Workspace` has **no view-offset field decoded**. A whole-output
  crop join is therefore geometrically incomplete on Niri even before occlusion
  and self-capture problems.

## The contract (normative, from the owner-approved proposal)

1. One foreign-toplevel handle per mapped window; its `identifier` is the decimal
   Niri window ID. The shell joins previews to switcher rows by that ID only —
   never by title, app id, PID, or enumeration order.
2. A capture source covers exactly one mapped window's scene subtree: no other
   windows, no output backdrop.
3. Frames are damage-driven: an initial full frame, then at most one outstanding
   frame per session; after `ready`, destroy the frame and arm the next. The
   compositor holds the request until the scene is damaged and coalesces.
   **No periodic capture timer; no copying unchanged pixels.**
4. `buffer_size` is untrusted: reject zero/overflowing dimensions, cap allocation
   at the existing 64 MiB capture limit. Resize delivers updated buffer
   constraints before a new-size capture; the shell tags every frame with the
   stable window ID and a size generation and discards stale-size frames.
5. Privacy is `ScreenCapture` semantics: a window whose rule blocks
   `screen-capture` gets no source; a rule change while a session is active stops
   the session before another frame is delivered. The window stays in the list
   without a preview. A `screencast`-only rule does **not** block previews.
6. SHM first, renderer-readable formats only; unsupported format or allocation
   failure removes only the preview. DMA-BUF only on a measured requirement.
7. Teardown order on switcher close: outstanding frame → session → source →
   foreign handle. On unmap the compositor stops sessions and closes handles; a
   stopped session produces no further frame.
8. Frame failure or unsupported capture removes only the preview; the switcher
   keeps identity, title, and actions.

## Decisions

### D1 — Protocol path: the approved staging trio, SHM-only

Bind `ext_foreign_toplevel_list_v1`,
`ext_foreign_toplevel_image_capture_source_manager_v1`, and
`ext_image_copy_capture_manager_v1`. Vendor the three staging XMLs into
`protocols/` with upstream URL + SHA-256 recorded; generate bindings with the
already-pinned scanner v0.3.3 (no new module dependency). SHM formats only
(ARGB8888/XRGB8888); `paint_cursors` option 0 (the cursor is not window content).
`create_session` options otherwise 0. No wlr-screencopy per-window mode exists;
no portal/PipeWire stream is used for previews.

### D2 — Capability-gated enrichment; Niri-first means unchanged Niri behavior

All three globals are optional (`interfaceMaximum`, never `requiredSingletons`).
A new `Capabilities.WindowPreviews` bool is reported through the existing
`capabilityState` → `SetCapabilities` relay only when all three are bound.
Niri v26.04 lacks the capture globals, so on Niri the switcher renders exactly
today's identity-only rows. Previews are an enrichment where the compositor
serves the contract (sysc-compositor), not a behavior change demanded of Niri.
Degradation is the default state, not an error.

### D3 — Identity join by decimal ID; the IPC snapshot stays authoritative

The switcher model continues to list windows from the niri IPC snapshot
(`focusedOutputWindows`, MRU order). The foreign-toplevel list supplies capture
handles only: an owner-goroutine map from parsed decimal identifier → handle,
maintained from `toplevel`/`identifier`/`done`/`closed`/`finished` events.
Identifier parsing rejects non-decimal, zero, and overflowing values. An unknown
or retired ID (remap retires IDs, compositor Task 1) means no preview for that
row; it never means a different window's preview.

### D4 — Session lifecycle and cadence

One session per visible row (≤ `MaxRows` = 8), created lazily when the row becomes
visible and the capability is on. Per session:

- Wait for constraints (`buffer_size`, `shm_format`, `done`) before creating a
  frame. Creating a second frame before the first is destroyed is a protocol
  error (`duplicate_frame`); the state machine enforces one outstanding frame.
- Frame flow: `create_frame` → `attach_buffer` → `damage_buffer` → `capture` →
  `ready`/`failed`. First frame damages the full buffer. v1 damages the full
  buffer on every capture; narrowing `damage_buffer` to the compositor-reported
  damage region is a deferred, measured optimization (OQ7). The compositor still
  produces frames only on scene damage, so idle windows cost zero captures.
- On `ready`: process the frame (D6), destroy it, arm the next. No timer anywhere.
- On `failed(buffer_constraints)`: wait for the new constraints `done`,
  reallocate, retry; bounded retries (3) then mark the preview unavailable.
- On `failed(stopped)` or session `stopped`: drop the session, mark the preview
  unavailable, keep the row. No retry loop against a stopped session.
- On constraints change: bump the size generation, reallocate the buffer, tag
  subsequent frames; discard any frame carrying a stale generation.
- Teardown on switcher close, row removal, unmap, or stop: frame → session →
  source → handle, in that order. A frame in flight at close is destroyed before
  the session.

### D5 — Buffers: exact-size pools, untrusted sizes, owned thumbnails only

Reuse the `captureBuffer` pattern: memfd (`MFD_CLOEXEC`), `ftruncate`, mmap,
SHM pool sized exactly one buffer (the exact-pool rule was measured against Niri's
screencopy; keeping it is safe under the new protocol too). Validate every
`buffer_size`: non-zero, overflow-safe `width*height*4 ≤ maxCaptureBytes`
(64 MiB), `stride == width*4`, format in {ARGB8888, XRGB8888}. Any rejection is a
missing preview, never a switcher failure and never a protocol error sent by the
shell. Transform: accept normal and flipped (y-invert handled by the existing
normalisation rules); other transforms degrade to no preview. Allocation failure
degrades the same way. The full-window mapped buffer is transient; the only
retained raster is the thumbnail (D6).

### D6 — Downscale once, deliver immutable thumbnails off the owner goroutine

On `ready`, the owner goroutine samples the mapped buffer **directly** into a
fixed thumbnail box (contain-fit, bilinear — reusing the existing `cropSample`
math; no new primitive), applying stride, y-invert, and force-opaque alpha rules
inline. There is no full-frame intermediate copy: owner-goroutine work per frame
is proportional to thumbnail pixels (~2.3k samples), not window pixels. The
result is an owned, immutable `*ui.Image` (~9 KiB at 64×36). It is handed to a
bounded relay channel (depth 8, drop-on-full, latest-wins — mirroring
`publishSurface`) consumed off the Wayland owner goroutine. The Registry relay
stores it per window ID; the switcher host attaches it under `Registry.mu` during
`rebuild` and invalidates via `publishSurface`. Drawing happens only after
invalidation; the existing aux render path respects frame callbacks and buffer
release. Preview pixels never touch disk and never outlive the open switcher.

### D7 — Row layout: identity first, preview as enrichment

Keep `RowHeight=44`, `MaxRows=8`, `CardWidth=720`. A row with a preview becomes
`[thumbnail box][existing text label]`; the label keeps its full content
(title · AppID · #ID) with `MaxWidth` reduced by the box plus gap. A row without
a preview renders exactly as today (text at full width). Proposed box: 64×36
logical, contain-fit (letterbox on the row fill, **no crop** — cropping hides
window content and misrepresents identity). The exact geometry is OQ4; any row
height change needs layout re-approval. `KindImage`/`ImageSize`/`imageBox`
already exist; no new UI primitive is added.

### D8 — Privacy: the compositor is the policy authority

Protection is enforced compositor-side with `ScreenCapture` semantics (D-contract
item 5): source creation is refused for blocked windows, and a rule change stops
an active session before the next frame. The shell cannot detect protection
itself and must not infer it from title or app id. A refused or stopped session
is a missing preview, not an error, and is not retried in a loop. The switcher is
an explicit user action, so no additional consent dialog is added; the
compositor's window rules are the consent surface. The shell never persists
preview pixels and destroys all sessions on close. A client-side app-id denylist
(password managers etc.) is OQ3; the recommendation is to rely on compositor
rules, since a second policy surface can drift from the first.

### D9 — Failure modes

| Failure | Shell behavior |
|---|---|
| Any of the three globals missing | `WindowPreviews=false`; identity-only rows (today's behavior) |
| Source refused (protected window) | Row keeps identity/title/actions; no preview; no retry loop |
| Session `stopped` / `failed(stopped)` (unmap, rule change) | Drop session; preview unavailable; row kept |
| `failed(buffer_constraints)` | Re-read constraints, reallocate, bounded retry (3), then unavailable |
| `failed(unknown)` | Preview unavailable; row kept |
| Zero/overflowing/oversize `buffer_size`, bad stride, unsupported format/transform | Reject allocation; preview unavailable; row kept |
| SHM allocation/mmap failure | Preview unavailable; row kept (decoration never fails open) |
| Stale window ID or size generation | Discard frame; never show another window's pixels |
| Relay channel full | Drop oldest pending update; latest-wins; no backpressure on the owner goroutine |
| Switcher closed mid-frame | Destroy frame → session → source → handle; deliver nothing |
| Output change / overview open / zero windows | Existing `refreshLocked` close paths, unchanged |
| Compositor disconnect | Existing `dropAux` path closes the switcher (test-seamed today) |

No failure mode kills the Wayland connection, removes a row's identity, or
blocks activation.

### D10 — Configuration

New `switcher` section with one key: `previews` (bool, default `true`). Effective
only when `Capabilities.WindowPreviews` is true; the config never forces capture
where the globals are absent. Absent section → defaults; unknown keys rejected at
load (existing rule); load/write round-trip tested. No existing switcher config
exists, so there is no migration. A settings entry is OQ5 (the typed settings
foundation exists; this design does not add one).

### D11 — Cost bounds and a measured stop-gate

Bounds: ≤8 sessions; one outstanding frame each; damage-driven (idle windows
produce zero captures); transient mapped buffer per session capped at 64 MiB
(typical 3440×1440 ≈ 19 MiB); retained raster ~9 KiB × 8; owner-goroutine
per-frame work proportional to thumbnail pixels. The implementation plan carries
measurement tasks (owner-goroutine frame cost, resize allocation churn, idle
capture count) and a **stop-and-re-review gate** if measured cost defeats the
design, following the blur precedent. DMA-BUF stays deferred until a measured
requirement (proposal; OQ7).

### D12 — Cross-repo qualification gate

sysc-compositor main serves the contract (M12 Task 3 merged, PR #60), but M12 is
open and Task 8 step 3 — protocol-client verification of the preview contract
(join identifier, distinct pixels, resize, remap, privacy reload, stop) — is the
qualification gate, run on owner hardware. A later shell implementation PR must
not claim live-preview acceptance before that gate passes. This design PR
changes no Go production code.

## Rejected alternatives

- **Whole-output screencopy + geometry crop.** Occlusion (overlapping windows
  bleed into crops), self-capture of the switcher overlay, and incomplete wire
  geometry on Niri (no tile position for tiled windows, no decoded workspace view
  offset). Privacy blast radius: one capture reads every window on the output,
  including protected ones. Rejected.
- **PipeWire / screen-portal stream.** Whole-screen consent UI and privacy story,
  portal dependency, per-frame cost of a full-output stream for eight thumbnails.
  The owner's triage names it as the alternative that changes the privacy story;
  the approved per-toplevel contract supersedes it. Rejected for previews.
- **Periodic one-shot `ScreenshotWindow` thumbnails.** Clipboard/disk side
  effects, 5 s timeout, not live, and the proposal forbids a periodic capture
  timer. Rejected.
- **wlr-screencopy per-window mode.** Does not exist in the protocol. Rejected.

## Open questions for the owner (block implementation)

- **OQ1.** Accept capability-gated previews with identity-only degradation on
  Niri v26.04 (recommended), or commission a Niri fallback (whole-output crop or
  one-shot screenshot thumbnails)? The recommendation is against a fallback:
  occlusion, self-capture, missing wire geometry, privacy blast radius, and the
  proposal's no-timer rule.
- **OQ2.** Default `switcher.previews` on when capable (recommended), or off
  until the owner enables it?
- **OQ3.** Compositor-only protection policy (recommended), or an additional
  client-side app-id denylist?
- **OQ4.** Thumbnail geometry: proposed 64×36 logical contain-fit inside the
  existing 44 px row. Approve, or specify a different box/row layout (a row
  height change needs layout re-approval)?
- **OQ5.** Add a settings entry for `switcher.previews` in the implementation PR,
  or defer to the settings rollout?
- **OQ6.** Implement against current sysc-compositor main once M12 Task 8 step 3
  passes, or wait for full M12 close?
- **OQ7.** Confirm DMA-BUF and damage-region narrowing stay deferred until a
  measured requirement.

## References

- Issue #299 and owner triage comments; beads `sysc-787`, `sysc-1663`.
- sysc-compositor `docs/plans/2026-10-18-window-preview-capture-proposal.md`
  (owner-approved contract) and `docs/plans/2026-10-24-m12-capture-portals.md`
  (M12 execution records; Task 3 merged PR #60; Task 8 step 3 boundary).
- Niri pin `8ed0da44d974c32c6877d2f4630c314da0717ecb` (v26.04);
  mango pin `a21b10fcbe6156b76ea96178d1941de5cb36137f` (0.18.0, lessons only).
- Staging XMLs: `ext-foreign-toplevel-list-v1`, `ext-image-capture-source-v1`
  (frozen), `ext-image-copy-capture-v1`.
- Shell anchors: `internal/shell/window_switcher{,_host}.go`,
  `internal/platform/wayland/{capture.go,capabilities.go,registry.go,aux_surface.go}`,
  `internal/platform/niri/events.go`, `internal/ui/tree.go`,
  `internal/render/image.go`, `internal/platform/wayland/screencopy/generate.go`.
- Design-only PR precedent: #653, #655, #656.
