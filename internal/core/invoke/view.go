package invoke

import (
	"fmt"
	"strings"
)

// ResultView selects how a successful invocation is reported. The full view is
// the complete output: the plan, every diagnostic, and the result with each
// Java object as {"type", "fields", "fieldNames"}. The compact view reports what
// a caller acts on after a success: the result as plain JSON, the target it
// reached and the trace ID. A failure reports in full under either view, since
// the plan and diagnostics are what the caller acts on then; dry runs report in
// full too, since their purpose is the plan.
type ResultView string

const (
	ResultViewCompact ResultView = "compact"
	ResultViewFull    ResultView = "full"
)

// ParseResultView reads a caller's view choice. Empty selects def.
func ParseResultView(raw string, def ResultView) (ResultView, error) {
	switch view := ResultView(strings.ToLower(strings.TrimSpace(raw))); view {
	case "":
		return def, nil
	case ResultViewCompact, ResultViewFull:
		return view, nil
	}
	return "", fmt.Errorf("view must be compact or full; got %q", raw)
}

// CompactOutput is the compact-view report of a successful invocation.
type CompactOutput struct {
	Ok bool `json:"ok"`
	// Target is the address the plan resolved to, so a caller can see which
	// environment it reached without reading the plan.
	Target  string `json:"target,omitempty"`
	Profile string `json:"profile,omitempty"`
	TraceID string `json:"traceId,omitempty"`
	// PlanID replays this exact plan through sofarpc_replay in the same session.
	PlanID string `json:"planId,omitempty"`
	Result any    `json:"result,omitempty"`
}

// NewCompactOutput reports a successful execution of plan in the compact view.
func NewCompactOutput(plan Plan, outcome Outcome, planID string) CompactOutput {
	out := CompactOutput{
		Ok:      true,
		Result:  outcome.CompactResult,
		Target:  plan.Target.DirectURL,
		Profile: plan.Profile,
		PlanID:  planID,
	}
	if out.Target == "" {
		out.Target = string(plan.Target.Mode)
	}
	if traceID, ok := outcome.Diagnostics["traceId"].(string); ok {
		out.TraceID = traceID
	}
	return out
}
