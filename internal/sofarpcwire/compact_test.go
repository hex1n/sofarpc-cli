package sofarpcwire

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// fullSuccessDTOJSON is the full-view result of response-success-dto.json as
// the formatter produced it before the compact view existed. The full view is a
// published output contract, so it must not move by a byte.
const fullSuccessDTOJSON = `{"fieldNames":["success","message","primary","items","itemByCode","count","status"],"fields":{"count":{"fieldNames":["signum","bitCount","bitLength","lowestSetBit","firstNonzeroIntNum","mag"],"fields":{"bitCount":0,"bitLength":0,"firstNonzeroIntNum":0,"lowestSetBit":0,"mag":{"items":[42],"type":"[int"},"signum":1},"type":"java.math.BigInteger"},"itemByCode":{"entries":{"primary":{"fieldNames":["code","status","amount"],"fields":{"amount":{"fieldNames":["value"],"fields":{"value":"1000.50"},"type":"java.math.BigDecimal"},"code":"primary","status":"ACTIVE"},"type":"com.example.FixtureItem"}},"type":"java.util.LinkedHashMap"},"items":[{"fieldNames":["code","status","amount"],"fields":{"amount":{"fieldNames":["value"],"fields":{"value":"1000.50"},"type":"java.math.BigDecimal"},"code":"primary","status":"ACTIVE"},"type":"com.example.FixtureItem"}],"message":"ok-中😀","primary":{"fieldNames":["code","status","amount"],"fields":{"amount":{"fieldNames":["value"],"fields":{"value":"1000.50"},"type":"java.math.BigDecimal"},"code":"primary","status":"ACTIVE"},"type":"com.example.FixtureItem"},"status":{"fieldNames":["name"],"fields":{"name":"ACTIVE"},"type":"com.example.FixtureStatus"},"success":true},"type":"com.example.FixtureResult"}`

func decodeGoldenResponseContent(t *testing.T, name string) DecodedResponse {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "golden", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		ContentHex string `json:"contentHex"`
	}
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	content, err := hex.DecodeString(fixture.ContentHex)
	if err != nil {
		t.Fatalf("decode contentHex: %v", err)
	}
	resp, err := DecodeResponse(content)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	return resp
}

func marshalResult(t *testing.T, value any, err error) string {
	t.Helper()
	if err != nil {
		t.Fatalf("format result: %v", err)
	}
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return string(body)
}

func TestCompactResult_JavaGoldenDTO(t *testing.T) {
	resp := decodeGoldenResponseContent(t, "response-success-dto.json")

	full, err := resp.Result()
	if got := marshalResult(t, full, err); got != fullSuccessDTOJSON {
		t.Fatalf("full view changed\n got: %s\nwant: %s", got, fullSuccessDTOJSON)
	}

	compact, err := resp.CompactResult()
	got := marshalResult(t, compact, err)
	// The enum stays {"name": ...}: without the contract a one-field object
	// named "name" cannot be told from an enum, and the compact view does not guess.
	want := `{"count":"42","itemByCode":{"primary":{"amount":"1000.50","code":"primary","status":"ACTIVE"}},"items":[{"amount":"1000.50","code":"primary","status":"ACTIVE"}],"message":"ok-中😀","primary":{"amount":"1000.50","code":"primary","status":"ACTIVE"},"status":{"name":"ACTIVE"},"success":true}`
	if got != want {
		t.Fatalf("compact view\n got: %s\nwant: %s", got, want)
	}
}

func TestCompactResult_JavaGoldenSharedReference(t *testing.T) {
	resp := decodeGoldenResponseContent(t, "response-list-first-shared-reference.json")
	compact, err := resp.CompactResult()
	got := marshalResult(t, compact, err)
	want := `{"items":[{"amount":"1","code":"shared","status":"ACTIVE"}],"laterAmount":"1"}`
	if got != want {
		t.Fatalf("compact view\n got: %s\nwant: %s", got, want)
	}
}

func TestCompactResult_ExactNumbers(t *testing.T) {
	appResponse := javaTypedObject{
		typeName: "com.example.Numbers",
		fields: map[string]interface{}{
			"id":       int64(1000000004326400001),
			"small":    int64(42),
			"negative": javaTypedObject{typeName: "java.math.BigInteger", fields: map[string]interface{}{"signum": int32(-1), "mag": []any{int32(1), int32(5)}}},
			"highWord": javaTypedObject{typeName: "java.math.BigInteger", fields: map[string]interface{}{"signum": int32(1), "mag": []any{int32(-1)}}},
			"zero":     javaTypedObject{typeName: "java.math.BigInteger", fields: map[string]interface{}{"signum": int32(0), "mag": []any{}}},
		},
	}
	content, err := BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	resp, err := DecodeResponse(content)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}

	compact, err := resp.CompactResult()
	got := marshalResult(t, compact, err)
	want := `{"highWord":"4294967295","id":"1000000004326400001","negative":"-4294967301","small":42,"zero":"0"}`
	if got != want {
		t.Fatalf("compact view\n got: %s\nwant: %s", got, want)
	}

	full, err := resp.Result()
	fields := full.(map[string]any)["fields"].(map[string]any)
	if got := marshalResult(t, fields["id"], err); got != `{"@type":"java.lang.Long","value":"1000000004326400001"}` {
		t.Fatalf("full view long = %s", got)
	}
}

// A business Map whose keys match the decoder's wrapper keys is data, not a
// wrapper: the compact view must keep every key.
func TestCompactResult_KeepsBusinessMapLookingLikeWrapper(t *testing.T) {
	appResponse := map[string]interface{}{
		"type":       "order",
		"fields":     map[string]interface{}{"value": "1.5"},
		"fieldNames": []string{"value"},
		"entries":    map[string]interface{}{"a": "b"},
	}
	content, err := BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	resp, err := DecodeResponse(content)
	if err != nil {
		t.Fatalf("DecodeResponse: %v", err)
	}
	compact, err := resp.CompactResult()
	got := marshalResult(t, compact, err)
	want := `{"entries":{"a":"b"},"fieldNames":["value"],"fields":{"value":"1.5"},"type":"order"}`
	if got != want {
		t.Fatalf("compact view\n got: %s\nwant: %s", got, want)
	}
}
