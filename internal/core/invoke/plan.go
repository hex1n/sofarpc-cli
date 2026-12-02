// Package invoke owns the generic-invoke core path: it builds Plans from
// resolved target + contract + args, and it executes them through the
// pure-Go direct transport. The planning half remains independently
// testable, so dryRun never needs a runtime.
package invoke

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/hex1n/sofarpc-cli/internal/core/contract"
	"github.com/hex1n/sofarpc-cli/internal/core/invocationprops"
	"github.com/hex1n/sofarpc-cli/internal/core/target"
	"github.com/hex1n/sofarpc-cli/internal/errcode"
	"github.com/hex1n/sofarpc-cli/internal/javamodel"
	"github.com/hex1n/sofarpc-cli/internal/javatype"
)

const PlanSchemaVersion = "sofarpc.invoke.plan/v2"

// Input is what sofarpc_invoke passes in. Target fields are merged into
// target.Sources via target.Resolve — BuildPlan does that internally.
type Input struct {
	Service              string
	Method               string
	ParamTypes           []string
	Args                 any
	Version              string
	TargetAppName        string
	Target               target.Input
	InvocationProperties invocationprops.Declarations
}

// Plan is the replayable invocation payload plus diagnostics. Env-backed
// InvocationProperties stay redacted in the plan and are resolved immediately
// before a real invoke/replay touches the wire.
type Plan struct {
	SchemaVersion        string                       `json:"schemaVersion"`
	Service              string                       `json:"service"`
	Method               string                       `json:"method"`
	ParamTypes           []string                     `json:"paramTypes"`
	ReturnType           string                       `json:"returnType,omitempty"`
	Args                 []any                        `json:"args"`
	Version              string                       `json:"version,omitempty"`
	TargetAppName        string                       `json:"targetAppName,omitempty"`
	Target               target.Config                `json:"target"`
	InvocationProperties invocationprops.Declarations `json:"invocationProperties,omitempty"`
	Overloads            []javamodel.Method           `json:"overloads,omitempty"`
	Selected             int                          `json:"selected"`
	ContractSource       string                       `json:"contractSource,omitempty"`
	TargetLayers         []target.Layer               `json:"targetLayers,omitempty"`
	ArgSource            string                       `json:"argSource,omitempty"`
	// Profile records the Active Target Profile this plan was built under, for
	// replay provenance. It is additive to the v2 schema (omitempty) and does
	// not affect replay: the resolved Target and InvocationProperties are
	// already frozen above, so replay executes them verbatim.
	Profile string `json:"profile,omitempty"`
}

// ValidatePlanSchema rejects payload/session plans produced by incompatible
// future or pre-versioned plan shapes. Replay callers should run this before
// dry-run output or execution so unknown payloads are never treated as valid.
func ValidatePlanSchema(plan Plan, phase string) error {
	if strings.TrimSpace(plan.SchemaVersion) == PlanSchemaVersion {
		return nil
	}
	if strings.TrimSpace(plan.SchemaVersion) == "" {
		return errcode.New(errcode.PlanVersionUnsupported, phase,
			fmt.Sprintf("plan schemaVersion is missing; expected %q", PlanSchemaVersion)).
			WithHint("sofarpc_invoke", map[string]any{"dryRun": true},
				"produce a fresh replayable plan with invoke dryRun")
	}
	return errcode.New(errcode.PlanVersionUnsupported, phase,
		fmt.Sprintf("unsupported plan schemaVersion %q; expected %q", plan.SchemaVersion, PlanSchemaVersion)).
		WithHint("sofarpc_invoke", map[string]any{"dryRun": true},
			"produce a fresh replayable plan with invoke dryRun")
}

// ValidateReplayPlan rejects captured or literal plans that cannot be safely
// replayed. It owns the stable plan invariants so MCP session replay and
// literal payload replay fail with the same structured errors.
func ValidateReplayPlan(plan Plan, phase string) error {
	if err := ValidatePlanSchema(plan, phase); err != nil {
		return err
	}
	if strings.TrimSpace(plan.Service) == "" || strings.TrimSpace(plan.Method) == "" {
		return errcode.New(errcode.ArgsInvalid, phase,
			"plan is missing service or method").
			WithHint("sofarpc_invoke", map[string]any{"dryRun": true},
				"use invoke dryRun to get a valid plan shape")
	}
	if len(plan.Args) != len(plan.ParamTypes) {
		return errcode.New(errcode.ArgsInvalid, phase,
			fmt.Sprintf("plan arity mismatch: got %d args, paramTypes has %d", len(plan.Args), len(plan.ParamTypes))).
			WithHint("sofarpc_invoke", map[string]any{"dryRun": true},
				"use invoke dryRun to get a validated plan")
	}
	if err := contract.ValidateJSONNumberSafety(plan.Args); err != nil {
		return unsafeJSONNumberError(phase, plan.Service, plan.Method, err)
	}
	if strings.TrimSpace(plan.Target.Mode) == "" {
		return errcode.New(errcode.TargetMissing, phase,
			"plan has no target mode").
			WithHint("sofarpc_target", map[string]any{"explain": true},
				"resolve the target and re-plan")
	}
	if _, err := invocationprops.NormalizePlan(plan.InvocationProperties); err != nil {
		return invocationPropertiesInvalidError(phase, err)
	}
	return nil
}

// ValidateExecutablePlan applies replay-safe plan invariants plus the current
// pure-Go transport and argument rules before touching the wire layer.
func ValidateExecutablePlan(plan Plan, phase string) error {
	if err := ValidateReplayPlan(plan, phase); err != nil {
		return err
	}
	if plan.ArgSource == "skeleton" && len(plan.Args) > 0 {
		return errcode.New(errcode.ArgsInvalid, phase, "the plan contains generated argument placeholders; provide explicit args before execution").
			WithHint("sofarpc_invoke", map[string]any{"service": plan.Service, "method": plan.Method, "dryRun": true}, "build a new plan with explicit args")
	}
	if err := ValidateTargetTransport(plan.Target, phase); err != nil {
		return err
	}
	return validateJSONMethodContract(plan, phase)
}

// validateJSONMethodContract rejects the methods a provider's JSON decoder
// cannot dispatch. It finds the method by name alone and binds the arguments
// to whichever same-named method reflection lists first, so an overloaded
// name may run a different overload than the plan selected; and it refuses a
// void method before running it. Only a contract-resolved plan records the
// overloads and return type, so a trusted plan passes unchecked.
func validateJSONMethodContract(plan Plan, phase string) error {
	if !usesJSON(plan.Target) {
		return nil
	}
	var reason string
	switch {
	case len(plan.Overloads) > 1:
		reason = fmt.Sprintf("the service declares %d methods named %q and the provider's JSON decoder picks one by name only", len(plan.Overloads), plan.Method)
	case strings.TrimSpace(plan.ReturnType) == "void":
		reason = fmt.Sprintf("%q returns void and the provider's JSON decoder rejects void methods", plan.Method)
	default:
		return nil
	}
	return errcode.New(errcode.InvocationRejected, phase,
		"json serialization cannot call this method: "+reason+"; call it through a target whose serialization is hessian2").
		WithHint("sofarpc_target", map[string]any{"explain": true},
			"inspect where the resolved serialization comes from, then pick a profile or project config with serialization hessian2")
}

// usesJSON reports whether cfg executes through the provider's JSON
// serializer, whose argument shape and method rules differ from Hessian's.
func usesJSON(cfg target.Config) bool {
	return target.WireSerialization(cfg) == target.SerializationJSON
}

// BuildPlan resolves target + contract + args and returns a Plan.
// It never performs I/O — callers have already materialised target.Sources
// and plugged a contract.Store.
//
// Two modes:
//   - facade-store: facade != nil, standard path with overload
//     disambiguation and skeleton rendering.
//   - trusted: facade == nil, the agent supplies a complete
//     service/method/paramTypes/args tuple and we hand it straight to
//     the direct transport. The agent is expected to know the wire
//     shape from elsewhere (IDL, prior describe output, etc.).
//
// Failure modes (all *errcode.Error):
//   - target.missing: no layer supplied a target mode.
//   - workspace.facade-not-configured: trusted mode is missing paramTypes
//     or args — without a facade we cannot synthesize either.
//   - contract.*: propagated from contract.ResolveMethod (facade mode only).
//   - input.args-invalid: args provided with the wrong arity.
func BuildPlan(in Input, facade contract.Store, sources target.Sources) (Plan, error) {
	report := target.Resolve(in.Target, sources)
	if report.ProfileError != "" {
		return Plan{}, errcode.New(errcode.ProfileNotDefined, "invoke", report.ProfileError).
			WithHint("sofarpc_target", map[string]any{"explain": true},
				"list available profiles before selecting one")
	}
	if err := ValidateTargetResolved(report.Target, "invoke"); err != nil {
		return Plan{}, err
	}
	plannedInvocationProperties, err := planInvocationProperties(in, sources)
	if err != nil {
		return Plan{}, err
	}
	if facade == nil {
		return buildTrustedPlan(in, report, plannedInvocationProperties)
	}

	resolved, err := contract.ResolveMethod(facade, in.Service, in.Method, in.ParamTypes)
	if err != nil {
		return Plan{}, err
	}

	args, argSource, err := resolveArgs(in.Service, in.Method, in.Args, resolved.Method.ParamTypes, facade, usesJSON(report.Target))
	if err != nil {
		return Plan{}, err
	}

	return Plan{
		SchemaVersion:        PlanSchemaVersion,
		Service:              in.Service,
		Method:               in.Method,
		ParamTypes:           contract.WireParamTypes(resolved.Method.DeclaredParamTypes, facade),
		ReturnType:           resolved.Method.ReturnType,
		Args:                 args,
		Version:              strings.TrimSpace(in.Version),
		TargetAppName:        strings.TrimSpace(in.TargetAppName),
		Target:               report.Target,
		InvocationProperties: plannedInvocationProperties,
		Overloads:            resolved.Overloads,
		Selected:             resolved.Selected,
		ContractSource:       "facade-store",
		TargetLayers:         report.Layers,
		ArgSource:            argSource,
		Profile:              report.ActiveProfile,
	}, nil
}

// buildTrustedPlan is the facade-less path. The agent must supply
// service/method plus complete paramTypes + args — we cannot synthesize
// a skeleton or disambiguate overloads without an index. The error
// shapes deliberately mirror the facade-mode errors so MCP callers
// branch on the same codes regardless of which mode ran.
func buildTrustedPlan(in Input, report target.Report, plannedInvocationProperties invocationprops.Declarations) (Plan, error) {
	if strings.TrimSpace(in.Service) == "" {
		return Plan{}, errcode.New(errcode.ServiceMissing, "invoke",
			"service is required").
			WithHint("sofarpc_open", nil,
				"open a workspace or pass service on the invoke call")
	}
	if strings.TrimSpace(in.Method) == "" {
		return Plan{}, errcode.New(errcode.MethodMissing, "invoke",
			"method is required").
			WithHint("sofarpc_describe",
				map[string]any{"service": in.Service},
				"describe the service to see its methods")
	}
	if in.ParamTypes == nil {
		return Plan{}, errcode.New(errcode.FacadeNotConfigured, "invoke",
			"contract information is not attached; pass paramTypes on the invoke call to proceed in trusted mode").
			WithHint("sofarpc_doctor", nil,
				"doctor reports whether this workspace can describe methods or must use trusted-mode invoke")
	}
	if in.Args == nil {
		return Plan{}, errcode.New(errcode.FacadeNotConfigured, "invoke",
			"contract information is not attached; pass args on the invoke call — trusted mode cannot synthesize a skeleton").
			WithHint("sofarpc_doctor", nil,
				"doctor reports whether this workspace can describe methods or must use trusted-mode invoke")
	}
	expandedArgs, err := expandStringifiedJSONArgs(in.Args, in.ParamTypes)
	if err != nil {
		return Plan{}, errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("trusted mode expects %d arg(s): %v", len(in.ParamTypes), err)).
			WithHint("sofarpc_describe",
				describeHintArgs(in.Service, in.Method),
				"align args shape with paramTypes")
	}
	if err := contract.ValidateJSONNumberSafety(expandedArgs); err != nil {
		return Plan{}, unsafeJSONNumberError("invoke", in.Service, in.Method, err)
	}
	args, err := coerceArgsVector(expandedArgs, len(in.ParamTypes))
	if err != nil {
		return Plan{}, errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("trusted mode expects %d arg(s): %v", len(in.ParamTypes), err)).
			WithHint("sofarpc_describe",
				describeHintArgs(in.Service, in.Method),
				"align args shape with paramTypes")
	}
	if len(args) != len(in.ParamTypes) {
		return Plan{}, errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("arity mismatch: got %d args, paramTypes has %d", len(args), len(in.ParamTypes))).
			WithHint("sofarpc_describe",
				describeHintArgs(in.Service, in.Method),
				"align args length with paramTypes")
	}
	if usesJSON(report.Target) {
		args, err = contract.PlainJSONArgs(args)
		if err != nil {
			return Plan{}, errcode.New(errcode.ArgsInvalid, "invoke",
				fmt.Sprintf("normalize args: %v", err)).
				WithHint("sofarpc_describe",
					describeHintArgs(in.Service, in.Method),
					"json serialization takes plain JSON values without @type")
		}
	}
	return Plan{
		SchemaVersion:        PlanSchemaVersion,
		Service:              in.Service,
		Method:               in.Method,
		ParamTypes:           contract.WireParamTypes(in.ParamTypes, nil),
		Args:                 args,
		Version:              strings.TrimSpace(in.Version),
		TargetAppName:        strings.TrimSpace(in.TargetAppName),
		Target:               report.Target,
		InvocationProperties: plannedInvocationProperties,
		ContractSource:       "trusted",
		TargetLayers:         report.Layers,
		ArgSource:            "user",
		Profile:              report.ActiveProfile,
	}, nil
}

// planInvocationProperties merges invocation properties in the same
// descending precedence as target fields: the active profile's declarations
// overlay the base declarations, and local wins over shared within each tier.
// The layer order lives in target.InvocationPropertySources so plan building
// and doctor never drift apart.
func planInvocationProperties(in Input, sources target.Sources) (invocationprops.Declarations, error) {
	props, err := invocationprops.Merge(target.InvocationPropertySources(in.InvocationProperties, in.Target.Profile, sources)...)
	if err != nil {
		return nil, invocationPropertiesInvalidError("invoke", err)
	}
	return props, nil
}

func invocationPropertiesInvalidError(phase string, err error) *errcode.Error {
	return errcode.New(errcode.ArgsInvalid, phase, fmt.Sprintf("invalid invocationProperties: %v", err)).
		WithHint("sofarpc_doctor", nil,
			"inspect invocationProperties declarations and missing environment references")
}

func unsafeJSONNumberError(phase, service, method string, err error) *errcode.Error {
	return errcode.New(errcode.ArgsInvalid, phase, err.Error()).
		WithHint("sofarpc_describe", describeHintArgs(service, method),
			"send large Java Long values as decimal strings or explicit java.lang.Long wrappers")
}

// resolveArgs chooses the arg vector that will go on the wire.
//
//   - user args == nil          → render skeleton from paramTypes.
//   - stringified JSON + structured paramType → decode before shaping.
//   - len(user) == len(types)   → pass through verbatim (user retains @type duty).
//   - len(user) != len(types)   → input.args-invalid with an explicit message.
//
// argSource is "user" or "skeleton" so the MCP output can say which path
// was taken without re-deriving it.
//
// service/method are threaded through only to pre-fill the hint's
// NextArgs on arity errors — passing empty strings would give the agent
// a hint it can't follow, so an empty value is dropped from NextArgs
// rather than emitted.
func resolveArgs(service, method string, userArgs any, paramTypes []string, facade contract.Store, jsonShape bool) ([]any, string, error) {
	normalize := contract.NormalizeArgs
	if jsonShape {
		normalize = contract.NormalizeJSONArgs
	}
	if userArgs == nil {
		skeleton := decodeSkeleton(contract.BuildSkeleton(paramTypes, facade))
		if jsonShape {
			// The skeleton is rendered in the Hessian shape; show the caller
			// the shape a JSON target actually takes.
			plain, err := normalize(paramTypes, skeleton, facade)
			if err != nil {
				return nil, "", errcode.New(errcode.ArgsInvalid, "invoke",
					fmt.Sprintf("render json skeleton: %v", err)).
					WithHint("sofarpc_describe",
						describeHintArgs(service, method),
						"describe the method to see its paramTypes")
			}
			return plain, "skeleton", nil
		}
		// The skeleton renders source-canonical type names for readability;
		// this branch skips NormalizeArgs, so nested-class @type values must
		// be rewritten to JVM binary names here before they reach the wire.
		return contract.RewriteWireTypeNames(skeleton, facade), "skeleton", nil
	}
	expandedArgs, err := expandStringifiedJSONArgs(userArgs, paramTypes)
	if err != nil {
		return nil, "", errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("parse args: %v", err)).
			WithHint("sofarpc_describe",
				describeHintArgs(service, method),
				"describe the method to see its paramTypes")
	}
	vector, err := coerceArgsVector(expandedArgs, len(paramTypes))
	if err != nil {
		return nil, "", errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("method takes %d arg(s): %v", len(paramTypes), err)).
			WithHint("sofarpc_describe",
				describeHintArgs(service, method),
				"describe the method to see its paramTypes")
	}
	if len(vector) != len(paramTypes) {
		return nil, "", errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("arity mismatch: got %d args, method takes %d", len(vector), len(paramTypes))).
			WithHint("sofarpc_describe",
				describeHintArgs(service, method),
				"describe the method to see its paramTypes")
	}
	normalized, err := normalize(paramTypes, vector, facade)
	if err != nil {
		return nil, "", errcode.New(errcode.ArgsInvalid, "invoke",
			fmt.Sprintf("normalize args: %v", err)).
			WithHint("sofarpc_describe",
				describeHintArgs(service, method),
				"describe the method to inspect field types or pass a canonical payload")
	}
	return normalized, "user", nil
}

func expandStringifiedJSONArgs(raw any, paramTypes []string) (any, error) {
	text, ok := raw.(string)
	if !ok {
		return raw, nil
	}
	trimmed := strings.TrimSpace(text)
	if !shouldExpandStringifiedJSON(trimmed, paramTypes) {
		return raw, nil
	}
	parsed, err := decodeStringifiedJSONValue(trimmed)
	if err != nil {
		return nil, fmt.Errorf("stringified JSON: %w", err)
	}
	if trimmed[0] == '[' && len(paramTypes) == 1 && expectsStructuredJSONParam(paramTypes[0]) {
		return []any{parsed}, nil
	}
	return parsed, nil
}

func shouldExpandStringifiedJSON(trimmed string, paramTypes []string) bool {
	if trimmed == "" || len(paramTypes) == 0 {
		return false
	}
	switch trimmed[0] {
	case '[':
		if len(paramTypes) > 1 {
			return true
		}
		return expectsStructuredJSONParam(paramTypes[0])
	case '{':
		return len(paramTypes) == 1 && expectsStructuredJSONParam(paramTypes[0])
	default:
		return false
	}
}

func expectsStructuredJSONParam(paramType string) bool {
	spec := contract.ParseTypeSpec(paramType)
	if spec.Wildcard != contract.WildcardNone {
		spec = spec.Effective()
	}
	if spec.ArrayDepth > 0 {
		return true
	}
	switch javatype.Placeholder(spec.Base) {
	case javatype.PlaceholderObject, javatype.PlaceholderCollection, javatype.PlaceholderMap:
		return true
	default:
		return false
	}
}

func decodeStringifiedJSONValue(text string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("multiple JSON values")
		}
		return nil, err
	}
	return parsed, nil
}

func coerceArgsVector(raw any, arity int) ([]any, error) {
	if raw == nil {
		return nil, nil
	}
	if values, ok := raw.([]any); ok {
		return values, nil
	}
	if arity == 1 {
		return []any{raw}, nil
	}
	return nil, fmt.Errorf("pass args as a JSON array for multi-arg methods, got %T", raw)
}

// describeHintArgs builds the NextArgs payload for a describe hint. We
// only include fields that are non-empty — a hint the agent can actually
// run — and return nil when there is nothing useful to pre-fill.
func describeHintArgs(service, method string) map[string]any {
	if service == "" && method == "" {
		return nil
	}
	args := map[string]any{}
	if service != "" {
		args["service"] = service
	}
	if method != "" {
		args["method"] = method
	}
	return args
}

// decodeSkeleton converts []json.RawMessage into []any so the MCP
// SDK's schema inference doesn't mistake the bytes for a byte array.
func decodeSkeleton(raw []json.RawMessage) []any {
	out := make([]any, len(raw))
	for i, r := range raw {
		var v any
		if err := json.Unmarshal(r, &v); err != nil {
			v = string(r)
		}
		out[i] = v
	}
	return out
}
