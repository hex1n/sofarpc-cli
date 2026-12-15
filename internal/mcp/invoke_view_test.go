package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/errcode"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// viewFixtureResponse is a typical facade result: a wrapper object holding a
// long id beyond the JavaScript safe range, a BigDecimal and a list of DTOs.
func viewFixtureResponse(t *testing.T) []byte {
	t.Helper()
	appResponse := sofarpcwire.NormalizeArgs([]any{map[string]any{
		"@type":   "com.example.Result",
		"success": true,
		"id":      int64(1000000004326400001),
		"amount":  map[string]any{"@type": "java.math.BigDecimal", "value": "1.50"},
		"rows": []any{
			map[string]any{"@type": "com.example.Row", "code": "000001"},
		},
	}})[0]
	content, err := sofarpcwire.BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	return content
}

func viewFixtureProject(t *testing.T, url string) string {
	t.Helper()
	t.Setenv(envAllowInvoke, "true")
	t.Setenv(envAllowTargetOverride, "false")
	t.Setenv(envAllowedTargetHosts, "127.0.0.1")
	project := t.TempDir()
	writeOpenFile(t, project, ".sofarpc/config.json", fmt.Sprintf(`{"directUrl": %q}`, url))
	return project
}

func structuredMap(t *testing.T, content any) map[string]any {
	t.Helper()
	body, err := json.Marshal(content)
	if err != nil {
		t.Fatalf("marshal structured: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("unmarshal structured: %v", err)
	}
	return out
}

var compactFixtureResult = map[string]any{
	"success": true,
	"id":      "1000000004326400001",
	"amount":  "1.50",
	"rows":    []any{map[string]any{"code": "000001"}},
}

func TestInvoke_SuccessReportsCompactViewByDefault(t *testing.T) {
	url, stop := fakeDirectServer(t, viewFixtureResponse(t))
	defer stop()
	project := viewFixtureProject(t, url)

	body, _ := json.Marshal(map[string]any{
		"project": project, "service": "com.example.Facade", "method": "query",
		"types": []string{}, "args": []any{},
	})
	_, result := callInvokeResult(t, Options{}, body)
	out := structuredMap(t, result.StructuredContent)

	for _, absent := range []string{"plan", "diagnostics", "preflight", "error"} {
		if _, ok := out[absent]; ok {
			t.Errorf("compact success should leave out %q: %v", absent, out)
		}
	}
	if out["ok"] != true || out["target"] != url {
		t.Fatalf("compact envelope: %v", out)
	}
	if traceID, _ := out["traceId"].(string); traceID == "" {
		t.Fatalf("compact success should carry traceId: %v", out)
	}
	if !reflect.DeepEqual(out["result"], compactFixtureResult) {
		t.Fatalf("compact result\n got: %#v\nwant: %#v", out["result"], compactFixtureResult)
	}
}

func TestInvoke_FullViewKeepsJavaTypes(t *testing.T) {
	url, stop := fakeDirectServer(t, viewFixtureResponse(t))
	defer stop()
	project := viewFixtureProject(t, url)

	out := callInvoke(t, Options{}, map[string]any{
		"project": project, "service": "com.example.Facade", "method": "query",
		"types": []string{}, "args": []any{}, "view": "full",
	})
	if !out.Ok || out.Plan == nil || out.Diagnostics["transport"] == nil {
		t.Fatalf("full view should keep plan and diagnostics: %+v", out)
	}
	result, _ := out.Result.(map[string]any)
	if result["type"] != "com.example.Result" || result["fieldNames"] == nil {
		t.Fatalf("full view should keep the Java type wrapper: %#v", out.Result)
	}
}

func TestInvoke_RejectsUnknownView(t *testing.T) {
	out := callInvoke(t, Options{}, map[string]any{
		"service": "com.example.Facade", "method": "query", "types": []string{}, "args": []any{}, "view": "brief",
	})
	if out.Ok || out.Error == nil || out.Error.Code != errcode.ArgsInvalid {
		t.Fatalf("unknown view should be rejected as args invalid: %+v", out)
	}
}

func TestReplay_SuccessReportsCompactViewByDefault(t *testing.T) {
	url, stop := fakeDirectServer(t, viewFixtureResponse(t))
	defer stop()
	project := viewFixtureProject(t, url)

	preview := callInvoke(t, Options{}, map[string]any{
		"project": project, "service": "com.example.Facade", "method": "query",
		"types": []string{}, "args": []any{}, "dryRun": true,
	})
	if !preview.Ok || preview.Plan == nil {
		t.Fatalf("dry run should report the plan in full: %+v", preview)
	}

	body, _ := json.Marshal(map[string]any{"project": project, "payload": preview.Plan})
	result := callReplayToolResult(t, Options{}, body)
	out := structuredMap(t, result.StructuredContent)
	if _, ok := out["plan"]; ok {
		t.Errorf("compact replay success should leave out the plan: %v", out)
	}
	if out["ok"] != true || out["target"] != url || !reflect.DeepEqual(out["result"], compactFixtureResult) {
		t.Fatalf("compact replay: %v", out)
	}
}

func callReplayToolResult(t *testing.T, opts Options, raw json.RawMessage) *sdkmcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	client := connect(t, ctx, New(opts))
	defer client.Close()
	result, err := client.CallTool(ctx, &sdkmcp.CallToolParams{Name: "sofarpc_replay", Arguments: raw})
	if err != nil {
		t.Fatalf("call replay: %v", err)
	}
	return result
}

func TestInvoke_CompactViewCarriesSessionPlanID(t *testing.T) {
	url, stop := fakeDirectServer(t, viewFixtureResponse(t))
	defer stop()
	project := viewFixtureProject(t, url)
	sessions := NewSessionStore()
	session := sessions.Create(Session{ProjectRoot: project})

	body, _ := json.Marshal(map[string]any{
		"sessionId": session.ID, "service": "com.example.Facade", "method": "query",
		"types": []string{}, "args": []any{},
	})
	_, result := callInvokeResult(t, Options{Sessions: sessions}, body)
	out := structuredMap(t, result.StructuredContent)
	planID, _ := out["planId"].(string)
	if out["ok"] != true || planID == "" {
		t.Fatalf("compact success in a session should carry planId: %v", out)
	}
	if _, ok := sessions.PlanByID(session.ID, planID); !ok {
		t.Fatalf("planId %q does not address a captured plan", planID)
	}
}
