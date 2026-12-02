package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
	"github.com/hex1n/sofarpc-cli/internal/core/contract"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
)

type goldenWireFixture struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Codec      string            `json:"codec,omitempty"`
	HeaderHex  string            `json:"headerHex,omitempty"`
	ContentHex string            `json:"contentHex"`
	Want       goldenFixtureWant `json:"want"`
}

type goldenFixtureWant struct {
	Service                 string            `json:"service,omitempty"`
	Method                  string            `json:"method,omitempty"`
	ParamTypes              []string          `json:"paramTypes,omitempty"`
	TargetServiceUniqueName string            `json:"targetServiceUniqueName,omitempty"`
	RequestBaggage          map[string]string `json:"requestBaggage,omitempty"`
	TraceContext            map[string]string `json:"traceContext,omitempty"`
	ArgsJSON                json.RawMessage   `json:"argsJson,omitempty"`
	RealizedArgsJSON        json.RawMessage   `json:"realizedArgsJson,omitempty"`
}

func main() {
	outputDir := defaultOutputDir()
	if len(os.Args) > 1 {
		outputDir = os.Args[1]
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		die(err)
	}

	for _, output := range []struct {
		fileName string
		build    func() (goldenWireFixture, error)
	}{
		{"request-query-fixture.json", requestContentFixture},
		{"request-json-query-fixture.json", jsonRequestContentFixture},
	} {
		fixture, err := output.build()
		if err != nil {
			die(err)
		}

		data, err := json.MarshalIndent(fixture, "", "  ")
		if err != nil {
			die(err)
		}
		data = append(data, '\n')

		path := filepath.Join(outputDir, output.fileName)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			die(err)
		}
		fmt.Println(path)
	}
}

// jsonRequestContentFixture is the same call as requestContentFixture in the
// shape a json target plans it: untagged objects, an enum by name, and
// exact-number wrappers. The provider needs the BOLT header to decode JSON
// content, so the fixture records both.
func jsonRequestContentFixture() (goldenWireFixture, error) {
	const realizedArgsJSON = `[
  {
    "type": "com.example.FixtureRequest",
    "fields": {
      "amount": {
        "type": "java.math.BigDecimal",
        "value": "1000.50"
      },
      "id": 9007199254740993,
      "items": {
        "type": "java.util.ArrayList",
        "items": [
          {
            "type": "com.example.FixtureItem",
            "fields": {
              "amount": null,
              "code": "primary",
              "status": "ACTIVE"
            }
          }
        ]
      },
      "status": "ACTIVE"
    }
  },
  {"type": "java.util.ArrayList", "items": ["中😀"]}
]`

	trace := sofarpcwire.TraceContext{
		TraceID:   "0a0000011700000000000100012345",
		RPCID:     "0",
		CallerApp: sofarpcwire.TraceCallerApp,
		CallerIP:  "10.0.0.1",
		Sampled:   true,
	}
	req, err := sofarpcwire.BuildJSONRequest(sofarpcwire.RequestSpec{
		Service:    "com.example.FixtureFacade",
		Method:     "query",
		ParamTypes: []string{"com.example.FixtureRequest", "java.util.List"},
		Args: []any{
			map[string]any{
				"id": map[string]any{
					"@type": "java.lang.Long",
					"value": "9007199254740993",
				},
				"amount": map[string]any{
					"@type": "java.math.BigDecimal",
					"value": "1000.50",
				},
				"status": "ACTIVE",
				"items": []any{
					map[string]any{
						"code":   "primary",
						"status": "ACTIVE",
					},
				},
			},
			[]any{"中\U0001f600"},
		},
		RequestBaggage: map[string]string{
			"tenant": "dev",
			"route":  "blue",
		},
		Trace: trace,
	})
	if err != nil {
		return goldenWireFixture{}, err
	}
	header, err := boltclient.EncodeSimpleMap(req.Header)
	if err != nil {
		return goldenWireFixture{}, err
	}

	return goldenWireFixture{
		Name:       "Go-encoded JSON query request with DTO, BigDecimal, unsafe long and list",
		Kind:       "request-content",
		Codec:      "json",
		HeaderHex:  hex.EncodeToString(header),
		ContentHex: hex.EncodeToString(req.Content),
		Want: goldenFixtureWant{
			Service:                 "com.example.FixtureFacade",
			Method:                  "query",
			ParamTypes:              []string{"com.example.FixtureRequest", "java.util.List"},
			TargetServiceUniqueName: "com.example.FixtureFacade:1.0",
			RequestBaggage:          map[string]string{"route": "blue", "tenant": "dev"},
			TraceContext: map[string]string{
				"samp":          "true",
				"sofaCallerApp": sofarpcwire.TraceCallerApp,
				"sofaCallerIp":  "10.0.0.1",
				"sofaRpcId":     "0",
				"sofaTraceId":   trace.TraceID,
			},
			RealizedArgsJSON: json.RawMessage(realizedArgsJSON),
		},
	}, nil
}

func requestContentFixture() (goldenWireFixture, error) {
	const argsJSON = `[
  {
    "type": "com.example.FixtureRequest",
    "fields": {
      "amount": {
        "type": "java.math.BigDecimal",
        "value": "1000.50"
      },
      "id": 1001,
      "items": {
        "type": "java.util.ArrayList",
        "items": [
          {
            "type": "com.example.FixtureItem",
            "fields": {
              "amount": null,
              "code": "primary",
              "status": "ACTIVE"
            }
          }
        ]
      },
      "status": "ACTIVE"
    }
  },
  {"type": "java.util.ArrayList", "items": ["\u4e2d\ud83d\ude00"]}
]`

	const realizedArgsJSON = `[
  {
    "type": "com.example.FixtureRequest",
    "fields": {
      "amount": {
        "type": "java.math.BigDecimal",
        "value": "1000.50"
      },
      "id": 1001,
      "items": {
        "type": "java.util.ArrayList",
        "items": [
          {
            "type": "com.example.FixtureItem",
            "fields": {
              "amount": null,
              "code": "primary",
              "status": "ACTIVE"
            }
          }
        ]
      },
      "status": "ACTIVE"
    }
  },
  {"type": "java.util.ArrayList", "items": ["\u4e2d\ud83d\ude00"]}
]`

	req, err := sofarpcwire.BuildGenericRequest(sofarpcwire.RequestSpec{
		Service: "com.example.FixtureFacade",
		Method:  "query",
		ParamTypes: contract.WireParamTypes([]string{
			"com.example.FixtureRequest", "java.util.List<java.lang.String>",
		}, nil),
		Args: []any{
			map[string]any{
				"@type": "com.example.FixtureRequest",
				"id":    int64(1001),
				"amount": map[string]any{
					"@type": "java.math.BigDecimal",
					"value": "1000.50",
				},
				"status": map[string]any{
					"@type": "com.example.FixtureStatus",
					"name":  "ACTIVE",
				},
				"items": []any{
					map[string]any{
						"@type":  "com.example.FixtureItem",
						"code":   "primary",
						"status": "ACTIVE",
					},
				},
			},
			[]any{"\u4e2d\U0001f600"},
		},
		RequestBaggage: map[string]string{
			"tenant": "dev",
			"route":  "blue",
		},
	})
	if err != nil {
		return goldenWireFixture{}, err
	}

	return goldenWireFixture{
		Name:       "Go-encoded generic query request with DTO, BigDecimal and list",
		Kind:       "request-content",
		ContentHex: hex.EncodeToString(req.Content),
		Want: goldenFixtureWant{
			Service:                 "com.example.FixtureFacade",
			Method:                  "query",
			ParamTypes:              []string{"com.example.FixtureRequest", "java.util.List"},
			TargetServiceUniqueName: "com.example.FixtureFacade:1.0",
			RequestBaggage:          map[string]string{"route": "blue", "tenant": "dev"},
			ArgsJSON:                json.RawMessage(argsJSON),
			RealizedArgsJSON:        json.RawMessage(realizedArgsJSON),
		},
	}, nil
}

func defaultOutputDir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return filepath.Join("internal", "sofarpcwire", "testdata", "golden")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "golden"))
}

func die(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
