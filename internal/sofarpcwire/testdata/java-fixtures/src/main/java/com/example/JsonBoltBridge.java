package com.example;

import com.alipay.remoting.exception.DeserializationException;
import com.alipay.remoting.exception.SerializationException;
import com.alipay.remoting.rpc.protocol.RpcRequestCommand;
import com.alipay.remoting.rpc.protocol.RpcResponseCommand;
import com.alipay.sofa.rpc.codec.SerializerFactory;
import com.alipay.sofa.rpc.codec.bolt.SofaRpcSerialization;
import com.alipay.sofa.rpc.core.request.SofaRequest;
import com.alipay.sofa.rpc.core.response.SofaResponse;

/**
 * @author hex1n
 * @date 2026/12/02 11:45
 * @description Runs JSON fixtures through the same BOLT serialization bridge a SOFARPC provider uses, header and content together.
 **/
final class JsonBoltBridge {
    /** The code SOFARPC registers its Jackson serializer under; it is the BOLT frame's codec byte. */
    static final byte JSON_CODE = 12;

    private JsonBoltBridge() {
    }

    static boolean serializerAvailable() {
        try {
            return SerializerFactory.getSerializer(JSON_CODE) != null;
        } catch (RuntimeException e) {
            return false;
        }
    }

    /** Encodes a response the way a provider answers a JSON request: the error flag goes to the header. */
    static RpcResponseCommand encodeResponse(SofaResponse response) throws SerializationException {
        RpcResponseCommand command = new RpcResponseCommand(response);
        command.setSerializer(JSON_CODE);
        SofaRpcSerialization serialization = new SofaRpcSerialization();
        serialization.serializeHeader(command);
        serialization.serializeContent(command);
        return command;
    }

    /** Decodes a request frame's header and content the way a provider receives them. */
    static SofaRequest decodeRequest(byte[] header, byte[] content) throws DeserializationException {
        RpcRequestCommand command = new RpcRequestCommand();
        command.setSerializer(JSON_CODE);
        command.setRequestClass(SofaRequest.class.getName());
        command.setHeader(header);
        command.setContent(content);
        SofaRpcSerialization serialization = new SofaRpcSerialization();
        serialization.deserializeHeader(command);
        serialization.deserializeContent(command);
        return (SofaRequest) command.getRequestObject();
    }
}
