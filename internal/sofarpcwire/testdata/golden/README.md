# SOFARPC wire golden fixtures

Drop SOFARPC/Hessian wire fixtures here as `*.json`. These fixtures are the
default Go test gate for Java wire compatibility.

`contentHex` is always the Hessian payload inside the BOLT frame, not the full
BOLT frame.

## Fixture shape

```json
{
  "name": "response-success-bigdecimal",
  "description": "Captured from the Java fixture generator",
  "kind": "response-content",
  "contentHex": "4f...",
  "want": {
    "isError": false,
    "appResponseType": "com.example.Result",
    "appResponseJson": {
      "type": "com.example.Result",
      "fields": {
        "success": true
      }
    }
  }
}
```

Supported `kind` values:

- `request-content`: Go-produced `SofaRequest` Hessian content. The Go test
  validates fixture schema and committed coverage; the Java verifier decodes it
  and checks semantic expectations.
- `response-content`: Java-produced `SofaResponse` or throwable Hessian
  content. The Go test decodes it with `DecodeResponse` and checks semantic
  expectations. `want.appResponseJson` is matched as a semantic subset of the
  decoded Go tree, so fixtures can lock important fields without depending on
  every Java runtime implementation detail.

The Go test fails when no JSON fixtures are present, when either required kind
is missing, when `contentHex` is empty, or when an unknown field/kind appears.

## JSON serialization fixtures

A fixture with `"codec": "json"` holds content for SOFARPC's Jackson
serializer instead of Hessian. `headerHex` is the BOLT header in its wire
encoding: a JSON request names its service and method there and carries the
trace context and request baggage as `<name>.<key>` entries, and a JSON
response sets `sofa_head_response_error` there.

- `request-content`: the Java verifier decodes header and content together
  through `SofaRpcSerialization`, the bridge a provider uses, and compares the
  service, method, parameter signature, `want.requestBaggage`,
  `want.traceContext` and `want.realizedArgsJson`.
- `response-content`: the Go test decodes the frame and compares
  `want.isError`, `want.errorMsg` and, for a success, `want.resultJson`. The
  comparison is exact, because a JSON result has no Java type names to
  tolerate.

The committed fixtures must include a JSON request and a JSON response. A run
against another directory (`SOFARPCWIRE_GOLDEN_DIR`) checks whatever that
SOFARPC version produced: versions before 5.5.0 have no JSON serializer, and
versions before 5.9.0 cannot encode a `null` return, so
`response-json-null.json` exists only for later versions.

## Request fixture example

```json
{
  "name": "request-dto-bigdecimal-list",
  "description": "Go request content decoded by the Java verifier",
  "kind": "request-content",
  "contentHex": "4f...",
  "want": {
    "service": "com.example.FixtureFacade",
    "method": "query",
    "paramTypes": ["com.example.FixtureRequest"],
    "targetServiceUniqueName": "com.example.FixtureFacade:1.0",
    "requestBaggage": {
      "route": "blue",
      "tenant": "dev"
    },
    "argsJson": [
      {
        "type": "com.example.FixtureRequest",
        "fields": {
          "amount": {
            "type": "java.math.BigDecimal",
            "value": "1000.5"
          }
        }
      }
    ],
    "realizedArgsJson": [
      {
        "type": "com.example.FixtureRequest",
        "fields": {
          "status": "ACTIVE"
        }
      }
    ]
  }
}
```

## Response fixture example

```json
{
  "name": "response-success-dto",
  "description": "Java response content decoded by Go",
  "kind": "response-content",
  "contentHex": "4f...",
  "want": {
    "isError": false,
    "appResponseType": "com.example.FixtureResult",
    "appResponseJson": {
      "type": "com.example.FixtureResult",
      "fields": {
        "message": "ok",
        "success": true
      }
    }
  }
}
```

## Error response fixture example

```json
{
  "name": "response-error",
  "description": "Java SofaResponse error decoded by Go",
  "kind": "response-content",
  "contentHex": "4f...",
  "want": {
    "isError": true,
    "errorMsg": "fixture error"
  }
}
```

## Remote exception fixture example

```json
{
  "name": "response-remote-exception",
  "description": "Java throwable content decoded by Go as a remote exception",
  "kind": "response-content",
  "contentHex": "4f...",
  "want": {
    "isError": true,
    "errorMsg": "fixture remote failure",
    "appResponseType": "java.lang.IllegalStateException",
    "remoteExceptionType": "java.lang.IllegalStateException"
  }
}
```

Keeping these fixtures Java-backed is intentional: they prove compatibility
beyond Go encoder/decoder round trips.

## Regeneration and version matrix

Committed fixtures use the repository's baseline Java fixture version. Company
projects may run different SOFARPC versions, so the Java fixture project accepts
`-Dsofarpc.version=...` for manual compatibility checks.

Use the repo helper for the baseline and local matrix:

```sh
bash scripts/verify-wire-fixtures.sh
bash scripts/verify-wire-fixtures.sh --matrix 5.4.0,5.7.6,5.8.0
```

For matrix runs, generate fixtures into a temporary directory and point the Go
test at it with `SOFARPCWIRE_GOLDEN_DIR`. Do not commit duplicate fixture files
for every supported SOFARPC version unless a version-specific behavior needs a
documented fixture.
