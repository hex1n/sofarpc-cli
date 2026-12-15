package mcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
	"github.com/hex1n/sofarpc-cli/internal/core/contract"
	coreinvoke "github.com/hex1n/sofarpc-cli/internal/core/invoke"
	"github.com/hex1n/sofarpc-cli/internal/core/target"
	"github.com/hex1n/sofarpc-cli/internal/errcode"
	"github.com/hex1n/sofarpc-cli/internal/javamodel"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestInvoke_DryRunReturnsPlan(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}, ReturnType: "java.lang.String"},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":       "com.foo.Svc",
		"method":        "doThing",
		"version":       "2.0",
		"targetAppName": "demo-app",
		"directUrl":     "bolt://host:12200",
		"dryRun":        true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan == nil {
		t.Fatal("plan should be populated")
	}
	if out.Plan.Target.Mode != target.ModeDirect {
		t.Fatalf("plan.target.mode: got %q", out.Plan.Target.Mode)
	}
	if out.Plan.ArgSource != "skeleton" {
		t.Fatalf("argSource: got %q", out.Plan.ArgSource)
	}
	if out.Plan.Version != "2.0" {
		t.Fatalf("version: got %q want 2.0", out.Plan.Version)
	}
	if out.Plan.TargetAppName != "demo-app" {
		t.Fatalf("targetAppName: got %q want demo-app", out.Plan.TargetAppName)
	}
}

func TestInvoke_DryRunRedactsInvocationPropertyEnv(t *testing.T) {
	t.Setenv("SOFARPC_AUTH_TOKEN", "secret-token")
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}, ReturnType: "java.lang.String"},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://host:12200",
		"dryRun":    true,
		"invocationProperties": map[string]any{
			"authToken": map[string]any{"env": "SOFARPC_AUTH_TOKEN"},
			"tenant":    map[string]any{"value": "dev"},
		},
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan == nil {
		t.Fatal("plan should be populated")
	}
	auth := out.Plan.InvocationProperties["authToken"]
	if auth.Env != "SOFARPC_AUTH_TOKEN" || !auth.Redacted || auth.Value != nil {
		t.Fatalf("authToken should be a redacted env reference: %+v", auth)
	}
	body, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal output: %v", err)
	}
	if bytes.Contains(body, []byte("secret-token")) {
		t.Fatalf("dry-run output leaked env value: %s", body)
	}
}

func TestInvoke_UnsupportedTargetSurfacesInvocationRejected(t *testing.T) {
	t.Setenv(envAllowInvoke, "true")
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}, ReturnType: "java.lang.String"},
			},
		},
	)
	// A resolved direct target with a non-bolt protocol is the only remaining
	// "resolved but unexecutable" shape now that registry is retired.
	out := callInvoke(t, Options{
		Contract: store,
		TargetSources: target.Sources{
			Env: target.Config{DirectURL: "bolt://host:12200", Protocol: "tr3"},
		},
	}, map[string]any{
		"service": "com.foo.Svc",
		"method":  "doThing",
		"args":    []any{"hello"},
	})
	if out.Error == nil || out.Error.Code != errcode.InvocationRejected {
		t.Fatalf("expected InvocationRejected, got %+v", out.Error)
	}
	if out.Plan == nil {
		t.Fatal("plan should still be attached on InvocationRejected")
	}
}

func TestInvoke_TimeoutStillReportsTraceId(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}, ReturnType: "java.lang.String"},
			},
		},
	)
	directURL, stop := fakeDeafDirectServer(t)
	defer stop()
	project := t.TempDir()
	t.Setenv(envAllowInvoke, "true")
	writeInvokeProfile(t, project, directURL, "hessian2")
	body, err := json.Marshal(map[string]any{
		"project":   project,
		"profile":   "test",
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"args":      []any{"hello"},
		"timeoutMs": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, result := callInvokeResult(t, Options{
		Contract: store,
	}, body)
	if out.Error == nil || out.Error.Code != errcode.InvocationTimeout {
		t.Fatalf("expected InvocationTimeout, got %+v", out.Error)
	}
	// A timed-out request most likely did reach the provider, so the id
	// has to survive to the tool output on the error path too.
	traceID, _ := out.Diagnostics["traceId"].(string)
	if traceID == "" {
		t.Fatalf("expected traceId in diagnostics on the timeout path, got %+v", out.Diagnostics)
	}
	first, ok := result.Content[0].(*sdkmcp.TextContent)
	if !result.IsError || !ok {
		t.Fatalf("expected plain text MCP error, got %+v", result)
	}
	projectJSON, _ := json.Marshal(project)
	for _, field := range []string{"runtime.timeout", "phase=invoke", "stage=read", "requestState=request-written", "traceId=" + traceID, "nextTool=sofarpc_doctor", `"profile":"test"`, `"project":` + string(projectJSON)} {
		if !strings.Contains(first.Text, field) {
			t.Errorf("first text block missing %q: %s", field, first.Text)
		}
	}
}

func TestInvoke_DryRunPreflightSeparatesPlanFromExecution(t *testing.T) {
	t.Setenv(envAllowInvoke, "true")
	t.Setenv(envAllowTargetOverride, "false")
	t.Setenv(envAllowedTargetHosts, "")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	directURL := "bolt://" + listener.Addr().String()
	for _, tc := range []struct {
		name, serialization, override   string
		policyBlocked, executionBlocked bool
	}{
		{name: "supported", serialization: "hessian2"},
		{name: "json serialization", serialization: "json"},
		{name: "unsupported serialization", serialization: "protobuf", executionBlocked: true},
		{name: "target override", serialization: "hessian2", override: "bolt://127.0.0.1:1", policyBlocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := t.TempDir()
			writeInvokeProfile(t, project, directURL, tc.serialization)
			input := map[string]any{
				"project": project, "profile": "test", "service": "com.example.UnknownFacade",
				"method": "ping", "types": []string{}, "args": []any{}, "trusted": true, "dryRun": true,
			}
			if tc.override != "" {
				input["directUrl"] = tc.override
			}
			out := callInvoke(t, Options{}, input)
			if !out.Ok || out.Error != nil || out.Plan == nil || out.Result != nil {
				t.Fatalf("expected usable plan: %+v", out)
			}
			check := out.Preflight
			if check == nil || check.Ready != (!tc.policyBlocked && !tc.executionBlocked) ||
				(check.PolicyError != nil) != tc.policyBlocked || (check.ExecutionError != nil) != tc.executionBlocked {
				t.Fatalf("unexpected preflight: %+v", check)
			}
			for _, err := range []*errcode.Error{check.PolicyError, check.ExecutionError} {
				if err != nil && (err.Code != errcode.InvocationRejected || err.Hint == nil || err.Hint.NextArgs["profile"] != "test" || err.Hint.NextArgs["project"] != project) {
					t.Errorf("incorrect target diagnostic: %+v", err.Hint)
				}
			}
		})
	}
	tcp := listener.(*net.TCPListener)
	if err := tcp.SetDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	conn, err := tcp.Accept()
	if err == nil {
		conn.Close()
		t.Fatal("dry-run made a TCP connection")
	}
	if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatalf("checking dry-run TCP activity: %v", err)
	}
}

func writeInvokeProfile(t *testing.T, project, directURL, serialization string) {
	t.Helper()
	config := filepath.Join(project, ".sofarpc")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"profiles": map[string]any{
			"test": map[string]any{"directUrl": directURL, "serialization": serialization},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "config.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInvoke_RejectsRetiredRegistryField(t *testing.T) {
	for _, key := range []string{"registryAddress", "registryProtocol"} {
		t.Run(key, func(t *testing.T) {
			out := callInvoke(t, Options{}, map[string]any{
				"service": "com.foo.Svc",
				"method":  "doThing",
				key:       "zookeeper://host:2181",
			})
			if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
				t.Fatalf("a retired registry field must be rejected, not silently dropped: %+v", out.Error)
			}
			if !strings.Contains(out.Error.Message, key) {
				t.Fatalf("error should name the retired field %q: %+v", key, out.Error)
			}
			if out.Ok {
				t.Fatal("invoke must not proceed when a retired registry field is sent")
			}
		})
	}
}

func TestInvoke_DirectTransportRoundTripSetsOkAndResult(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.example.demo.ExampleFacade",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{
					Name:       "query",
					ParamTypes: []string{"com.example.demo.ExampleRequest"},
					ReturnType: "com.example.demo.Result",
				},
			},
		},
	)
	appResponse := sofarpcwire.NormalizeArgs([]any{
		map[string]any{
			"@type":   "com.example.demo.Result",
			"success": true,
			"message": "ok",
		},
	})[0]
	responseBytes, err := sofarpcwire.BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	directURL, stop := fakeDirectServer(t, responseBytes)
	defer stop()

	out := callInvoke(t, Options{
		Contract: store,
		TargetSources: target.Sources{
			Env: target.Config{DirectURL: directURL},
		},
	}, map[string]any{
		"service":       "com.example.demo.ExampleFacade",
		"method":        "query",
		"version":       "2.0",
		"targetAppName": "demo-app",
		"args": []any{
			map[string]any{
				"@type": "com.example.demo.ExampleRequest",
				"id":    float64(1001),
				"items": []any{float64(1001)},
			},
		},
		"view": "full",
	})
	if !out.Ok {
		t.Fatalf("expected Ok=true, got error=%+v diagnostics=%+v", out.Error, out.Diagnostics)
	}
	if transport, _ := out.Diagnostics["transport"].(string); transport != coreinvoke.DirectTransportName {
		t.Fatalf("transport: got %q want %q", transport, coreinvoke.DirectTransportName)
	}
	if got, _ := out.Diagnostics["targetServiceUniqueName"].(string); got != "com.example.demo.ExampleFacade:2.0" {
		t.Fatalf("targetServiceUniqueName: got %q", got)
	}
	// traceId is what an agent searches provider logs by, so it has to
	// survive the diagnostics wrapping into the tool output.
	if traceID, _ := out.Diagnostics["traceId"].(string); traceID == "" {
		t.Fatalf("expected traceId in invoke diagnostics, got %+v", out.Diagnostics)
	}
	result, ok := out.Result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", out.Result)
	}
	if got := result["type"]; got != "com.example.demo.Result" {
		t.Fatalf("result.type: got %#v", got)
	}
	fields, ok := result["fields"].(map[string]any)
	if !ok {
		t.Fatalf("result.fields type = %T", result["fields"])
	}
	if got, ok := fields["success"].(bool); !ok || !got {
		t.Fatalf("result.fields.success = %#v", fields["success"])
	}
}

func TestInvoke_DirectTransportRendersMapWithTypedObjectValues(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.example.demo.RankingListFacade",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{
					Name:       "rankingList",
					ParamTypes: []string{"java.lang.String"},
					ReturnType: "com.example.demo.Result",
				},
			},
		},
	)
	appResponse := sofarpcwire.NormalizeArgs([]any{
		map[string]any{
			"@type":   "com.example.demo.Result",
			"success": true,
			"rankVo": map[string]any{
				"@type": "com.example.demo.RankVo",
				"rankTypeConfigMap": map[string]any{
					"daily": map[string]any{
						"@type":    "com.example.demo.RankTypeConfig",
						"rankType": "daily",
						"title":    "Daily Ranking",
					},
				},
			},
		},
	})[0]
	responseBytes, err := sofarpcwire.BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	directURL, stop := fakeDirectServer(t, responseBytes)
	defer stop()

	out := callInvoke(t, Options{
		Contract: store,
		TargetSources: target.Sources{
			Env: target.Config{DirectURL: directURL},
		},
	}, map[string]any{
		"service": "com.example.demo.RankingListFacade",
		"method":  "rankingList",
		"args":    []any{"request"},
		"view":    "full",
	})
	if !out.Ok {
		t.Fatalf("expected Ok=true, got error=%+v diagnostics=%+v", out.Error, out.Diagnostics)
	}

	result, ok := out.Result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", out.Result)
	}
	fields, ok := result["fields"].(map[string]any)
	if !ok {
		t.Fatalf("result.fields type = %T", result["fields"])
	}
	rankVo, ok := fields["rankVo"].(map[string]any)
	if !ok {
		t.Fatalf("rankVo type = %T", fields["rankVo"])
	}
	rankFields, ok := rankVo["fields"].(map[string]any)
	if !ok {
		t.Fatalf("rankVo.fields type = %T", rankVo["fields"])
	}
	configs, ok := rankFields["rankTypeConfigMap"].(map[string]any)
	if !ok {
		t.Fatalf("rankTypeConfigMap type = %T", rankFields["rankTypeConfigMap"])
	}
	entries, ok := configs["entries"].(map[string]any)
	if !ok {
		t.Fatalf("rankTypeConfigMap.entries type = %T", configs["entries"])
	}
	daily, ok := entries["daily"].(map[string]any)
	if !ok {
		t.Fatalf("daily config type = %T", entries["daily"])
	}
	if got := daily["type"]; got != "com.example.demo.RankTypeConfig" {
		t.Fatalf("daily.type = %#v", got)
	}
	dailyFields, ok := daily["fields"].(map[string]any)
	if !ok {
		t.Fatalf("daily.fields type = %T", daily["fields"])
	}
	if got := dailyFields["rankType"]; got != "daily" {
		t.Fatalf("daily.fields.rankType = %#v", got)
	}
	if got := dailyFields["title"]; got != "Daily Ranking" {
		t.Fatalf("daily.fields.title = %#v", got)
	}
}
func TestInvoke_ConfigErrorDiagnosticsUseSessionProject(t *testing.T) {
	t.Setenv(envAllowInvoke, "true")
	t.Setenv(envAllowTargetOverride, "false")
	projectRoot := t.TempDir()
	writeMCPProjectFile(t, projectRoot, ".sofarpc/config.json", `{"mode":"direct","directUrl":"bolt://project-host:12200"}`)
	sessions := NewSessionStore()
	session := sessions.Create(Session{ProjectRoot: projectRoot})

	out := callInvoke(t, Options{
		Sessions: sessions,
		TargetSources: target.Sources{
			Env: target.Config{DirectURL: "bolt://env-host:12200"},
		},
	}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"types":     []string{"java.lang.String"},
		"args":      []any{"x"},
		"sessionId": session.ID,
	})

	if out.Error == nil || out.Error.Code != errcode.InvocationRejected {
		t.Fatalf("expected invocation rejected, got %+v", out.Error)
	}
	if out.Error.Hint == nil || out.Error.Hint.NextArgs["project"] != projectRoot {
		t.Fatalf("hint should preserve project context, got %+v", out.Error.Hint)
	}
	assertConfigDiagnostics(t, out.Diagnostics, projectRoot)
}

func TestInvoke_UsesSessionProjectContract(t *testing.T) {
	projectRoot := t.TempDir()
	sessions := NewSessionStore()
	session := sessions.Create(Session{ProjectRoot: projectRoot})
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.SessionFacade",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "query", ParamTypes: []string{"com.foo.SessionRequest"}},
			},
		},
		javamodel.Class{
			FQN:  "com.foo.SessionRequest",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "id", JavaType: "java.lang.Long"},
			},
		},
	)

	out := callInvoke(t, Options{
		Sessions: sessions,
		ProjectContractLoader: func(root string) (contract.Store, error) {
			if root != projectRoot {
				t.Fatalf("loader projectRoot: got %q want %q", root, projectRoot)
			}
			return store, nil
		},
	}, map[string]any{
		"service":   "com.foo.SessionFacade",
		"method":    "query",
		"directUrl": "bolt://host:12200",
		"sessionId": session.ID,
		"dryRun":    true,
	})

	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan == nil || out.Plan.ArgSource != "skeleton" {
		t.Fatalf("expected skeleton plan, got %+v", out.Plan)
	}
	if got := out.Plan.ParamTypes[0]; got != "com.foo.SessionRequest" {
		t.Fatalf("paramTypes[0]: got %q", got)
	}
}

func TestInvoke_AutoFallsBackToTrustedWhenContractMissesCompleteTuple(t *testing.T) {
	out := callInvoke(t, Options{
		Contract: contract.NewInMemoryStore(),
	}, map[string]any{
		"service":   "com.foo.MissingFacade",
		"method":    "query",
		"directUrl": "bolt://host:12200",
		"types":     []any{"java.lang.String"},
		"args":      []any{"hello"},
		"dryRun":    true,
	})

	if !out.Ok {
		t.Fatalf("auto trusted fallback should succeed; got error=%+v", out.Error)
	}
	if out.Plan == nil || out.Plan.ContractSource != "trusted" {
		t.Fatalf("contractSource: got %+v", out.Plan)
	}
}

func TestInvoke_StrictModeDoesNotFallbackOnContractMiss(t *testing.T) {
	out := callInvoke(t, Options{
		Contract: contract.NewInMemoryStore(),
	}, map[string]any{
		"service":      "com.foo.MissingFacade",
		"method":       "query",
		"directUrl":    "bolt://host:12200",
		"types":        []any{"java.lang.String"},
		"args":         []any{"hello"},
		"contractMode": "strict",
		"dryRun":       true,
	})

	if out.Error == nil || out.Error.Code != errcode.ContractUnresolvable {
		t.Fatalf("expected ContractUnresolvable, got %+v", out.Error)
	}
}

func TestInvoke_RejectsInvalidContractMode(t *testing.T) {
	out := callInvoke(t, Options{}, map[string]any{
		"service":      "com.foo.Svc",
		"method":       "query",
		"directUrl":    "bolt://host:12200",
		"contractMode": "loose",
		"dryRun":       true,
	})

	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
}

func TestInvoke_FacadeNilWithoutParamTypesSurfacesErrcode(t *testing.T) {
	out := callInvoke(t, Options{}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://host:12200",
	})
	if out.Error == nil || out.Error.Code != errcode.FacadeNotConfigured {
		t.Fatalf("expected FacadeNotConfigured, got %+v", out.Error)
	}
}

// Trusted mode: no contract guidance, but the agent supplies a complete
// service/method/paramTypes/args tuple. Plan should build cleanly with
// contractSource=trusted.
func TestInvoke_FacadeNilWithTrustedArgsDryRunSucceeds(t *testing.T) {
	out := callInvoke(t, Options{}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://host:12200",
		"types":     []any{"java.lang.String"},
		"args":      []any{"hello"},
		"dryRun":    true,
	})
	if !out.Ok {
		t.Fatalf("trusted dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan == nil {
		t.Fatal("plan should be populated")
	}
	if out.Plan.ContractSource != "trusted" {
		t.Fatalf("contractSource: got %q want trusted", out.Plan.ContractSource)
	}
	if out.Plan.ArgSource != "user" {
		t.Fatalf("argSource: got %q want user", out.Plan.ArgSource)
	}
	if out.Plan.Args[0] != "hello" {
		t.Fatalf("user arg should pass through, got %v", out.Plan.Args[0])
	}
}

func TestInvoke_TargetMissingSurfacesErrcode(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{{Name: "doThing"}},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service": "com.foo.Svc",
		"method":  "doThing",
	})
	if out.Error == nil || out.Error.Code != errcode.TargetMissing {
		t.Fatalf("expected TargetMissing, got %+v", out.Error)
	}
}

func TestInvoke_UserArgsPassThrough(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      []any{"hello"},
		"dryRun":    true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan.ArgSource != "user" {
		t.Fatalf("argSource: got %q want user", out.Plan.ArgSource)
	}
	if out.Plan.Args[0] != "hello" {
		t.Fatalf("user arg should pass through, got %v", out.Plan.Args[0])
	}
}

func TestInvoke_SingleParamAllowsBareValue(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "hello",
		"dryRun":    true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if got := out.Plan.Args[0]; got != "hello" {
		t.Fatalf("args[0]: got %v want hello", got)
	}
}

func TestInvoke_DryRunNormalizesFacadeBackedArgs(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"com.foo.Req"}},
			},
		},
		javamodel.Class{
			FQN:  "com.foo.Req",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "amount", JavaType: "java.math.BigDecimal"},
			},
		},
	)

	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args": []any{
			map[string]any{"amount": 1000.5},
		},
		"dryRun": true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	arg, ok := out.Plan.Args[0].(map[string]any)
	if !ok {
		t.Fatalf("arg type: %T", out.Plan.Args[0])
	}
	if got := arg["@type"]; got != "com.foo.Req" {
		t.Fatalf("@type: got %#v", got)
	}
	amount, ok := arg["amount"].(map[string]any)
	if !ok {
		t.Fatalf("amount type: %T", arg["amount"])
	}
	if amount["@type"] != "java.math.BigDecimal" || amount["value"] != "1000.5" {
		t.Fatalf("amount: %#v", amount)
	}
}

func TestInvoke_StringifiedInlineJSONObjectForDTOIsDecoded(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"com.foo.Req"}},
			},
		},
		javamodel.Class{
			FQN:  "com.foo.Req",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "id", JavaType: "java.lang.Long"},
			},
		},
	)

	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      `{"id":7}`,
		"dryRun":    true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	arg, ok := out.Plan.Args[0].(map[string]any)
	if !ok {
		t.Fatalf("arg type: %T", out.Plan.Args[0])
	}
	if got := arg["@type"]; got != "com.foo.Req" {
		t.Fatalf("@type: got %#v", got)
	}
	if got := arg["id"]; got != json.Number("7") {
		t.Fatalf("id: got %#v want 7", got)
	}
}

func TestInvoke_MultiArgBareValueIsErrcode(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String", "java.lang.String"}},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "not an array",
	})
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
	// The hint must preserve service/method so the agent can follow it
	// verbatim — an empty NextArgs would force it to remember the failed
	// call's inputs, defeating the "follow this" contract.
	if out.Error.Hint == nil || out.Error.Hint.NextTool != "sofarpc_describe" {
		t.Fatalf("hint should route to sofarpc_describe, got %+v", out.Error.Hint)
	}
	if svc, _ := out.Error.Hint.NextArgs["service"].(string); svc != "com.foo.Svc" {
		t.Fatalf("hint.NextArgs.service: got %q want com.foo.Svc", svc)
	}
	if m, _ := out.Error.Hint.NextArgs["method"].(string); m != "doThing" {
		t.Fatalf("hint.NextArgs.method: got %q want doThing", m)
	}
}

func TestInvoke_ArgsAtFileLoadsJSONValue(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"com.foo.Req"}},
			},
		},
		javamodel.Class{
			FQN: "com.foo.Req", Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "id", JavaType: "java.lang.Long"},
			},
		},
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "args.json")
	if err := os.WriteFile(path, []byte(`{"id": 7}`), 0o644); err != nil {
		t.Fatalf("write args file: %v", err)
	}

	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "@" + path,
		"dryRun":    true,
	})
	if !out.Ok {
		t.Fatalf("dry-run should succeed; got error=%+v", out.Error)
	}
	if out.Plan.ArgSource != "user" {
		t.Fatalf("argSource: got %q want user", out.Plan.ArgSource)
	}
	arg, ok := out.Plan.Args[0].(map[string]any)
	if !ok {
		t.Fatalf("arg type: %T", out.Plan.Args[0])
	}
	if got := arg["id"]; got != json.Number("7") {
		t.Fatalf("args[0].id: got %#v want 7", got)
	}
}

func TestInvoke_ArgsAtFileMissingIsErrcode(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "@/definitely/does/not/exist.json",
	})
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
}

func TestInvoke_ArgsAtFileMultiArgNonArrayIsErrcode(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String", "java.lang.String"}},
			},
		},
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "args.json")
	if err := os.WriteFile(path, []byte(`{"not":"an array"}`), 0o644); err != nil {
		t.Fatalf("write args file: %v", err)
	}

	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "@" + path,
	})
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
}

func TestDecodeInvokeInput_PreservesLargeLongFromRawJSON(t *testing.T) {
	req := &sdkmcp.CallToolRequest{
		Params: &sdkmcp.CallToolParamsRaw{
			Arguments: json.RawMessage(`{
				"service":"com.foo.Svc",
				"method":"doThing",
				"directUrl":"bolt://h:1",
				"dryRun":true,
				"args":{"id":434153733362950144}
			}`),
		},
	}
	in, args, err := decodeInvokeInput(req)
	if err != nil {
		t.Fatalf("decodeInvokeInput: %v", err)
	}
	if in.Service != "com.foo.Svc" || in.Method != "doThing" {
		t.Fatalf("decoded input: %+v", in)
	}
	obj, ok := args.(map[string]any)
	if !ok {
		t.Fatalf("args type: %T", args)
	}
	if got, _ := obj["id"].(json.Number); got.String() != "434153733362950144" {
		t.Fatalf("id: got %#v", obj["id"])
	}
}

func TestInvoke_RejectsUnsafeBareJSONInteger(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Svc",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.Long"}},
			},
		},
	)
	out := callInvokeRaw(t, Options{Contract: store}, json.RawMessage(`{
		"service":"com.foo.Svc",
		"method":"doThing",
		"directUrl":"bolt://h:1",
		"args":[482723555369426944]
	}`))
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
	if !strings.Contains(out.Error.Message, "decimal string") {
		t.Fatalf("error should explain the exact input channel: %q", out.Error.Message)
	}
}

func TestInvoke_ArgsEmptyAtIsErrcode(t *testing.T) {
	store := contract.NewInMemoryStore(
		javamodel.Class{
			FQN: "com.foo.Svc", Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "doThing", ParamTypes: []string{"java.lang.String"}},
			},
		},
	)
	out := callInvoke(t, Options{Contract: store}, map[string]any{
		"service":   "com.foo.Svc",
		"method":    "doThing",
		"directUrl": "bolt://h:1",
		"args":      "@",
	})
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("expected ArgsInvalid, got %+v", out.Error)
	}
}

func callInvoke(t *testing.T, opts Options, args map[string]any) InvokeOutput {
	t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return callInvokeRaw(t, opts, body)
}

func callInvokeRaw(t *testing.T, opts Options, raw json.RawMessage) InvokeOutput {
	t.Helper()
	out, _ := callInvokeResult(t, opts, raw)
	return out
}

func callInvokeResult(t *testing.T, opts Options, raw json.RawMessage) (InvokeOutput, *sdkmcp.CallToolResult) {
	t.Helper()
	server := New(opts)
	ctx := context.Background()
	client := connect(t, ctx, server)
	defer client.Close()

	result, err := client.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "sofarpc_invoke",
		Arguments: raw,
	})
	if err != nil {
		t.Fatalf("call invoke: %v", err)
	}
	body, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured: %v", err)
	}
	var out InvokeOutput
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("unmarshal structured: %v", err)
	}
	return out, result
}

// fakeDeafDirectServer accepts a connection and never answers, so the
// client hits its own invoke timeout.
func fakeDeafDirectServer(t *testing.T) (string, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer listener.Close()

		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-stop
	}()

	return "bolt://" + listener.Addr().String(), func() {
		close(stop)
		_ = listener.Close()
		<-done
	}
}

func fakeDirectServer(t *testing.T, content []byte) (string, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer listener.Close()

		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		requestID, err := readBoltRequestID(conn)
		if err != nil {
			return
		}
		_ = writeBoltResponse(conn, requestID, content)
	}()

	return "bolt://" + listener.Addr().String(), func() {
		_ = listener.Close()
		<-done
	}
}

func readBoltRequestID(r io.Reader) (uint32, error) {
	fixed := make([]byte, 22)
	if _, err := io.ReadFull(r, fixed); err != nil {
		return 0, err
	}
	classLen := binary.BigEndian.Uint16(fixed[14:16])
	headerLen := binary.BigEndian.Uint16(fixed[16:18])
	contentLen := binary.BigEndian.Uint32(fixed[18:22])
	body := make([]byte, int(classLen)+int(headerLen)+int(contentLen))
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(fixed[5:9]), nil
}

func writeBoltResponse(w io.Writer, requestID uint32, content []byte) error {
	classBytes := []byte(sofarpcwire.ResponseClass)
	fixed := make([]byte, 20)
	fixed[0] = boltclient.ProtocolCodeV1
	fixed[1] = boltclient.ResponseType
	binary.BigEndian.PutUint16(fixed[2:4], boltclient.CmdCodeRPCResponse)
	fixed[4] = boltclient.CmdVersion
	binary.BigEndian.PutUint32(fixed[5:9], requestID)
	fixed[9] = boltclient.CodecHessian2
	binary.BigEndian.PutUint16(fixed[10:12], 0)
	binary.BigEndian.PutUint16(fixed[12:14], uint16(len(classBytes)))
	binary.BigEndian.PutUint16(fixed[14:16], 0)
	binary.BigEndian.PutUint32(fixed[16:20], uint32(len(content)))

	if _, err := w.Write(fixed); err != nil {
		return err
	}
	if _, err := w.Write(classBytes); err != nil {
		return err
	}
	_, err := w.Write(content)
	return err
}
