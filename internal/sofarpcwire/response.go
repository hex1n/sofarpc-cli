package sofarpcwire

import (
	"fmt"
	"reflect"
)

// response.go holds the Sofa-layer adapters that sit on top of the
// Hessian decoder. They interpret a generic decoded value (either a
// Sofa response envelope or a java throwable) and flatten it into the
// DecodedResponse shape the invoke pipeline consumes.

// BuildSuccessResponse encodes a SofaResponse envelope that carries
// appResponse as its application payload with no error or response
// props. It is the symmetric counterpart to DecodeResponse and exists
// so tests can synthesize server frames without pinning hand-captured
// hex fixtures. appResponse may be any value writeValue accepts — a
// plain scalar, a javaTypedObject, a map, or a list.
func BuildSuccessResponse(appResponse any) ([]byte, error) {
	w := newHessianWriter()
	fields := []string{"isError", "errorMsg", "appResponse", "responseProps"}
	values := []any{false, nil, appResponse, nil}
	if err := w.writeObject(ResponseClass, fields, values); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

func decodeSofaResponse(content []byte) (DecodedResponse, error) {
	decoder := hessianDecoder{data: content, limits: defaultHessianDecoderLimits()}
	value, err := decoder.readValue()
	if err != nil {
		return DecodedResponse{}, fmt.Errorf("decode SofaResponse: %w", err)
	}

	fields, typeName, ok := typedObject(value)
	if !ok {
		return DecodedResponse{}, fmt.Errorf("unexpected response type %T", value)
	}
	if typeName != ResponseClass {
		return decodeRemoteException(typeName, fields), nil
	}

	resp := DecodedResponse{
		AppResponse:   fields["appResponse"],
		ResponseProps: toStringMap(fields["responseProps"]),
	}
	if isError, ok := fields["isError"].(bool); ok {
		resp.IsError = isError
	}
	if errorMsg, ok := fields["errorMsg"].(string); ok {
		resp.ErrorMsg = errorMsg
	}
	// A provider method that throws answers isError=false with the
	// Throwable as appResponse, and the Java client rethrows it. Report it
	// the same way rather than as a result: its cause field points back at
	// the exception itself, so it is not a value a caller can read anyway.
	if !resp.IsError {
		if appFields, appType, ok := typedObject(resp.AppResponse); ok && isJavaThrowable(appFields) {
			thrown := decodeRemoteException(appType, appFields)
			for key, value := range resp.ResponseProps {
				if _, set := thrown.ResponseProps[key]; !set {
					thrown.ResponseProps[key] = value
				}
			}
			return thrown, nil
		}
	}
	return resp, nil
}

// isJavaThrowable recognizes a decoded java.lang.Throwable subclass by the
// fields Throwable itself declares, which Hessian writes for every subclass.
func isJavaThrowable(fields map[string]any) bool {
	_, hasMessage := fields["detailMessage"]
	_, hasStack := fields["stackTrace"]
	return hasMessage && hasStack
}

func typedObject(value any) (map[string]any, string, bool) {
	object, ok := objectMap(value)
	if !ok {
		return nil, "", false
	}
	gotType, _ := object["type"].(string)
	fields, ok := object["fields"].(map[string]any)
	if !ok {
		return nil, gotType, false
	}
	return fields, gotType, true
}

// objectMap reads a decoded Java object, or a map shaped like one, as a plain
// map. The Sofa envelope and throwable readers accept both.
func objectMap(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case decodedObject:
		return typed, true
	case map[string]any:
		return typed, true
	}
	return nil, false
}

func decodeRemoteException(typeName string, fields map[string]any) DecodedResponse {
	resp := DecodedResponse{
		IsError:     true,
		AppResponse: map[string]any{"type": typeName, "fields": fields},
	}
	resp.ErrorMsg = firstNonEmptyString(
		stringField(fields, "message"),
		stringField(fields, "errorMsg"),
		stringField(fields, "msg"),
		stringField(fields, "detailMessage"),
		stringField(fields, "localizedMessage"),
	)
	if resp.ErrorMsg == "" {
		if causeType := nestedTypeField(fields, "cause"); causeType != "" {
			resp.ErrorMsg = typeName + ": cause=" + causeType
		} else {
			resp.ErrorMsg = typeName
		}
	}
	if stack, ok := fields["stackTrace"]; ok {
		resp.ResponseProps = map[string]string{
			"remoteExceptionType": typeName,
			"stackTrace":          summarizeValue(stack),
		}
		return resp
	}
	resp.ResponseProps = map[string]string{
		"remoteExceptionType": typeName,
	}
	return resp
}

func stringField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	raw, ok := fields[key]
	if !ok || raw == nil {
		return ""
	}
	switch typed := raw.(type) {
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case int64:
		return fmt.Sprintf("%d", typed)
	case int:
		return fmt.Sprintf("%d", typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	default:
		return ""
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func nestedTypeField(fields map[string]any, key string) string {
	if fields == nil {
		return ""
	}
	raw, ok := fields[key]
	if !ok {
		return ""
	}
	obj, ok := objectMap(raw)
	if !ok {
		return ""
	}
	// Throwable marks "no cause" by pointing cause at itself.
	if nested, ok := obj["fields"].(map[string]any); ok && reflect.ValueOf(nested).Pointer() == reflect.ValueOf(fields).Pointer() {
		return ""
	}
	typeName, _ := obj["type"].(string)
	return typeName
}

func summarizeValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case *decodedList:
		return fmt.Sprintf("list(len=%d)", len(typed.items))
	case []any:
		return fmt.Sprintf("list(len=%d)", len(typed))
	case decodedObject:
		typeName, _ := typed["type"].(string)
		return "object(" + typeName + ")"
	case decodedTypedMap:
		entries, _ := typed["entries"].(map[string]any)
		return fmt.Sprintf("map(len=%d)", len(entries))
	case map[string]any:
		if typeName, _ := typed["type"].(string); typeName != "" {
			return "object(" + typeName + ")"
		}
		if entries, ok := typed["entries"].(map[string]any); ok {
			return fmt.Sprintf("map(len=%d)", len(entries))
		}
		return fmt.Sprintf("map(len=%d)", len(typed))
	default:
		return fmt.Sprintf("%T", value)
	}
}

func toStringMap(value any) map[string]string {
	switch typed := value.(type) {
	case nil:
		return nil
	case map[string]string:
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			out[key] = item
		}
		return out
	case decodedTypedMap:
		entries, _ := typed["entries"].(map[string]any)
		return toStringMap(entries)
	case map[string]any:
		if entries, ok := typed["entries"].(map[string]any); ok {
			return toStringMap(entries)
		}
		if len(typed) == 0 {
			return nil
		}
		out := make(map[string]string, len(typed))
		for key, item := range typed {
			out[key] = fmt.Sprint(item)
		}
		return out
	default:
		return map[string]string{
			"value": fmt.Sprint(value),
		}
	}
}
