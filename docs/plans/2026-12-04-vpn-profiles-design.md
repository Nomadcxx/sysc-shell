# First-party VPN profiles — design

GitHub issue #291 · audit item S-03 · beads `sysc-1314` (live gate blocked by
`sysc-1329`). Companion plan: `2026-12-04-vpn-profiles.md`. Prior design covering
the same audit item: `2026-10-17-caelestia-tranche-5-network-design.md` (its VPN
decisions remain in force; this document narrows the remaining work and records
the owner-decision gate). Status lives in beads, not in this document.

## Gate determination: owner decision first

This design is **design-only**. No Go change is proposed for execution until the
owner answers the open questions below. Evidence:

- Issue #291, owner comment 2026-10-27T09:47:14Z (latest, governing):
  > Triage: owner decision first; the transport below it is the smaller half.
  > Tracked in beads as sysc-1314. A 'first-party VPN profile' means the shell
  > ships a curated set of providers together with their credentials and keeps
  > them current. Which providers, whose keys, and how a subscription is
  > refreshed are policy questions the owner has to answer before the wire-up
  > to NetworkManager's VPN plugin or WireGuard can be designed. Left open
  > until the providers and the credential model are named.
- Issue #291, owner comment 2026-10-24T12:26:33Z: failure paths (backend
  missing, profile without secret, connection refused) need a real VPN server
  to exercise; nothing on this desktop provides one. `sysc-1314` reopened.
- Register row for `2026-10-24-cross-repo-issue-triage-round-two-execution-handover.md`:
  backlog verdicts "#290/#291/#306/#307 hardware or owner-gated".
- Beads `sysc-1314` is open and blocked by `sysc-1329` ("Provide isolated lab
  profiles for the Network panel live gate", P2). Its notes record that the
  local service/panel implementation and the Go suite pass, and that safe live
  qualification is delayed pending isolated lab profiles or a runner.
- Precedent: issue #310 was owner-decision gated; its PR #653 is design + TDD
  plan only. This document pair follows that shape.

One triage evidence line is stale and is corrected here for the record: the
2026-10-24T13:01:49Z comment says "not shipped … the shell has no VPN profile
model … nothing in the network panel that lists or switches the existing
connections", citing `493d8f4e`. Verified in this clone: commit `69950d23`
("Add manual Wi-Fi joins and VPN controls (#320)", merged 2026-10-17) **is an
ancestor of `493d8f4e` and of current HEAD `c47a6130`**. The installed-profile
transport and panel surface described below are already on `main`. What remains
gated is the *product* question (curated providers and credentials) plus the
small transport gaps G1–G3.

## What already ships (verified at HEAD c47a6130)

All line references are to this tree; symbols are the stable anchors.

### Service model — `internal/services/network.go`

- `VPNStatus` (`VPNDisconnected`, `VPNConnecting`, `VPNConnected`,
  `VPNDisconnecting`); `VPNProfile{UUID, Name, Status}` carries identity and
  runtime state only — stored credentials never enter the shell snapshot.
- `backend` interface: `VPNProfiles() ([]VPNProfile, error)`,
  `ConnectVPN(uuid string) error`, `DisconnectVPN(uuid string) error`.
- Cache: `vpns`/`vpnErr` behind `mu`; `CachedVPNProfiles()` clones without bus
  I/O; `CachedVPNError()`; `RefreshVPNProfiles()` reads off the Wayland owner
  loop and sorts by name then UUID (`sortVPNProfiles` — status-independent).
- Control serialization: separate `vpnConnectMu`/`vpnDisconnectMu` so a
  disconnect can cancel a connect waiting for activation; `vpnRefreshMu`.
- `ConnectVPN`: invalid UUID → "services: invalid VPN profile identity";
  cached `Connecting`/`Connected` → no-op; otherwise backend call + refresh.
  `DisconnectVPN`: cached `Disconnected`/`Disconnecting` → no-op.
- Degradation: `unavailableBackend` returns `errNoNetworkManager` from all
  three methods; iwd/kernel tiers return `errVPNUnsupported`
  ("services: VPN controls require NetworkManager").
- The shell's secret prompt (`secretSlot`, `secretReqs`) is WPA-Personal
  wireless scope. VPN secrets are NetworkManager's own agent domain; the shell
  neither prompts for nor stores them.

### NM backend — `internal/services/networkbackend.go`

Pinned binding `github.com/Wifx/gonetworkmanager/v2 v2.2.0` (go.mod); nothing
above `nmBackend` knows D-Bus exists. `newNMBackend` proves the daemon answers
(`GetPropertyVersion`) before accepting the tier, so a machine without NM falls
through instead of crashing.

- `VPNProfiles()`: `settings.ListConnections` → per-profile `GetSettings`
  (errors wrapped "list NetworkManager profiles" / "read NetworkManager
  profile settings"); `GetPropertyActiveConnections` → per active connection
  `GetPropertyVPN` (skip non-VPN), `GetPropertyUUID`, `GetPropertyState`;
  maps `Activating→VPNConnecting`, `Activated→VPNConnected`,
  `Deactivating→VPNDisconnecting`.
- `nmVPNProfilesFromSettings`: keeps only `connection.type == "vpn"` with a
  valid 36-char UUID; name from `connection.id`, fallback UUID; status from the
  active-states map, else `VPNDisconnected`.
- `ConnectVPN(uuid)`: resolves the saved connection (`vpnConnection`); missing
  → "services: installed VPN profile not found"; `ActivateConnection` wrapped
  "services: activate VPN profile"; `waitForActivation` subscribes to state
  changes *before* reading state (catches fast activation/failure), honors
  `networkActivationTimeout` (2 min) and a reason grace period
  (`networkActivationReasonGracePeriod`, 100 ms) because the binding forwards
  D-Bus signals on another goroutine.
- `activationResult(kind, reason)` already explains VPN failures in actionable
  terms: `NoSecrets` → "VPN profile needs credentials; add them in
  NetworkManager"; `LoginFailed` → "VPN authentication failed; check the saved
  credentials"; `ConnectTimeout` → "VPN connection timed out";
  `ServiceStartFailed`/`ServiceStartTimeout` → "VPN service could not start;
  check the installed NetworkManager VPN plugin"; `UserDisconnected` → nil
  (cancellation, not failure); `ConnectionRemoved` → "VPN profile was removed
  while connecting"; default → "VPN activation failed; check its NetworkManager
  profile and logs".
- `DisconnectVPN(uuid)`: finds the active VPN connection by UUID and
  deactivates it.

### Panel — `internal/shell/popout_network.go`

- VPN tab (`networkTab "vpn"`, segment action `network-tab:vpn`) renders
  `networkVPNTree` from `CachedVPNProfiles()`/`CachedVPNError()` — no bus I/O
  on the render path.
- Backend notices via `networkNotice` + `cardT`: `net.vpn.unavailable`
  ("VPN profiles require NetworkManager."), `net.vpn.kernel`, `net.vpn.iwd`,
  `net.vpn.load_error` (+ retained backend error text), `net.vpn.empty` (+ hint).
- `networkVPNRow`: Disconnected → Connect (`network-vpn-connect:<uuid>`);
  Connecting → enabled Cancel (`network-vpn-disconnect:<uuid>`); Connected →
  Disconnect; Disconnecting → disabled. Detail "Profile <shortID> · <state>";
  accessible name "<button> <profile name>".
- Actions dispatch through `r.scheduleControl` (defined in
  `popout_audio.go`): off-owner goroutine, stale-host check, `h.errLabel` set
  from the returned error, `rebuildPanel` — the existing error-reporting
  pattern; no new plumbing needed.
- The privacy plugin's VPN snapshot schema in `controlcenter_pages.go`
  (`ccPrivacyVPN`) is plugin-provided behavior and stays out of scope.

### Acceptance-criteria mapping to shipped code

| #291 criterion | Shipped surface | Existing checks |
|---|---|---|
| 1. Show connection state of supported installed profiles | `VPNProfiles` + `networkVPNTree`/`networkVPNRow` (but see G1–G3) | `TestNMVPNProfilesUseUUIDStateAndOnlyExposeMetadata`, `TestNetworkVPNRowsUseUUIDActionsAndShowState`, `TestNetworkTabsHaveWifiEthernetAndVPNWithWifiSelected` |
| 2. Connect/disconnect a selected profile | `ConnectVPN`/`DisconnectVPN` + UUID actions + `scheduleControl` | `TestNetworkRefreshesAndControlsVPNProfilesByUUID`, `TestNetworkSerializesDuplicateVPNControls`, `TestNetworkDisconnectVPNCanCancelPendingConnect`, `TestNetworkVPNConnectingRowOffersEnabledCancel` |
| 3. Explain backend and connection failures | tier notices, `CachedVPNError`, `activationResult`, `errLabel` | `TestNetworkVPNBackendErrorsAreRetainedWithoutSecrets`, `TestNetworkVPNBackendUnavailableIsExplicit`, `TestNMConnectVPNReportsAsynchronousActivationFailure`, `TestNMConnectVPNTreatsUserDisconnectAsCancellation`, `TestNetworkVPNControlDisplaysBackendError`, `TestNetworkVPNTabExplainsUnsupportedBackend` |
| 4. Provider-specific editing out of scope | no editor, no helper commands, no provider config anywhere in the VPN path | tranche-5 design decision; nothing to add |

All existing checks use fakes/fixtures; none touches a real bus or credentials.

## Verified transport gaps (the "smaller half")

- **G1 — native WireGuard profiles are invisible.** `nmVPNProfilesFromSettings`
  keeps only `connection.type == "vpn"`. NetworkManager (≥ 1.16) handles
  WireGuard natively with `connection.type == "wireguard"` and no VPN plugin;
  such installed profiles are filtered out. Confirmed: no "wireguard" string
  anywhere in `internal/services/`. The issue scope explicitly names wireguard
  as an example of what NM reports.
- **G2 — unknown active state collapses to Disconnected.** The active-state
  switch maps only Activating/Activated/Deactivating. An active VPN connection
  in `NmActiveConnectionStateUnknown` (or any other unmapped state) leaves its
  UUID out of the states map, so the row claims Disconnected while an active
  connection object exists. The task's test list names unknown as a state to
  map; there is no `VPNUnknown` today.
- **G3 — supported-type enumeration is implicit.** The issue asks to enumerate
  what NM reports (e.g. wireguard/openvpn via `connection.type` or the `vpn`
  setting). Today every `vpn`-type profile is listed regardless of
  `vpn.service-type`, and a missing plugin surfaces only at activation time
  (explained by `activationResult`). That is acceptable behavior, but the
  design must state the supported set explicitly (D2) rather than leave it
  implicit in one string comparison.

## Decisions (proposed; binding once the owner approves)

- **D1 — scope is installed-profile management.** The issue body's scope
  ("Start with VPN profiles already installed in NetworkManager") is what this
  design covers. The curated-provider product sketched in the 2026-10-27
  triage (providers + credentials + subscription refresh) is a different,
  larger feature; it is not designed here and nothing in this plan builds
  toward it. OQ1 asks the owner to confirm which reading closes #291.
- **D2 — supported set = `connection.type ∈ {"vpn", "wireguard"}`.** No
  `vpn.service-type` allowlist: NM itself reports which plugin profiles are
  installed, and a missing plugin already produces an actionable activation
  failure ("check the installed NetworkManager VPN plugin"). Curating
  providers is the owner's policy question (OQ2), not a transport filter.
- **D3 — WireGuard inclusion is transport-only.** Listing, state, connect and
  disconnect reuse the identical UUID path; no WireGuard-specific UI, keys or
  config. Whether NM sets the active-connection `Vpn` flag for native
  WireGuard actives must be confirmed live under `sysc-1329`; if it does not,
  the active-side match extends to the connection type as well (plan task A
  carries the fallback). No production connection is touched before that gate.
- **D4 — add `VPNUnknown` for unmapped active states.** An active VPN
  connection whose state is not Activating/Activated/Deactivating maps to a new
  `VPNUnknown` status instead of falling through to Disconnected. Panel row:
  state text "Unknown", Connect not offered, Disconnect offered (an active
  connection object exists; disconnect is the safe recovery, mirroring the
  Connecting-row cancel). Service guards: `ConnectVPN` no-ops on cached
  `VPNUnknown` (added to the existing no-op set); `DisconnectVPN` proceeds
  (Unknown is not in its no-op set). `sortVPNProfiles` is status-independent,
  so ordering is unaffected. New i18n key `net.vpn.unknown` with English
  default "Unknown" in `cardT`, translated in all five catalogs
  (`internal/i18n/catalog/{es,ja,ko,pt,ru}.json`); `TestCatalogsAreConsistent`
  enforces parity.
- **D5 — failure vocabulary stays as shipped.** `activationResult` wording,
  tier notices, `errNoNetworkManager`/`errVPNUnsupported`, invalid-UUID and
  not-found errors are already actionable and credential-free. The only new
  user-visible string is D4's state text. No new error-reporting plumbing.
- **D6 — credentials remain NetworkManager's.** The shell never reads, stores,
  prompts for, logs or snapshots VPN secrets. The existing secret prompt stays
  WPA-Personal-only. `VPNProfile` keeps carrying identity + runtime state only.
- **D7 — rung ladder honored.** Existing pinned binding
  (`gonetworkmanager/v2 v2.2.0`), existing `backend` interface, cache,
  `scheduleControl`, `networkNotice`/`cardT`/catalog i18n. No new dependency,
  no CGO, no new UI primitive (the VPN row already exists; D4 adds a state
  string, not a control kind). `go.mod`/`go.sum` unchanged.

## Open questions — owner answers required before code

- **OQ1 (scope).** Does installed-profile management (the issue body) satisfy
  #291, or does the owner require the curated-provider product from the
  2026-10-27 triage before this issue can close? If the latter, this design
  covers only the transport floor and a separate product design is needed.
- **OQ2 (providers/credentials, only if OQ1 = curated).** Which providers,
  whose keys, and how a subscription is refreshed. Out of scope here; no
  secrets handling beyond what NM already stores is designed or built.
- **OQ3 (WireGuard).** Approve D2/D3: extend the filter to native
  `wireguard` profiles, transport-only, live flag confirmation under
  `sysc-1329`.
- **OQ4 (unknown state).** Approve D4: `VPNUnknown` + Disconnect-as-recovery
  row, or prefer a read-only Unknown row with no control.
- **OQ5 (live gate).** `sysc-1329` must provide isolated lab profiles (or a
  runner) before any live NM verification; nothing in this plan runs against
  production connections.

## Non-goals

Provider-specific profile creation/import/editing; plugin-provided VPN
behavior; WPA-Enterprise (#306); manual SSID (#289); cellular (#307); new
dependencies; new UI primitives; any change to the wireless secret prompt.

## Exit gate for the follow-up implementation

Unit checks green per package under the serial race gate; live NM gate under
`sysc-1329` exercised with lab profiles (list, state, connect, disconnect,
failure explanations) and recorded in a completion handover; beads `sysc-1314`
closed only when the owner's OQ1 answer is satisfied. Until then this document
pair is the deliverable, mirroring PR #653.