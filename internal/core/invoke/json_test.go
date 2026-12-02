package invoke

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
	"github.com/hex1n/sofarpc-cli/internal/core/contract"
	"github.com/hex1n/sofarpc-cli/internal/core/target"
	"github.com/hex1n/sofarpc-cli/internal/errcode"
	"github.com/hex1n/sofarpc-cli/internal/javamodel"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
)

func jsonFacade() contract.Store {
	return contract.NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.OrderFacade",
			Kind: javamodel.KindInterface,
			Methods: []javamodel.Method{
				{Name: "create", ParamTypes: []string{"com.foo.Order"}, ReturnType: "com.foo.Order"},
				{Name: "find", ParamTypes: []string{"java.lang.Long"}, ReturnType: "com.foo.Order"},
				{Name: "find", ParamTypes: []string{"java.lang.String"}, ReturnType: "com.foo.Order"},
				{Name: "touch", ParamTypes: []string{"java.lang.Long"}, ReturnType: "void"},
				{Name: "annotate", ParamTypes: []string{"com.foo.Note"}, ReturnType: "java.lang.String"},
			},
		},
		javamodel.Class{
			FQN:  "com.foo.Note",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "any", JavaType: "java.lang.Object"},
				{Name: "attrs", JavaType: "java.util.Map<java.lang.String, java.lang.Object>"},
				{Name: "items", JavaType: "java.util.List<?>"},
			},
		},
		javamodel.Class{
			FQN:  "com.foo.Order",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "id", JavaType: "java.lang.Long"},
				{Name: "status", JavaType: "com.foo.Status"},
			},
		},
		javamodel.Class{FQN: "com.foo.Status", Kind: javamodel.KindEnum, EnumConstants: []string{"OPEN", "CLOSED"}},
	)
}

func jsonTarget() target.Input {
	return target.Input{DirectURL: "bolt://host:12200", Serialization: target.SerializationJSON}
}

// The target's serialization picks the argument shape: the payload that a
// hessian2 plan tags with "@type" is planned untagged for json.
func TestBuildPlanShapesArgsByTargetSerialization(t *testing.T) {
	args := []any{map[string]any{"@type": "com.foo.Order", "id": json.Number("7"), "status": "OPEN"}}

	jsonPlan, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: "create", Args: args, Target: jsonTarget()},
		jsonFacade(), target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan(json): %v", err)
	}
	if want := []any{map[string]any{"id": int64(7), "status": "OPEN"}}; !reflect.DeepEqual(jsonPlan.Args, want) {
		t.Fatalf("json args = %#v\nwant %#v", jsonPlan.Args, want)
	}
	if jsonPlan.Target.Serialization != target.SerializationJSON {
		t.Fatalf("plan must freeze the serialization it was shaped for, got %q", jsonPlan.Target.Serialization)
	}

	hessianPlan, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: "create", Args: args,
		Target: target.Input{DirectURL: "bolt://host:12200"}}, jsonFacade(), target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan(hessian2): %v", err)
	}
	want := []any{map[string]any{
		"@type":  "com.foo.Order",
		"id":     int64(7),
		"status": map[string]any{"@type": "com.foo.Status", "name": "OPEN"},
	}}
	if !reflect.DeepEqual(hessianPlan.Args, want) {
		t.Fatalf("hessian2 args = %#v\nwant %#v", hessianPlan.Args, want)
	}
}

func TestBuildPlanJSONSkeletonShowsTheShapeToSend(t *testing.T) {
	plan, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: "create", Target: jsonTarget()},
		jsonFacade(), target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if plan.ArgSource != "skeleton" {
		t.Fatalf("argSource = %q", plan.ArgSource)
	}
	order, ok := plan.Args[0].(map[string]any)
	if !ok {
		t.Fatalf("skeleton arg type = %T", plan.Args[0])
	}
	if _, tagged := order["@type"]; tagged {
		t.Fatalf("a json skeleton must not carry @type: %#v", order)
	}
	if _, isName := order["status"].(string); !isName {
		t.Fatalf("a json skeleton renders an enum as its constant name, got %#v", order["status"])
	}
}

// The skeleton fills every Object slot with {"@type":"java.lang.Object"};
// shaping that for json once looped until the process died.
func TestBuildPlanJSONSkeletonWithObjectSlots(t *testing.T) {
	plan, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: "annotate", Target: jsonTarget()},
		jsonFacade(), target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	encoded, err := json.Marshal(plan.Args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	if strings.Contains(string(encoded), "@type") {
		t.Fatalf("a json skeleton must not carry @type: %s", encoded)
	}
	note, ok := plan.Args[0].(map[string]any)
	if !ok {
		t.Fatalf("skeleton arg type = %T", plan.Args[0])
	}
	for _, field := range []string{"any", "attrs", "items"} {
		if _, present := note[field]; !present {
			t.Fatalf("skeleton lost field %s: %s", field, encoded)
		}
	}
}

func TestBuildPlanTrustedJSONDropsObjectTags(t *testing.T) {
	plan, err := BuildPlan(Input{
		Service:    "com.foo.OrderFacade",
		Method:     "create",
		ParamTypes: []string{"com.foo.Order"},
		Args:       []any{map[string]any{"@type": "com.foo.Order", "status": "OPEN"}},
		Target:     jsonTarget(),
	}, nil, target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if want := []any{map[string]any{"status": "OPEN"}}; !reflect.DeepEqual(plan.Args, want) {
		t.Fatalf("args = %#v\nwant %#v", plan.Args, want)
	}
}

// The rule belongs to execution, not planning: a dry run still returns the
// plan so the caller can see what was resolved, and preflight reports why it
// will not run.
func TestValidateExecutablePlanRejectsMethodsJSONCannotDispatch(t *testing.T) {
	build := func(method string, paramTypes []string, args any, in target.Input) Plan {
		t.Helper()
		plan, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: method, ParamTypes: paramTypes, Args: args, Target: in},
			jsonFacade(), target.Sources{})
		if err != nil {
			t.Fatalf("BuildPlan(%s): %v", method, err)
		}
		return plan
	}
	hessian := target.Input{DirectURL: "bolt://host:12200"}
	longType := []string{"java.lang.Long"}

	for _, tc := range []struct {
		name string
		plan Plan
	}{
		{name: "overloaded name", plan: build("find", longType, []any{"7"}, jsonTarget())},
		{name: "void return", plan: build("touch", nil, []any{"7"}, jsonTarget())},
	} {
		ecerr := assertErrcode(t, ValidateExecutablePlan(tc.plan, "invoke"), errcode.InvocationRejected)
		if ecerr.Hint == nil || ecerr.Hint.NextTool != "sofarpc_target" {
			t.Fatalf("%s: the rejection should point at the target's serialization, got %+v", tc.name, ecerr.Hint)
		}
	}

	for _, tc := range []struct {
		name string
		plan Plan
	}{
		{name: "unique non-void method over json", plan: build("create", nil, []any{map[string]any{"status": "OPEN"}}, jsonTarget())},
		{name: "overloaded name over hessian2", plan: build("find", longType, []any{"7"}, hessian)},
		{name: "void return over hessian2", plan: build("touch", nil, []any{"7"}, hessian)},
	} {
		if err := ValidateExecutablePlan(tc.plan, "invoke"); err != nil {
			t.Fatalf("%s must stay executable: %v", tc.name, err)
		}
	}

	trusted, err := BuildPlan(Input{Service: "com.foo.OrderFacade", Method: "find", ParamTypes: longType, Args: []any{"7"}, Target: jsonTarget()},
		nil, target.Sources{})
	if err != nil {
		t.Fatalf("BuildPlan(trusted): %v", err)
	}
	if err := ValidateExecutablePlan(trusted, "invoke"); err != nil {
		t.Fatalf("a trusted plan has no contract to judge by and must pass: %v", err)
	}
}

type jsonServerReply struct {
	codec   byte
	status  uint16
	class   string
	header  map[string]string
	content []byte
}

type jsonServerRequest struct {
	codec   byte
	class   string
	header  map[string]string
	content []byte
}

// fakeCodecServer answers one BOLT request with reply and reports the request
// frame it received, split into the parts a provider reads.
func fakeCodecServer(t *testing.T, reply jsonServerReply) (string, func() jsonServerRequest) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	received := make(chan jsonServerRequest, 1)
	go func() {
		defer close(received)
		defer listener.Close()
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		fixed := make([]byte, 22)
		if _, err := io.ReadFull(conn, fixed); err != nil {
			return
		}
		classLen := int(binary.BigEndian.Uint16(fixed[14:16]))
		headerLen := int(binary.BigEndian.Uint16(fixed[16:18]))
		contentLen := int(binary.BigEndian.Uint32(fixed[18:22]))
		body := make([]byte, classLen+headerLen+contentLen)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		header, err := boltclient.DecodeSimpleMap(body[classLen : classLen+headerLen])
		if err != nil {
			return
		}
		received <- jsonServerRequest{
			codec:   fixed[9],
			class:   string(body[:classLen]),
			header:  header,
			content: body[classLen+headerLen:],
		}

		replyHeader, _ := boltclient.EncodeSimpleMap(reply.header)
		out := make([]byte, 20)
		out[0] = boltclient.ProtocolCodeV1
		out[1] = boltclient.ResponseType
		binary.BigEndian.PutUint16(out[2:4], boltclient.CmdCodeRPCResponse)
		out[4] = boltclient.CmdVersion
		copy(out[5:9], fixed[5:9])
		out[9] = reply.codec
		binary.BigEndian.PutUint16(out[10:12], reply.status)
		binary.BigEndian.PutUint16(out[12:14], uint16(len(reply.class)))
		binary.BigEndian.PutUint16(out[14:16], uint16(len(replyHeader)))
		binary.BigEndian.PutUint32(out[16:20], uint32(len(reply.content)))
		out = append(out, reply.class...)
		out = append(out, replyHeader...)
		out = append(out, reply.content...)
		_, _ = conn.Write(out)
	}()
	return "bolt://" + listener.Addr().String(), func() jsonServerRequest { return <-received }
}

func jsonExecPlan(directURL, serialization string) Plan {
	return Plan{
		SchemaVersion: PlanSchemaVersion,
		Service:       "com.foo.OrderFacade",
		Method:        "create",
		ParamTypes:    []string{"com.foo.Order"},
		Version:       "2.0",
		Args: []any{map[string]any{
			"id":     map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"},
			"status": "OPEN",
		}},
		Target: target.Config{Mode: target.ModeDirect, DirectURL: directURL, Serialization: serialization},
	}
}

func TestExecuteJSONRoundTrip(t *testing.T) {
	directURL, received := fakeCodecServer(t, jsonServerReply{
		codec:   boltclient.CodecJSON,
		class:   sofarpcwire.ResponseClass,
		content: []byte(`{"id":9007199254740993,"status":"OPEN","lines":2}`),
	})

	outcome, err := Execute(context.Background(), jsonExecPlan(directURL, target.SerializationJSON), "invoke")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	request := received()
	if request.codec != boltclient.CodecJSON || request.class != sofarpcwire.RequestClass {
		t.Fatalf("request codec=%d class=%q", request.codec, request.class)
	}
	if got := string(request.content); got != `{"id":9007199254740993,"status":"OPEN"}` {
		t.Fatalf("request content = %s", got)
	}
	traceID, _ := outcome.Diagnostics["traceId"].(string)
	if traceID == "" || request.header["rpc_trace_context.sofaTraceId"] != traceID {
		t.Fatalf("the reported trace id must be the one sent: diagnostics=%q header=%q",
			traceID, request.header["rpc_trace_context.sofaTraceId"])
	}
	for key, want := range map[string]string{
		"service":                  "com.foo.OrderFacade:2.0",
		"sofa_head_target_service": "com.foo.OrderFacade:2.0",
		"sofa_head_method_name":    "create",
	} {
		if request.header[key] != want {
			t.Fatalf("header %s = %q, want %q", key, request.header[key], want)
		}
	}
	if _, generic := request.header["sofa_head_generic_type"]; generic {
		t.Fatalf("a json request must not be marked generic: %#v", request.header)
	}

	want := map[string]any{"id": "9007199254740993", "status": "OPEN", "lines": json.Number("2")}
	if !reflect.DeepEqual(outcome.Result, want) {
		t.Fatalf("result = %#v\nwant %#v", outcome.Result, want)
	}
	if outcome.Diagnostics["requestCodec"] != boltclient.CodecJSON || outcome.Diagnostics["responseCodec"] != boltclient.CodecJSON {
		t.Fatalf("codec diagnostics: %#v", outcome.Diagnostics)
	}
}

func TestExecuteJSONBusinessErrorCarriesProviderMessage(t *testing.T) {
	directURL, _ := fakeCodecServer(t, jsonServerReply{
		codec:   boltclient.CodecJSON,
		class:   sofarpcwire.ResponseClass,
		header:  map[string]string{"sofa_head_response_error": "true"},
		content: []byte(`"order not found"`),
	})

	_, err := Execute(context.Background(), jsonExecPlan(directURL, target.SerializationJSON), "invoke")
	ecerr := assertErrcode(t, err, errcode.InvocationRejected)
	if ecerr.Message != "order not found" {
		t.Fatalf("message = %q", ecerr.Message)
	}
	if ecerr.Hint != nil {
		t.Fatalf("a business error is not a serialization problem, got hint %+v", ecerr.Hint)
	}
}

// The hessian2 counterpart: a thrown exception arrives as a successful
// SofaResponse whose appResponse is the Throwable. It used to reach the result
// formatter and fail on the exception's self-referencing cause.
func TestExecuteHessianBusinessExceptionCarriesProviderMessage(t *testing.T) {
	raw, err := os.ReadFile("../../sofarpcwire/testdata/golden/response-business-exception.json")
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var fixture struct {
		ContentHex string `json:"contentHex"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse golden fixture: %v", err)
	}
	content, err := hex.DecodeString(fixture.ContentHex)
	if err != nil {
		t.Fatalf("decode fixture hex: %v", err)
	}
	directURL, _ := fakeCodecServer(t, jsonServerReply{
		codec:   boltclient.CodecHessian2,
		class:   sofarpcwire.ResponseClass,
		content: content,
	})

	outcome, err := Execute(context.Background(), jsonExecPlan(directURL, target.SerializationHessian2), "invoke")
	ecerr := assertErrcode(t, err, errcode.InvocationRejected)
	if ecerr.Message != "fixture business failure" {
		t.Fatalf("message = %q", ecerr.Message)
	}
	if ecerr.Hint != nil {
		t.Fatalf("a business exception is not a serialization problem, got hint %+v", ecerr.Hint)
	}
	props, _ := outcome.Diagnostics["responseProps"].(map[string]string)
	if props["remoteExceptionType"] != "java.lang.IllegalStateException" || props["traceId"] != "fixture-business-trace" {
		t.Fatalf("responseProps = %#v", props)
	}
}

// The provider's remoting layer answers in Hessian when its serializer fails.
// The exception content is the Java-produced throwable from the wire golden
// fixture; the status decides which advice the caller gets.
func TestExecuteJSONExplainsProviderSerializerFailures(t *testing.T) {
	raw, err := os.ReadFile("../../sofarpcwire/testdata/golden/response-remote-exception.json")
	if err != nil {
		t.Fatalf("read golden fixture: %v", err)
	}
	var fixture struct {
		ContentHex string `json:"contentHex"`
		Want       struct {
			ErrorMsg string `json:"errorMsg"`
		} `json:"want"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse golden fixture: %v", err)
	}
	exception, err := hex.DecodeString(fixture.ContentHex)
	if err != nil {
		t.Fatalf("decode fixture hex: %v", err)
	}

	for _, tc := range []struct {
		name          string
		serialization string
		status        uint16
		wantHintTool  string
	}{
		{name: "request not decoded", serialization: target.SerializationJSON, status: boltclient.StatusServerDeserialException, wantHintTool: "sofarpc_describe"},
		{name: "result not encoded", serialization: target.SerializationJSON, status: boltclient.StatusServerSerialException, wantHintTool: "sofarpc_target"},
		{name: "hessian2 request keeps its plain rejection", serialization: target.SerializationHessian2, status: boltclient.StatusServerDeserialException},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directURL, _ := fakeCodecServer(t, jsonServerReply{
				codec:   boltclient.CodecHessian2,
				status:  tc.status,
				class:   "com.alipay.remoting.rpc.exception.RpcServerException",
				content: exception,
			})
			plan := jsonExecPlan(directURL, tc.serialization)
			if tc.serialization == target.SerializationHessian2 {
				plan.Args = []any{map[string]any{"@type": "com.foo.Order"}}
			}

			_, err := Execute(context.Background(), plan, "invoke")
			ecerr := assertErrcode(t, err, errcode.InvocationRejected)
			if ecerr.Message != fixture.Want.ErrorMsg {
				t.Fatalf("message = %q, want the provider's %q", ecerr.Message, fixture.Want.ErrorMsg)
			}
			gotTool := ""
			if ecerr.Hint != nil {
				gotTool = ecerr.Hint.NextTool
			}
			if gotTool != tc.wantHintTool {
				t.Fatalf("hint tool = %q, want %q", gotTool, tc.wantHintTool)
			}
		})
	}
}
