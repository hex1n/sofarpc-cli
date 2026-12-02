//go:build e2e

package e2e_test

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
	coreinvoke "github.com/hex1n/sofarpc-cli/internal/core/invoke"
	"github.com/hex1n/sofarpc-cli/internal/core/target"
	"github.com/hex1n/sofarpc-cli/internal/sofarpcwire"
)

func TestDirectBoltHessian2Smoke(t *testing.T) {
	appResponse := sofarpcwire.NormalizeArgs([]any{
		map[string]any{
			"@type":   "com.example.demo.Result",
			"success": true,
			"message": "ok",
		},
	})[0]
	responseBytes, err := sofarpcwire.BuildSuccessResponse(appResponse)
	if err != nil {
		t.Fatalf("BuildSuccessResponse: %v", err)
	}
	directURL, _, stop := fakeBoltServer(t, boltclient.CodecHessian2, responseBytes)
	defer stop()

	outcome, err := coreinvoke.Execute(context.Background(), coreinvoke.Plan{
		SchemaVersion: coreinvoke.PlanSchemaVersion,
		Service:       "com.example.demo.ExampleFacade",
		Method:        "query",
		ParamTypes:    []string{"com.example.demo.ExampleRequest"},
		Version:       "2.0",
		TargetAppName: "demo-app",
		Args: []any{
			map[string]any{
				"@type": "com.example.demo.ExampleRequest",
				"id":    int64(1001),
			},
		},
		Target: target.Config{
			Mode:      target.ModeDirect,
			DirectURL: directURL,
		},
	}, "e2e")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if transport, _ := outcome.Diagnostics["transport"].(string); transport != coreinvoke.DirectTransportName {
		t.Fatalf("transport: got %q want %q", transport, coreinvoke.DirectTransportName)
	}
	if targetService, _ := outcome.Diagnostics["targetServiceUniqueName"].(string); targetService != "com.example.demo.ExampleFacade:2.0" {
		t.Fatalf("targetServiceUniqueName: got %q", targetService)
	}
	result, ok := outcome.Result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", outcome.Result)
	}
	if got := result["type"]; got != "com.example.demo.Result" {
		t.Fatalf("result.type: got %#v", got)
	}
}

func TestDirectBoltJSONSmoke(t *testing.T) {
	directURL, received, stop := fakeBoltServer(t, boltclient.CodecJSON,
		[]byte(`{"success":true,"orderId":9007199254740993}`))
	defer stop()

	outcome, err := coreinvoke.Execute(context.Background(), coreinvoke.Plan{
		SchemaVersion: coreinvoke.PlanSchemaVersion,
		Service:       "com.example.demo.ExampleFacade",
		Method:        "query",
		ParamTypes:    []string{"com.example.demo.ExampleRequest"},
		Version:       "2.0",
		TargetAppName: "demo-app",
		Args:          []any{map[string]any{"id": int64(1001)}},
		Target: target.Config{
			Mode:          target.ModeDirect,
			DirectURL:     directURL,
			Serialization: target.SerializationJSON,
		},
	}, "e2e")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	request, ok := <-received
	if !ok {
		t.Fatal("the server did not read a complete request")
	}
	if request.codec != boltclient.CodecJSON {
		t.Fatalf("request codec: got %d want %d", request.codec, boltclient.CodecJSON)
	}
	if got := request.header["sofa_head_method_name"]; got != "query" {
		t.Fatalf("request header sofa_head_method_name: got %q", got)
	}
	if got := string(request.content); got != `{"id":1001}` {
		t.Fatalf("request content: got %s", got)
	}

	result, ok := outcome.Result.(map[string]any)
	if !ok {
		t.Fatalf("result type = %T", outcome.Result)
	}
	if got := result["success"]; got != true {
		t.Fatalf("result.success: got %#v", got)
	}
	if got := result["orderId"]; got != "9007199254740993" {
		t.Fatalf("result.orderId: got %#v", got)
	}
}

type boltRequest struct {
	id      uint32
	codec   byte
	header  map[string]string
	content []byte
}

func fakeBoltServer(t *testing.T, codec byte, content []byte) (string, <-chan boltRequest, func()) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	done := make(chan struct{})
	received := make(chan boltRequest, 1)
	go func() {
		defer close(done)
		defer close(received)
		defer listener.Close()

		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		request, err := readBoltRequest(conn)
		if err != nil {
			return
		}
		received <- request
		_ = writeBoltResponse(conn, request.id, codec, content)
	}()

	return "bolt://" + listener.Addr().String(), received, func() {
		_ = listener.Close()
		<-done
	}
}

func readBoltRequest(r io.Reader) (boltRequest, error) {
	fixed := make([]byte, 22)
	if _, err := io.ReadFull(r, fixed); err != nil {
		return boltRequest{}, err
	}
	classLen := int(binary.BigEndian.Uint16(fixed[14:16]))
	headerLen := int(binary.BigEndian.Uint16(fixed[16:18]))
	contentLen := int(binary.BigEndian.Uint32(fixed[18:22]))
	body := make([]byte, classLen+headerLen+contentLen)
	if _, err := io.ReadFull(r, body); err != nil {
		return boltRequest{}, err
	}
	header, err := boltclient.DecodeSimpleMap(body[classLen : classLen+headerLen])
	if err != nil {
		return boltRequest{}, err
	}
	return boltRequest{
		id:      binary.BigEndian.Uint32(fixed[5:9]),
		codec:   fixed[9],
		header:  header,
		content: body[classLen+headerLen:],
	}, nil
}

func writeBoltResponse(w io.Writer, requestID uint32, codec byte, content []byte) error {
	classBytes := []byte(sofarpcwire.ResponseClass)
	fixed := make([]byte, 20)
	fixed[0] = boltclient.ProtocolCodeV1
	fixed[1] = boltclient.ResponseType
	binary.BigEndian.PutUint16(fixed[2:4], boltclient.CmdCodeRPCResponse)
	fixed[4] = boltclient.CmdVersion
	binary.BigEndian.PutUint32(fixed[5:9], requestID)
	fixed[9] = codec
	binary.BigEndian.PutUint16(fixed[10:12], 0)
	binary.BigEndian.PutUint16(fixed[12:14], uint16(len(classBytes)))
	binary.BigEndian.PutUint16(fixed[14:16], 0)
	binary.BigEndian.PutUint32(fixed[16:20], uint32(len(content)))

	if _, err := w.Write(fixed); err != nil {
		return err
	}
	if _, err := w.Write(classBytes); err != nil {
		return err
	}
	_, err := w.Write(content)
	return err
}
