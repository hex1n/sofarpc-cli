package sofarpcwire

import (
	"context"
	"fmt"
	"time"

	"github.com/hex1n/sofarpc-cli/internal/boltclient"
)

type DirectInvokeOptions struct {
	Addr             string
	Codec            byte
	Timeout          time.Duration
	ConnectTimeout   time.Duration
	RequestID        uint32
	MaxResponseBytes int64
}

type DirectInvokeResult struct {
	RequestID uint32
	Request   EncodedRequest
	Response  boltclient.Response
	Decoded   *DecodedResponse
	DecodeErr error
}

func InvokeDirect(ctx context.Context, spec RequestSpec, opts DirectInvokeOptions) (DirectInvokeResult, error) {
	encoded, err := buildRequest(spec, opts.Codec)
	if err != nil {
		return DirectInvokeResult{}, &boltclient.AttemptError{
			Stage:        boltclient.StageEncode,
			RequestState: boltclient.RequestNotSent,
			Cause:        err,
		}
	}
	resp, err := boltclient.Invoke(ctx, opts.Addr, boltclient.Request{
		RequestID:        opts.RequestID,
		RequestClass:     encoded.Class,
		Header:           encoded.Header,
		Content:          encoded.Content,
		Codec:            opts.Codec,
		Timeout:          opts.Timeout,
		ConnectTimeout:   opts.ConnectTimeout,
		MaxResponseBytes: opts.MaxResponseBytes,
	})
	if err != nil {
		return DirectInvokeResult{}, err
	}

	result := DirectInvokeResult{
		RequestID: opts.RequestID,
		Request:   encoded,
		Response:  resp,
	}
	result.Decoded, result.DecodeErr = decodeBoltResponse(opts.Codec, resp)
	return result, nil
}

// buildRequest picks the content codec the BOLT frame's codec byte names.
func buildRequest(spec RequestSpec, codec byte) (EncodedRequest, error) {
	switch codec {
	case 0, boltclient.CodecHessian2:
		return BuildGenericRequest(spec)
	case boltclient.CodecJSON:
		return BuildJSONRequest(spec)
	default:
		return EncodedRequest{}, fmt.Errorf("unsupported request codec %d", codec)
	}
}

// decodeBoltResponse decodes content by the codec the response frame itself
// declares, not the one the request used. A provider answers a JSON request
// in JSON only once its serializer has run: a failure its remoting layer
// reports instead (the request could not be decoded, the result could not be
// encoded, the thread pool is full) arrives as a Hessian-encoded exception.
// The reverse never happens: a provider answers a Hessian request in Hessian,
// so a JSON response to one is not an answer to it.
func decodeBoltResponse(requestCodec byte, resp boltclient.Response) (*DecodedResponse, error) {
	if len(resp.Content) == 0 {
		return nil, nil
	}
	var (
		decoded DecodedResponse
		err     error
	)
	switch resp.Codec {
	case boltclient.CodecHessian2:
		decoded, err = DecodeResponse(resp.Content)
	case boltclient.CodecJSON:
		if requestCodec != boltclient.CodecJSON {
			return nil, fmt.Errorf("response codec %d does not answer a request sent with codec %d", resp.Codec, requestCodec)
		}
		decoded, err = decodeJSONResponse(resp.Header, resp.Content)
	default:
		err = fmt.Errorf("unsupported response codec %d", resp.Codec)
	}
	if err != nil {
		return nil, err
	}
	return &decoded, nil
}
