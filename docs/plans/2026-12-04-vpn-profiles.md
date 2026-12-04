# First-party VPN profiles — implementation plan

GitHub issue #291 · audit item S-03 · beads `sysc-1314` (live gate blocked by
`sysc-1329`). Companion to `2026-12-04-vpn-profiles-design.md`. **Not executed
until the owner approves the design** (issue #291 is owner-decision gated; see
the design's gate determination). This plan fixes the test-first order, the
exact files, and the commit boundaries for the approved contract. Status lives
in beads (`sysc-1314`), not in this document.

## 0. Preconditions

- Design approved by the owner; OQ1–OQ5 resolved (defaults proposed in the
  design stand unless the owner changes them). OQ1 = curated-provider product
  invalidates this plan's scope: stop and commission a product design instead.
- `sysc-1329` provides isolated lab VPN profiles (or a runner) before task E.
- Claim the bead: `bd update sysc-1314 --status in_progress` from
  `/home/nomadx/sysc-shell` (the SQLite database lives only in the primary
  checkout; worktree commits need
  `BEADS_DB=/home/nomadx/sysc-shell/.beads/beads.db`).
- Work in a dedicated worktree based on `origin/main`. Branch
  `feat/291-vpn-profiles`.
- Read the design's D1–D7 before each task; the contract is the source of
  truth. No provider editing, no plugin VPN behavior, no credentials beyond
  what NM stores, nothing logged that contains a secret.

## 1. Rungs (stop at the first that works)

1. Existing NM binding: `github.com/Wifx/gonetworkmanager/v2 v2.2.0` (pinned in
   `go.mod`). Reuse `nmBackend`, `waitForActivation`, `activationResult`.
2. Existing service plumbing: `backend` interface, `vpns`/`vpnErr` cache,
   `CachedVPNProfiles`/`CachedVPNError`/`RefreshVPNProfiles`,
   `vpnConnectMu`/`vpnDisconnectMu`/`vpnRefreshMu`, `validVPNUUID`,
   `sortVPNProfiles`. Reuse; no new state channel.
3. Existing panel plumbing: `networkVPNTree`/`networkVPNRow`,
   `networkNotice`, `cardT` + `internal/i18n/catalog/*.json`,
   `scheduleControl` error reporting (`h.errLabel` + `rebuildPanel`). Reuse;
   no new UI primitive.
4. New code only where the contract needs it: the `wireguard` filter arm, the
   `VPNUnknown` constant + mapping + row state, and their tests. No new
   dependency, no CGO, no `dankgo`.

## 2. Task order (test-first)

Each task: write the smallest failing check, run it red, implement to green,
run the package check, commit at the boundary. Pure logic gets table tests
(AGENTS.md). Tests use fakes/fixtures only — never a real bus, never
credentials (tranche-5 design decision, still in force).

### Task A — native WireGuard profiles are listed (G1, D2/D3)

Files:
- `internal/services/networkbackend_test.go` — extend
  `TestNMVPNProfilesUseUUIDStateAndOnlyExposeMetadata`'s fixture style with a
  table test on `nmVPNProfilesFromSettings`: `connection.type` values `vpn`
  and `wireguard` included; `802-11-wireless`, `802-3-ethernet`, `bridge`,
  empty type excluded; invalid UUID excluded; missing `connection.id` falls
  back to UUID; active-states map applied per UUID.
- `internal/services/networkbackend.go` — `nmVPNProfilesFromSettings`: replace
  `profileType != "vpn"` with a supported-set check
  (`profileType != "vpn" && profileType != "wireguard"`).
- Active-side fallback (only if the live gate under `sysc-1329` shows NM does
  not set the `Vpn` flag for native WireGuard actives): match the active
  connection's type as well in `VPNProfiles`/`DisconnectVPN`. Do not build
  this speculatively; the fake-based unit path keeps `GetPropertyVPN` as the
  active-side filter until live evidence says otherwise.

Red: the wireguard fixture row is dropped by today's filter. Green: filter
arm. Package check:
`GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/services`.

Commit boundary: `feat(network): list native WireGuard VPN profiles (#291)`.

### Task B — unknown active state maps to VPNUnknown (G2, D4)

Files:
- `internal/services/network.go` — add `VPNUnknown` after `VPNDisconnecting`
  (iota order keeps existing values stable); add `VPNUnknown` to
  `ConnectVPN`'s cached no-op set. `DisconnectVPN` unchanged (Unknown is not
  in its no-op set).
- `internal/services/networkbackend.go` — in `VPNProfiles`' active-state
  switch, add `default: states[uuid] = VPNUnknown` (only reached for active
  connections already proven VPN by `GetPropertyVPN`).
- `internal/services/networkbackend_test.go` — table test: active state
  `NmActiveConnectionStateUnknown` (and one other unmapped value) yields
  `VPNUnknown`, not `VPNDisconnected`; no active connection still yields
  `VPNDisconnected`.
- `internal/services/network_test.go` — `ConnectVPN` no-ops on a cached
  `VPNUnknown` profile (fake backend records zero calls); `DisconnectVPN`
  dispatches for `VPNUnknown`.
- `internal/shell/popout_network.go` — `networkVPNRow`: `case
  services.VPNUnknown:` state `cardT(tr, "net.vpn.unknown", "Unknown")`,
  action `network-vpn-disconnect:`, button Disconnect (enabled).
- `internal/shell/popout_network_test.go` — Unknown row shows the Unknown
  state and a `network-vpn-disconnect:<uuid>` action; no connect action.
- `internal/i18n/catalog/{es,ja,ko,pt,ru}.json` — add `net.vpn.unknown`
  translations next to the existing `net.vpn.*` keys;
  `TestCatalogsAreConsistent` in `internal/i18n/i18n_test.go` enforces parity.

Red: unknown-state fixture collapses to Disconnected. Green: constant +
default arm + row case + catalog keys. Package checks (each its own
invocation): `./internal/services`, `./internal/i18n`, `./internal/shell`
(shell with `-timeout 20m`).

Commit boundary: `feat(network): show unknown VPN activation state (#291)`.

### Task C — failure-explanation checks (AC3 hardening, D5)

Most paths are already covered (design's AC table). Add only what is missing:
- `internal/services/networkbackend_test.go` — table test on
  `activationResult("VPN", reason)` for every mapped reason: `NoSecrets`,
  `LoginFailed`, `ConnectTimeout`, `ServiceStartFailed`,
  `ServiceStartTimeout`, `UserDisconnected` (nil), `ConnectionRemoved`,
  default. Assert the exact actionable wording and that no fixture secret
  string appears in any error.
- `internal/services/network_test.go` — connect and disconnect of an unknown
  UUID surface the backend's "installed VPN profile not found" (fake returns
  it; service retains it via `CachedVPNError` after refresh failure path is
  already covered — assert the control error propagates to the caller).
- No production code change expected; if a check goes red, fix the smallest
  responsible layer and note it in the completion handover.

Package check: `./internal/services`.

Commit boundary: `test(network): cover VPN failure explanations (#291)`.

### Task D — full gate sweep

No new files. Run, in order, from the worktree:

```bash
gofmt -w . && test -z "$(gofmt -l .)"
GOMAXPROCS=2 go vet -p 1 ./...
git diff --exit-code -- go.mod go.sum
```

Serial per-package race — each package its own invocation, never an
aggregated `go test -race ./...` (machine safety hook). At minimum every
touched package plus the panel's dependency surface:

```bash
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/services
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/i18n
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/ui
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/config
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 ./internal/settings
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 -timeout 20m ./internal/shell
```

`internal/shell` needs `-timeout 20m` (established precedent; a timeout alarm
is not an assertion failure — rerun with the longer timeout). Known shell
race issues are tracked as `sysc-1298`/`sysc-1285`; a stack dump there is
reported, not papered over.

Commit boundary: none (gate only). Record real outputs in the completion
handover.

### Task E — live NetworkManager gate (blocked by sysc-1329)

Only after the owner provides isolated lab profiles or a runner. Never
against production connections; never with real credentials in logs.

1. Export the live Niri environment per AGENTS.md; confirm NM answers
   (`nmcli general status` or the service tier read).
2. With lab profiles installed (one plugin VPN, one native WireGuard):
   verify the panel lists both with correct states; connect each; verify
   Activated state and the Disconnect control; disconnect; verify
   Disconnected.
3. Failure paths with lab fixtures: stop NM (backend-absent notice), remove
   a lab profile mid-connect (ConnectionRemoved wording), use a lab profile
   with no stored secret (NoSecrets wording — the shell must not prompt).
4. Confirm D3's open live fact: NM's active-connection `Vpn` flag for native
   WireGuard. If false, implement task A's fallback and re-run tasks A–D.
5. Record measurements and observations in a completion handover
   (`YYYY-MM-DD-vpn-profiles-completion-handover.md`, registered); close
   `sysc-1314` only when OQ1's answer is satisfied; `sysc-1329` closes with
   the lab evidence.

## 3. Commit-message constraints

The machine `commit-msg` hook (`~/.git-hooks/commit-msg`) rejects
case-insensitive substrings including `bot`, `agent`, `llm`, `both`, `claude`,
`openai`, `gemini`, `cursor`, `codex`, and attribution patterns (`generated
with/by`, `assisted by`, …). Screen every message before committing; the
boundary messages above are already screened. Conventional style, reference
#291, never "Closes" (acceptance items remain with the owner).

## 4. What this plan does not do

No provider-specific profile creation/import/editing; no plugin-provided VPN
behavior; no WPA-Enterprise (#306), manual SSID (#289) or cellular (#307)
work; no new dependency or UI primitive; no change to the wireless secret
prompt; no deploy (any machine verification goes through `scripts/deploy`
per AGENTS.md, and only after the live gate).