# Remappable in-shell navigation keys — implementation plan

GitHub issue #310 · GAP-18 · beads `sysc-1321`.

Companion to `2026-12-04-remap-navigation-design.md`. **Not executed until the
owner approves the design** (issue #310 is owner-decision gated). This plan
fixes the test-first order, the exact files, and the commit boundaries for the
approved contract. Status lives in beads (`sysc-1321`), not in this document.

## 0. Preconditions

- Design approved by the owner; OQ1–OQ4 resolved (defaults proposed in the
  design stand unless the owner changes them).
- Claim the bead: `bd update sysc-1321 --status in_progress` from
  `/home/nomadx/sysc-shell`.
- Work in a dedicated worktree based on `origin/main`. Branch
  `feat/310-remap-navigation`.
- Read the design's D1–D9 before each task; the contract is the source of truth.

## 1. Rungs (stop at the first that works)

1. Existing key domain: `internal/ui/keys.go` (`Mods`, `KeyInput`, keysym consts,
   `navCodes`, `NavCode`, `FallbackKey`). Reuse, do not re-derive.
2. Existing config plumbing: `wireConfig` pointer-to-wire + `apply*` +
   `pathErr`/`newPathError` diagnostics + `Default()` + strict decode. Reuse the
   `applySounds`/`applyMonitor` shape.
3. Existing settings plumbing: `Entry`/`KindString`/`setNightLight` shared
   validator pattern + per-entry `Default`/`Reset`/`IsDefault`. Reuse; no new
   control.
4. New code only where the contract needs it: `internal/ui/navbind.go` (pure
   chord model + resolver) and the `keyboard` config section. No new dependency,
   no CGO, no `dankgo`.

## 2. Task order (test-first)

Each task: write the smallest failing check, run it red, implement to green,
run the package check, commit at the boundary. Pure logic gets table tests
(AGENTS.md). Tests assert on settled state (CONTRIBUTING.md); use
`testing/synctest` for any virtual-time reload check (no `t.Parallel` inside the
bubble).

### Task A — chord model + parser (pure, `internal/ui/navbind.go`)

Files: `internal/ui/navbind.go` (new), `internal/ui/navbind_test.go` (new).

- Failing check first: table test `TestParseChord` covering `up`, `ctrl+up`,
  `shift+tab`, `alt+left`, `j`, `ctrl+enter`, `space`, `iso-left-tab`
  (normalizes to `shift+tab`), case-insensitivity (`Ctrl+Up` → `ctrl+up`), and
  rejects: empty, unknown key (`foo`), unknown modifier (`hyper+x`), duplicate
  modifier (`ctrl+ctrl+up`), modifier-only (`ctrl+`), `super` reserved
  (`super+up`), multi-char non-named key (`ab`).
- Implement: `Chord{Mods Mods; Sym uint32}` (or a canonical string form),
  `ParseChord(s string) (Chord, error)`, the key-name table built from `ui`'s
  existing keysym consts + printable ASCII, `normalize` (ISO_Left_Tab →
  shift+tab). Canonical lowercase string form for conflict comparison.
- Gate: `go test ./internal/ui/ -run TestParseChord -count=1`.
- Commit boundary A: `feat(ui): chord parser for panel navigation bindings`.

### Task B — binding set + validator (pure, `internal/ui/navbind.go`)

Files: `internal/ui/navbind.go`, `internal/ui/navbind_test.go`.

- Failing check first: table test `TestValidateBindings` over the eight actions:
  defaults valid; empty list rejected; duplicate chord within an action
  rejected; same chord across two actions rejected (conflict); `super` rejected;
  malformed chord rejected. Assert the error names the rule (and, where the
  surface allows, the action).
- Implement: `Bindings` (per-action chord lists), `DefaultBindings()` matching
  design D1, `ValidateBindings(Bindings) error` returning actionable rule
  errors. This is the pure core `config.ValidateKeyboard` delegates to.
- Gate: `go test ./internal/ui/ -run TestValidateBindings -count=1`.
- Commit boundary B: `feat(ui): bounded navigation binding set and validator`.

### Task C — resolver (pure, `internal/ui/navbind.go`)

Files: `internal/ui/navbind.go`, `internal/ui/navbind_test.go`.

- Failing check first: table test `TestResolveNav` asserting, for an incoming
  `KeyInput` and effective bindings + focus flags:
  - default bindings: every default key resolves to itself (behavior unchanged);
  - remap `navigate-up`=`ctrl+up`: `ctrl+up` → canonical Up (`Code 103`,
    `SymUp`), bare `up` → neutral (`Code 0`) when no field focused;
  - remap `activate`=`ctrl+enter`: `ctrl+enter` → canonical Enter (`Code 28`,
    `SymReturn`, not Space); bare `enter` → neutral when no field focused;
  - text guard: printable `k` with a field focused → unchanged (typing wins);
  - suppression guard: bare `enter` with a field focused → unchanged (submit
    protected);
  - `Serial` preserved on rewrite; unmatched non-default key passes through.
- Implement: `ResolveNav(k KeyInput, b Bindings, textFieldFocused bool) KeyInput`
  — effective chord→action map, match→canonical (`FallbackKey`), removed-default
  →neutral, guards per design D5. Canonical-key table per D1 (activate→Enter).
- Gate: `go test ./internal/ui/ -run TestResolveNav -count=1`.
- Commit boundary C: `feat(ui): translate panel keys to canonical navigation actions`.

### Task D — config section (`internal/config`)

Files: `internal/config/config.go` (`Keyboard` type + `Config.Keyboard` +
`Default()`), `internal/config/load.go` (`wireKeyboard` + `applyKeyboard` +
`parseCandidate` wiring), `internal/config/validate.go` or `config.go`
(`ValidateKeyboard` exported), `internal/config/load_test.go` /
`config_test.go` (diagnostics tests).

- Failing check first: table test `TestLoadKeyboard` asserting:
  - absent `keyboard` → defaults (D1);
  - a valid override parses and replaces that action's list;
  - unknown action field → `DisallowUnknownFields` error with field path;
  - malformed/`super`/empty/duplicate/conflict → `pathErr` with the action's
    field path printed (`keyboard.navigate-up` etc.) and the rule named;
  - **redaction**: the diagnostic message does not echo the raw chord string
    (string args redacted), the excerpt/field path locate it;
  - `ValidateKeyboard` agrees with `applyKeyboard` (shared rule).
- Implement: `Keyboard` struct (eight `[]string`), `defaultKeyboard()`,
  `wireKeyboard` (eight `*[]string`, kebab json, omitempty), `applyKeyboard`
  (model `applySounds`), `ValidateKeyboard` delegating to `ui.ValidateBindings`.
  Add `Keyboard *wireKeyboard` to `wireConfig` and the `applyKeyboard` call to
  `parseCandidate`. **`config` imports `ui`** (new acyclic leaf edge, design D9).
- Gate: `go test ./internal/config/ -run 'TestLoadKeyboard|TestValidateKeyboard' -count=1`;
  `go build ./internal/config/`.
- Commit boundary D: `feat(config): keyboard section for panel navigation bindings`.

### Task E — settings entries (`internal/settings`)

Files: `internal/settings/registry.go` (eight entries + `setKeyboard` helper +
"Keyboard" in `SectionClusters()`/`SectionNames()`),
`internal/settings/registry_test.go`.

- Failing check first: table test `TestKeyboardEntries` asserting:
  - each `keyboard.<action>` entry exists, `KindString`, Section "Keyboard";
  - `Get` returns the comma-separated effective list; default `Get` == `Default`
    → `IsDefault` true;
  - `Set` a valid chord list updates `cfg.Keyboard`; `Set` an invalid/conflicting
    list returns an error and leaves the draft unchanged (shared validator);
  - `Reset` restores the default list; after `Reset`, `IsDefault` true;
  - the "Keyboard" section appears in the System cluster after Accessibility.
- Implement: `setKeyboard(path, update)` modeled on `setNightLight`
  (`registry.go:1402`): candidate → update → `config.ValidateKeyboard` → assign.
  Eight `Entry` rows with `Get`/`Set`/`Default`/`Reset`. Add the section to the
  cluster/rail maps. No new control primitive.
- Gate: `go test ./internal/settings/ -run TestKeyboardEntries -count=1`.
- Commit boundary E: `feat(settings): keyboard navigation rows with per-action reset`.

### Task F — shell wiring (`internal/shell/panelhost.go`)

Files: `internal/shell/panelhost.go` (resolver call at top of `keyInput`/
`keyEvent`), `internal/shell/panelhost_test.go` (or the existing key-dispatch
test file).

- Failing check first: dispatch tests using the existing `keyPress`/`keyInput`
  test entry points asserting:
  - **defaults unchanged**: with no `keyboard` config, Esc closes, Tab roves,
    arrows move selection/adjust slider, Enter/Space activate — identical to
    today (regression guard);
  - **remap fires**: with `navigate-up`=`ctrl+up`, `ctrl+up` moves the selection
    up in a grid panel and bare `up` does nothing (no field focused);
  - **activate remap**: `activate`=`ctrl+enter` activates on `ctrl+enter`;
  - **text safety**: with a field focused, typing a letter bound to a navigation
    action inserts the letter (does not navigate); Enter still submits;
  - **reset restores**: removing the override restores default dispatch.
- Implement: at the top of `keyInput` (and `keyEvent` before it builds the
  `KeyInput`), call `ui.ResolveNav(k, bindingsFrom(r.cfg.Keyboard),
  textFieldFocused(r))`. Derive the focus flag from the existing focused-field/
  menu-filter state. Handlers, menu, field engine unchanged. Runs under
  `Registry.mu` on the Wayland goroutine (existing contract).
- Gate: `go test ./internal/shell/ -run 'TestKey' -count=1` (the focused
  dispatch tests); `go build ./internal/shell/`.
- Commit boundary F: `feat(shell): resolve remapped navigation keys before panel dispatch`.

### Task G — documentation + acceptance

Files: `docs/niri-hotkeys.md` **unchanged** (criterion 4). Add a short user note
where shell key configuration is documented (the settings describe text and, if
a tracked user doc is appropriate, a bounded paragraph — confirm with the owner
whether a tracked doc is wanted, given plans/designs are local-only). The
comma-list string form, the `super` reservation, the reset paths and the
launcher type-to-search boundary (OQ1) are documented for users.

- Failing check first: a test asserting the default config marshals with no
  `keyboard` section (omitempty) so an unconfigured file is byte-identical to
  today's default output (no spurious diff on reload).
- Gate: full package checks (§3).
- Commit boundary G: `docs(shell): document remappable navigation keys and reset`.

## 3. Checks (real exit codes recorded)

Per AGENTS.md / CONTRIBUTING.md, before each code-touching commit:

```bash
gofmt -w . && test -z "$(gofmt -l .)"
go vet ./...
go test -race -count=1 ./...
go build ./...
git diff --exit-code -- go.mod go.sum
```

If the workstation hook refuses `-race` or `./...` forms (recorded in prior
handovers), substitute per-package capped checks and record each step's real
exit code:

```bash
go vet ./internal/ui/ ./internal/config/ ./internal/settings/ ./internal/shell/
go test -count=1 ./internal/ui/ ./internal/config/ ./internal/settings/ ./internal/shell/
go build ./...
```

`go mod tidy -diff` must stay clean (CI). No new dependency is added, so
`go.mod`/`go.sum` must not change. `govulncheck` runs in CI (`.github/workflows/
vuln.yml`); no new module surface is introduced.

## 4. Live Niri gate (deferred to implementation, after unit green)

The unit gate needs no compositor. The live gate (AGENTS.md "Live Niri") runs
only after the design is approved and Tasks A–G are green:

```bash
export NIRI_SOCKET=$(ls /run/user/1000/niri.wayland-*.sock | head -1)
export WAYLAND_DISPLAY=wayland-1
export XDG_RUNTIME_DIR=/run/user/1000
```

- Deploy only via `scripts/deploy --host desktop` from the worktree (never
  hand-copy, never build from the primary checkout).
- Assert mapped surfaces with `niri msg -j layers`.
- Drive a panel with a remapped navigation chord and confirm the action; confirm
  a conflicting/invalid config is rejected with the field-path diagnostic;
  confirm reset restores default keys.
- `wtype` cannot reach a layer-shell panel, so a panel's own field is not
  drivable by key injection — use the panel's roving focus and the IPC
  `panel.toggle` verb to open a panel, then inject navigation keys to the
  focused surface. If the session is locked by `sysc-lock`, ask the owner to
  unlock; do not try to pass it.
- Record measurements and unresolved hardware behavior in the milestone
  handoff. Stop when the exit gate passes; do not pull deferred work (§5)
  forward.

## 5. Stop / deferred

Stop when the four acceptance criteria pass on the unit gate and the live gate
confirms a remap takes effect, defaults are unchanged, invalid/conflicting
mappings are rejected with an actionable message, and reset works. Do **not**
implement the design's deferred list (scroll keys, file ops, plugin shortcuts,
bar Alt+arrows, text editing, non-panel surfaces, capture editor, unbinding,
extra function keys). Record any discovered work as
`bd create "..." --deps discovered-from:sysc-1321`.

## 6. Commit-message hook

The machine `commit-msg` hook rejects case-insensitive substrings including
`agent`, `cursor`, `codex`, `llm`, `both`, `bot`, `Hallmark` and similar. Screen
every message before committing. The proposed boundary messages above avoid
those substrings (note: "navigation", "bindings", "canonical" are safe; avoid
"both", "bottom", "robot", "agent"). Reference the issue with `Refs #310` in the
PR body, not `Closes` (the design awaits owner approval and deferred work
remains).