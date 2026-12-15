# Changelog

All notable changes to this project are recorded here.

## Unreleased

### Changed

- A successful `sofarpc_invoke` or `sofarpc_replay` now reports in the compact
  view by default: `ok`, `target`, `profile`, `traceId`, `planId` and the
  result as plain JSON without Java type names (`BigDecimal`, `BigInteger` and
  longs outside JavaScript's safe range as decimal strings). Pass
  `view: "full"` for the previous output. Failures and dry runs are unchanged.
  `sofarpc-mcp call` keeps the full view by default and adds `-view compact`.
  See ADR 0005.

### Added

- JSON serialization on the direct BOLT path: `serialization: "json"` calls a
  provider through SOFARPC's Jackson serializer. Plans for a JSON target use
  plain JSON arguments (no `@type`, enums by name), results return integers
  outside JavaScript's safe range and decimals a double would change as
  strings, and execution rejects overloaded
  and `void` methods the provider's JSON decoder cannot dispatch. `hessian2`
  stays the default and no codec is selected or retried automatically. Wire
  fixtures cover both codecs against real SOFARPC releases. See ADR 0004.
- SOFATracer trace correlation: direct invokes and replays now generate a trace
  context, send it as `SofaRequest.requestProps["rpc_trace_context"]`, and
  return it as `diagnostics.traceId` so provider logs can be searched by the
  same id. The trace is reported on wire failures too, including timeouts, and
  is minted per execution so replays stay separately traceable.
- `sofarpc_describe` listing modes: omit `method` to list a service's callable
  methods (including inherited ones), omit `service` too to list the
  method-bearing interfaces in the contract index.
- Session plan history: sessions keep the 10 most recent captured plans, each
  addressable by `planId` through `sofarpc_replay` and the new
  `sofarpc://session/{sessionId}/plans/{planId}` resource; successful captures
  now return the `planId` in invoke `sessionPlanCapture` diagnostics.
- `sofarpc-mcp call`: one-shot CLI invocation (flags or `-plan` file) through
  the same plan/execute pipeline and real-invoke guardrails as the MCP tools.

- Added `sofarpc-mcp version` and `sofarpc-mcp version -json` for release and support diagnostics.
- Added build-time version metadata injection through `-ldflags` for version, commit, and build date.
- Added MCP server version injection so the MCP implementation metadata matches the CLI build version.
- Added release-oriented documentation covering tag installs, version inspection, and release checklist.
- Added `schemaVersion` to invoke plans so dry-run output has an explicit replay contract.
- Added replay schema validation that rejects missing or unsupported plan versions before dry-run replay or execution.
- Added plan schema and replay compatibility tests.
- Added `SOFARPC_SESSION_PLAN_MAX_BYTES` to bound how much plan data sessions retain for `sessionId` replay.
- Added diagnostics for skipped session plan capture when a plan exceeds the session capture limit.
- Added doctor visibility into session count, capacity, and session plan capture limit.
- Added optional `e2e` build-tagged direct BOLT/Hessian2 smoke test covering the real `invoke.Execute -> sofarpcwire -> boltclient` path.
- Added a manual GitHub Actions `e2e` workflow for optional smoke validation.
- Added `sofarpc-mcp setup --scope=user|project`, including project config writing for `.sofarpc/config.json` and `.sofarpc/config.local.json`.
- Added MCPB bundle packaging for macOS, Linux, and Windows, including a local build script and manual GitHub Actions workflow.

### Changed

- Recommended tag-based installs for repeatable environments while keeping `@latest` available for development snapshots.
- `sofarpc_replay` now requires captured plans to use the current `sofarpc.invoke.plan/v1` schema.
- Oversized plans are still returned by `sofarpc_invoke`, but are no longer retained in session memory for `sessionId` replay.
- `sofarpc-mcp setup` now merges existing sofarpc env by default; use `--replace-env` for the previous replacement behavior.
- `long`/`java.lang.Long` values outside the JavaScript safe-integer range must
  enter through a decimal string or explicit `{"@type":"java.lang.Long","value":"<digits>"}`
  wrapper. Bare unsafe integer JSON literals are rejected before planning so a
  JS MCP client cannot silently route a Snowflake id or order number to a
  neighbouring entity.
- Response values follow the same rule: a returned `long` outside the safe range
  is rendered as that wrapper instead of a bare number, so an id read out of a
  result can be pasted straight back into the next call.
- Explicit boxed-scalar wrappers (`java.lang.Long`, `Integer`, `Short`, `Byte`,
  `Double`, `Float`, `Boolean`, `Character`, `String`) now encode as native
  Hessian2 scalars instead of object definitions, which the server deserialized
  as `null`. A malformed wrapper is rejected at encode time instead of being
  sent as a null-producing object.

### Fixed

- A business exception thrown by a provider method on the `hessian2` path is
  now reported as `runtime.rejected` with the exception's message and
  `responseProps.remoteExceptionType`, as the SOFARPC Java client rethrows it.
  It used to fail as `runtime.deserialize-failed` with "format value cycle
  detected at result.fields.cause", because a Java exception's `cause` points
  at itself when no cause is set.

### Removed

- Retired the registry target configuration surface. `.sofarpc` config
  (base and profiles), `sofarpc-mcp setup` (`--registry-address`,
  `--registry-protocol`), and the `sofarpc_invoke`/`sofarpc_replay`/
  `sofarpc_target`/`sofarpc_init_project` tool inputs no longer accept
  `registryAddress`/`registryProtocol`. The pure-Go mainline executes only
  direct `bolt + hessian2` targets. Every entrypoint fails loud rather than
  silently ignoring a stale registry field: the config parser rejects it as an
  unknown field, `setup` rejects the removed flags, `sofarpc_invoke`/
  `sofarpc_replay`/`sofarpc_init_project` reject it in arguments with an
  `input.args-invalid` error, and `sofarpc_target`/`sofarpc_describe` reject it
  through input-schema validation.

## v0.1.0 - planned

Initial hardening release target.

### Added

- Pure-Go SOFARPC direct generic invoke path for `direct + bolt + hessian2`.
- Six MCP tools: `sofarpc_open`, `sofarpc_target`, `sofarpc_describe`, `sofarpc_invoke`, `sofarpc_replay`, and `sofarpc_doctor`.
- Source-first Java contract scan for describe/skeleton generation.
- Trusted invoke mode when local contract information is unavailable.
- Real-invoke safety guardrails: explicit invoke opt-in, optional service allowlist, and bounded `@file` args.
- Shared target address parsing for probe and direct invoke.
- Structured errcode recovery hints for agent workflows.
