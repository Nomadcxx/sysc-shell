# Config Diagnostic Format Pins Implementation Plan

> **For the implementing engineer:** REQUIRED SUB-SKILL: Use `superpowers:executing-plans` to implement this plan task by task after the owner approves the paired design.

**Goal:** Pin the exact rendered output format gh#245 requires — full `config: <path>:<line>:<col>:` form with excerpt and caret, the offset-0 path-only fallback, validation-error degradation through `Load`, and the CRLF excerpt shape — as exact-string tests over the already-approved tranche C behavior.

**Architecture:** None. Test-only characterization of `internal/config/diagnostic.go` and the `Load`/`Parse` paths; no production code, dependency, goroutine, protocol or UI change.

**Tech stack:** Go standard library only; the test file's existing imports (`encoding/json`, `errors`, `os`, `path/filepath`, `strings`, `testing`) suffice. No module or pin changes.

Kind: plan. Paired design: `2026-12-04-config-diagnostic-format-pins-design.md`, D1–D5. Issue: gh#245 / `sysc-1171`. Approval posture: the pinned behavior was owner-approved 2026-10-15 in `2026-10-15-tier1-config-quality-design.md` and executed under `2026-10-15-tier1-execution-handover.md` (commit `76802da8`, on `origin/main`). This tranche adds no behavior, so it needs no new owner approval (design D1). The validation-position half stays deferred to `sysc-734` (open, design awaiting owner approval); design D4 specifies its seam.

## Execution entry and boundaries

Baseline: `origin/main` `c47a6130` in the issue clone `/tmp/opencode/issue-work/shell-245`. Work on branch `feat/245-positional-config-diagnostics` created from that HEAD. No merges, no push to main, no issue closure, no deploy, no subagents. Documents stay in the primary checkout's `docs/plans/` (gitignored); never `git add` them. Run bd only from `/home/nomadx/sysc-shell`.

These are characterization pins of existing behavior: each new test is expected to pass on first run (GREEN). A failure means either the expected string was derived wrong (correct the pin against the code, recording why) or approved behavior is broken (file `bd create ... --deps discovered-from:sysc-1171` and stop; do not silently change product code).

Before the code commit run the tranche C gate battery (the machine safety hook forbids aggregate race commands; coverage is one package at a time, serial):

```bash
gofmt -w .
test -z "$(gofmt -l .)"
GOMAXPROCS=2 go vet -p 1 ./...
set -o pipefail
go list ./... | while IFS= read -r pkg; do
  GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 "$pkg" || exit
done
git diff --exit-code -- go.mod go.sum
```

Expected: every command exits 0 and the final diff is empty. Screen the commit message against `~/.git-hooks/commit-msg` (case-insensitive banned substrings include `agent`, `cursor`, `codex`, `llm`, `bot`, `both`; note `both` contains `bot`). The proposed message below avoids them.

## Task 1. The four exact-string format pins

Files: modify `internal/config/diagnostic_test.go` (append four functions; no other file). Design D2–D3.

Append exactly these tests. They reuse the fixtures and excerpt shapes already pinned by
`TestSyntaxDiagnosticKeepsLocationButMasksSource` and
`TestDiagnosticPositionsUseSourceRunesAndFirstValueOffset`, and the validation fixture from
`bargeometry_test.go`'s unknown-edge case:

```go
// gh#245 pins the full located form with a real file path: the prefix carries
// path:line:col, and the excerpt is the pleamar margin/line/caret shape.
func TestLoadSyntaxDiagnosticRendersFullPathLineColAndExcerpt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := []byte("{\n  \"secret\": \"token-do-not-publish\",\n  \"bar\": @\n}\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRequired(path)
	want := "config: " + path + ":3:10: invalid JSON\n   3 |   \"***\": *\n     |          ^"
	if err == nil || err.Error() != want {
		t.Fatalf("Load diagnostic = %q, want %q", err, want)
	}
}

// Offset zero means the position is unknown: path-only text, never a guessed
// line, and no excerpt.
func TestDiagnosticZeroOffsetFallsBackToPathOnlyText(t *testing.T) {
	err := diagnosticAt("/etc/sysc/config.json", []byte("{ @ }"), 0, errors.New("private source data"))
	want := "config: /etc/sysc/config.json: invalid JSON"
	if err.Error() != want {
		t.Fatalf("offset-0 diagnostic = %q, want %q", err, want)
	}
}

// Until sysc-734's origin seam lands, a validation error has no offset and
// degrades to path-only text through the real Load path. The string argument
// stays redacted; %q quotes the redaction marker.
func TestLoadValidationErrorDegradesToPathOnlyUntilOriginsLand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"bar":{"edge":"sideways"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRequired(path)
	want := "config: " + path + ": bar.edge: " + `"[redacted]" is not one of top, bottom, left, right`
	if err == nil || err.Error() != want {
		t.Fatalf("validation diagnostic = %q, want %q", err, want)
	}
}

// CRLF ends a line exactly once: the displayed line excludes the terminator,
// the caret aligns under the rune column, and no \r survives rendering.
func TestDiagnosticCRLFRendersExcerptWithoutCarriageReturns(t *testing.T) {
	_, err := Parse([]byte("{\r\n  @\r\n}"))
	want := "config: <config>:2:3: invalid JSON\n   2 |   *\n     |   ^"
	if err == nil || err.Error() != want {
		t.Fatalf("CRLF diagnostic = %q, want %q", err, want)
	}
	if strings.ContainsRune(err.Error(), '\r') {
		t.Fatalf("carriage return survived: %q", err)
	}
}
```

Run the focused check:

```bash
GOMAXPROCS=2 go test -race -p 1 -parallel 1 -count=1 -run 'TestLoadSyntaxDiagnosticRendersFullPathLineColAndExcerpt|TestDiagnosticZeroOffsetFallsBackToPathOnlyText|TestLoadValidationErrorDegradesToPathOnlyUntilOriginsLand|TestDiagnosticCRLFRendersExcerptWithoutCarriageReturns' ./internal/config
```

Expected: PASS, all four. On failure apply the failure protocol above (derivation vs defect); the
most likely derivation trap is the `%q` quoting of `[redacted]` in the validation message.

Commit boundary: one commit containing the four pins (they pin one approved contract and share
fixtures):

```
test(config): pin positional diagnostic format and fallbacks

Refs #245
```

## Task 2. Gate battery, branch push and PR

Run the full gate battery from "Execution entry and boundaries" in the clone; record the real
output (all packages pass, `go.mod`/`go.sum` diff empty). Then:

```bash
git push -u origin feat/245-positional-config-diagnostics
gh pr create -R Nomadcxx/sysc-shell --title "test(config): pin positional config diagnostic format (#245)" --body "..."
```

PR body must state: what the registered design records (format pins over the approved tranche C
behavior; the `sysc-734` plug-in seam), what is implemented vs deferred (independent half already
on `origin/main` via `76802da8`; this PR adds the four missing exact-format pins; validation
positions deferred to `sysc-734`, owner approval pending), the real test results, and the gates
needing owner action (`sysc-734` design approval; tranche C live matrix already passed). Use
`Refs #245`, never `Closes`. Do not merge.

After the PR: comment on `sysc-1171` in bd (from the primary checkout) recording the PR URL and
that the syntax-half format acceptance is pinned; the issue stays open on the validation half.