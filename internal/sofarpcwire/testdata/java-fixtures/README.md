# Java SOFARPC Wire Fixtures

This project generates Java-produced `response-content` fixtures and verifies
Go-produced `request-content` fixtures with the real SOFARPC/Hessian runtime.

The default SOFARPC baseline is defined in `pom.xml` as `sofarpc.version`.
Override it for company/project compatibility checks:

```sh
mvn -q -Dsofarpc.version=5.4.0 package
mvn -q -Dsofarpc.version=5.4.0 dependency:build-classpath -Dmdep.outputFile=target/classpath.txt
java -cp "target/classes:$(cat target/classpath.txt)" com.example.WireFixtureVerifier ../golden
```

The repository helper wraps the same sequence and also runs the Go golden
fixture gate:

```sh
bash scripts/verify-wire-fixtures.sh
bash scripts/verify-wire-fixtures.sh --sofarpc-version 5.8.0
```

To regenerate the committed baseline fixtures:

```sh
go run ../go-fixtures
mvn -q package
mvn -q dependency:build-classpath -Dmdep.outputFile=target/classpath.txt
java -cp "target/classes:$(cat target/classpath.txt)" com.example.WireFixtureGenerator ../golden
java -cp "target/classes:$(cat target/classpath.txt)" com.example.WireFixtureVerifier ../golden
```

JSON serialization fixtures go through the same commands. The generator and
verifier run them through `SofaRpcSerialization` with the BOLT header and
content together, and skip them on a SOFARPC version that has no `json`
serializer. On Windows, join the classpath with `;` instead of `:`.

For a version matrix, generate into a temporary directory, run both Java and Go
checks against that directory, and keep only the baseline fixtures committed.
