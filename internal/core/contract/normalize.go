package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"

	"github.com/hex1n/sofarpc-cli/internal/javamodel"
	"github.com/hex1n/sofarpc-cli/internal/javatype"
)

// NormalizeArgs performs contract-aware semantic normalization. Its output is
// still replayable JSON-like data; sofarpcwire owns the later Hessian adapter
// preparation step.
func NormalizeArgs(paramTypes []string, args []any, store Store) ([]any, error) {
	return normalizeArgs(paramTypes, args, store, shapeTyped)
}

// NormalizeJSONArgs normalizes args for a provider that binds JSON to the
// declared parameter types, as SOFARPC's Jackson serializer does. The result
// carries no "@type" on objects and renders an enum as its constant name,
// because that provider cannot be told which Java class to build: an explicit
// "@type" naming a subtype of the declared type is rejected rather than
// silently dropped. Exact-number wrappers (Long, BigDecimal, BigInteger) stay
// in the plan and are folded into number literals when the request is encoded.
func NormalizeJSONArgs(paramTypes []string, args []any, store Store) ([]any, error) {
	return normalizeArgs(paramTypes, args, store, shapePlain)
}

// PlainJSONArgs is NormalizeJSONArgs without a contract: every value is read
// by its own shape, so it applies when the caller supplied the tuple directly.
// With no class index an enum cannot be told from an object, so the caller
// passes an enum as its constant name.
func PlainJSONArgs(args []any) ([]any, error) {
	if err := ValidateJSONNumberSafety(args); err != nil {
		return nil, err
	}
	out := make([]any, len(args))
	for i, arg := range args {
		normalized, err := normalizeLoose(arg, nil, ClassLookup(nil), shapePlain)
		if err != nil {
			return nil, fmt.Errorf("arg %d: %w", i, err)
		}
		out[i] = normalized
	}
	return out, nil
}

// argShape selects the JSON shape normalization produces for user objects
// and enums.
type argShape int

const (
	// shapeTyped tags objects and enums with "@type", which Hessian needs to
	// pick the Java class.
	shapeTyped argShape = iota
	// shapePlain leaves them untagged for a provider that binds by declared type.
	shapePlain
)

func normalizeArgs(paramTypes []string, args []any, store Store, shape argShape) ([]any, error) {
	if len(paramTypes) != len(args) {
		return nil, fmt.Errorf("arity mismatch: got %d args for %d paramTypes", len(args), len(paramTypes))
	}
	if err := ValidateJSONNumberSafety(args); err != nil {
		return nil, err
	}
	// One shared resolution budget for the whole call: the args tree is
	// caller-supplied and processed before the invoke limiter, so '$'-name
	// fallback work must not scale with the number of values in it.
	store = withRequestScopedResolution(store)
	lookup := ClassLookup(store)
	out := make([]any, len(args))
	for i, arg := range args {
		normalized, err := normalizeForType(ParseTypeSpec(paramTypes[i]), arg, store, lookup, shape)
		if err != nil {
			return nil, fmt.Errorf("arg %d (%s): %w", i, paramTypes[i], err)
		}
		out[i] = normalized
	}
	return out, nil
}

func normalizeForType(spec TypeSpec, raw any, store Store, lookup javatype.ClassLookup, shape argShape) (any, error) {
	if raw == nil {
		return nil, nil
	}
	if spec.IsZero() {
		return normalizeLoose(raw, store, lookup, shape)
	}
	if spec.Wildcard != WildcardNone {
		spec = spec.Effective()
	}
	if spec.Base == "" || spec.Base == "java.lang.Object" {
		if shape == shapePlain && spec.Base == "java.lang.Object" {
			if err := rejectClassTagInObjectSlot(raw, lookup); err != nil {
				return nil, err
			}
		}
		return normalizeLoose(raw, store, lookup, shape)
	}
	if spec.ArrayDepth > 0 {
		items, ok := sliceValues(raw)
		if !ok {
			return nil, fmt.Errorf("expected array/slice for %s, got %T", spec.Base, raw)
		}
		child := spec.Element()
		out := make([]any, len(items))
		for i, item := range items {
			normalized, err := normalizeForType(child, item, store, lookup, shape)
			if err != nil {
				return nil, fmt.Errorf("element %d: %w", i, err)
			}
			out[i] = normalized
		}
		return out, nil
	}

	if isEnumType(spec.Base, store, lookup) {
		return normalizeEnum(spec.Base, raw, store, shape)
	}

	role := javatype.Classify(spec.Base, lookup)
	switch role {
	case javatype.RoleContainer:
		if javatype.Placeholder(spec.Base) == javatype.PlaceholderMap {
			return normalizeMap(spec, raw, store, lookup, shape)
		}
		return normalizeCollection(spec, raw, store, lookup, shape)
	case javatype.RolePassthrough:
		return normalizeScalar(spec.Base, raw)
	case javatype.RoleUserType:
		if _, known := classFor(store, spec.Base); !known {
			if value, ok := raw.(string); ok {
				if shape == shapePlain {
					return value, nil
				}
				return enumObject(spec.Base, value), nil
			}
		}
		return normalizeObject(spec, raw, store, lookup, shape)
	default:
		return normalizeLoose(raw, store, lookup, shape)
	}
}

func classFor(store Store, fqn string) (javamodel.Class, bool) {
	if store == nil {
		return javamodel.Class{}, false
	}
	return store.Class(fqn)
}

func isEnumType(base string, store Store, lookup javatype.ClassLookup) bool {
	base = strings.TrimSpace(base)
	if base == "" || base == "java.lang.Enum" {
		return false
	}
	if cls, ok := classFor(store, base); ok && cls.Kind == javamodel.KindEnum {
		return true
	}
	if lookup == nil {
		return false
	}
	seen := map[string]bool{}
	current := base
	for current != "" && !seen[current] {
		seen[current] = true
		super, ok := lookup.Superclass(current)
		if !ok || strings.TrimSpace(super) == "" {
			return false
		}
		superBase := ParseTypeSpec(super).Base
		if superBase == "java.lang.Enum" {
			return true
		}
		current = superBase
	}
	return false
}

func normalizeCollection(spec TypeSpec, raw any, store Store, lookup javatype.ClassLookup, shape argShape) (any, error) {
	items, ok := sliceValues(raw)
	if !ok {
		return nil, fmt.Errorf("expected collection for %s, got %T", spec.Base, raw)
	}
	if len(spec.Args) == 0 {
		return normalizeLoose(raw, store, lookup, shape)
	}
	out := make([]any, len(items))
	for i, item := range items {
		normalized, err := normalizeForType(spec.Args[0], item, store, lookup, shape)
		if err != nil {
			return nil, fmt.Errorf("element %d: %w", i, err)
		}
		out[i] = normalized
	}
	return out, nil
}

func normalizeMap(spec TypeSpec, raw any, store Store, lookup javatype.ClassLookup, shape argShape) (any, error) {
	values, ok := stringMap(raw)
	if !ok {
		return nil, fmt.Errorf("expected object for %s, got %T", spec.Base, raw)
	}
	if len(spec.Args) < 2 {
		return normalizeLoose(values, store, lookup, shape)
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		// Jackson builds the declared map type, so a tag here only
		// names an implementation; as an entry it would be sent as data.
		if shape == shapePlain && isTypeTag(key, value) {
			continue
		}
		normalized, err := normalizeForType(spec.Args[1], value, store, lookup, shape)
		if err != nil {
			return nil, fmt.Errorf("map value %q: %w", key, err)
		}
		out[key] = normalized
	}
	return out, nil
}

func normalizeObject(spec TypeSpec, raw any, store Store, lookup javatype.ClassLookup, shape argShape) (any, error) {
	values, ok := stringMap(raw)
	if !ok {
		return nil, fmt.Errorf("expected object for %s, got %T", spec.Base, raw)
	}

	typeName := spec.Base
	if explicit, ok := values["@type"].(string); ok && strings.TrimSpace(explicit) != "" {
		typeName = strings.TrimSpace(explicit)
		if err := validateExplicitType(spec.Base, typeName, store); err != nil {
			return nil, err
		}
		if shape == shapePlain && !sameStoreType(spec.Base, typeName, store) {
			return nil, fmt.Errorf("explicit @type %q cannot be sent with json serialization: the provider builds the declared type %s and cannot be told to build a subtype",
				typeName, strings.TrimSpace(spec.Base))
		}
	}
	fieldTypes := resolvedFieldMap(store, storeTypeName(typeName, store))
	out := make(map[string]any, len(values)+1)
	if shape == shapeTyped {
		out["@type"] = wireTypeName(typeName, store)
	}

	for key, value := range values {
		if key == "@type" {
			continue
		}
		field, ok := fieldTypes[key]
		if !ok {
			normalized, err := normalizeLoose(value, store, lookup, shape)
			if err != nil {
				return nil, fmt.Errorf("field %s: %w", key, err)
			}
			out[key] = normalized
			continue
		}
		normalized, err := normalizeForType(ParseTypeSpec(field.JavaType), value, store, lookup, shape)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", key, err)
		}
		out[key] = normalized
	}
	return out, nil
}

func normalizeEnum(base string, raw any, store Store, shape argShape) (any, error) {
	if shape == shapePlain {
		value, ok := raw.(map[string]any)
		if !ok {
			return raw, nil
		}
		if name, ok := value["name"].(string); ok {
			return name, nil
		}
		return nil, fmt.Errorf("enum %s needs its constant name for json serialization: send the name as a string", strings.TrimSpace(base))
	}
	switch value := raw.(type) {
	case string:
		return enumObject(wireTypeName(base, store), value), nil
	case map[string]any:
		out := make(map[string]any, len(value)+1)
		if explicit, ok := value["@type"].(string); ok && strings.TrimSpace(explicit) != "" {
			out["@type"] = wireTypeName(strings.TrimSpace(explicit), store)
		} else {
			out["@type"] = wireTypeName(base, store)
		}
		for key, field := range value {
			if key == "@type" {
				continue
			}
			out[key] = field
		}
		return out, nil
	default:
		return raw, nil
	}
}

func enumObject(base, name string) map[string]any {
	return map[string]any{"@type": base, "name": name}
}

// jsSafeInteger is Number.MAX_SAFE_INTEGER. Plans travel to the agent as JSON
// and are re-read by JavaScript clients, which silently round any bare number
// past this — a Snowflake id comes back pointing at a neighbouring entity. Long
// values outside the range are carried as an explicit wrapper instead; the wire
// layer folds it back into a native Hessian long.
const jsSafeInteger = 1<<53 - 1

// ValidateJSONNumberSafety rejects bare integer JSON numbers that cannot cross
// a JavaScript MCP client's numeric boundary without losing identity. Callers
// must use a decimal string or an explicit boxed Long wrapper for those values.
func ValidateJSONNumberSafety(raw any) error {
	return validateJSONNumberSafety(raw, "args")
}

func validateJSONNumberSafety(raw any, path string) error {
	switch value := raw.(type) {
	case json.Number:
		text := value.String()
		if strings.ContainsAny(text, ".eE") {
			return nil
		}
		parsed, err := value.Int64()
		if err != nil || parsed > jsSafeInteger || parsed < -jsSafeInteger {
			return fmt.Errorf("unsafe integer literal %q at %s cannot cross the JSON/JavaScript boundary; send it as a decimal string or explicit {\"@type\":\"java.lang.Long\",\"value\":\"...\"} wrapper", text, path)
		}
	case []any:
		for i, item := range value {
			if err := validateJSONNumberSafety(item, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, item := range value {
			if err := validateJSONNumberSafety(item, path+"."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsSafeLong(value int64) any {
	if value > jsSafeInteger || value < -jsSafeInteger {
		return map[string]any{"@type": "java.lang.Long", "value": strconv.FormatInt(value, 10)}
	}
	return value
}

// boxedScalar names the wrapper class a scalar type accepts as an explicit
// {"@type": ..., "value": ...} envelope.
func boxedScalar(base string) (string, bool) {
	switch base {
	case "boolean", "java.lang.Boolean":
		return "java.lang.Boolean", true
	case "byte", "java.lang.Byte":
		return "java.lang.Byte", true
	case "short", "java.lang.Short":
		return "java.lang.Short", true
	case "int", "java.lang.Integer":
		return "java.lang.Integer", true
	case "long", "java.lang.Long":
		return "java.lang.Long", true
	case "float", "java.lang.Float":
		return "java.lang.Float", true
	case "double", "java.lang.Double":
		return "java.lang.Double", true
	default:
		return "", false
	}
}

// unwrapBoxedScalar reduces an explicit wrapper envelope to its inner value so
// the rest of normalization sees a plain scalar and the plan shows what really
// goes on the wire.
func unwrapBoxedScalar(base, wrapper string, raw any) (any, error) {
	values, ok := stringMap(raw)
	if !ok {
		return raw, nil
	}
	if explicit, ok := values["@type"].(string); ok {
		if explicit = strings.TrimSpace(explicit); explicit != "" && explicit != wrapper && explicit != base {
			return nil, fmt.Errorf("explicit @type %q is not assignable to declared type %s", explicit, base)
		}
	}
	value, ok := values["value"]
	if !ok || len(values) != 2 {
		return nil, fmt.Errorf("%s wrapper expects exactly one \"value\" field", wrapper)
	}
	return value, nil
}

func normalizeScalar(base string, raw any) (any, error) {
	base = strings.TrimSpace(base)
	if wrapper, ok := boxedScalar(base); ok {
		unwrapped, err := unwrapBoxedScalar(base, wrapper, raw)
		if err != nil {
			return nil, err
		}
		raw = unwrapped
	}
	switch base {
	case "boolean", "java.lang.Boolean":
		return normalizeBool(raw), nil
	case "byte", "java.lang.Byte":
		if value, ok := toInt64(raw); ok && value >= math.MinInt8 && value <= math.MaxInt8 {
			return int8(value), nil
		}
	case "short", "java.lang.Short":
		if value, ok := toInt64(raw); ok && value >= math.MinInt16 && value <= math.MaxInt16 {
			return int16(value), nil
		}
	case "int", "java.lang.Integer":
		if value, ok := toInt64(raw); ok && value >= math.MinInt32 && value <= math.MaxInt32 {
			return int32(value), nil
		}
	case "long", "java.lang.Long":
		if value, ok := toInt64(raw); ok {
			return jsSafeLong(value), nil
		}
	case "float", "java.lang.Float":
		if value, ok := toFloat64(raw); ok {
			return float32(value), nil
		}
	case "double", "java.lang.Double":
		if value, ok := toFloat64(raw); ok {
			return value, nil
		}
	case "java.math.BigDecimal", "java.math.BigInteger":
		if values, ok := stringMap(raw); ok {
			if explicit, ok := values["@type"].(string); ok && strings.TrimSpace(explicit) != "" && strings.TrimSpace(explicit) != base {
				return nil, fmt.Errorf("explicit @type %q is not assignable to declared type %s", strings.TrimSpace(explicit), base)
			}
		}
		if value, ok := decimalObjectFor(base, raw); ok {
			return value, nil
		}
	}
	return raw, nil
}

func validateExplicitType(declared, actual string, store Store) error {
	declaredName := storeTypeName(rawJavaTypeName(declared), store)
	actualName := storeTypeName(rawJavaTypeName(actual), store)
	if declaredName == "" || actualName == "" || declaredName == "java.lang.Object" || declaredName == actualName {
		return nil
	}
	if typeAssignable(store, actualName, declaredName) {
		return nil
	}
	// Echo the caller's own spelling, not the resolved lookup keys.
	return fmt.Errorf("explicit @type %q is not assignable to declared type %s",
		strings.TrimSpace(actual), strings.TrimSpace(declared))
}

// sameStoreType reports whether two type expressions name one class once
// their generic arguments and nested-class spellings are resolved.
func sameStoreType(left, right string, store Store) bool {
	return storeTypeName(rawJavaTypeName(left), store) == storeTypeName(rawJavaTypeName(right), store)
}

func typeAssignable(store Store, actual, declared string) bool {
	if store == nil {
		return false
	}
	seen := map[string]bool{}
	var walk func(string) bool
	walk = func(name string) bool {
		name = storeTypeName(rawJavaTypeName(name), store)
		if name == "" || seen[name] {
			return false
		}
		if name == declared {
			return true
		}
		seen[name] = true
		cls, ok := store.Class(name)
		if !ok {
			return false
		}
		if walk(cls.Superclass) {
			return true
		}
		for _, iface := range cls.Interfaces {
			if walk(iface) {
				return true
			}
		}
		return false
	}
	return walk(actual)
}

// rawJavaTypeName reduces a type expression to its base class name.
// '$'-vs-'.' equivalence is NOT applied here — that requires the Store
// (a literal '$' may name a real top-level class); callers that compare
// or look up identities resolve through storeTypeName.
func rawJavaTypeName(name string) string {
	spec := ParseTypeSpec(strings.TrimSpace(name))
	if spec.Base == "" {
		return strings.TrimSpace(name)
	}
	return spec.Base
}

func normalizeBool(raw any) any {
	if value, ok := raw.(bool); ok {
		return value
	}
	if value, ok := raw.(string); ok {
		switch strings.TrimSpace(strings.ToLower(value)) {
		case "true":
			return true
		case "false":
			return false
		}
	}
	return raw
}

func normalizeLoose(raw any, store Store, lookup javatype.ClassLookup, shape argShape) (any, error) {
	if raw == nil {
		return nil, nil
	}
	if values, ok := stringMap(raw); ok {
		if explicit, ok := values["@type"].(string); ok && strings.TrimSpace(explicit) != "" {
			// A tag that names no shape of its own would dispatch straight
			// back here with the same value; read the entries instead.
			if spec := ParseTypeSpec(explicit); !namesNoShape(spec, lookup) {
				return normalizeForType(spec, values, store, lookup, shape)
			}
		}
		out := make(map[string]any, len(values))
		for key, value := range values {
			if shape == shapePlain && isTypeTag(key, value) {
				continue
			}
			normalized, err := normalizeLoose(value, store, lookup, shape)
			if err != nil {
				return nil, err
			}
			out[key] = normalized
		}
		return out, nil
	}
	if items, ok := sliceValues(raw); ok {
		out := make([]any, len(items))
		for i, item := range items {
			normalized, err := normalizeLoose(item, store, lookup, shape)
			if err != nil {
				return nil, err
			}
			out[i] = normalized
		}
		return out, nil
	}
	// An untyped integer literal this large can only be a Java long, and it
	// would not survive the plan's round trip through a JS client as a bare
	// number. Same wrapper, same wire bytes.
	if number, ok := raw.(json.Number); ok && !strings.ContainsAny(number.String(), ".eE") {
		if value, err := number.Int64(); err == nil && (value > jsSafeInteger || value < -jsSafeInteger) {
			return jsSafeLong(value), nil
		}
	}
	return raw, nil
}

// namesNoShape reports whether a tag leaves a value to be read by its own
// shape: Object, an unbounded wildcard, or a Map without a value type.
func namesNoShape(spec TypeSpec, lookup javatype.ClassLookup) bool {
	if spec.Wildcard != WildcardNone {
		spec = spec.Effective()
	}
	if spec.Base == "" || spec.Base == "java.lang.Object" {
		return true
	}
	return spec.ArrayDepth == 0 && len(spec.Args) < 2 &&
		javatype.Classify(spec.Base, lookup) == javatype.RoleContainer &&
		javatype.Placeholder(spec.Base) == javatype.PlaceholderMap
}

func isTypeTag(key string, value any) bool {
	if key != "@type" {
		return false
	}
	_, ok := value.(string)
	return ok
}

// rejectClassTagInObjectSlot refuses a value that names a class for a slot
// declared Object: the provider's Jackson builds a Map there and cannot be
// told to build the class. Tags of exact-value wrappers (Long, BigDecimal),
// containers and Object itself name no class to build and pass, as do JDK
// classes such as java.util.HashMap, which the classifier cannot see into.
func rejectClassTagInObjectSlot(raw any, lookup javatype.ClassLookup) error {
	values, ok := stringMap(raw)
	if !ok {
		return nil
	}
	explicit, ok := values["@type"].(string)
	if !ok || strings.TrimSpace(explicit) == "" {
		return nil
	}
	spec := ParseTypeSpec(explicit)
	if namesNoShape(spec, lookup) || javatype.Classify(spec.Base, lookup) != javatype.RoleUserType ||
		strings.HasPrefix(spec.Base, "java.") || strings.HasPrefix(spec.Base, "javax.") {
		return nil
	}
	return fmt.Errorf("explicit @type %q cannot be sent with json serialization: the provider builds the declared type java.lang.Object as a map and cannot be told to build a class",
		strings.TrimSpace(explicit))
}

func decimalObjectFor(base string, raw any) (map[string]any, bool) {
	if values, ok := stringMap(raw); ok {
		typeName := base
		if explicit, ok := values["@type"].(string); ok && strings.TrimSpace(explicit) != "" {
			typeName = strings.TrimSpace(explicit)
		}
		if value, ok := values["value"]; ok {
			if asString, ok := decimalString(value); ok {
				return map[string]any{"@type": typeName, "value": asString}, true
			}
		}
		return nil, false
	}
	if asString, ok := decimalString(raw); ok {
		return map[string]any{"@type": base, "value": asString}, true
	}
	return nil, false
}

func decimalString(raw any) (string, bool) {
	switch value := raw.(type) {
	case string:
		return strings.TrimSpace(value), true
	case json.Number:
		return value.String(), true
	case int:
		return strconv.FormatInt(int64(value), 10), true
	case int8:
		return strconv.FormatInt(int64(value), 10), true
	case int16:
		return strconv.FormatInt(int64(value), 10), true
	case int32:
		return strconv.FormatInt(int64(value), 10), true
	case int64:
		return strconv.FormatInt(value, 10), true
	case uint:
		return strconv.FormatUint(uint64(value), 10), true
	case uint8:
		return strconv.FormatUint(uint64(value), 10), true
	case uint16:
		return strconv.FormatUint(uint64(value), 10), true
	case uint32:
		return strconv.FormatUint(uint64(value), 10), true
	case uint64:
		return strconv.FormatUint(value, 10), true
	case float32:
		return strconv.FormatFloat(float64(value), 'f', -1, 32), true
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64), true
	default:
		return "", false
	}
}

func toInt64(raw any) (int64, bool) {
	switch value := raw.(type) {
	case json.Number:
		v, err := value.Int64()
		return v, err == nil
	case int:
		return int64(value), true
	case int8:
		return int64(value), true
	case int16:
		return int64(value), true
	case int32:
		return int64(value), true
	case int64:
		return value, true
	case uint:
		if uint64(value) > math.MaxInt64 {
			return 0, false
		}
		return int64(value), true
	case uint8:
		return int64(value), true
	case uint16:
		return int64(value), true
	case uint32:
		return int64(value), true
	case uint64:
		if value > math.MaxInt64 {
			return 0, false
		}
		return int64(value), true
	case float32:
		if math.Trunc(float64(value)) != float64(value) {
			return 0, false
		}
		return int64(value), true
	case float64:
		if math.Trunc(value) != value || value < math.MinInt64 || value > math.MaxInt64 {
			return 0, false
		}
		return int64(value), true
	case string:
		v, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		return v, err == nil
	default:
		return 0, false
	}
}

func toFloat64(raw any) (float64, bool) {
	switch value := raw.(type) {
	case json.Number:
		v, err := value.Float64()
		return v, err == nil
	case int:
		return float64(value), true
	case int8:
		return float64(value), true
	case int16:
		return float64(value), true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	case uint:
		return float64(value), true
	case uint8:
		return float64(value), true
	case uint16:
		return float64(value), true
	case uint32:
		return float64(value), true
	case uint64:
		return float64(value), true
	case float32:
		return float64(value), true
	case float64:
		return value, true
	case string:
		v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return v, err == nil
	default:
		return 0, false
	}
}

func sliceValues(raw any) ([]any, bool) {
	switch values := raw.(type) {
	case []any:
		return values, true
	case []string:
		out := make([]any, len(values))
		for i, value := range values {
			out[i] = value
		}
		return out, true
	}
	rv := reflect.ValueOf(raw)
	if !rv.IsValid() {
		return nil, false
	}
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := range out {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

func stringMap(raw any) (map[string]any, bool) {
	switch values := raw.(type) {
	case map[string]any:
		return values, true
	}

	rv := reflect.ValueOf(raw)
	if !rv.IsValid() || rv.Kind() != reflect.Map {
		return nil, false
	}
	out := make(map[string]any, rv.Len())
	iter := rv.MapRange()
	for iter.Next() {
		out[fmt.Sprint(iter.Key().Interface())] = iter.Value().Interface()
	}
	return out, true
}
