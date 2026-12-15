# ADR 0005: Compact Result View

Date: 2026-12-15

Status: accepted

## Context

A real invoke reported everything it knew: the plan it executed, every
transport diagnostic, and the result with each Java object written as
`{"type", "fields", "fieldNames"}`, a `BigDecimal` as an object holding
`value`, and a typed map as `{"type", "entries"}`. Measured on two read-only
calls to a test provider:

| Call | Output | Plan | Diagnostics | Result | Result without wrappers |
|---|---|---|---|---|---|
| one-row page | 3324 B | 1520 B | 571 B | 1189 B | 552 B |
| six-row page | 5557 B | 1597 B | 572 B | 3344 B | 1487 B |

The business data was 17% to 27% of the output. The rest repeats what the
caller already holds: the plan echoes its own arguments, `fieldNames` repeats
the keys of `fields`, and every object repeats a class name the method's
return type already gives. An agent reading MCP output pays for all of it in
context on every call and cannot filter it first. Scripts calling the CLI each
wrote their own unwrapping, and one did it by matching keys, which reads a
business `Map` with keys `fields` and `fieldNames` as a Java object.

The full output stays necessary in some cases: after a failure, where the plan
and `requestState` decide the next step, and when the Java runtime type carries
information, such as a polymorphic field.

## Decision

- Results have two views, selected by `view` on `sofarpc_invoke` and
  `sofarpc_replay` and by `-view` on `sofarpc-mcp call`:
  - `full` is the previous output, unchanged.
  - `compact` reports a successful call as `ok`, `target`, `profile`,
    `traceId`, `planId` (when a session captured the plan) and `result`.
- The compact `result` drops the wrappers: an object becomes its fields, a
  typed list or map its items or entries, and a `BigDecimal`, a `BigInteger`
  or a long outside JavaScript's safe range becomes a decimal string, so no
  digit is lost through a JavaScript client. An enum stays `{"name": ...}`:
  without the contract, a one-field object named `name` cannot be told from
  an enum, and the view does not guess.
- The unwrapping happens in the formatter, which sees the decoder's own types,
  not on formatted JSON. The decoder gives a Java object and a typed map their
  own Go types (`decodedObject`, `decodedTypedMap`), so a business `Map` whose
  keys look like a wrapper keeps every key.
- Failures and dry runs report in full under either view. The plan and the
  diagnostics are what a caller acts on after a failure, and a dry run exists
  to show the plan.
- Defaults differ by entry point. MCP tools default to `compact`: their reader
  is an agent, which pays for every byte and reads structure flexibly. The CLI
  defaults to `full`: scripts parse it, and a script reading `result.fields`
  from a changed default would find nothing and could report a call that
  succeeded, possibly a write, as one that never ran.

## Alternatives

- Leave the output and let callers unwrap it. Every caller repeats the work,
  key matching misreads business maps, and an agent on MCP cannot run a script
  before the output reaches its context.
- Default both entry points to `compact`. One behaviour everywhere, but it
  silently breaks existing CLI scripts in the way described above.
- Keep `full` as the default everywhere and add the option. Safe, but an agent
  has to remember the option on every call to get the benefit.
- Add field selection, such as a path expression. It shrinks large pages
  further, but adds a query language and leaves the wrappers in place. It can
  be added later if compact pages are still too large.

## Consequences

- A successful MCP call is 70% to 80% smaller on the calls measured above.
- A compact long beyond the safe range comes back as a decimal string. Sent
  back as an argument it is accepted where the contract declares a `long`;
  in trusted mode without a contract, send it as the
  `{"@type": "java.lang.Long", "value": "..."}` wrapper the full view shows.
- `callOutput` in the CLI no longer mirrors `sofarpc_invoke` by default; it
  mirrors `sofarpc_invoke` with `view: "full"`.
- Tests that read the plan or diagnostics of a successful MCP call now pass
  `view: "full"`.

## Verification

- `internal/sofarpcwire/compact_test.go`: the full view of the Java golden
  DTO fixture is pinned byte for byte to the output before this change; the
  compact view of that fixture, of the shared-reference fixture, of exact
  numbers (long, negative and multi-word `BigInteger`, zero) and of a business
  map shaped like a wrapper.
- `internal/mcp/invoke_view_test.go`: MCP invoke and replay default to the
  compact view, `full` keeps the Java types, `planId` addresses the captured
  plan, and an unknown view is rejected. The existing failure-path tests pass
  unchanged under the compact default.
- `cmd/sofarpc-mcp/call_view_test.go`: the CLI defaults to the full view,
  `-view compact` prints the compact view, and an unknown view is rejected.
