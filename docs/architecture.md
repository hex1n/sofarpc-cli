# sofarpc-cli Architecture

This document defines the pure-Go mainline architecture of `sofarpc-cli`.
It intentionally omits migration steps and compatibility concerns. The system
described here is the one the project should optimize around.

## 1. Core idea

`sofarpc-cli` is an agent-first local MCP server for SOFARPC generic invoke.
Its smallest useful unit is:

```text
service + method + paramTypes + args + target
-> build a plan
-> encode a SofaRequest
-> send one BOLT request
-> decode one SofaResponse
-> return JSON plus structured diagnostics
```

Everything else exists only to make that loop reliable for agents.

## 2. Design principles

1. **Agent-first surface.** The public API is a small MCP tool set with typed
   JSON inputs and outputs.
2. **Single visible runtime.** Users and agents interact with one binary:
   `cmd/sofarpc-mcp`. The `call` subcommand gives humans and scripts a
   one-shot invoke path over the same core pipeline and guardrails.
3. **Pure-Go invoke path.** Direct invocation is implemented in Go for
   `direct + bolt`, carrying `hessian2` (the default) or `json` content.
4. **Source-first contract guidance, mandatory execution.** `describe`
   should work from local Java sources when they exist, but invoke must remain
   usable in trusted mode without any local contract cache requirement.
5. **Project defaults are layered target config.** Target defaults live in
   project-local `.sofarpc/config.local.json` or shared
   `.sofarpc/config.json`; per-call input still wins. MCP process env remains
   only as a legacy/manual fallback, not an installation target.
6. **Structured recovery.** Errors return stable codes and next-step hints so
   agents can recover by calling another tool, not by parsing prose.

## 3. System topology

```mermaid
flowchart TB
    subgraph Client["Client"]
        Agent["Agent / MCP client"]
    end

    subgraph MCP["MCP layer · internal/mcp"]
        Server["sofarpc-mcp\ntools"]
        Sessions["SessionStore\nTTL + LRU"]
    end

    subgraph Core["Core · internal/core"]
        Workspace["workspace\nproject root"]
        Source["sourcecontract\nscan .java"]
        Target["target\nresolve + probe"]
        Contract["contract\nresolve + skeleton"]
        Invoke["invoke\nplan + execute"]
    end

    subgraph Transport["Pure-Go transport"]
        Bolt["boltclient\nBOLT v1 client"]
        Wire["sofarpcwire\nSofaRequest / SofaResponse"]
    end

    Service["SOFARPC service"]

    Agent --> Server
    Server --> Sessions
    Server --> Workspace
    Server --> Source
    Server --> Target
    Server --> Contract
    Server --> Invoke
    Invoke --> Bolt --> Wire --> Service
```

The architectural split is:

- `internal/mcp` exposes the public tool contract.
- `internal/sourcecontract` materializes contract information lazily by
  scanning project Java sources only when a tool first needs contracts.
- `internal/core` owns planning, target resolution, contract handling, and
  execution policy.
- `internal/boltclient` and `internal/sofarpcwire` own the wire protocol.
- no Java sidecar or local contract persistence is required for the mainline
  path.

## 4. Public MCP surface

The public API is intentionally small and project-scoped. Tools are the
execution surface; prompts are user-invoked workflow shortcuts that tell an
agent how to use the tools and resources safely.

| Tool | Purpose |
| --- | --- |
| `sofarpc_init_project` | Initialize `.sofarpc/config*.json` with target settings for a Java project. |
| `sofarpc_open` | Open a workspace and return project root, resolved target, capabilities, and a session id. |
| `sofarpc_target` | Resolve the effective target and probe TCP reachability when an address is available. |
| `sofarpc_describe` | Resolve overloads and build a JSON skeleton when contract information is available. Without `method` it lists the service's callable methods; without `service` it lists known services. |
| `sofarpc_invoke` | Build and execute an invocation plan. `dryRun=true` returns the plan and local preflight checks. |
| `sofarpc_replay` | Re-run a captured plan from `sessionId` (optionally a specific `planId` from the session's history) or a literal `payload`. |
| `sofarpc_doctor` | Run structured diagnostics across target, workspace state, and invoke prerequisites. |

All tools speak JSON. All tool failures use stable `errcode` values and may
include a machine-usable recovery hint.

| Prompt | Purpose |
| --- | --- |
| `sofarpc_bootstrap_project` | Safe first-project bootstrap workflow. |
| `sofarpc_dry_run_facade_call` | Standard dry-run facade invocation workflow, including optional args and invocation properties. |
| `sofarpc_diagnose_failure` | Structured errcode recovery workflow with session/plan resource guidance. |

Example:

```json
{
  "code": "target.unreachable",
  "message": "direct dial failed: ...",
  "phase": "invoke",
  "hint": {
    "nextTool": "sofarpc_target",
    "nextArgs": { "explain": true },
    "reason": "the configured target could not be reached"
  }
}
```

## 5. Configuration and target model

`sofarpc-cli` has no required project manifest. Target defaults should come
from optional project files; MCP process env is limited to global guardrails.
Target resolution is:

```text
per-call MCP input > .sofarpc/config.local.json > .sofarpc/config.json > built-in defaults
```

This is implemented by `internal/core/target.Resolve`.

### 5.1 Supported fields

Resolved target config contains:

- `mode`
- `directUrl`
- `protocol`
- `serialization`
- `uniqueId`
- `timeoutMs`
- `connectTimeoutMs`

Built-in defaults:

- `protocol = bolt`
- `serialization = hessian2`
- `timeoutMs = 3000`
- `connectTimeoutMs = 1000`

`mode` is inferred from the resolved fields:

- `directUrl != ""` -> `direct`
- otherwise -> unresolved target

The pure-Go mainline executes only `direct` targets (`bolt` with `hessian2`
or `json` serialization). `serialization` is never probed or switched
automatically: a call runs with the value the target resolved to.
Registry-based resolution is not part of the tool surface. Every entrypoint
rejects a `registryAddress`/`registryProtocol` rather than silently ignoring
it:

- the `.sofarpc` config parser rejects the key as an unknown field;
- `sofarpc-mcp setup` rejects the removed `--registry-address`/
  `--registry-protocol` flags;
- `sofarpc_invoke`, `sofarpc_replay`, and `sofarpc_init_project` reject the
  field in tool arguments with an `input.args-invalid` error (their argument
  decoders are otherwise lenient, so the retired keys are rejected explicitly);
- `sofarpc_target`/`sofarpc_describe` reject the unknown property through
  input-schema validation.

### 5.2 Setup scopes and project defaults

`sofarpc-mcp setup` has two scopes:

- `--scope=user` registers the MCP server in user-level Claude Code / Codex
  config and installs the embedded `sofarpc-invoke` skill. Existing sofarpc env
  keys are merged by default; `--replace-env` restores full replacement.
- `--scope=project` writes `.sofarpc/config.local.json` or
  `.sofarpc/config.json` in a Java project. Local config is added to the
  project's `.gitignore`; shared config never accepts real-invoke guardrails.

Per-project defaults live in `.sofarpc/config*.json`, not in user-level MCP
client env. User setup scrubs stale target and service allowlist env such as
`SOFARPC_PROJECT_ROOT`, `SOFARPC_DIRECT_URL`, and
`SOFARPC_ALLOWED_SERVICES` from the managed sofarpc entry, and the MCP
entrypoint ignores those project-specific env keys at runtime. With project
config, normal `sofarpc_invoke` requests do not need to repeat `directUrl`.
Per-call target fields exist only for explicit override. Project config does
not accept a literal `mode`; the mode is derived from the resolved `directUrl`.

### 5.3 `sofarpc_init_project`

`sofarpc_init_project` is the agent-facing equivalent of project-scope setup.
It resolves a project from `project`, `cwd`, or `sessionId`; if none is
provided, it attempts safe Java project auto-discovery from the MCP process cwd.
The tool writes either `.sofarpc/config.local.json` or `.sofarpc/config.json`
and uses the same project config serializer as the CLI only after scope is
explicit.

Auto-discovery is write-safe: no-scope calls return `projectResolution` only
and never write files, even when exactly one high-confidence candidate is found.
High-confidence evidence is an existing `.sofarpc/config*.json`, or Java build
and source markers inside a git worktree. Discovery includes candidates and
`scanTruncated` evidence so agents can retry with an explicit `project`, `cwd`,
or `sessionId`.

The tool requires at least one target setting. Callers supply any `directUrl`
explicitly. Service discovery from Java sources is available in
`sofarpc_describe`.

Local config initialization also ensures `.sofarpc/config.local.json` is
ignored by the project `.gitignore`. Existing config is not overwritten unless
`force=true` is supplied.

### 5.4 `sofarpc_target`

`sofarpc_target` is the inspection tool for target resolution. It returns:

- resolved `target`
- contributing `layers`
- project `configErrors`, if `.sofarpc/config*.json` could not be parsed
- optional `trace`
- optional `explain`
- a cheap TCP `probe`

It accepts optional `project` or `cwd` fields so diagnostics can inspect the
same project context that produced an invoke/replay failure.

The probe only checks whether a TCP connection can be opened within
`connectTimeoutMs`. It does not perform a SOFA handshake.

## 6. Workspace and session model

`sofarpc_open` establishes the working context for a project:

- resolve project root from `cwd` or `project`
- resolve the ambient target from project config and defaults
- return capabilities and a new session id

Representative output:

```json
{
  "sessionId": "ws_...",
  "projectRoot": "/abs/path",
  "target": { "mode": "direct", "directUrl": "bolt://..." },
  "capabilities": {
    "directInvoke": true,
    "describe": true,
    "replay": true
  },
  "contract": {
    "attached": true,
    "source": "sourcecontract",
    "indexedClasses": 692,
    "indexedFiles": 692,
    "parsedClasses": 0
  }
}
```

Sessions are deliberately small and disposable:

- in-memory only
- TTL 24 hours
- capacity 256
- LRU eviction
- 64 MiB aggregate retained plan JSON, evicting the oldest plans first

Each session stores:

- `id`
- `projectRoot`
- `target`
- `createdAt`
- `lastPlan`
- `plans`: a newest-first, bounded history (10 entries) of captured plans,
  each with a `planId` handle

Successful plan capture returns the `planId` in invoke diagnostics
(`sessionPlanCapture`), and the session resources expose the history
(`sofarpc://session/{sessionId}` and
`sofarpc://session/{sessionId}/plans/{planId}`). `sofarpc_replay` accepts
`planId` to re-run an older captured plan — for example to compare the last
successful call against a failing one — while plain `sessionId` replay keeps
using the most recent capture. This is enough to support `replay` and avoid
forcing the agent to respecify the same call context repeatedly.

## 7. Contract model

The contract layer exists to bridge Java method signatures into agent-editable
JSON. In the pure-Go mainline, `cmd/sofarpc-mcp` lazily builds and caches a
store per resolved project root by scanning that project's `.java` files. It
owns:

- overload resolution
- parameter and return type resolution
- JSON skeleton generation
- `@type` injection for user-defined Java objects

This logic lives in `internal/core/contract`.

### 7.1 Describe

`sofarpc_describe` uses the attached source-derived contract store to:

1. resolve matching overloads
2. pick the selected signature
3. build a JSON skeleton for agent editing

It also has two listing modes so agents can discover the surface instead of
guessing names: without `method` it lists the service's callable methods
(including inherited ones, sorted), and without `service` it lists the
method-bearing interfaces in the contract index.

Describe diagnostics include:

- `contractSource`
- `cacheHit`
- `contract.indexedClasses`
- `contract.indexedFiles`
- `contract.parsedClasses`
- `contract.indexFailures`
- `contract.parseFailures`

The source scan is best-effort:

- hidden directories are skipped
- `src/test` trees are skipped
- common build-output directories are skipped

If a workspace has no Java sources, `describe` is unavailable and invoke falls
back to trusted mode.

### 7.2 Generic Type Resolution

The source-derived contract store keeps both resolved Java types and generic
type templates. This matters for common facade patterns such as:

```java
interface BaseFacade<T> {
    Result<T> query(T request);
}

interface UserFacade extends BaseFacade<UserRequest> {}
```

The parser resolves the inherited `query` method on `UserFacade` as:

- parameter type: `com.foo.UserRequest`
- return type: `com.foo.Result<com.foo.UserRequest>`

Class-level and method-level generic bounds are also resolved conservatively.
For a method such as `<T extends BaseRequest> Result<T> query(T request)`,
`describe` renders a `BaseRequest` skeleton while preserving the template
metadata needed for later substitutions.

### 7.3 Overload Selection

Overload resolution is intentionally conservative:

1. exact `paramTypes` match wins
2. if no exact match exists, assignable match is allowed
3. if assignable matching selects more than one overload, resolution stays
   ambiguous

Assignable matching is only used to pick the overload. The invoke plan still
uses the declaring method's erased JVM signature on the wire. The source
contract continues to supply the types used for argument normalization. If the
caller passes an explicit subtype payload with `@type`, argument normalization
keeps that subtype payload while sending the declared method signature.

### 7.4 Trusted mode

If contract information is unavailable, invoke still works as long as the
caller provides:

- `service`
- `method`
- `types`
- `args`

In trusted mode:

- no overload disambiguation happens
- no skeleton is generated
- `contractSource` is marked as trusted

Trusted mode is important because execution is the core feature; contract
guidance is an optimization layer on top of it.

## 8. Invoke pipeline

Invoke is split into two phases:

1. plan building
2. plan execution

Both are owned by `internal/core/invoke`.

### 8.1 Plan building

`BuildPlan` merges:

- target resolution
- contract resolution, if contract information exists
- argument normalization
- invoke-level fields such as `version` and `targetAppName`
- gateway-carried `invocationProperties`, with per-call input overriding
  `.sofarpc/config.local.json` and `.sofarpc/config.json`

The plan is the stable unit shared by:

- `sofarpc_invoke`
- `sofarpc_replay`
- dry-run output

Facade-backed plan building performs contract-aware argument normalization before
execution:

- DTO objects are upgraded to canonical `{"@type":"..."}` payloads
- nested DTOs and `List<DTO>` / `Map<String, V>` values are normalized
  recursively
- common numeric Java types such as `BigDecimal` and `BigInteger` are wrapped
  into typed-object form
- Bare integer JSON values outside JavaScript's safe-integer range are rejected
  at the plan boundary; callers must use a decimal string or explicit Java
  `Long` wrapper so the original identifier cannot be rounded by the MCP host.
- enum constants are wrapped into SOFA's canonical enum object shape,
  `{"@type":"com.foo.Status","name":"ACTIVE"}`, so `GenericUtils` can realize
  them into Java enum constants

This is semantic normalization: it produces replayable JSON-like canonical
payloads. Wire preparation is a separate `internal/sofarpcwire` step that turns
those canonical payloads into Hessian-ready Java collection/object adapters.

Trusted mode deliberately skips semantic normalization. In trusted mode the
caller owns the exact Java payload shape.

A plan built for a `json` target uses a different canonical shape, because the
provider binds JSON to the declared parameter types and cannot be told which
class to build:

- objects carry no `@type`, and an enum is its constant name
- an explicit `@type` naming a subtype of the declared type is rejected, as is
  a project class named in a slot declared `Object`; tags that name no class
  to build (`java.lang.Object`, a wildcard, a map implementation) are dropped
- the `java.lang.Long`, `java.math.BigInteger` and `java.math.BigDecimal`
  wrappers stay in the plan and are folded when the request is encoded: the
  first two into number literals, `BigDecimal` into a string, since the
  provider reads a fractional number through a double
- trusted mode drops `@type` from objects and keeps the wrappers; with no
  contract an enum cannot be told from an object, so the caller passes the
  constant name

See [ADR 0004](adr/0004-bolt-json-serialization.md).

Session capture is an MCP-layer retention step after plan building; it does not
change the plan itself.

Key plan fields:

- `service`
- `method`
- `paramTypes`
- `returnType`
- `args`
- `version`
- `targetAppName`
- `invocationProperties`
- `target`
- `overloads`
- `selected`
- `contractSource`
- `targetLayers`
- `argSource`

### 8.2 Execution rule

The pure-Go mainline supports one transport with two content codecs:

- `mode = direct`
- `protocol = bolt`
- `serialization = hessian2` or `json`

If a call does not fit that shape, it is outside the mainline architecture
described here.

With `json` the provider finds the method by name alone and refuses a void
method, so execution rejects a contract-resolved plan whose method name is
overloaded or whose return type is `void`. A trusted plan carries no contract
and is not checked.

`tr://` selects TR explicitly. Preflight and execution reject that scheme
before dialing, including when `protocol` is `bolt`. The separate TCP
reachability probe checks whether the port is reachable.

`Execute` validates the plan schema, service/method identity, target mode,
argument arity, and supported transport shape before touching the wire layer.

### 8.3 Execution policy

Non-dry-run invoke and replay share one execution policy owned by
`internal/core/invoke`. MCP reads the `SOFARPC_*` environment and adapts it into
that policy; the guardrail decisions are not implemented in the tool handlers.

The policy controls:

- real invoke opt-in via `SOFARPC_ALLOW_INVOKE`
- direct target override rules via `SOFARPC_ALLOW_TARGET_OVERRIDE`
- direct host allowlisting via `SOFARPC_ALLOWED_TARGET_HOSTS`
- rejection of invalid project target config before execution

Existing top-level `allowedServices` values are accepted for config
compatibility and ignored by the execution policy. Profile edits preserve
the legacy field on disk.

For invoke and replay dry runs, `preflight` reports policy and executable-plan
checks separately as `policyError` and `executionError`. The dry run returns
the generated or extracted plan even when these checks reject it.
`preflight.ready` covers local checks. TCP reachability, baggage environment
resolution, and wire encoding are checked separately.

### 8.4 Sequence

```mermaid
sequenceDiagram
    autonumber
    participant A as Agent
    participant M as MCP tool
    participant P as core/invoke.BuildPlan
    participant D as core/invoke.Execute
    participant B as boltclient
    participant W as sofarpcwire
    participant S as SOFARPC service

    A->>M: sofarpc_invoke
    M->>P: build plan
    P-->>M: plan
    alt Dry run
        M->>M: check policy and plan locally
        M-->>A: plan and preflight
    else Execute
        M->>D: execute plan after policy checks
        D->>W: construct and encode SofaRequest
        W->>B: send encoded payload
        B->>S: write BOLT request
        S-->>B: BOLT response frame
        B-->>W: correlated response payload
        W-->>D: decoded result and transport details
        D-->>M: outcome
        M-->>A: result with diagnostics or errcode
    end
```

### 8.5 Transport responsibilities

`internal/boltclient` owns:

- BOLT v1 request framing
- request/response correlation
- low-level socket I/O
- transport-level timeouts

`internal/sofarpcwire` owns:

- `SofaRequest` construction
- generic invoke payload encoding
- `targetServiceUniqueName = service:version[:uniqueId]`
- SOFA header fields such as method name, target service, generic type, and
  optional target app
- SOFARPC request baggage encoding as
  `SofaRequest.requestProps["rpc_req_baggage"]`, which downstream Java code can
  read through `RpcInvokeContext.getRequestBaggage(...)` when provider baggage
  is enabled
- SOFATracer trace-context encoding as
  `SofaRequest.requestProps["rpc_trace_context"]`, carrying `sofaTraceId`,
  `sofaRpcId`, `samp`, and the caller identity in SOFATracer's own
  `TraceIdGenerator` format. A provider running SOFATracer adopts that trace id
  for its server span (`RpcSofaTracer.serverReceived`), so the id reported back
  to the agent is the one to search provider logs by. Providers without
  SOFATracer carry the map and ignore it.
- `SofaResponse` decoding into JSON-friendly data, in two views: the full view
  keeps each Java object as `{type, fields, fieldNames}`; the compact view
  drops the wrappers and turns `BigDecimal`, `BigInteger` and longs outside
  JavaScript's safe range into decimal strings. The decoder gives Java objects
  and typed maps their own Go types, so the compact view never unwraps a
  business `Map` whose keys look like a wrapper (ADR 0005)
- the `json` content codec: a request whose content is the argument values
  alone, with the trace context and request baggage flattened into BOLT header
  keys (`rpc_trace_context.<key>`, `rpc_req_baggage.<key>`) and no
  generic-invoke markers; and a response read from its bare value plus the
  `sofa_head_response_error` header
- choosing the response decoder by the codec the response frame declares: a
  provider answers a JSON request in JSON, but reports a remoting-layer failure
  as a Hessian-encoded exception; it never answers a Hessian request in JSON,
  so that pairing is rejected

A JSON response carries no Java type names. An integer outside JavaScript's
safe range, and a decimal a double would read as a different value, is
returned as its decimal string; an error is the provider's
message only, without the exception class or stack trace.

Direct-path diagnostics include:

- `transport`
- `target`
- `dialTarget`
- `requestId`
- `traceId`
- `stage`
- `requestState`
- `requestCodec`
- `requestClass`
- `targetServiceUniqueName`
- `responseStatus`
- `responseClass`
- `responseCodec`
- `responseContentLength`

An attempt can report a stage, request state, and trace ID even if invocation
fails. `request-written` means the local socket accepted the full request.
Each execution generates a new trace when it reaches the transport. MCP
invoke and replay errors surface the error code, phase, available transport
details, and applicable diagnostic hint in the first text block.

This is the core runtime path the project should continue to harden.

## 9. Replay and diagnostics

### 9.1 Replay

`sofarpc_replay` exists so an agent can re-run a call without rebuilding the
arguments or target context.

Input is exactly one of:

- `sessionId`, optionally with `planId` to select an older plan from the
  session's captured history instead of the most recent one
- `payload`

`payload` is either a serialized invoke plan or a structured dry-run output
object containing `plan`. Replay is not a separate protocol; it is the same
execution path as invoke after plan building is skipped.

Replay validates the captured plan schema, service/method identity, target
mode, and `paramTypes` / `args` arity before any execution policy or transport
step runs.

`dryRun=true` lets callers inspect captured plans. Plans with generated
argument placeholders require explicit arguments before execution. Capture a
new plan with explicit arguments to replay a template. An older archive
that recorded a substituted inherited generic signature may also require
re-planning.

### 9.2 Error model

`internal/errcode` defines stable error groups:

- `input.*`
- `target.*`
- `contract.*`
- `workspace.*`
- `runtime.*`

Representative codes:

- `target.missing`
- `target.unreachable`
- `contract.method-not-found`
- `workspace.facade-not-configured`
- `runtime.deserialize-failed`
- `runtime.rejected`

The important property is not only stable codes, but stable recovery hints.

### 9.3 `sofarpc_doctor`

`sofarpc_doctor` is the catch-all diagnostic tool. It should answer:

- is the target configuration valid
- is the target reachable
- is the current workspace sufficiently specified for describe or trusted-mode invoke
- is the current workspace/session state usable for invoke or replay
- is real invoke allowed by execution policy and compatible with the resolved
  direct transport shape
- are invocation-property declarations valid and are their env references
  present; remote `invoke.baggage.enable` remains a service-side prerequisite

Each check returns:

- `name`
- `ok`
- `detail`
- optional `nextStep`

This gives agents a deterministic escalation path when invoke cannot proceed.

## 10. Directory map

```text
cmd/
  sofarpc-mcp/           MCP entrypoint
  spike-invoke/          direct-transport validation CLI
internal/
  boltclient/            pure-Go BOLT client
  sofarpcwire/           SofaRequest / SofaResponse encoding
  sourcecontract/        Java source scan -> contract store
  errcode/               stable error codes + recovery hints
  mcp/                   tool registration + handlers
  core/
    workspace/           project root resolution
    target/              precedence chain + TCP probe
    contract/            overload resolution + skeleton generation
    invoke/              plan building + execution
  javatype/              Java type classification helpers
docs/
  architecture.md        this document
```

## 11. Non-goals

The pure-Go mainline deliberately does not include:

- a required repo-local project manifest beyond optional `.sofarpc/` target defaults
- a local contract persistence format as an architectural prerequisite
- a larger MCP tool surface for every sub-step
- invoke modes that need Java classes on the caller's side
- pure-Go registry resolution
- durable session storage

Those are outside the architecture contract described here.
