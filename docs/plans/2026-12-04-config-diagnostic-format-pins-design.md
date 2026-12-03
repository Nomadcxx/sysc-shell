# Config Diagnostic Format Pins — Design (gh#245 independent-half verification)

Kind: design. Issues: gh#245 / `sysc-1171` (GAP-core-lang-02). Governing approved design:
`2026-10-15-tier1-config-quality-design.md` (owner-approved 2026-10-15), tranche C Task 1.
Deferred half: `sysc-734`, design `2026-10-16-config-origins-design.md` (awaiting owner approval).
Paired plan: `2026-12-04-config-diagnostic-format-pins.md`.

## Context

gh#245 asks for `config: <path>:<line>:<col>: <message>` with the offending source line and a
caret under the column, falling back to path-only text when no position is known. Its independent
(syntax-level) half is already implemented on `origin/main` by commit `76802da8` ("feat: locate
config errors without source disclosure"), executed under the owner-approved tranche C design and
the `2026-10-15-tier1-execution-handover.md` commission. The validation-position half consumes
`sysc-734`'s origin seam, which is open and unapproved; it is out of scope here.

What gh#245 still lacks on `origin/main` is the issue's explicit acceptance that the **exact output
format is pinned by tests** across its named cases. Existing tests pin positions, redaction,
bounds, EOF offsets, tab expansion, multi-value offsets and the consumer layers
(`internal/shell/configerror_test.go`, `internal/ipc/server_test.go`), but four format guarantees
are not pinned as exact rendered strings:

1. The full positional prefix with a **real file path** through `Load` (existing syntax pins use
   `Parse`/`<config>` and substring checks).
2. The **offset-0 fallback**: `diagnosticAt(file, source, 0, cause)` renders path-only text —
   no `:line:col`, no excerpt, no guessed line.
3. **Validation-error degradation through `Load` with a real path**: a `pathError` (no offset)
   renders `config: <path>: <field>: <message>` — the graceful form that must hold until
   `sysc-734` lands.
4. The **CRLF excerpt shape** as an exact string: the displayed line excludes `\r`, the caret
   aligns under the rune column, and no `\r` survives anywhere in the rendered output.

## Decisions

**D1 — Test-only characterization, no product change.** This tranche adds exact-string pins for
behavior the owner already approved in tranche C. It changes no production code, no dependency,
no goroutine ownership, no protocol, no surface and no UI primitive. Under the
`2026-08-26-development-orchestration.md` gates it therefore needs no new owner approval: the
design gate governs new behavior, and there is none. If a pin fails, the failure is either a wrong
expectation in the pin (correct the pin) or a real defect in approved behavior (file it in bd as
`discovered-from:sysc-1171`; do not silently change behavior).

**D2 — The pinned output contract (as implemented by `internal/config/diagnostic.go`).**

- Located form: `config: <file>:<line>:<col>: <message>` — with `<field>: ` inserted before the
  message when a field is known — followed by `\n` and the excerpt. Rendered only when
  `Line > 0 && Column > 0`; the excerpt additionally requires a non-empty `Excerpt`.
- Excerpt shape (pleamar `src/language/mod.rs:40-49`, frozen snapshot `27caa881`): a right-aligned
  line-number margin 4 wide (widening when the line number needs more digits), ` | `, the redacted
  source line; second row the same margin blank, ` | `, spaces to the display column, `^`.
- Fallback form: `config: <file>: <message>` (field inserted when known). When the file is empty
  or the literal `<config>`, the path segment is omitted entirely: `config: <message>`.
- Positions are 1-based; columns count runes, not bytes; CR, LF and CRLF each end a line; the
  displayed line never includes its terminator. Offsets past EOF clamp to `len(source)`; the
  loader maps EOF/ErrUnexpectedEOF to `len(data)+1`.
- Source values are redacted to `*`; tabs expand to 4-column display stops; only `{}[]:,` and
  whitespace appear raw. Output is bounded to 4096 bytes; excerpt lines crop at 240 display
  columns with `…` markers; control characters are stripped and invalid UTF-8 masked.
- The excerpt is copied from the exact bytes read for the failing parse — never re-read from
  disk — so a rewritten file cannot move the caret (pinned by the existing buffer-mutation test).
- Offset 0 means "position unknown": no line is ever guessed.

**D3 — The four pins.** Exact expected strings, derived from D2 and the current code:

1. `Load` of a real temp file containing `{\n  "secret": "token-do-not-publish",\n  "bar": @\n}\n`
   renders exactly
   `config: <path>:3:10: invalid JSON\n   3 |   "***": *\n     |          ^`.
2. `diagnosticAt("/etc/sysc/config.json", data, 0, errors.New("private source data"))` renders
   exactly `config: /etc/sysc/config.json: invalid JSON`.
3. `Load` of a real temp file containing `{"bar":{"edge":"sideways"}}` renders exactly
   `config: <path>: bar.edge: [redacted] is not one of top, bottom, left, right` — no position,
   no excerpt, no newline (the string argument is redacted by `newPathError`).
4. `Parse("{\r\n  @\r\n}")` renders exactly
   `config: <config>:2:3: invalid JSON\n   2 |   *\n     |   ^` and contains no `\r`.

Already pinned elsewhere and deliberately not duplicated: multi-line excerpt and buffer-mutation
stability, multibyte rune columns, tab caret expansion, second-document/extra-value offsets, EOF
and malformed-string offsets, unknown-field no-guess, type-error location, 4096 bound, 240-column
crop, filename sanitization, and every shell/IPC consumer behavior.

**D4 — How the deferred validation half plugs in (specification only, not built here).**
`sysc-734`'s `originOffset(data, dottedPath)` walks the bytes already read and returns the byte
offset of a validation error's dotted path (lazy, structural, last-duplicate-wins, no index).
The seam in `parseCandidate` is one wrap: the returned `pathError` becomes
`parseIssueFor(err, originOffset(data, field))`. `decoderOffset` already unwraps `parseIssue`,
and `diagnosticAt` already renders any positive offset through the existing location/excerpt
machinery — so the formatter needs no change when that half lands. Until it does, validation
errors carry offset 0 and degrade to the path-only form pinned by D3.3. At no point is a line
guessed: an origin lookup that cannot find the path returns 0, not an approximation.

**D5 — Rung ladder.** Everything pinned here is existing project code over the Go standard
library (`encoding/json` `SyntaxError.Offset` / `UnmarshalTypeError.Offset`). No new dependency,
service or code rung is consumed. The pins themselves use only `testing`, `os`, `path/filepath`,
`strings`, `errors` — already imported by `diagnostic_test.go`.

## Checks

One focused runnable check set: four exact-string test functions appended to
`internal/config/diagnostic_test.go` (plan Task 1). Commit gate per the tranche C execution
rules: `gofmt`, `go vet -p 1`, per-package serial race coverage (`GOMAXPROCS=2`, `-p 1`,
`-parallel 1`, one package per invocation — the machine safety hook forbids aggregate race
commands), and an empty `go.mod`/`go.sum` diff. No live Niri gate is claimed by a test-only
tranche; the tranche C live matrix (`2026-10-16-tier1-config-quality-live-completion-handover.md`)
already exercised these renderings on hardware.