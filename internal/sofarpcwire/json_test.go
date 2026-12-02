package sofarpcwire

import (
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
)

// The header set is what SOFARPC's JacksonSerializer.decodeSofaRequest reads:
// it requires sofa_head_target_service and sofa_head_method_name, and rebuilds
// rpc_trace_context / rpc_req_baggage from "<name>.<key>" entries. Comparing
// the whole map also shows the generic-invoke markers are absent.
func TestBuildJSONRequestPutsRoutingAndContextInHeader(t *testing.T) {
	req, err := BuildJSONRequest(RequestSpec{
		Service:        "com.example.OrderFacade",
		Method:         "query",
		ParamTypes:     []string{"com.example.Query"},
		Args:           []any{map[string]any{"id": json.Number("7")}},
		Version:        "2.0",
		UniqueID:       "blue",
		TargetAppName:  "order-app",
		RequestBaggage: map[string]string{" tenant ": "t1"},
		Trace: TraceContext{
			TraceID:   "0a00000117000000000001000123",
			RPCID:     "0",
			CallerApp: TraceCallerApp,
			CallerIP:  "10.0.0.1",
			Sampled:   true,
		},
	})
	if err != nil {
		t.Fatalf("BuildJSONRequest() error = %v", err)
	}

	wantHeader := map[string]string{
		"service":                         "com.example.OrderFacade:2.0:blue",
		"sofa_head_target_service":        "com.example.OrderFacade:2.0:blue",
		"sofa_head_method_name":           "query",
		"sofa_head_target_app":            "order-app",
		"rpc_req_baggage.tenant":          "t1",
		"rpc_trace_context.sofaTraceId":   "0a00000117000000000001000123",
		"rpc_trace_context.sofaRpcId":     "0",
		"rpc_trace_context.samp":          "true",
		"rpc_trace_context.sofaCallerApp": "sofarpc-cli",
		"rpc_trace_context.sofaCallerIp":  "10.0.0.1",
	}
	if !reflect.DeepEqual(req.Header, wantHeader) {
		t.Fatalf("header = %#v\nwant %#v", req.Header, wantHeader)
	}
	if req.Class != RequestClass {
		t.Fatalf("class = %q, want %q", req.Class, RequestClass)
	}
	if req.TargetServiceUniqueName != "com.example.OrderFacade:2.0:blue" {
		t.Fatalf("targetServiceUniqueName = %q", req.TargetServiceUniqueName)
	}
	if got := string(req.Content); got != `{"id":7}` {
		t.Fatalf("content = %s", got)
	}
}

// Content shapes follow JacksonSerializer.decode: one parameter reads the
// body as the value itself, several read a JSON array of the same length, and
// an empty body is refused before the method is looked up.
func TestBuildJSONRequestContentShape(t *testing.T) {
	unsafeLong := map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"}
	tests := []struct {
		name string
		args []any
		want string
	}{
		{name: "no args still has a body", args: []any{}, want: `[]`},
		{name: "one object is the bare object", args: []any{map[string]any{"name": "a"}}, want: `{"name":"a"}`},
		{name: "one list is the bare array", args: []any{[]any{json.Number("1"), json.Number("2")}}, want: `[1,2]`},
		{name: "one null", args: []any{nil}, want: `null`},
		{name: "several args are an array", args: []any{"a", map[string]any{"n": json.Number("1")}}, want: `["a",{"n":1}]`},
		{name: "long wrapper becomes an exact literal", args: []any{map[string]any{"id": unsafeLong}}, want: `{"id":9007199254740993}`},
		{
			// As a number the provider would read it through a double and
			// build 1000.5; the Java fixture verifier pins the exact value.
			name: "decimal wrapper travels as text to keep its digits",
			args: []any{map[string]any{"amount": map[string]any{"@type": "java.math.BigDecimal", "value": "1000.50"}}},
			want: `{"amount":"1000.50"}`,
		},
		{
			name: "big integer wrapper beyond int64",
			args: []any{map[string]any{"@type": "java.math.BigInteger", "value": "123456789012345678901234567890"}},
			want: `123456789012345678901234567890`,
		},
		{name: "text is not HTML-escaped", args: []any{"a<b&c"}, want: `"a<b&c"`},
		{
			name: "a caller's own @type property is sent as given",
			args: []any{map[string]any{"@type": "dog", "name": "rex"}},
			want: `{"@type":"dog","name":"rex"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := BuildJSONRequest(RequestSpec{
				Service:    "com.example.Facade",
				Method:     "call",
				ParamTypes: make([]string, len(tt.args)),
				Args:       tt.args,
			})
			if err != nil {
				t.Fatalf("BuildJSONRequest() error = %v", err)
			}
			if got := string(req.Content); got != tt.want {
				t.Fatalf("content = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestBuildJSONRequestRejectsWrappersItCannotFold(t *testing.T) {
	tests := []struct {
		name string
		arg  any
	}{
		{name: "long that is not a number", arg: map[string]any{"@type": "java.lang.Long", "value": "abc"}},
		{name: "long with an extra field", arg: map[string]any{"@type": "java.lang.Long", "value": "1", "x": "y"}},
		{name: "decimal that is not a JSON number", arg: map[string]any{"@type": "java.math.BigDecimal", "value": "1,5"}},
		{name: "decimal without a value", arg: map[string]any{"@type": "java.math.BigDecimal"}},
		{name: "big integer with a fraction", arg: map[string]any{"@type": "java.math.BigInteger", "value": "1.5"}},
		{name: "big integer with an exponent", arg: map[string]any{"@type": "java.math.BigInteger", "value": json.Number("1e30")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := BuildJSONRequest(RequestSpec{
				Service:    "com.example.Facade",
				Method:     "call",
				ParamTypes: []string{"java.lang.Object"},
				Args:       []any{tt.arg},
			})
			if err == nil {
				t.Fatal("a malformed wrapper must fail instead of reaching the provider as an object")
			}
		})
	}
}

// Response shapes follow JacksonSerializer.encodeSofaResponse: the body is
// the return value alone, and an error (framework or business) is its message
// string with sofa_head_response_error=true in the header.
func TestDecodeBoltResponseJSON(t *testing.T) {
	errorHeader := map[string]string{"sofa_head_response_error": "true"}
	tests := []struct {
		name       string
		header     map[string]string
		content    string
		wantError  bool
		wantMsg    string
		wantResult any
	}{
		{
			name:    "integers past the JS safe range become strings",
			content: `{"id":9007199254740993,"safe":9007199254740991,"neg":-9007199254740992,"huge":123456789012345678901234567890}`,
			wantResult: map[string]any{
				"id":   "9007199254740993",
				"safe": json.Number("9007199254740991"),
				"neg":  "-9007199254740992",
				"huge": "123456789012345678901234567890",
			},
		},
		{
			name:    "other values keep the provider's literal",
			content: `{"rate":0.10,"tags":["a",null],"ok":true,"nested":{"n":1}}`,
			wantResult: map[string]any{
				"rate":   json.Number("0.10"),
				"tags":   []any{"a", nil},
				"ok":     true,
				"nested": map[string]any{"n": json.Number("1")},
			},
		},
		{
			// A double reads 0.1, 1000.50 and 1.5e3 back as the same
			// value; it cannot hold the long decimal or the out-of-range ones.
			name:    "decimals a double would change become strings",
			content: `{"small":0.1,"scaled":1000.50,"exp":1.5e3,"zero":-0.0,"long":12345678901234567890.123456,"many":0.12345678901234567890,"over":1e400,"under":1e-400,"list":[2.5,3.14159265358979323846]}`,
			wantResult: map[string]any{
				"small":  json.Number("0.1"),
				"scaled": json.Number("1000.50"),
				"exp":    json.Number("1.5e3"),
				"zero":   json.Number("-0.0"),
				"long":   "12345678901234567890.123456",
				"many":   "0.12345678901234567890",
				"over":   "1e400",
				"under":  "1e-400",
				"list":   []any{json.Number("2.5"), "3.14159265358979323846"},
			},
		},
		{
			name:       "a business field named @type is returned untouched",
			content:    `{"@type":"dog","fields":["a"]}`,
			wantResult: map[string]any{"@type": "dog", "fields": []any{"a"}},
		},
		{name: "null return", content: `null`, wantResult: nil},
		{name: "bare scalar return", content: `"done"`, wantResult: "done"},
		{name: "error message", header: errorHeader, content: `"order not found"`, wantError: true, wantMsg: "order not found"},
		{name: "error with a null message", header: errorHeader, content: `null`, wantError: true, wantMsg: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decoded, err := decodeBoltResponse(boltclient.CodecJSON, boltclient.Response{
				Codec:   boltclient.CodecJSON,
				Header:  tt.header,
				Content: []byte(tt.content),
			})
			if err != nil {
				t.Fatalf("decodeBoltResponse() error = %v", err)
			}
			if decoded.IsError != tt.wantError || decoded.ErrorMsg != tt.wantMsg {
				t.Fatalf("isError=%v errorMsg=%q, want %v %q", decoded.IsError, decoded.ErrorMsg, tt.wantError, tt.wantMsg)
			}
			result, err := decoded.Result()
			if err != nil {
				t.Fatalf("Result() error = %v", err)
			}
			if !reflect.DeepEqual(result, tt.wantResult) {
				t.Fatalf("result = %#v\nwant %#v", result, tt.wantResult)
			}
		})
	}
}

// A provider reports a remoting-layer failure as a Hessian-encoded exception
// even when the request was JSON. The content is the Java-produced throwable
// from the golden fixture; its expected message is the fixture's own.
func TestDecodeBoltResponseReadsHessianExceptionByResponseCodec(t *testing.T) {
	fixture := loadGoldenFixture(t, filepath.Join(goldenFixtureDir(), "response-remote-exception.json"))
	content, err := hex.DecodeString(fixture.ContentHex)
	if err != nil {
		t.Fatalf("decode fixture hex: %v", err)
	}
	decoded, err := decodeBoltResponse(boltclient.CodecJSON, boltclient.Response{
		Codec:          boltclient.CodecHessian2,
		ResponseStatus: boltclient.StatusServerDeserialException,
		Content:        content,
	})
	if err != nil {
		t.Fatalf("decodeBoltResponse() error = %v", err)
	}
	if !decoded.IsError || decoded.ErrorMsg != fixture.Want.ErrorMsg {
		t.Fatalf("isError=%v errorMsg=%q, want true %q", decoded.IsError, decoded.ErrorMsg, fixture.Want.ErrorMsg)
	}
	if got := decoded.ResponseProps["remoteExceptionType"]; got != fixture.Want.RemoteExceptionType {
		t.Fatalf("remoteExceptionType = %q, want %q", got, fixture.Want.RemoteExceptionType)
	}
}

func TestDecodeBoltResponseRejectsWhatItCannotRead(t *testing.T) {
	tests := []struct {
		name         string
		requestCodec byte
		resp         boltclient.Response
		want         string
	}{
		{name: "unknown codec", requestCodec: boltclient.CodecJSON, resp: boltclient.Response{Codec: 7, Content: []byte(`{}`)}, want: "unsupported response codec 7"},
		{name: "malformed JSON", requestCodec: boltclient.CodecJSON, resp: boltclient.Response{Codec: boltclient.CodecJSON, Content: []byte(`{"a":`)}, want: "decode JSON response"},
		{name: "trailing data", requestCodec: boltclient.CodecJSON, resp: boltclient.Response{Codec: boltclient.CodecJSON, Content: []byte(`{} {}`)}, want: "decode JSON response"},
		// Valid JSON content, so only the request codec can reject it.
		{name: "JSON answer to a hessian2 request", requestCodec: boltclient.CodecHessian2, resp: boltclient.Response{Codec: boltclient.CodecJSON, Content: []byte(`{"a":1}`)}, want: "does not answer a request sent with codec 1"},
		{name: "JSON answer to a default-codec request", requestCodec: 0, resp: boltclient.Response{Codec: boltclient.CodecJSON, Content: []byte(`{"a":1}`)}, want: "does not answer a request sent with codec 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decoded, err := decodeBoltResponse(tt.requestCodec, tt.resp)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("decoded=%+v err=%v, want error containing %q", decoded, err, tt.want)
			}
		})
	}

	decoded, err := decodeBoltResponse(boltclient.CodecJSON, boltclient.Response{Codec: 7})
	if decoded != nil || err != nil {
		t.Fatalf("a response without content has nothing to decode, got %+v, %v", decoded, err)
	}
}
