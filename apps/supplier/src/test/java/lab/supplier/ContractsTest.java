package lab.supplier;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.google.protobuf.ByteString;
import io.temporal.api.common.v1.Payload;
import io.temporal.common.converter.DefaultDataConverter;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import org.junit.jupiter.api.Test;

/**
 * Reads and writes the JSON samples shared with the Go applications, through the converter that
 * Temporal uses by default for workflow inputs and signals.
 */
class ContractsTest {

    private static final String ORDER_NUMBER = "PO261204120000A1B2C3";
    private static final String INSTANCE_ID = "i-0123456789abcdef0";
    private static final String SOURCE_KEY = "to-supplier/" + INSTANCE_ID + "/" + ORDER_NUMBER + "-850.x12";

    private final ObjectMapper json = new ObjectMapper();

    @Test
    void supplierStartMatchesTheFixture() throws IOException {
        assertFixture("supplier-start.json", Contracts.SupplierStart.class,
                new Contracts.SupplierStart(ORDER_NUMBER, "WIDGET-1", 10, SOURCE_KEY));
    }

    @Test
    void supplierDecisionMatchesTheFixture() throws IOException {
        assertFixture("supplier-decision.json", Contracts.SupplierDecision.class,
                new Contracts.SupplierDecision(Contracts.Decision.ACCEPT_WITH_CHANGES, 6));
    }

    @Test
    void eventMatchesTheFixture() throws IOException {
        assertFixture("event.json", Contracts.Event.class, new Contracts.Event(
                Contracts.Event.workflowId(ORDER_NUMBER, Contracts.EVENT_AWAITING_DECISION, 0),
                Instant.parse("2026-12-04T12:01:00Z"),
                Contracts.SOURCE_SUPPLIER,
                Contracts.EVENT_AWAITING_DECISION,
                "Reservation held, waiting for a decision",
                ORDER_NUMBER,
                SOURCE_KEY,
                10));
    }

    @Test
    void decisionWithoutQuantityOmitsIt() throws IOException {
        // This is what the Go panel sends for a plain accept.
        Contracts.SupplierDecision decision =
                read("{\"decision\":\"ACCEPT\"}".getBytes(StandardCharsets.UTF_8), Contracts.SupplierDecision.class);

        assertEquals(Contracts.Decision.ACCEPT, decision.decision());
        assertNull(decision.quantity());
        assertEquals(json.readTree("{\"decision\":\"ACCEPT\"}"), json.readTree(write(decision)));
    }

    @Test
    void absentEventFieldsAreOmittedButQuantityZeroIsKept() throws IOException {
        Contracts.Event event = new Contracts.Event("id-1", Instant.parse("2026-12-04T12:01:00Z"),
                Contracts.SOURCE_SUPPLIER, Contracts.EVENT_VALIDATED, "Checked", null, null, 0);

        assertEquals(
                json.readTree("""
                        {"id":"id-1","time":"2026-12-04T12:01:00Z","source":"supplier",
                         "type":"validated","message":"Checked","quantity":0}"""),
                json.readTree(write(event)));
        assertEquals(event, read(write(event), Contracts.Event.class));
    }

    @Test
    void repeatableEventsAreNumbered() {
        assertEquals(ORDER_NUMBER + "-supplier-decision_ignored-2",
                Contracts.Event.workflowId(ORDER_NUMBER, Contracts.EVENT_DECISION_IGNORED, 2));
    }

    @Test
    void namesAndKeysFollowTheSharedLayout() {
        assertEquals("supplier-po-" + ORDER_NUMBER, Contracts.supplierWorkflowId(ORDER_NUMBER));
        assertEquals("to-retailer/" + INSTANCE_ID + "/" + ORDER_NUMBER + "-855.x12",
                Keys.acknowledgmentKey(INSTANCE_ID, ORDER_NUMBER));
        assertEquals("events/" + INSTANCE_ID + "/", Keys.eventPrefix(INSTANCE_ID));
        assertEquals("events/" + INSTANCE_ID + "/some-id.json", Keys.eventKey(INSTANCE_ID, "some-id"));
    }

    /** The fixture must be read as the expected record, and the record written as the fixture. */
    private <T> void assertFixture(String name, Class<T> type, T expected) throws IOException {
        byte[] fixture = Files.readAllBytes(Path.of("..", "..", "testdata", "contracts", name));

        assertEquals(expected, read(fixture, type));
        assertEquals(json.readTree(fixture), json.readTree(write(expected)));
    }

    private static <T> T read(byte[] content, Class<T> type) {
        Payload payload = Payload.newBuilder()
                .putMetadata("encoding", ByteString.copyFromUtf8("json/plain"))
                .setData(ByteString.copyFrom(content))
                .build();
        return DefaultDataConverter.STANDARD_INSTANCE.fromPayload(payload, type, type);
    }

    private static byte[] write(Object value) {
        return DefaultDataConverter.STANDARD_INSTANCE.toPayload(value).orElseThrow().getData().toByteArray();
    }
}
