package sofarpcwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// json.go is the content codec for SOFARPC's Jackson serializer ("json",
// code 12). Unlike the Hessian codec it writes no SofaRequest envelope: the
// content is the argument values alone. The provider takes the service and
// method from the BOLT header, finds the method by name through reflection,
// and binds the JSON to the declared parameter types, so ParamTypes never
// reach the wire and an argument cannot name its own Java class.

const (
	// responseErrorHeader marks a response whose content is an error message
	// rather than the method's return value. The provider sets it for both a
	// framework error and a thrown business exception.
	responseErrorHeader = "sofa_head_response_error"
)

// BuildJSONRequest encodes spec for a provider's Jackson serializer.
//
// The request props Hessian carries inside SofaRequest travel as flattened
// BOLT header keys here ("rpc_trace_context.sofaTraceId"), which is where the
// provider's JSON decoder rebuilds them from. The generic-invoke markers are
// left out: to the provider this is an ordinary typed call.
func BuildJSONRequest(spec RequestSpec) (EncodedRequest, error) {
	if err := validateRequestSpec(spec); err != nil {
		return EncodedRequest{}, err
	}

	targetServiceUniqueName := TargetServiceUniqueName(spec.Service, spec.Version, spec.UniqueID)
	header := map[string]string{
		"service":                  targetServiceUniqueName,
		"sofa_head_method_name":    spec.Method,
		"sofa_head_target_service": targetServiceUniqueName,
	}
	if targetAppName := strings.TrimSpace(spec.TargetAppName); targetAppName != "" {
		header["sofa_head_target_app"] = targetAppName
	}
	baggage, err := normalizeRequestBaggage(spec.RequestBaggage)
	if err != nil {
		return EncodedRequest{}, err
	}
	for key, value := range baggage {
		header[RequestBaggageKey+"."+key] = value
	}
	if strings.TrimSpace(spec.Trace.TraceID) != "" {
		for key, value := range spec.Trace.props() {
			header[TraceContextKey+"."+key] = fmt.Sprint(value)
		}
	}

	content, err := encodeJSONArgs(spec.Args)
	if err != nil {
		return EncodedRequest{}, err
	}
	return EncodedRequest{
		Class:                   RequestClass,
		Header:                  header,
		Content:                 content,
		TargetServiceUniqueName: targetServiceUniqueName,
	}, nil
}

// encodeJSONArgs renders the argument vector the way the provider's decoder
// reads it back: one argument is the bare value, several are a JSON array.
// No arguments still needs a body, because the provider rejects empty
// content before it looks at the method.
func encodeJSONArgs(args []any) ([]byte, error) {
	values := make([]any, len(args))
	for i, arg := range args {
		value, err := jsonWireValue(arg, fmt.Sprintf("args[%d]", i))
		if err != nil {
			return nil, fmt.Errorf("encode JSON arg %d: %w", i, err)
		}
		values[i] = value
	}
	var payload any = values
	if len(values) == 1 {
		payload = values[0]
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, fmt.Errorf("encode JSON args: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// jsonWireValue folds the plan's scalar wrappers into bare JSON values.
// {"@type":"java.lang.Long","value":"..."} and the BigDecimal/BigInteger
// form exist so an exact number survives a JavaScript MCP client; Jackson
// has no reader for them, so they become plain scalars here. Every other
// value, including an "@type" key on an ordinary object, is sent as given.
func jsonWireValue(v any, path string) (any, error) {
	switch value := v.(type) {
	case map[string]interface{}:
		if className, ok := value[javaTypeKey].(string); ok {
			scalar, handled, err := jsonScalarWrapper(strings.TrimSpace(className), value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			if handled {
				return scalar, nil
			}
		}
		out := make(map[string]any, len(value))
		for key, item := range value {
			converted, err := jsonWireValue(item, path+"."+key)
			if err != nil {
				return nil, err
			}
			out[key] = converted
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			converted, err := jsonWireValue(item, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = converted
		}
		return out, nil
	default:
		return v, nil
	}
}

func jsonScalarWrapper(className string, input map[string]interface{}) (any, bool, error) {
	switch className {
	case "java.math.BigDecimal", "java.math.BigInteger":
		// The provider reads the body into a JSON tree first, and a tree holds
		// a fractional number as a double: 1000.50 arrives as 1000.5 and long
		// decimals lose digits. A string reaches BigDecimal's own parser
		// intact, so a decimal travels as text. Integers are exact in the tree.
		raw, ok := input["value"]
		if !ok || len(input) != 2 {
			return nil, true, fmt.Errorf(`%s wrapper expects exactly one "value" field`, className)
		}
		var text string
		switch typed := raw.(type) {
		case string:
			text = strings.TrimSpace(typed)
		case json.Number:
			text = typed.String()
		default:
			return nil, true, fmt.Errorf("%s wrapper value must be a decimal string, got %T", className, raw)
		}
		if !isJSONNumberLiteral(text) {
			return nil, true, fmt.Errorf("%s wrapper value %q is not a JSON number", className, text)
		}
		if className == "java.math.BigDecimal" {
			return text, true, nil
		}
		// Jackson would truncate 1.5 to 1 rather than reject it.
		if strings.ContainsAny(text, ".eE") {
			return nil, true, fmt.Errorf("%s wrapper value %q is not an integer", className, text)
		}
		return json.Number(text), true, nil
	}
	unwrapped, ok := unwrapBoxedScalar(className, input)
	if !ok {
		return nil, false, nil
	}
	if invalid, bad := unwrapped.(invalidBoxedScalar); bad {
		return nil, true, fmt.Errorf("%s wrapper %s", invalid.typeName, invalid.reason)
	}
	return unwrapped, true, nil
}

func isJSONNumberLiteral(text string) bool {
	if text == "" || (text[0] != '-' && (text[0] < '0' || text[0] > '9')) {
		return false
	}
	return json.Valid([]byte(text))
}

// decodeJSONResponse interprets content a provider's Jackson serializer
// wrote. Jackson emits only the application value, so the error flag comes
// from the BOLT header and an error body is just its message string: the
// exception class and stack trace are not on the wire.
func decodeJSONResponse(header map[string]string, content []byte) (DecodedResponse, error) {
	value, err := decodeJSONValue(content)
	if err != nil {
		return DecodedResponse{}, fmt.Errorf("decode JSON response: %w", err)
	}
	if header[responseErrorHeader] == "true" {
		resp := DecodedResponse{IsError: true, plainJSON: true}
		switch message := value.(type) {
		case nil:
		case string:
			resp.ErrorMsg = message
		default:
			resp.ErrorMsg = strings.TrimSpace(string(content))
		}
		return resp, nil
	}
	return DecodedResponse{AppResponse: jsonResultValue(value), plainJSON: true}, nil
}

func decodeJSONValue(content []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON value")
	}
	return value, nil
}

// jsonResultValue makes a decoded response safe to hand to a JavaScript MCP
// client. An integer past Number.MAX_SAFE_INTEGER would be rounded there, so
// it is returned as its decimal string. JSON carries no Java type, so unlike
// the Hessian path the value cannot be labelled a Long: it may equally be a
// BigInteger. A decimal a double would read as a different value (a long
// BigDecimal, or one past the double range) is returned as its string for the
// same reason. Other numbers keep the provider's literal.
func jsonResultValue(v any) any {
	switch value := v.(type) {
	case json.Number:
		text := value.String()
		if strings.ContainsAny(text, ".eE") {
			if decimalSurvivesDouble(text) {
				return value
			}
			return text
		}
		if parsed, err := value.Int64(); err == nil && parsed <= jsSafeInteger && parsed >= -jsSafeInteger {
			return value
		}
		return text
	case map[string]interface{}:
		for key, item := range value {
			value[key] = jsonResultValue(item)
		}
		return value
	case []any:
		for i, item := range value {
			value[i] = jsonResultValue(item)
		}
		return value
	default:
		return v
	}
}

// decimalSurvivesDouble reports whether a JSON number literal names the same
// value as the double a JavaScript client reads it into. 0.1 does (the
// double's shortest form is 0.1 again); 12345678901234567890.123456 does not.
// It compares decimal digits rather than doing big-number arithmetic, so a
// provider-supplied exponent cannot make the check expensive.
func decimalSurvivesDouble(literal string) bool {
	parsed, err := strconv.ParseFloat(literal, 64)
	if err != nil {
		return false
	}
	want, ok := canonicalDecimal(literal)
	if !ok {
		return false
	}
	got, ok := canonicalDecimal(strconv.FormatFloat(parsed, 'e', -1, 64))
	return ok && got == want
}

// canonicalDecimal rewrites a JSON number literal as sign, significant digits
// and the power of ten of the first digit, so equal values compare equal:
// "1000.50" and "1.0005e3" both become {false, "10005", 4}.
func canonicalDecimal(literal string) (decimalForm, bool) {
	var form decimalForm
	text := literal
	if strings.HasPrefix(text, "-") {
		form.negative = true
		text = text[1:]
	}
	exponent := 0
	if cut := strings.IndexAny(text, "eE"); cut >= 0 {
		parsed, err := strconv.Atoi(strings.TrimPrefix(text[cut+1:], "+"))
		if err != nil {
			return decimalForm{}, false
		}
		exponent = parsed
		text = text[:cut]
	}
	intPart, fracPart, _ := strings.Cut(text, ".")
	digits := strings.TrimLeft(intPart+fracPart, "0")
	// The first digit sits len(intPart) places left of the point, one place
	// lower for every leading zero dropped before it.
	form.exponent = exponent + len(intPart) - (len(intPart+fracPart) - len(digits))
	form.digits = strings.TrimRight(digits, "0")
	if form.digits == "" {
		return decimalForm{}, true
	}
	return form, true
}

type decimalForm struct {
	negative bool
	digits   string
	exponent int
}
