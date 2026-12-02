package boltclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestEncodeDecodeSimpleMap(t *testing.T) {
	t.Parallel()

	encoded, err := EncodeSimpleMap(map[string]string{
		"service": "com.example.DemoFacade:1.0",
		"type":    "sync",
	})
	if err != nil {
		t.Fatalf("EncodeSimpleMap() error = %v", err)
	}

	decoded, err := DecodeSimpleMap(encoded)
	if err != nil {
		t.Fatalf("DecodeSimpleMap() error = %v", err)
	}
	if decoded["service"] != "com.example.DemoFacade:1.0" {
		t.Fatalf("decoded service = %q", decoded["service"])
	}
	if decoded["type"] != "sync" {
		t.Fatalf("decoded type = %q", decoded["type"])
	}
}

func TestReadResponse(t *testing.T) {
	t.Parallel()

	header, err := EncodeSimpleMap(map[string]string{"sofa_head_generic_type": "2"})
	if err != nil {
		t.Fatalf("EncodeSimpleMap() error = %v", err)
	}

	classBytes := []byte("com.alipay.sofa.rpc.core.response.SofaResponse")
	contentBytes := []byte{0x4e}

	raw := make([]byte, responseHeaderLengthV1+len(classBytes)+len(header)+len(contentBytes))
	raw[0] = ProtocolCodeV1
	raw[1] = ResponseType
	binary.BigEndian.PutUint16(raw[2:4], CmdCodeRPCResponse)
	raw[4] = CmdVersion
	binary.BigEndian.PutUint32(raw[5:9], 42)
	raw[9] = CodecHessian2
	binary.BigEndian.PutUint16(raw[10:12], 0)
	binary.BigEndian.PutUint16(raw[12:14], uint16(len(classBytes)))
	binary.BigEndian.PutUint16(raw[14:16], uint16(len(header)))
	binary.BigEndian.PutUint32(raw[16:20], uint32(len(contentBytes)))
	offset := responseHeaderLengthV1
	copy(raw[offset:], classBytes)
	offset += len(classBytes)
	copy(raw[offset:], header)
	offset += len(header)
	copy(raw[offset:], contentBytes)

	resp, err := ReadResponse(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadResponse() error = %v", err)
	}
	if resp.RequestID != 42 {
		t.Fatalf("RequestID = %d", resp.RequestID)
	}
	if resp.ResponseClass != string(classBytes) {
		t.Fatalf("ResponseClass = %q", resp.ResponseClass)
	}
	if resp.Header["sofa_head_generic_type"] != "2" {
		t.Fatalf("generic header = %q", resp.Header["sofa_head_generic_type"])
	}
}

func TestReadResponseRejectsOversizedBodyBeforeAllocation(t *testing.T) {
	t.Parallel()

	raw := validResponseHeader()
	binary.BigEndian.PutUint32(raw[16:20], uint32(DefaultMaxResponseBytes+1))

	_, err := ReadResponse(bytes.NewReader(raw))
	if err == nil {
		t.Fatal("expected oversized response to be rejected")
	}
	if !strings.Contains(err.Error(), "exceeds limit") {
		t.Fatalf("error = %v, want limit message", err)
	}
}

func TestReadResponseRejectsUnexpectedFrameMetadata(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func([]byte)
		want   string
	}{
		{
			name: "type",
			mutate: func(raw []byte) {
				raw[1] = RequestType
			},
			want: "frame type",
		},
		{
			name: "command code",
			mutate: func(raw []byte) {
				binary.BigEndian.PutUint16(raw[2:4], CmdCodeRPCRequest)
			},
			want: "command code",
		},
		{
			name: "command version",
			mutate: func(raw []byte) {
				raw[4] = CmdVersion + 1
			},
			want: "command version",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			raw := validResponseHeader()
			tt.mutate(raw)
			_, err := ReadResponse(bytes.NewReader(raw))
			if err == nil {
				t.Fatal("expected response to be rejected")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

// The frame reader reports the codec byte instead of judging it: a provider
// answers a JSON request in JSON (12) but reports a remoting-layer failure as
// a Hessian exception (1), so only the content decoder can decide.
func TestReadResponseReportsCodecWithoutJudgingIt(t *testing.T) {
	t.Parallel()

	for _, codec := range []byte{CodecHessian2, CodecJSON, 7} {
		raw := validResponseHeader()
		raw[9] = codec
		resp, err := ReadResponse(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("codec %d: ReadResponse() error = %v", codec, err)
		}
		if resp.Codec != codec {
			t.Fatalf("codec = %d, want %d", resp.Codec, codec)
		}
	}
}

// The header length field is 16 bits and BOLT's Java decoder reads it as a
// signed short, so the largest header a provider accepts is 32767 bytes. One
// entry costs 4+len(key)+4+len(value) bytes.
func TestEncodeRequestRejectsHeaderBeyondFrameLimit(t *testing.T) {
	t.Parallel()

	request := func(valueLen int) Request {
		return Request{
			RequestID:    1,
			RequestClass: "com.example.Request",
			Header:       map[string]string{"k": strings.Repeat("v", valueLen)},
		}
	}
	const entryOverhead = 4 + 1 + 4
	// The Java decoder reads the length as a signed short.
	if _, err := EncodeRequest(request(32767 - entryOverhead)); err != nil {
		t.Fatalf("a 32767-byte header fits the frame: %v", err)
	}
	_, err := EncodeRequest(request(32767 - entryOverhead + 1))
	if err == nil || !strings.Contains(err.Error(), "BOLT header limit") {
		t.Fatalf("a 32768-byte header must be rejected, got %v", err)
	}
}

// TestEncodeRequestFrameLayout pins the BOLT v1 request frame layout:
// fixed prefix (protocol, type, cmd, cmd-version, request-id, codec,
// timeout, class-len, header-len, content-len), followed by class name,
// serialized header, then content verbatim. This replaces an older
// test that compared against a golden hex captured from a Java client;
// the structural assertions here catch the same encoder drifts without
// pinning any specific facade name.
func TestEncodeRequestFrameLayout(t *testing.T) {
	t.Parallel()

	const (
		requestClass = "com.alipay.sofa.rpc.core.request.SofaRequest"
		serviceUID   = "com.example.demo.ExampleFacade:1.0"
		methodName   = "query"
	)
	headers := map[string]string{
		"service":                  serviceUID,
		"sofa_head_method_name":    methodName,
		"sofa_head_target_service": serviceUID,
		"sofa_head_generic_type":   "2",
		"type":                     "sync",
		"generic.revise":           "true",
	}
	content := []byte{0xDE, 0xAD, 0xBE, 0xEF}

	frame, err := EncodeRequest(Request{
		RequestID:    1,
		RequestClass: requestClass,
		Header:       headers,
		Content:      content,
		Codec:        CodecHessian2,
		Timeout:      10_000_000_000,
	})
	if err != nil {
		t.Fatalf("EncodeRequest() error = %v", err)
	}

	if got := frame[0]; got != ProtocolCodeV1 {
		t.Fatalf("protocol code = 0x%02x", got)
	}
	if got := frame[1]; got != RequestType {
		t.Fatalf("frame type = 0x%02x", got)
	}
	if got := binary.BigEndian.Uint16(frame[2:4]); got != CmdCodeRPCRequest {
		t.Fatalf("cmd code = %d", got)
	}
	if got := frame[4]; got != CmdVersion {
		t.Fatalf("cmd version = %d", got)
	}
	if got := binary.BigEndian.Uint32(frame[5:9]); got != 1 {
		t.Fatalf("request id = %d", got)
	}
	if got := frame[9]; got != CodecHessian2 {
		t.Fatalf("codec = 0x%02x", got)
	}
	if got := binary.BigEndian.Uint32(frame[10:14]); got != 10_000 {
		t.Fatalf("timeout ms = %d", got)
	}

	classLen := int(binary.BigEndian.Uint16(frame[14:16]))
	headerLen := int(binary.BigEndian.Uint16(frame[16:18]))
	contentLen := int(binary.BigEndian.Uint32(frame[18:22]))
	if classLen != len(requestClass) {
		t.Fatalf("class length = %d want %d", classLen, len(requestClass))
	}
	if contentLen != len(content) {
		t.Fatalf("content length = %d want %d", contentLen, len(content))
	}
	if want := requestHeaderLengthV1 + classLen + headerLen + contentLen; len(frame) != want {
		t.Fatalf("frame length = %d want %d", len(frame), want)
	}

	classStart := requestHeaderLengthV1
	classEnd := classStart + classLen
	if got := string(frame[classStart:classEnd]); got != requestClass {
		t.Fatalf("request class = %q", got)
	}

	headerStart := classEnd
	headerEnd := headerStart + headerLen
	decodedHeader, err := DecodeSimpleMap(frame[headerStart:headerEnd])
	if err != nil {
		t.Fatalf("DecodeSimpleMap() error = %v", err)
	}
	for key, want := range headers {
		if got := decodedHeader[key]; got != want {
			t.Fatalf("header[%q] = %q want %q", key, got, want)
		}
	}

	if got := frame[headerEnd:]; !bytes.Equal(got, content) {
		t.Fatalf("content bytes = % x want % x", got, content)
	}
}

func validResponseHeader() []byte {
	raw := make([]byte, responseHeaderLengthV1)
	raw[0] = ProtocolCodeV1
	raw[1] = ResponseType
	binary.BigEndian.PutUint16(raw[2:4], CmdCodeRPCResponse)
	raw[4] = CmdVersion
	binary.BigEndian.PutUint32(raw[5:9], 42)
	raw[9] = CodecHessian2
	return raw
}

func TestInvokeCancelsDuringResponseRead(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	requestStarted := make(chan error, 1)
	releasePeer := make(chan struct{})
	defer close(releasePeer)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			requestStarted <- err
			return
		}
		defer conn.Close()
		var firstByte [1]byte
		_, err = io.ReadFull(conn, firstByte[:])
		requestStarted <- err
		<-releasePeer
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := Invoke(ctx, listener.Addr().String(), Request{
			RequestID: 1, RequestClass: "com.example.Request", Timeout: 6 * time.Second,
		})
		result <- err
	}()
	select {
	case err := <-requestStarted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("loopback did not receive request")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want cancellation, got %v", err)
		}
		var attempt *AttemptError
		if !errors.As(err, &attempt) || attempt.Stage != StageRead || attempt.RequestState != RequestWritten {
			t.Fatalf("canceled read attempt: %#v", attempt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt the response read")
	}
}

func TestWriteRequestFrameReportsProgressOnError(t *testing.T) {
	for _, test := range []struct {
		name  string
		n     int
		state string
	}{
		{name: "zero bytes", n: 0, state: RequestWriteUnknown},
		{name: "partial write", n: 1, state: RequestWriteUnknown},
		{name: "complete write", n: 2, state: RequestWritten},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := writeRequestFrame(context.Background(), failingWriter{n: test.n}, []byte("ok"))
			var attempt *AttemptError
			if !errors.As(err, &attempt) || attempt.Stage != StageWrite || attempt.RequestState != test.state {
				t.Fatalf("write attempt: %#v", attempt)
			}
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("write cause: got %v want %v", err, io.ErrClosedPipe)
			}
		})
	}
}

type failingWriter struct {
	n int
}

func (w failingWriter) Write([]byte) (int, error) {
	return w.n, io.ErrClosedPipe
}
