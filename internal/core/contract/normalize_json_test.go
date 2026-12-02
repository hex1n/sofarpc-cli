package contract

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/javamodel"
)

func jsonShapeStore() Store {
	return NewInMemoryStore(
		javamodel.Class{
			FQN:  "com.foo.Order",
			Kind: javamodel.KindClass,
			Fields: []javamodel.Field{
				{Name: "id", JavaType: "java.lang.Long"},
				{Name: "status", JavaType: "com.foo.Status"},
				{Name: "amount", JavaType: "java.math.BigDecimal"},
				{Name: "buyer", JavaType: "com.foo.Buyer"},
				{Name: "lines", JavaType: "java.util.List<com.foo.Line>"},
				{Name: "labels", JavaType: "java.util.Map<java.lang.String, com.foo.Status>"},
				{Name: "extra", JavaType: "java.lang.Object"},
			},
		},
		javamodel.Class{FQN: "com.foo.VipOrder", Kind: javamodel.KindClass, Superclass: "com.foo.Order"},
		javamodel.Class{FQN: "com.foo.Buyer", Kind: javamodel.KindClass, Fields: []javamodel.Field{{Name: "name", JavaType: "java.lang.String"}}},
		javamodel.Class{FQN: "com.foo.Line", Kind: javamodel.KindClass, Fields: []javamodel.Field{{Name: "sku", JavaType: "java.lang.String"}}},
		javamodel.Class{FQN: "com.foo.Status", Kind: javamodel.KindEnum},
	)
}

// The same caller payload a Hessian plan would tag with "@type" comes out
// plain: a provider that binds JSON by declared type has no reader for the
// tag, and reads an enum from its constant name.
func TestNormalizeJSONArgsProducesUntaggedObjectsAndNamedEnums(t *testing.T) {
	args, err := NormalizeJSONArgs([]string{"com.foo.Order"}, []any{
		map[string]any{
			"@type":  "com.foo.Order",
			"id":     "9007199254740993",
			"status": map[string]any{"@type": "com.foo.Status", "name": "OPEN"},
			"amount": json.Number("10.50"),
			"buyer":  map[string]any{"@type": "com.foo.Buyer", "name": "ann"},
			"lines":  []any{map[string]any{"sku": "a"}, map[string]any{"@type": "com.foo.Line", "sku": "b"}},
			"labels": map[string]any{"first": "CLOSED"},
			"extra":  map[string]any{"@type": "java.lang.Object", "note": "x"},
		},
	}, jsonShapeStore())
	if err != nil {
		t.Fatalf("NormalizeJSONArgs: %v", err)
	}

	want := []any{
		map[string]any{
			"id":     map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"},
			"status": "OPEN",
			"amount": map[string]any{"@type": "java.math.BigDecimal", "value": "10.50"},
			"buyer":  map[string]any{"name": "ann"},
			"lines":  []any{map[string]any{"sku": "a"}, map[string]any{"sku": "b"}},
			"labels": map[string]any{"first": "CLOSED"},
			"extra":  map[string]any{"note": "x"},
		},
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v\nwant %#v", args, want)
	}
}

// A tag that names no shape of its own (Object, a wildcard, a Map without a
// value type) must not send the value back to the loose reader it came
// from: that loop overflowed the stack and killed the process. The skeleton
// writes {"@type":"java.lang.Object"} into every Object slot, so a json plan
// reached it without the caller sending any tag.
func TestNormalizeTagsThatNameNoShapeTerminate(t *testing.T) {
	for _, tag := range []string{"java.lang.Object", "?", "java.util.Map", "java.util.HashMap"} {
		t.Run(tag, func(t *testing.T) {
			arg := func() []any { return []any{map[string]any{"@type": tag, "a": "x"}} }

			plain, err := NormalizeJSONArgs([]string{"java.lang.Object"}, arg(), jsonShapeStore())
			if err != nil {
				t.Fatalf("NormalizeJSONArgs: %v", err)
			}
			if want := []any{map[string]any{"a": "x"}}; !reflect.DeepEqual(plain, want) {
				t.Fatalf("json args = %#v, want %#v", plain, want)
			}

			untyped, err := PlainJSONArgs(arg())
			if err != nil {
				t.Fatalf("PlainJSONArgs: %v", err)
			}
			if want := []any{map[string]any{"a": "x"}}; !reflect.DeepEqual(untyped, want) {
				t.Fatalf("trusted json args = %#v, want %#v", untyped, want)
			}

			typed, err := NormalizeArgs([]string{"java.lang.Object"}, arg(), jsonShapeStore())
			if err != nil {
				t.Fatalf("NormalizeArgs: %v", err)
			}
			if want := []any{map[string]any{"@type": tag, "a": "x"}}; !reflect.DeepEqual(typed, want) {
				t.Fatalf("hessian2 args = %#v, want the caller's tag kept: %#v", typed, want)
			}
		})
	}
}

// Jackson builds a Map for a slot declared Object, so a class named there is
// a subtype the provider cannot be told to build. Exact-number wrappers stay:
// they describe a value, not a class.
func TestNormalizeJSONArgsRejectsClassTagInObjectSlot(t *testing.T) {
	_, err := NormalizeJSONArgs([]string{"com.foo.Order"}, []any{
		map[string]any{"extra": map[string]any{"@type": "com.foo.Buyer", "name": "bob"}},
	}, jsonShapeStore())
	if err == nil || !strings.Contains(err.Error(), "cannot be sent with json serialization") {
		t.Fatalf("a class tag in an Object slot must be rejected for json, got %v", err)
	}

	args, err := NormalizeJSONArgs([]string{"java.lang.Object"}, []any{
		map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"},
	}, jsonShapeStore())
	if err != nil {
		t.Fatalf("NormalizeJSONArgs(Long wrapper): %v", err)
	}
	if want := []any{map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"}}; !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want the wrapper kept for the encoder", args)
	}
}

func TestNormalizeJSONArgsDropsMapTagAndRequiresEnumName(t *testing.T) {
	args, err := NormalizeJSONArgs([]string{"com.foo.Order"}, []any{
		map[string]any{"labels": map[string]any{"@type": "java.util.HashMap", "first": "CLOSED"}},
	}, jsonShapeStore())
	if err != nil {
		t.Fatalf("NormalizeJSONArgs: %v", err)
	}
	if want := []any{map[string]any{"labels": map[string]any{"first": "CLOSED"}}}; !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v, want the map tag dropped: %#v", args, want)
	}

	_, err = NormalizeJSONArgs([]string{"com.foo.Status"}, []any{map[string]any{"@type": "com.foo.Status"}}, jsonShapeStore())
	if err == nil || !strings.Contains(err.Error(), "constant name") {
		t.Fatalf("an enum object without a name has nothing to send for json, got %v", err)
	}
}

// A subtype tag is a request the JSON provider cannot honor. Dropping it
// would build the declared type instead and report success.
func TestNormalizeJSONArgsRejectsSubtypeTag(t *testing.T) {
	payload := []any{map[string]any{"@type": "com.foo.VipOrder", "id": json.Number("1")}}

	_, err := NormalizeJSONArgs([]string{"com.foo.Order"}, payload, jsonShapeStore())
	if err == nil || !strings.Contains(err.Error(), "cannot be sent with json serialization") {
		t.Fatalf("a subtype @type must be rejected for json, got %v", err)
	}

	typed, err := NormalizeArgs([]string{"com.foo.Order"}, payload, jsonShapeStore())
	if err != nil {
		t.Fatalf("the same payload stays valid for the tagged shape: %v", err)
	}
	if got := typed[0].(map[string]any)["@type"]; got != "com.foo.VipOrder" {
		t.Fatalf("tagged shape keeps the subtype, got %#v", got)
	}
}

func TestNormalizeJSONArgsKeepsEnumNameForUnindexedClass(t *testing.T) {
	args, err := NormalizeJSONArgs([]string{"com.other.Mode"}, []any{"FAST"}, jsonShapeStore())
	if err != nil {
		t.Fatalf("NormalizeJSONArgs: %v", err)
	}
	if !reflect.DeepEqual(args, []any{"FAST"}) {
		t.Fatalf("args = %#v, want the constant name as given", args)
	}
}

// Without a contract every value is read by its own shape: object tags are
// dropped, exact-number wrappers survive for the encoder to fold.
func TestPlainJSONArgsWithoutContract(t *testing.T) {
	args, err := PlainJSONArgs([]any{
		map[string]any{
			"@type": "com.foo.Order",
			"id":    map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"},
			"small": map[string]any{"@type": "java.lang.Long", "value": "7"},
			"buyer": map[string]any{"@type": "com.foo.Buyer", "name": "ann"},
			"tags":  []any{"a", map[string]any{"@type": "com.foo.Line", "sku": "b"}},
		},
		"plain",
	})
	if err != nil {
		t.Fatalf("PlainJSONArgs: %v", err)
	}
	want := []any{
		map[string]any{
			"id":    map[string]any{"@type": "java.lang.Long", "value": "9007199254740993"},
			"small": int64(7),
			"buyer": map[string]any{"name": "ann"},
			"tags":  []any{"a", map[string]any{"sku": "b"}},
		},
		"plain",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %#v\nwant %#v", args, want)
	}

	if _, err := PlainJSONArgs([]any{json.Number("9007199254740993")}); err == nil {
		t.Fatal("a bare integer past the JS safe range is rejected as in every other plan")
	}
}
