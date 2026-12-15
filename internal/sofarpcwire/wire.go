package sofarpcwire

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

const (
	RequestClass  = "com.alipay.sofa.rpc.core.request.SofaRequest"
	ResponseClass = "com.alipay.sofa.rpc.core.response.SofaResponse"
	javaTypeKey   = "@type"

	DefaultVersion    = "1.0"
	GenericType       = "2"
	InvokeTypeSync    = "sync"
	RequestBaggageKey = "rpc_req_baggage"
)

type RequestSpec struct {
	Service    string
	Method     string
	ParamTypes []string
	// Args are contract-normalized JSON-like values. BuildGenericRequest calls
	// PrepareArgs to adapt typed maps and collections for Hessian encoding.
	Args           []any
	Version        string
	UniqueID       string
	TargetAppName  string
	RequestBaggage map[string]string
	// Trace is the caller's SOFATracer context. The zero value sends no
	// trace, which leaves the provider to mint its own trace id.
	Trace TraceContext
}

type EncodedRequest struct {
	Class                   string
	Header                  map[string]string
	Content                 []byte
	TargetServiceUniqueName string
}

type DecodedResponse struct {
	IsError       bool
	ErrorMsg      string
	AppResponse   any
	ResponseProps map[string]string

	// plainJSON marks an AppResponse the JSON codec decoded: it is already
	// tool-output JSON and must not go through the Hessian formatter, which
	// would read a business field named "@type" as a Java class marker.
	plainJSON bool
}

// Result returns the application value in the full JSON shape tool output
// uses: every Java object as {"type", "fields", "fieldNames"}.
func (r DecodedResponse) Result() (any, error) {
	if r.plainJSON {
		return r.AppResponse, nil
	}
	return FormatValueSafe(r.AppResponse)
}

// CompactResult returns the application value with the Hessian type wrappers
// removed: an object becomes its fields, a typed list or map its items or
// entries, and a BigDecimal, BigInteger or a long beyond the JavaScript safe
// range a decimal string. A JSON-codec response carries no wrappers, so it is
// returned as decoded.
func (r DecodedResponse) CompactResult() (any, error) {
	if r.plainJSON {
		return r.AppResponse, nil
	}
	return formatValueSafe(r.AppResponse, true)
}

type javaLinkedHashMap map[string]interface{}

func (javaLinkedHashMap) JavaClassName() string { return "java.util.LinkedHashMap" }

type javaTypedObject struct {
	typeName string
	fields   map[string]interface{}
}

// javaArrayList carries a Go slice that should land on the wire as
// java.util.ArrayList. We use this instead of the Arrays$ArrayList
// JDK-internal class because some SOFARPC servers' hessian2 factories
// don't register the internal type and fall back to Map-of-index or fail
// to decode; java.util.ArrayList is the lowest-common-denominator shape.
type javaArrayList struct {
	values []interface{}
}

func (*javaArrayList) JavaClassName() string { return "java.util.ArrayList" }

func (j *javaArrayList) Get() []interface{} { return append([]interface{}(nil), j.values...) }

func (j *javaArrayList) Set(values []interface{}) {
	j.values = append([]interface{}(nil), values...)
}

func validateRequestSpec(spec RequestSpec) error {
	if strings.TrimSpace(spec.Service) == "" {
		return fmt.Errorf("service is required")
	}
	if strings.TrimSpace(spec.Method) == "" {
		return fmt.Errorf("method is required")
	}
	if len(spec.ParamTypes) != len(spec.Args) {
		return fmt.Errorf("paramTypes/args length mismatch: %d != %d", len(spec.ParamTypes), len(spec.Args))
	}
	return nil
}

func BuildGenericRequest(spec RequestSpec) (EncodedRequest, error) {
	if err := validateRequestSpec(spec); err != nil {
		return EncodedRequest{}, err
	}

	targetServiceUniqueName := TargetServiceUniqueName(spec.Service, spec.Version, spec.UniqueID)
	header := requestHeader(spec.Method, targetServiceUniqueName, spec.TargetAppName)

	preparedArgs := PrepareArgs(spec.Args)
	requestProps := fixedGenericRequestProps()
	if err := addRequestBaggage(requestProps, spec.RequestBaggage); err != nil {
		return EncodedRequest{}, err
	}
	addTraceContext(requestProps, spec.Trace)
	var targetAppName *string
	if strings.TrimSpace(spec.TargetAppName) != "" {
		value := strings.TrimSpace(spec.TargetAppName)
		targetAppName = &value
	}

	enc := newHessianWriter()
	if err := enc.writeSofaRequest(spec.Method, targetServiceUniqueName, requestProps, spec.ParamTypes, targetAppName); err != nil {
		return EncodedRequest{}, fmt.Errorf("encode SofaRequest: %w", err)
	}
	for i, arg := range preparedArgs {
		if err := enc.writeValue(arg); err != nil {
			return EncodedRequest{}, fmt.Errorf("encode arg %d: %w", i, err)
		}
	}

	return EncodedRequest{
		Class:                   RequestClass,
		Header:                  header,
		Content:                 enc.Bytes(),
		TargetServiceUniqueName: targetServiceUniqueName,
	}, nil
}

func fixedGenericRequestProps() map[string]interface{} {
	return map[string]interface{}{
		"sofa_head_generic_type": GenericType,
		"type":                   InvokeTypeSync,
		"generic.revise":         "true",
	}
}

func addRequestBaggage(requestProps map[string]interface{}, baggage map[string]string) error {
	normalized, err := normalizeRequestBaggage(baggage)
	if err != nil || len(normalized) == 0 {
		return err
	}
	requestBaggage := make(map[string]interface{}, len(normalized))
	for key, value := range normalized {
		requestBaggage[key] = value
	}
	requestProps[RequestBaggageKey] = requestBaggage
	return nil
}

// normalizeRequestBaggage trims baggage keys and rejects the ones no codec
// can carry: an empty key, or two keys that collide once trimmed.
func normalizeRequestBaggage(baggage map[string]string) (map[string]string, error) {
	if len(baggage) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(baggage))
	for key := range baggage {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(baggage))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if err := validateRequestBaggageKey(key); err != nil {
			return nil, err
		}
		if _, ok := out[key]; ok {
			return nil, fmt.Errorf("request baggage key %q is duplicated after trimming", key)
		}
		out[key] = baggage[rawKey]
	}
	return out, nil
}

// addTraceContext encodes the caller's trace so a SOFATracer-enabled
// provider adopts our trace id instead of minting its own. An empty
// trace id means the caller opted out, so nothing is written.
func addTraceContext(requestProps map[string]interface{}, trace TraceContext) {
	if strings.TrimSpace(trace.TraceID) == "" {
		return
	}
	requestProps[TraceContextKey] = trace.props()
}

func validateRequestBaggageKey(key string) error {
	if key == "" {
		return fmt.Errorf("request baggage key must not be empty")
	}
	return nil
}

func DecodeResponse(content []byte) (DecodedResponse, error) {
	return decodeSofaResponse(content)
}

func TargetServiceUniqueName(service, version, uniqueID string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		version = DefaultVersion
	}
	uniqueName := strings.TrimSpace(service) + ":" + version
	if strings.TrimSpace(uniqueID) != "" {
		uniqueName += ":" + strings.TrimSpace(uniqueID)
	}
	return uniqueName
}

func LoadArgsFile(path string) ([]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var raw []any
	dec := json.NewDecoder(f)
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// PrepareArgs adapts contract-normalized JSON-like args for the Hessian writer
// by replacing typed maps and collections with Java class adapters.
func PrepareArgs(args []any) []any {
	out := make([]any, len(args))
	for i, arg := range args {
		out[i] = PrepareValue(arg)
	}
	return out
}

// PrepareValue adapts one contract-normalized value for Hessian encoding.
func PrepareValue(v any) any {
	return normalizeValue(v)
}

// NormalizeArgs is kept for compatibility with existing tests and callers.
// New code should use PrepareArgs to avoid confusion with contract.NormalizeArgs.
func NormalizeArgs(args []any) []any {
	return PrepareArgs(args)
}

func FormatValue(v any) any {
	out, err := FormatValueSafe(v)
	if err != nil {
		return map[string]any{
			"error": err.Error(),
		}
	}
	return out
}

func FormatValueSafe(v any) (out any, err error) {
	return formatValueSafe(v, false)
}

func formatValueSafe(v any, compact bool) (out any, err error) {
	state := formatState{stack: map[formatVisit]string{}, compact: compact}
	defer func() {
		if recovered := recover(); recovered != nil {
			out = nil
			err = fmt.Errorf("format value panic: %v", recovered)
		}
	}()
	return state.formatValue(v, "result", 0)
}

type formatVisit struct {
	typ  reflect.Type
	kind reflect.Kind
	ptr  uintptr
}

type formatState struct {
	stack map[formatVisit]string
	// compact drops the decoder's Java type wrappers; see CompactResult.
	compact bool
}

func (s *formatState) formatValue(v any, path string, depth int) (any, error) {
	if depth > defaultHessianMaxDepth {
		return nil, fmt.Errorf("format value depth at %s exceeds limit %d", path, defaultHessianMaxDepth)
	}
	switch value := v.(type) {
	case nil, bool, string, float64, int32, int16, int8, int, uint32, uint16, uint8, uint:
		return value, nil
	case int64:
		return s.formatInt64(value), nil
	case uint64:
		if value > math.MaxInt64 {
			if s.compact {
				return strconv.FormatUint(value, 10), nil
			}
			return value, nil
		}
		return s.formatInt64(int64(value)), nil
	case *decodedList:
		return s.formatDecodedList(value, path, depth)
	case decodedObject:
		if s.compact {
			return s.formatCompactObject(value, path, depth)
		}
		return s.formatStringMap(map[string]interface{}(value), path, depth)
	case decodedTypedMap:
		if s.compact {
			entries, _ := value["entries"].(map[string]interface{})
			return s.formatStringMap(entries, path, depth)
		}
		return s.formatStringMap(map[string]interface{}(value), path, depth)
	case map[string]interface{}:
		return s.formatStringMap(value, path, depth)
	case map[interface{}]interface{}:
		leave, err := s.enter(value, path)
		if err != nil {
			return nil, err
		}
		defer leave()
		converted := make(map[string]interface{}, len(value))
		for key, item := range value {
			converted[fmt.Sprint(key)] = item
		}
		return s.formatStringMap(converted, path, depth)
	case []any:
		leave, err := s.enter(value, path)
		if err != nil {
			return nil, err
		}
		defer leave()
		out := make([]any, len(value))
		for i, item := range value {
			formatted, err := s.formatValue(item, fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = formatted
		}
		return out, nil
	case []string:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = item
		}
		return out, nil
	case []int64:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = s.formatInt64(item)
		}
		return out, nil
	case []float64:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = item
		}
		return out, nil
	case []bool:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = item
		}
		return out, nil
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		leave, err := s.enterReflect(rv, path)
		if err != nil {
			return nil, err
		}
		defer leave()
		out := make([]any, rv.Len())
		for i := range out {
			item := rv.Index(i)
			if !item.CanInterface() {
				return nil, fmt.Errorf("format value at %s[%d]: value cannot be represented as interface", path, i)
			}
			formatted, err := s.formatValue(item.Interface(), fmt.Sprintf("%s[%d]", path, i), depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = formatted
		}
		return out, nil
	case reflect.Map:
		leave, err := s.enterReflect(rv, path)
		if err != nil {
			return nil, err
		}
		defer leave()
		converted := make(map[string]interface{}, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			key := iter.Key()
			value := iter.Value()
			if !key.CanInterface() || !value.CanInterface() {
				return nil, fmt.Errorf("format value at %s: map key/value cannot be represented as interface", path)
			}
			converted[fmt.Sprint(key.Interface())] = value.Interface()
		}
		return s.formatStringMap(converted, path, depth)
	default:
		return v, nil
	}
}

func (s *formatState) formatDecodedList(value *decodedList, path string, depth int) (any, error) {
	if value == nil {
		return nil, nil
	}
	leave, err := s.enter(value, path)
	if err != nil {
		return nil, err
	}
	defer leave()

	items := make([]any, len(value.items))
	for i, item := range value.items {
		formatted, err := s.formatValue(item, fmt.Sprintf("%s[%d]", path, i), depth+1)
		if err != nil {
			return nil, err
		}
		items[i] = formatted
	}
	if value.typeName == "" || s.compact {
		return items, nil
	}
	return map[string]any{
		"type":  value.typeName,
		"items": items,
	}, nil
}

// formatCompactObject renders a decoded Java object as its fields alone.
// BigDecimal and BigInteger become decimal strings, so no digit is lost on the
// way through a JavaScript client.
func (s *formatState) formatCompactObject(value decodedObject, path string, depth int) (any, error) {
	fields, _ := value["fields"].(map[string]interface{})
	switch typeName, _ := value["type"].(string); typeName {
	case "java.math.BigDecimal":
		if text, ok := fields["value"].(string); ok {
			return text, nil
		}
	case "java.math.BigInteger":
		if text, ok := bigIntegerText(fields); ok {
			return text, nil
		}
	}
	if fields == nil {
		return map[string]any{}, nil
	}
	return s.formatStringMap(fields, path, depth)
}

// bigIntegerText rebuilds a BigInteger from the fields Hessian writes for it:
// signum and mag, the magnitude as big-endian 32-bit words.
func bigIntegerText(fields map[string]interface{}) (string, bool) {
	signum, ok := fields["signum"].(int64)
	if !ok || signum < -1 || signum > 1 {
		return "", false
	}
	words, ok := fields["mag"].(*decodedList)
	if !ok {
		return "", false
	}
	magnitude := new(big.Int)
	for _, item := range words.items {
		word, ok := item.(int64)
		if !ok {
			return "", false
		}
		magnitude.Lsh(magnitude, 32)
		magnitude.Or(magnitude, new(big.Int).SetUint64(uint64(uint32(word))))
	}
	if signum < 0 {
		magnitude.Neg(magnitude)
	}
	return magnitude.String(), true
}

// formatInt64 keeps a long a JavaScript client can read back exactly: within
// the safe range as a number, beyond it as the boxed-scalar wrapper in the full
// view and as a decimal string in the compact view.
func (s *formatState) formatInt64(value int64) any {
	if s.compact && (value > jsSafeInteger || value < -jsSafeInteger) {
		return strconv.FormatInt(value, 10)
	}
	return jsSafeInt64(value)
}

func (s *formatState) enter(v any, path string) (func(), error) {
	return s.enterReflect(reflect.ValueOf(v), path)
}

func (s *formatState) enterReflect(rv reflect.Value, path string) (func(), error) {
	key, ok := formatVisitKey(rv)
	if !ok {
		return func() {}, nil
	}
	if existing, seen := s.stack[key]; seen {
		return nil, fmt.Errorf("format value cycle detected at %s; already visited at %s", path, existing)
	}
	s.stack[key] = path
	return func() {
		delete(s.stack, key)
	}, nil
}

func formatVisitKey(rv reflect.Value) (formatVisit, bool) {
	if !rv.IsValid() {
		return formatVisit{}, false
	}
	switch rv.Kind() {
	case reflect.Map, reflect.Ptr, reflect.Slice:
		if rv.IsNil() {
			return formatVisit{}, false
		}
		return formatVisit{typ: rv.Type(), kind: rv.Kind(), ptr: rv.Pointer()}, true
	default:
		return formatVisit{}, false
	}
}

func normalizeValue(v any) any {
	switch value := v.(type) {
	case json.Number:
		return normalizeNumber(value)
	case []any:
		return normalizeSlice(value)
	case map[string]interface{}:
		return normalizeStringMap(value)
	default:
		return value
	}
}

func normalizeNumber(n json.Number) any {
	raw := n.String()
	if strings.ContainsAny(raw, ".eE") {
		if value, err := n.Float64(); err == nil {
			return value
		}
		return raw
	}
	if value, err := n.Int64(); err == nil {
		return value
	}
	if value, err := n.Float64(); err == nil {
		return value
	}
	return raw
}

func normalizeSlice(items []any) any {
	out := make([]interface{}, len(items))
	for i, item := range items {
		out[i] = normalizeValue(item)
	}
	return &javaArrayList{values: out}
}

func normalizeStringMap(input map[string]interface{}) any {
	if className, ok := input[javaTypeKey].(string); ok && strings.TrimSpace(className) != "" {
		if unwrapped, ok := unwrapBoxedScalar(strings.TrimSpace(className), input); ok {
			return unwrapped
		}
		fields := make(map[string]interface{}, len(input)-1)
		for key, value := range input {
			if key == javaTypeKey {
				continue
			}
			fields[key] = normalizeValue(value)
		}
		return javaTypedObject{
			typeName: strings.TrimSpace(className),
			fields:   fields,
		}
	}
	out := make(javaLinkedHashMap, len(input))
	for key, value := range input {
		out[key] = normalizeValue(value)
	}
	return out
}

// jsSafeInteger is Number.MAX_SAFE_INTEGER. A Java long past it cannot survive
// the tool result's trip through a JavaScript MCP client as a bare JSON number:
// an id read back rounded, then pasted into the next call, silently addresses a
// neighbouring entity. Values outside the range are rendered in the same
// wrapper form unwrapBoxedScalar accepts, so what the caller sees is exactly
// what it can send back. contract.jsSafeLong applies the same rule to plans.
const jsSafeInteger = 1<<53 - 1

func jsSafeInt64(value int64) any {
	if value > jsSafeInteger || value < -jsSafeInteger {
		return map[string]any{
			javaTypeKey: "java.lang.Long",
			"value":     strconv.FormatInt(value, 10),
		}
	}
	return value
}

// invalidBoxedScalar carries a malformed {"@type":"java.lang.Long", ...}
// wrapper to the encoder, which rejects it. Falling back to a typed object
// would land the field as null on the server — a silent wrong value is worse
// than a failed call.
type invalidBoxedScalar struct {
	typeName string
	reason   string
}

// unwrapBoxedScalar folds {"@type":"java.lang.Long","value":"4827235553694269
// 44"} into a native Hessian scalar. Java's Hessian2 has no field-based
// deserializer for the wrapper classes, so writing one as an object definition
// gives the server a null field. Callers use this form to carry a value beyond
// the JS safe-integer range as a string, so it has to reach the wire intact.
func unwrapBoxedScalar(className string, input map[string]interface{}) (any, bool) {
	switch className {
	case "java.lang.Long", "java.lang.Integer", "java.lang.Short", "java.lang.Byte",
		"java.lang.Double", "java.lang.Float", "java.lang.Boolean",
		"java.lang.Character", "java.lang.String":
	default:
		return nil, false
	}
	raw, ok := input["value"]
	if !ok || len(input) != 2 {
		return invalidBoxedScalar{className, `expects exactly one "value" field`}, true
	}
	value, err := coerceBoxedScalar(className, normalizeValue(raw))
	if err != nil {
		return invalidBoxedScalar{className, err.Error()}, true
	}
	return value, true
}

func coerceBoxedScalar(className string, value any) (any, error) {
	switch className {
	case "java.lang.Boolean":
		switch typed := value.(type) {
		case bool:
			return typed, nil
		case string:
			return strconv.ParseBool(strings.TrimSpace(typed))
		}
	case "java.lang.Character", "java.lang.String":
		if typed, ok := value.(string); ok {
			return typed, nil
		}
	case "java.lang.Double", "java.lang.Float":
		switch typed := value.(type) {
		case float64:
			return typed, nil
		case int64:
			return float64(typed), nil
		case string:
			return strconv.ParseFloat(strings.TrimSpace(typed), 64)
		}
	default:
		var number int64
		switch typed := value.(type) {
		case int64:
			number = typed
		case string:
			parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
			if err != nil {
				return nil, err
			}
			number = parsed
		default:
			return nil, fmt.Errorf("value %v is not an integer", value)
		}
		switch className {
		case "java.lang.Integer":
			if number < math.MinInt32 || number > math.MaxInt32 {
				return nil, fmt.Errorf("value %d is out of int range", number)
			}
			return int32(number), nil
		case "java.lang.Short":
			if number < math.MinInt16 || number > math.MaxInt16 {
				return nil, fmt.Errorf("value %d is out of short range", number)
			}
			return int16(number), nil
		case "java.lang.Byte":
			if number < math.MinInt8 || number > math.MaxInt8 {
				return nil, fmt.Errorf("value %d is out of byte range", number)
			}
			return int8(number), nil
		}
		return number, nil
	}
	return nil, fmt.Errorf("value %v is not a %s", value, className)
}

func formatStringMap(input map[string]interface{}) any {
	out, err := (&formatState{stack: map[formatVisit]string{}}).formatStringMap(input, "result", 0)
	if err != nil {
		return map[string]any{
			"error": err.Error(),
		}
	}
	return out
}

func (s *formatState) formatStringMap(input map[string]interface{}, path string, depth int) (any, error) {
	leave, err := s.enter(input, path)
	if err != nil {
		return nil, err
	}
	defer leave()

	if className, ok := input[javaTypeKey].(string); ok && className != "" && !s.compact {
		fields := make(map[string]any, len(input)-1)
		fieldNames := make([]string, 0, len(input)-1)
		for key, value := range input {
			if key == javaTypeKey {
				continue
			}
			formatted, err := s.formatValue(value, path+"."+key, depth+1)
			if err != nil {
				return nil, err
			}
			fields[key] = formatted
			fieldNames = append(fieldNames, key)
		}
		sort.Strings(fieldNames)
		return map[string]any{
			"type":       className,
			"fields":     fields,
			"fieldNames": fieldNames,
		}, nil
	}

	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := make(map[string]any, len(input))
	for _, key := range keys {
		formatted, err := s.formatValue(input[key], path+"."+key, depth+1)
		if err != nil {
			return nil, err
		}
		out[key] = formatted
	}
	return out, nil
}

func cloneStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func requestHeader(method, targetServiceUniqueName, targetAppName string) map[string]string {
	header := map[string]string{
		"service":                  targetServiceUniqueName,
		"sofa_head_method_name":    method,
		"sofa_head_target_service": targetServiceUniqueName,
		"sofa_head_generic_type":   GenericType,
		"type":                     InvokeTypeSync,
		"generic.revise":           "true",
	}
	if strings.TrimSpace(targetAppName) != "" {
		header["sofa_head_target_app"] = targetAppName
	}
	return header
}
