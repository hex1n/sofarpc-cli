package com.example;

import com.alipay.remoting.exception.SerializationException;
import com.alipay.remoting.rpc.protocol.RpcResponseCommand;
import com.alipay.sofa.rpc.codec.Serializer;
import com.alipay.sofa.rpc.codec.SerializerFactory;
import com.alipay.sofa.rpc.common.RpcConstants;
import com.alipay.sofa.rpc.core.response.SofaResponse;
import com.alipay.sofa.rpc.transport.AbstractByteBuf;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.SerializationFeature;

import java.io.IOException;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.Map;

public final class WireFixtureGenerator {
    private static final ObjectMapper MAPPER = new ObjectMapper()
            .enable(SerializationFeature.ORDER_MAP_ENTRIES_BY_KEYS);

    private WireFixtureGenerator() {
    }

    public static void main(String[] args) throws Exception {
        Path outputDir = args.length > 0
                ? Paths.get(args[0])
                : Paths.get("..", "golden");
        Files.createDirectories(outputDir);
        writeResponseSuccessFixture(outputDir);
        writeListFirstSharedReferenceFixture(outputDir);
        writeResponseErrorFixture(outputDir);
        writeRemoteExceptionFixture(outputDir);
        writeBusinessExceptionFixtures(outputDir);
        if (!JsonBoltBridge.serializerAvailable()) {
            System.err.println("json serializer is not registered in this SOFARPC version; skipping JSON fixtures");
            return;
        }
        writeJsonResponseSuccessFixture(outputDir);
        writeJsonResponseErrorFixture(outputDir);
        writeJsonBusinessExceptionFixture(outputDir);
        writeJsonNullResponseFixture(outputDir);
    }

    private static void writeJsonResponseSuccessFixture(Path outputDir) throws Exception {
        FixtureItem primary = new FixtureItem("primary", new BigDecimal("1000.50"), FixtureStatus.ACTIVE.name());
        ArrayList<FixtureItem> items = new ArrayList<FixtureItem>();
        items.add(primary);
        Map<String, FixtureItem> itemByCode = new LinkedHashMap<String, FixtureItem>();
        itemByCode.put("primary", primary);

        SofaResponse response = new SofaResponse();
        response.setAppResponse(new FixtureResult(
                true,
                "ok-中😀",
                primary,
                items,
                itemByCode,
                new BigInteger("9007199254740993"),
                FixtureStatus.ACTIVE));

        Map<String, Object> item = object(
                "code", "primary",
                "amount", new BigDecimal("1000.50"),
                "status", "ACTIVE");
        writeJsonResponseFixture(outputDir, "response-json-success-dto.json",
                "Java JSON-encoded success response with DTO, enum, BigDecimal, list, map and an unsafe integer",
                response,
                object(
                        "isError", false,
                        "resultJson", object(
                                "success", true,
                                "message", "ok-中😀",
                                "primary", item,
                                "items", Arrays.asList(item),
                                "itemByCode", object("primary", item),
                                "count", "9007199254740993",
                                "status", "ACTIVE")));
    }

    private static void writeJsonResponseErrorFixture(Path outputDir) throws Exception {
        SofaResponse response = new SofaResponse();
        response.setErrorMsg("fixture error");

        writeJsonResponseFixture(outputDir, "response-json-error.json",
                "Java JSON-encoded SofaResponse framework error",
                response,
                object("isError", true, "errorMsg", "fixture error"));
    }

    private static void writeJsonBusinessExceptionFixture(Path outputDir) throws Exception {
        SofaResponse response = new SofaResponse();
        response.setAppResponse(new IllegalStateException("fixture business failure"));

        writeJsonResponseFixture(outputDir, "response-json-business-exception.json",
                "Java JSON-encoded business exception, which carries only its message",
                response,
                object("isError", true, "errorMsg", "fixture business failure"));
    }

    private static void writeJsonNullResponseFixture(Path outputDir) throws Exception {
        SofaResponse response = new SofaResponse();
        response.setAppResponse(null);

        Map<String, Object> want = object("isError", false);
        want.put("resultJson", null);
        try {
            writeJsonResponseFixture(outputDir, "response-json-null.json",
                    "Java JSON-encoded null return value", response, want);
        } catch (SerializationException e) {
            // SOFARPC before 5.9.0 cannot JSON-encode a null return value; a
            // provider on those versions answers with a serialization failure.
            System.err.println("this SOFARPC version cannot JSON-encode a null return; skipping response-json-null.json");
        }
    }

    private static void writeJsonResponseFixture(
            Path outputDir, String fileName, String name, SofaResponse response, Map<String, Object> want)
            throws Exception {
        RpcResponseCommand command = JsonBoltBridge.encodeResponse(response);
        Map<String, Object> fixture = object(
                "name", name,
                "kind", "response-content",
                "codec", "json");
        if (command.getHeader() != null && command.getHeader().length > 0) {
            fixture.put("headerHex", hex(command.getHeader()));
        }
        fixture.put("contentHex", hex(command.getContent()));
        fixture.put("want", want);
        writeFixture(outputDir, fileName, fixture);
    }

    private static void writeResponseSuccessFixture(Path outputDir) throws IOException {
        FixtureItem primary = new FixtureItem("primary", new BigDecimal("1000.50"), FixtureStatus.ACTIVE.name());
        ArrayList<FixtureItem> items = new ArrayList<FixtureItem>();
        items.add(primary);
        Map<String, FixtureItem> itemByCode = new LinkedHashMap<String, FixtureItem>();
        itemByCode.put("primary", primary);

        FixtureResult result = new FixtureResult(
                true,
                "ok-\u4e2d\ud83d\ude00",
                primary,
                items,
                itemByCode,
                new BigInteger("42"),
                FixtureStatus.ACTIVE);

        SofaResponse response = new SofaResponse();
        response.setAppResponse(result);
        response.addResponseProp("traceId", "fixture-trace");

        writeFixture(outputDir, "response-success-dto.json", object(
                "name", "Java-encoded success response with DTO, enum, BigDecimal, list and map",
                "kind", "response-content",
                "contentHex", hex(encode(response)),
                "want", object(
                        "isError", false,
                        "appResponseType", "com.example.FixtureResult",
                        "appResponseJson", object(
                                "type", "com.example.FixtureResult",
                                "fields", object(
                                        "success", true,
                                        "message", "ok-\u4e2d\ud83d\ude00",
                                        "primary", fixtureItemJson(),
                                        "items", Arrays.asList(fixtureItemJson()),
                                        "itemByCode", object(
                                                "type", "java.util.LinkedHashMap",
                                                "map", object("primary", fixtureItemJson())),
                                        "count", object("type", "java.math.BigInteger"),
                                        "status", object(
                                                "type", "com.example.FixtureStatus",
                                                "fields", object("name", "ACTIVE")))),
                        "responseProps", object("traceId", "fixture-trace"))));
    }

    private static void writeResponseErrorFixture(Path outputDir) throws IOException {
        SofaResponse response = new SofaResponse();
        response.setErrorMsg("fixture error");
        response.addResponseProp("traceId", "fixture-error-trace");

        writeFixture(outputDir, "response-error.json", object(
                "name", "Java-encoded SofaResponse error",
                "kind", "response-content",
                "contentHex", hex(encode(response)),
                "want", object(
                        "isError", true,
                        "errorMsg", "fixture error",
                        "responseProps", object("traceId", "fixture-error-trace"))));
    }

    private static void writeListFirstSharedReferenceFixture(Path outputDir) throws IOException {
        BigDecimal sharedAmount = new BigDecimal("1");
        FixtureItem item = new FixtureItem("shared", sharedAmount, FixtureStatus.ACTIVE.name());
        ArrayList<FixtureItem> items = new ArrayList<FixtureItem>();
        items.add(item);

        SofaResponse response = new SofaResponse();
        response.setAppResponse(new ListFirstResult(items, sharedAmount));

        writeFixture(outputDir, "response-list-first-shared-reference.json", object(
                "name", "Java-encoded response with an object first seen in a list and referenced later",
                "description", "Guards Hessian reference-table order when a shared BigDecimal is first encountered inside a list",
                "kind", "response-content",
                "contentHex", hex(encode(response)),
                "want", object(
                        "isError", false,
                        "appResponseType", "com.example.ListFirstResult",
                        "appResponseJson", object(
                                "type", "com.example.ListFirstResult",
                                "fields", object(
                                        "items", Arrays.asList(fixtureItemJson("shared", "1", "ACTIVE")),
                                        "laterAmount", object(
                                                "type", "java.math.BigDecimal",
                                                "value", "1"))))));
    }

    private static void writeRemoteExceptionFixture(Path outputDir) throws IOException {
        IllegalStateException exception = new IllegalStateException("fixture remote failure");
        exception.setStackTrace(new StackTraceElement[0]);

        writeFixture(outputDir, "response-remote-exception.json", object(
                "name", "Java-encoded remote exception throwable",
                "description", "Top-level throwable content decoded by Go as a remote exception",
                "kind", "response-content",
                "contentHex", hex(encode(exception)),
                "want", object(
                        "isError", true,
                        "errorMsg", "fixture remote failure",
                        "appResponseType", "java.lang.IllegalStateException",
                        "remoteExceptionType", "java.lang.IllegalStateException")));
    }

    // A provider method that throws answers with a normal SofaResponse whose
    // appResponse is the Throwable; the Java client rethrows it. Throwable's
    // own cause field points back at the exception until a cause is set.
    private static void writeBusinessExceptionFixtures(Path outputDir) throws IOException {
        IllegalStateException exception = new IllegalStateException("fixture business failure");
        exception.setStackTrace(new StackTraceElement[0]);
        SofaResponse response = new SofaResponse();
        response.setAppResponse(exception);
        response.addResponseProp("traceId", "fixture-business-trace");

        writeFixture(outputDir, "response-business-exception.json", object(
                "name", "Java-encoded business exception thrown by the provider method",
                "description", "SofaResponse with isError=false and the throwable as appResponse",
                "kind", "response-content",
                "contentHex", hex(encode(response)),
                "want", object(
                        "isError", true,
                        "errorMsg", "fixture business failure",
                        "remoteExceptionType", "java.lang.IllegalStateException",
                        "responseProps", object("traceId", "fixture-business-trace"))));

        IllegalStateException silent = new IllegalStateException();
        silent.setStackTrace(new StackTraceElement[0]);
        SofaResponse silentResponse = new SofaResponse();
        silentResponse.setAppResponse(silent);

        writeFixture(outputDir, "response-business-exception-no-message.json", object(
                "name", "Java-encoded business exception without a message",
                "description", "The exception's cause is itself, so the message falls back to the type alone",
                "kind", "response-content",
                "contentHex", hex(encode(silentResponse)),
                "want", object(
                        "isError", true,
                        "errorMsg", "java.lang.IllegalStateException",
                        "remoteExceptionType", "java.lang.IllegalStateException")));
    }

    private static Map<String, Object> fixtureItemJson() {
        return fixtureItemJson("primary", "1000.50", "ACTIVE");
    }

    private static Map<String, Object> fixtureItemJson(String code, String amount, String status) {
        return object(
                "type", "com.example.FixtureItem",
                "fields", object(
                        "code", code,
                        "amount", object(
                                "type", "java.math.BigDecimal",
                                "value", amount),
                        "status", status));
    }

    private static void writeFixture(Path outputDir, String fileName, Map<String, Object> fixture) throws IOException {
        String json = MAPPER.writerWithDefaultPrettyPrinter().writeValueAsString(fixture) + "\n";
        Files.write(outputDir.resolve(fileName), json.getBytes(StandardCharsets.UTF_8));
    }

    private static Map<String, Object> object(Object... keyValues) {
        Map<String, Object> out = new LinkedHashMap<String, Object>();
        if ((keyValues.length % 2) != 0) {
            throw new IllegalArgumentException("object requires key/value pairs");
        }
        for (int i = 0; i < keyValues.length; i += 2) {
            out.put((String) keyValues[i], keyValues[i + 1]);
        }
        return out;
    }

    private static byte[] encode(Object value) {
        Serializer serializer = SerializerFactory.getSerializer(RpcConstants.SERIALIZE_HESSIAN2);
        AbstractByteBuf buffer = serializer.encode(value, new LinkedHashMap<String, String>());
        try {
            return Arrays.copyOf(buffer.array(), buffer.readableBytes());
        } finally {
            buffer.release();
        }
    }

    private static String hex(byte[] bytes) {
        char[] chars = new char[bytes.length * 2];
        final char[] alphabet = "0123456789abcdef".toCharArray();
        for (int i = 0; i < bytes.length; i++) {
            int value = bytes[i] & 0xff;
            chars[i * 2] = alphabet[value >>> 4];
            chars[i * 2 + 1] = alphabet[value & 0x0f];
        }
        return new String(chars);
    }
}
