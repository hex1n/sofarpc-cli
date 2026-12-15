package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/core/invoke"
	"github.com/hex1n/sofarpc-cli/internal/core/projectconfig"
	"github.com/hex1n/sofarpc-cli/internal/errcode"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
)

func runViewCall(t *testing.T, extra ...string) map[string]any {
	t.Helper()
	t.Setenv(invoke.EnvAllowInvoke, "true")
	appResponse := sofarpcwire.NormalizeArgs([]any{map[string]any{
		"@type":   "com.foo.Result",
		"success": true,
		"amount":  map[string]any{"@type": "java.math.BigDecimal", "value": "1.50"},
	}})[0]
	responseBytes, err := sofarpcwire.BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	directURL, _, stop := captureBoltServer(t, responseBytes)
	defer stop()
	root := t.TempDir()
	seedProjectConfig(t, root, projectconfig.KindLocal, `{"directUrl":"`+directURL+`"}`)

	var buf bytes.Buffer
	args := append([]string{"-project", root, "-service", "com.foo.UserFacade", "-method", "query", "-types=", "-args", "[]"}, extra...)
	if err := runCall(&buf, args); err != nil {
		t.Fatalf("call failed: %v\noutput: %s", err, buf.String())
	}
	var out map[string]any
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("call output is not JSON: %v\n%s", err, buf.String())
	}
	out["_target"] = directURL
	return out
}

// Scripts parse the CLI output, so its default stays the full view.
func TestRunCall_DefaultsToFullView(t *testing.T) {
	out := runViewCall(t)
	result, _ := out["result"].(map[string]any)
	if out["plan"] == nil || out["diagnostics"] == nil || result["type"] != "com.foo.Result" || result["fields"] == nil {
		t.Fatalf("default CLI output should be the full view: %v", out)
	}
}

func TestRunCall_CompactView(t *testing.T) {
	out := runViewCall(t, "-view", "compact")
	if _, ok := out["plan"]; ok {
		t.Errorf("compact view should leave out the plan: %v", out)
	}
	if _, ok := out["diagnostics"]; ok {
		t.Errorf("compact view should leave out diagnostics on success: %v", out)
	}
	want := map[string]any{"success": true, "amount": "1.50"}
	if out["ok"] != true || out["target"] != out["_target"] || !reflect.DeepEqual(out["result"], want) {
		t.Fatalf("compact view: %v", out)
	}
	if traceID, _ := out["traceId"].(string); traceID == "" {
		t.Fatalf("compact view should carry traceId: %v", out)
	}
}

func TestRunCall_RejectsUnknownView(t *testing.T) {
	var buf bytes.Buffer
	err := runCall(&buf, []string{"-project", t.TempDir(), "-service", "com.foo.UserFacade", "-method", "query", "-types=", "-args", "[]", "-view", "brief"})
	if err == nil {
		t.Fatalf("unknown view should fail\noutput: %s", buf.String())
	}
	out := decodeCallOutput(t, buf.Bytes())
	if out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("unknown view should be args invalid: %+v", out)
	}
}
