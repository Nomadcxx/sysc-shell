# Remappable in-shell navigation keys — design

GitHub issue #310 · GAP-18 · beads `sysc-1321`.

This design fixes the mapping contract before any code. The owner's triage on
#310 (2026-10-24, 2026-10-27) deferred the issue design-first: the panel key
path is wide, the acceptance criteria leave the action set open, and the bead
asks for the bounded action set, the config shape, the conflict and reset
semantics, and what a remappable key means for a panel with no equivalent
action. The round-four cross-repo triage handover lists #310 under
"Owner-decision gated". This document proposes those decisions for owner
approval; the companion implementation plan
(`2026-12-04-remap-navigation.md`) is not executed until the design is approved.

## 1. Problem and evidence on `origin/main`

Panel navigation keys are hard-coded. `internal/shell/panelhost.go` resolves a
key once (`keyEvent` → `keyInput`, `navKey` → `ui.KeyInput.NavCode`) and then
dispatches it through a fixed order: focused-field editing, the power menu,
onboarding move-mode, an open menu, a per-panel handler (`filesKeyPress`,
`launcherKeyPress`, `pluginStoreKeyPress`, `wallpaperKeyPress`, `artKeyPress`,
`clipboardKeyPress`, `barKeyPress`), plugin shortcuts, and finally a generic
switch on the evdev navigation code (`keyEsc`, `keyTab`, `keyLeft`/`keyUp`,
`keyRight`/`keyDown`, `keyHome`/`keyEnd`, `keyPageUp`/`keyPageDown`,
`keySpace`/`keyEnter`). Every handler switches on the same hard-coded constants
(`panelhost.go:42–54`) or on `ui.Sym*` keysyms. There is no config section for
shell key bindings (`internal/config/config.go:674` `Config` has none) and no
settings control for them.

The key-resolution domain already exists and is pure: `internal/ui/keys.go`
defines `Mods` (Shift/Ctrl/Alt/Super/CapsLock bitflags), `KeyInput{Code, Sym,
Text, Mods, Serial}`, the X11 keysym constants, the `navCodes` keysym→evdev
table, `NavCode()` (layout-decided navigation code) and `FallbackKey(code,
mods)` (the US-table resolver). The text-input-parity work (`sysc-623`) already
resolves keys once at the platform edge into `Event.Sym/Text/Mods`. This design
reuses that domain; it adds no new key-resolution machinery.

Global shortcuts belong to Niri and stay there. `docs/niri-hotkeys.md` documents
the compositor-owned binds and the shell IPC verbs (`panel.toggle`, `osd.step`).
Nothing in this design touches the Niri wire types, the IPC surface, or that
document.

## 2. Scope

In scope (the issue's four acceptance criteria):

1. A bounded, closed set of remappable in-shell navigation actions.
2. Current key behavior as the default, with a reset path.
3. Invalid or conflicting mappings rejected with an actionable message through
   the existing config diagnostics.
4. Niri global shortcut handling unchanged.

Out of scope (deferred, §10): scroll keys, file operations, plugin shortcuts,
bar-editor Alt+arrows, text-field editing keys, non-panel surfaces, a key-capture
editor, unbinding an action, and function keys beyond those `ui` already names.

This is the GAP-18 ledger's "conditional, medium slice". The ledger explicitly
warns: **do not build a general shortcut registry from this comparison alone.**
The action set below is a fixed vocabulary, not an extensible registry.

## 3. Decisions

### D1 — Bounded action set (8 actions, v1)

A closed vocabulary of eight panel-navigation actions. Each action maps to a
**list of chords**; the list models the keys that already drive it (activate is
Enter *and* Space today). Remapping an action **replaces** its whole default
list.

| Action | Default chord list | Canonical key the handlers already consume |
|---|---|---|
| `cancel` | `escape` | Esc (`keyEsc`, `SymEscape`) |
| `activate` | `enter`, `space` | Enter (`keyEnter`, `SymReturn`) |
| `focus-next` | `tab` | Tab (`keyTab`, `SymTab`) |
| `focus-prev` | `shift+tab` | Shift+Tab (`SymISOLeftTab`) |
| `navigate-up` | `up` | Up (`keyUp`, `SymUp`) |
| `navigate-down` | `down` | Down (`keyDown`, `SymDown`) |
| `navigate-left` | `left` | Left (`keyLeft`, `SymLeft`) |
| `navigate-right` | `right` | Right (`keyRight`, `SymRight`) |

Why four distinct `navigate-*` actions rather than one: the generic switch
folds Up/Left into "previous" and Down/Right into "next", but the grid panels
(launcher, wallpaper, terminal art) use Up/Down for rows and Left/Right for
columns. Keeping the four directions distinct preserves each panel's geometry
under a remap. `focus-next`/`focus-prev` are separate from `navigate-*` because
Tab roves focus while arrows move a selection or adjust a slider; they are
different actions even where the generic switch happens to share a case.

`activate`'s canonical key is **Enter, not Space**: in the files panel Space
toggles selection while Enter activates, so a remapped activate chord must
rewrite to Enter to mean "activate" everywhere. `focus-prev` normalizes the
layout's `ISO_Left_Tab` to `shift+tab` so the two physical forms of "previous
focus" are one chord.

This set is proposed for owner approval. The issue names "navigate, activate,
cancel, and switch tabs" as examples; `focus-next`/`focus-prev` are the in-shell
tab/roving-focus equivalent (Niri owns window-level tab switching). Scroll and
file actions are deliberately excluded to keep the slice bounded (§10).

### D2 — Chord grammar

A chord is `[modifier+]*keyname`, parsed case-insensitively and canonicalized to
lowercase.

- Modifiers: `shift`, `ctrl`, `alt`. **`super` is rejected** — it is reserved for
  compositor shortcuts (D8). A duplicate modifier (`ctrl+ctrl+up`) is rejected.
  A modifier-only chord (`ctrl+`) is rejected.
- Key names: the navigation/function keysyms `ui` already names — `escape`,
  `backspace`, `tab`, `iso-left-tab`, `enter`, `kp-enter`, `space`, `home`,
  `end`, `left`, `right`, `up`, `down`, `page-up`, `page-down`, `delete`, `f2` —
  plus any single printable ASCII character (letters, digits, punctuation;
  printable ASCII keysyms equal their code points, per `ui/keys.go`). `space`
  is the named form of the space character.
- Examples: `up`, `ctrl+up`, `shift+tab`, `alt+left`, `j`, `ctrl+enter`.

The accepted key-name table reuses `ui`'s existing keysym vocabulary (first
working rung); it does not introduce a new keysym database. Function keys beyond
`f2` and non-ASCII keysyms are deferred (§10).

### D3 — Config shape

A new top-level `keyboard` section in `internal/config`. The wire form uses
**explicit per-action fields** (not a free string map), so the strict decoder's
`DisallowUnknownFields` rejects an unknown action name for free and
`safeFieldPath` can print the field path:

```jsonc
{
  "keyboard": {
    "cancel": ["escape"],
    "activate": ["ctrl+enter"],
    "focus-next": ["tab"],
    "focus-prev": ["shift+tab"],
    "navigate-up": ["up"],
    "navigate-down": ["down"],
    "navigate-left": ["left"],
    "navigate-right": ["right"]
  }
}
```

- `Config.Keyboard` holds one `[]string` per action. A nil/absent list means
  "use the default"; an absent `keyboard` section means all defaults. This
  mirrors every other section's pointer-to-wire + `apply*` pattern
  (`load.go:269` `wireConfig`, `parseCandidate` starts from `Default()`).
- `wireKeyboard` has eight `*[]string` fields with kebab-case json tags and
  `omitempty`. `applyKeyboard(base Keyboard, w wireKeyboard, path string)
  (Keyboard, error)` starts from the defaults, applies each present list, and
  validates through the shared rule (D4). Model: `applySounds`/`applyMonitor`
  (`load.go:1209`, `1254`), which return `pathErr(path+".field", ...)`.
- Defaults live in `Default()` (`config.go:825`) exactly as the table in D1, so
  an unconfigured shell behaves identically to today.

A string-map (`map[string][]string`) was rejected: it would lose free
unknown-action rejection and printable field paths, and the settings surface
has no string-map editor (the M9 settings design D8 excluded list/string-map/
keybind editors). Explicit fields are the bounded, reviewable shape.

### D4 — Validation and diagnostics

One exported validator, `config.ValidateKeyboard(Keyboard) error`, is shared by
the loader (`applyKeyboard`) and the settings setter, following the
`ValidateNightLight` / `ValidatePluginSource` precedent and the repo rule that
"a setter … and a field that marks one valid as it is typed, must agree with the
loader." It rejects, with a field path naming the offending action:

| Rule | Message names |
|---|---|
| Malformed chord (empty, unknown key name, unknown modifier, duplicate modifier, modifier-only) | the rule violated + field path |
| `super` reserved | "super is reserved for compositor shortcuts" + field path |
| Empty list (an action must keep ≥1 chord) | "at least one key is required" + field path |
| Duplicate chord within one action's list | "duplicate binding" + field path |
| Same chord bound to two different actions (conflict) | "binding conflicts with another action" + field path |

**Redaction-aware messages.** Config errors go through `pathErr` =
`newPathError` (`config.go:1009`, `diagnostic.go:86`), which redacts every
`string` argument to `[redacted]` and keeps numbers/bools/durations. So a
config-load message must **not** rely on echoing the raw chord string; it names
the *rule* and the *field path*, and the `Diagnostic` excerpt (source line +
caret, `diagnosticAt`) shows *where*. The conflicting action's name is a known
identifier, not a secret, but it is still a string arg and would be redacted —
the message stays fixed ("binding conflicts with another action") and the field
path identifies which action. At the **settings** layer the setter wrapper may
include the raw value (settings setters such as `setEnum` use
`fmt.Errorf("settings: %s: %q …", path, v)` and are not redacted), so the inline
settings error can be richer. The shared validator returns the rule + path;
each surface renders it per its own redaction policy.

Validation runs at load (reject the candidate, keep the last good config — the
existing `parseCandidate`/reload behavior) and at every settings write (reject
the draft, surface the inline error). Unknown JSON fields are already rejected
by `DisallowUnknownFields` (`load.go:426`).

### D5 — Resolution mechanism (translate to canonical, with suppression)

A pure translation layer runs at the **top of `keyInput`/`keyEvent`**, before
any per-panel handler, the menu, or the field engine sees the key. It turns a
key event into a logical action and rewrites it to the action's **canonical
default `KeyInput`** (the `Code`/`Sym`/`Mods` the handlers already switch on,
preserving `Serial`). Every downstream handler, menu and field keeps its
hard-coded switch unchanged. This is the owner's "layer that turns a key event
into a logical action before the panels see it", realized with the smallest
possible diff: no handler is rewritten to consult an action enum.

The resolver builds an effective chord→action map from the defaults plus the
overrides, then for each incoming `ui.KeyInput`:

1. **Match.** Normalize the key to a chord (`Sym`, with `ISO_Left_Tab` →
   `shift+tab`; mods masked to Shift/Ctrl/Alt). If the chord is bound to an
   action, return that action's canonical default `KeyInput`
   (`ui.FallbackKey(defaultCode, defaultMods)`), preserving `Serial`.
2. **Suppress.** If the chord is a *removed default* of an overridden action
   (e.g. bare `enter` after `activate` was remapped), return a neutral key
   (`Code 0`, `Sym 0` → `NavCode()` 0 → matches no case → falls through). This
   is what makes a remap *replace* rather than merely *add*.
3. **Pass through.** Otherwise return the key unchanged.

**Text-safety guards (the contract's safety core):**

- *Translation guard.* A printable-text chord (`Text != ""` and no
  Ctrl/Alt/Super) is **never translated while a text field or menu filter is
  focused** — typing wins. Navigation chords (non-text) are always translated;
  the per-panel handlers and field engine then consume the canonical key exactly
  as they consume the default today (the existing dispatch order already runs
  `launcherKeyPress`/`filesKeyPress` before `fieldKey`).
- *Suppression guard.* Suppression of removed defaults is **disabled while a
  text field is focused**, so field submit (Enter) and editing keys are never
  swallowed.

**Known consequence (open question OQ1).** The launcher's search well is always
focused (type-to-search). With the suppression guard off there, remapping
`activate` *adds* the new chord but bare Enter/Space still activate in the
launcher; in panels with no focused field the remap *replaces*. This asymmetry
is a deliberate v1 safety boundary — it never breaks typing, caret, submit or
launcher activation. The owner may accept it or commission a launcher
special-case later. Letter-chord navigation (e.g. `navigate-up` = `k`) is inert
while typing, by the translation guard; this is expected for a vim-style bind
and is documented for users.

The resolver is pure and lives in `internal/ui/navbind.go` (the key-domain leaf,
alongside `keys.go`). It takes the effective bindings and the focus-context
flags and returns a `KeyInput`; it draws nothing and is not a UI primitive.

### D6 — Per-panel "no equivalent action" contract

Because the resolver rewrites to the **canonical key the handlers already
consume**, a panel that has no equivalent action simply ignores that code and
falls through (returns `false`), exactly as it does today for an unhandled key.
No per-panel special-casing is added. Examples: `navigate-left`/`right` rewrite
to Left/Right; the clipboard list (which only uses Up/Down/Home/End/Delete)
ignores Left/Right and falls through; the power menu (sym-based) consumes its
own keys before the generic switch and is unaffected by a navigation remap it
does not use. This answers the bead's question — "what a remappable key means
for a panel that has no equivalent action" — with: it means nothing there, the
key falls through, behavior is unchanged.

### D7 — Settings surface and reset

A new **"Keyboard" section in the System cluster** (after Accessibility), reusing
the existing settings machinery — **no new control primitive**. One `Entry` per
action:

- `Path: "keyboard.<action>"`, `Section: "Keyboard"`, `Kind: KindString`.
- The string form is the comma-separated chord list (e.g. `enter, space`).
  `Get` joins the effective list; `Set` parses and validates through a
  `setKeyboard` helper modeled on `setNightLight` (`registry.go:1402`): build a
  candidate, update it, call `config.ValidateKeyboard(candidate)`, assign on
  success. The setter and the loader share one rule (D4).
- `Default` returns the action's default list string; `Reset` removes the
  override (restores nil/default). `IsDefault` drives the existing per-row reset
  control. This is the settings-foundation per-entry reset rule
  (`Default()`-relative for a non-theme axis).

A key-**capture** editor (press-a-key-to-bind) is a new control and is
**deferred** — the M9 settings design D8 explicitly excluded keybind editors
from the approved control set. `KindString` is the first working rung; the
comma-list string form is editable today without a new primitive.

**Reset paths:**

- Per-action: the row's reset control restores that action's default list.
- Whole section: deleting the `keyboard` block from `config.json` restores all
  defaults (absent section = defaults, D3). Documented in the plan and the
  settings describe text.

### D8 — Niri global shortcuts unchanged

`super` is rejected in every chord (D2/D4), so no in-shell binding can collide
with a compositor shortcut. The design adds no IPC verb, changes no Niri wire
type (`internal/platform/niri` untouched), and does not edit
`docs/niri-hotkeys.md`. Global shortcut ownership stays with Niri exactly as
today. Acceptance criterion 4 is satisfied by construction.

### D9 — Package placement and dependency

- `internal/ui/navbind.go` (new): pure chord model, parser, validator helpers,
  the canonical-key table, and the resolver. Leaf key domain, no drawing.
- `internal/config`: gains `Keyboard`, `wireKeyboard`, `applyKeyboard`,
  `ValidateKeyboard`, and defaults. **`config` imports `ui`** for chord
  parse/validate — a new edge. It is acyclic: `ui` does not import `config`
  (verified), and `config` already depends on the `theme` leaf. This is the
  minimal placement that reuses the existing keysym/mod vocabulary instead of
  duplicating it in the schema package. The new edge is documented here and in
  the plan.
- `internal/shell/panelhost.go`: calls the `ui` resolver at the top of
  `keyInput`/`keyEvent`, passing the effective bindings from `r.cfg.Keyboard`
  and the focus-context flags. Handlers unchanged.
- `internal/settings/registry.go`: eight `KindString` entries + the "Keyboard"
  section in `SectionClusters()`/`SectionNames()`.

No `dankgo` import, no CGO, no new third-party dependency. The Wayland dispatch
loop stays on one goroutine; the resolver is a pure function called under
`Registry.mu` on that goroutine (the existing `keyInput` contract).

## 4. Acceptance-criteria mapping

| Criterion | How the design satisfies it |
|---|---|
| 1. Remap a defined set (navigate, activate, cancel, switch tabs) | D1 eight-action closed vocabulary; D5 resolver makes a remap take effect; `focus-next`/`prev` are the in-shell tab/roving equivalent |
| 2. Current behavior default + reset path | D1/D3 defaults equal today's keys; D7 per-row reset + absent-section reset |
| 3. Reject invalid/conflicting with actionable message | D4 shared validator, field-path diagnostics, redaction-aware messages, load + write rejection |
| 4. Niri global shortcuts unchanged | D8 super reserved, no IPC/wire/doc changes |

## 5. Deferred (explicit, with reasons)

- **Scroll keys** (`home`, `end`, `page-up`, `page-down`): not named by the
  issue; adds four actions and a wider per-panel matrix (clipboard/launcher/
  plugin-store paging). Keep fixed in v1.
- **File operations** (copy/cut/paste/delete/rename/select-all): these are
  editing commands, not navigation; the files panel's Ctrl+A/C/X/V and
  Delete/F2 stay fixed. Remapping them risks shadowing field editing.
- **Plugin shortcuts** (`panelShortcutKey`) and **bar-editor Alt+arrows**
  (`barKeyPress`): panel-specific command surfaces, outside the bounded
  navigation set.
- **Text-field editing keys** (Backspace/Delete/caret/Home/End/Enter-submit):
  owned by `ui.Field.HandleKey`; never remapped (D5 guards).
- **Non-panel surfaces** (tray menu, toast, drawer, running-apps menu,
  screenshot selector, plugin surface Esc): they use `navKey` directly, not
  `keyInput`; v1 scopes the remap to the panel host. Extending later is a
  separate slice.
- **Key-capture editor**: new control, excluded by settings design D8 (D7).
- **Unbinding an action** (empty list): rejected in v1 (≥1 chord required) to
  keep every action reachable; a future "disable" semantics is a product
  decision.
- **Function keys beyond `f2`, non-ASCII keysyms**: not in `ui`'s named table;
  deferred to avoid a new keysym database.

## 6. Open questions for the owner

- **OQ1 (D5).** Accept the launcher type-to-search asymmetry (remap adds in the
  launcher, replaces elsewhere), or commission a launcher special-case?
- **OQ2 (D1).** Is the eight-action set the right boundary, or should scroll
  keys (`page-up`/`page-down`/`home`/`end`) be included in v1?
- **OQ3 (D7).** Is the comma-separated `KindString` row acceptable for v1, with
  the capture editor deferred, or does the owner want the capture editor
  approved as a new control first?
- **OQ4 (D3).** Confirm the explicit per-action `keyboard` section shape over a
  string map.

## 7. References (verified on `origin/main` `c47a6130`)

- `internal/ui/keys.go` — `Mods`, `KeyInput`, keysym consts, `navCodes`,
  `NavCode`, `FallbackKey`.
- `internal/shell/panelhost.go:42–54` (evdev consts), `3058` (`handle`), `3329`
  (`keyEvent`), `3335` (`navKey`), `3341` (`keyPress`), `3345–3552` (`keyInput`
  dispatch), `3557` (`fieldKey`), `3577` (`panelShortcutKey`).
- Per-panel handlers: `files.go:576`, `popout_launcher.go:940`,
  `popout_plugin_store.go:591`, `popout_wallpaper.go:1354`,
  `popout_terminalart.go:388`, `popout_clipboard.go:555`, `bareditor.go:433`,
  `powermenu.go:286`, `menu.go:437`.
- `internal/config/config.go:674` (`Config`), `825` (`Default`), `1009`
  (`pathErr`); `load.go:269` (`wireConfig`), `426` (`DisallowUnknownFields`),
  `1209` (`applySounds`), `1254` (`applyMonitor`); `diagnostic.go:86`
  (`newPathError` redaction), `372` (`safeFieldPath`).
- `internal/settings/entry.go:50` (`Entry`), `registry.go:920`
  (`SectionClusters`), `1390` (`setEnum`), `1402` (`setNightLight`), `1416`
  (`setString`).
- `docs/niri-hotkeys.md` — compositor-owned binds and shell IPC verbs (unchanged).
- GAP-18 ledger `2026-10-17-noctalia-shell-gap-ledger.md:239`; owner triage on
  #310; round-four triage handover (owner-decision gated).