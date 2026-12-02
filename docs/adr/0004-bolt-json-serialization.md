# ADR 0004: JSON Serialization on the Direct BOLT Path

Date: 2026-12-02

Status: accepted

## Context

The pure-Go invoke path executed one shape only: `direct + bolt + hessian2`.
Some providers are called with SOFARPC's Jackson serializer instead, registered
as `json` with code `12`. The tool must reach them without a Java runtime, and
it is used against more than one SOFARPC version, so the design cannot assume
the versions found on any one machine.

How the provider handles a JSON request differs from Hessian in ways that
change what a caller can ask for. These were read from the upstream sources
(`v5.5.0` to `v5.14.3`) and confirmed by running the wire fixtures against
real SOFARPC releases (see Verification):

- The BOLT codec byte selects the serializer. The content holds only the
  argument values; the service and method come from the BOLT header
  (`sofa_head_target_service`, `sofa_head_method_name`).
- The provider finds the method by name through reflection and binds the JSON
  to the declared parameter types. The caller's `paramTypes` are not sent, and
  an argument cannot name its own Java class.
- Trace context and request baggage travel as flattened header keys
  (`rpc_trace_context.<key>`, `rpc_req_baggage.<key>`).
- A response is the return value alone, with no type information. A framework
  error and a thrown business exception are both a bare message string, marked
  by `sofa_head_response_error=true` in the header.
- A failure the provider's remoting layer reports (the request could not be
  decoded, the result could not be encoded, the thread pool is full) is a
  Hessian-encoded exception with codec `1`, even though the request was JSON.

## Decision

Add `json` as a second content codec on the same direct BOLT transport.

- **Selection.** The existing `serialization` target field selects it, through
  project config, a profile or `SOFARPC_SERIALIZATION`; a call has no
  serialization field of its own, and a saved plan keeps the serialization it
  was shaped for. `hessian2`
  stays the default. Nothing probes the provider and nothing falls back from
  one codec to the other: resending is a second execution of a call that may
  have side effects, and the two codecs do not mean the same thing.
- **Request.** No arguments send `[]`, one argument sends the bare value,
  several send a JSON array. The header carries the service, method, trace and
  baggage. The generic-invoke markers are not sent: to the provider this is an
  ordinary typed call, while the caller still needs no Java classes.
- **Argument shape.** A plan built for a `json` target has no `@type` on
  objects and renders an enum as its constant name. An explicit `@type` naming
  a subtype of the declared type is rejected, because the provider would build
  the declared type and report success; so is a project class named in a slot
  declared `Object`, where Jackson builds a map. Tags that name no class to
  build (`java.lang.Object`, a wildcard, a map implementation) are dropped.
  An enum given as an object without its `name` is rejected. Exact-number
  wrappers stay in the
  plan: a `java.lang.Long` or `java.math.BigInteger` wrapper becomes a number
  literal on the wire, a `java.math.BigDecimal` wrapper becomes a string. The
  provider reads the body into a JSON tree first, and a tree holds a
  fractional number as a double, so a decimal sent as a number loses its scale
  and, past double precision, its digits.
- **Response.** Content is decoded by the codec the response frame declares,
  not the one the request used; a JSON response to a Hessian request is
  rejected, since a provider never answers that way. An integer outside
  JavaScript's safe range is
  returned as its decimal string, not as a `java.lang.Long` wrapper: JSON does
  not say whether the value was a `long` or a `BigInteger`, and a string does
  not invent a type. A decimal that a double would read as a different value
  (a long `BigDecimal`, or one past the double range) is returned as its
  string too; `0.1` or `1000.50`, which a double reads back unchanged, stay
  numbers.
- **Methods JSON cannot dispatch.** When the plan was resolved from a contract,
  execution rejects an overloaded method name and a `void` method. The
  provider picks an overload by name alone, in an order reflection does not
  guarantee, and refuses a void method before running it. A trusted plan
  carries no contract and is not checked.
- **Version differences** are not handled by reading a version. Before the
  call, the contract checks above apply. After it, the BOLT status tells the
  caller which side of the provider's serializer failed: a request it could
  not decode did not run, a result it could not encode already did.

## Consequences

- `docs/architecture.md` listed "non-generic invoke modes" as a non-goal. A
  JSON call is not a generic invoke on the wire, but it keeps the property that
  non-goal protected: the caller supplies no Java classes. The non-goal now
  reads "invoke modes that need Java classes on the caller's side".
- ADR 0001 said `contentHex` always stores Hessian content. Fixtures now carry
  an optional `codec` and, for JSON, the BOLT header (`headerHex`), because a
  JSON request cannot be decoded without it.
- JSON loses things Hessian keeps, and callers have to know: the exception
  class and stack trace, polymorphic arguments, overloaded and void methods,
  and Java type names in the result. Property names follow Jackson's bean
  rules, which usually but not always match the field names the contract index
  reads.
- Without a contract an enum cannot be told from an object, so a trusted JSON
  call passes an enum as its constant name.
- A JSON request carries invocation properties in the BOLT header, whose
  length field is 16 bits and is read by BOLT's Java decoder as a signed
  short (bolt 1.4.6 to 1.6.10). A header past 32767 bytes is rejected before
  sending; the provider would otherwise skip the header and misread the
  frame.

## Provider version differences

| Behavior | Versions |
|---|---|
| `json` serializer exists | from 5.5.0 |
| More than one parameter | from 5.6.5; earlier versions accept one |
| Parameters typed as `List`, `Map` or another interface; a single list parameter | from 5.7.1; 5.6.5 to 5.7.0 look the method up by the argument's runtime class and do not find it |
| Generic return types | from 5.7.2 |
| A `null` return value or `null` error message | from 5.9.0; earlier versions fail to encode it after the method has run |

## Verification

The Java fixture project decodes the Go-produced JSON request, header and
content together, through `SofaRpcSerialization`, the bridge a provider uses,
and encodes JSON responses the same way for Go to decode. Run on 2026-12-02:

| SOFARPC | Go request decoded by Java | Java responses decoded by Go |
|---|---|---|
| 5.5.9 | rejected: one parameter only | pass |
| 5.6.5 | decoded; method signature uses runtime classes | pass |
| 5.7.6, 5.8.0 | pass | pass; `null` return not encodable |
| 5.9.1, 5.13.1, 5.14.3 | pass | pass, including a `null` return |

No call has been made to a live provider with `json`, and the enterprise
SOFARPC distribution has not been run through the fixtures.
