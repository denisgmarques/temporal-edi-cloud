package lab.supplier;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.fasterxml.jackson.databind.ObjectMapper;
import io.temporal.api.enums.v1.WorkflowIdReusePolicy;
import io.temporal.client.WorkflowClient;
import io.temporal.client.WorkflowExecutionAlreadyStarted;
import io.temporal.client.WorkflowOptions;
import io.temporal.client.WorkflowStub;
import io.temporal.common.converter.JacksonJsonPayloadConverter;
import io.temporal.testing.TestEnvironmentOptions;
import io.temporal.testing.TestWorkflowEnvironment;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.time.Duration;
import java.time.Instant;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

/** Runs the workflow in the Temporal test environment, which skips over timers, with fakes. */
@Timeout(60)
class SupplierWorkflowTest {

    private static final String ORDER_NUMBER = "PO261204120000A1B2C3";
    private static final String INSTANCE_ID = "i-0123456789abcdef0";
    private static final String SOURCE_KEY = "to-supplier/" + INSTANCE_ID + "/" + ORDER_NUMBER + "-850.x12";
    private static final String ACK_KEY = "to-retailer/" + INSTANCE_ID + "/" + ORDER_NUMBER + "-855.x12";

    private static final ObjectMapper JSON = JacksonJsonPayloadConverter.newDefaultObjectMapper();

    private final SimulatedErp erp = new SimulatedErp();
    private final InMemoryObjectStore objects = new InMemoryObjectStore();

    private TestWorkflowEnvironment environment;

    @BeforeEach
    void startEnvironment() {
        Settings settings = Settings.fromEnv(Map.of("LAB_BUCKET", "bucket", "LAB_INSTANCE_ID", INSTANCE_ID));
        // A fixed start on a full minute keeps the dates inside the 855 predictable.
        environment = TestWorkflowEnvironment.newInstance(TestEnvironmentOptions.newBuilder()
                .setInitialTime(Instant.parse("2026-12-04T12:00:00Z"))
                .build());
        Main.register(
                environment.newWorker(Contracts.SUPPLIER_TASK_QUEUE),
                new SupplierActivitiesImpl(erp, objects, settings));
        environment.start();
    }

    @AfterEach
    void closeEnvironment() {
        environment.close();
    }

    @Test
    void theWorkflowTypeIsTheNameTheRouterStarts() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);

        assertEquals("SupplierWorkflow",
                WorkflowStub.fromTyped(workflow).describe().getWorkflowType());
    }

    @Test
    void acceptKeepsTheReservationAndWritesAnAccepting855() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);
        decideAfter(60, workflow, Contracts.Decision.ACCEPT, null);

        finish(workflow);

        assertEquals(10, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 10, writtenAt()));
        assertEquals(
                List.of("validated", "reserved", "awaiting_decision", "decision_received", "file_written"),
                eventTypes());
        assertEquals(10, event("awaiting_decision").quantity());
        assertEquals(SOURCE_KEY, event("awaiting_decision").key());
        assertEquals(ACK_KEY, event("file_written").key());
    }

    @Test
    void acceptWithChangesReducesTheReservation() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);
        decideAfter(60, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 6);

        finish(workflow);

        assertEquals(6, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.acceptWithChanges(ORDER_NUMBER, "WIDGET-1", 10, 6, writtenAt()));
        assertEquals(6, event("decision_received").quantity());
    }

    @Test
    void rejectReleasesTheReservation() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);
        AtomicReference<Integer> held = new AtomicReference<>();
        environment.registerDelayedCallback(Duration.ofSeconds(30), () -> held.set(erp.reservedQuantity(ORDER_NUMBER)));
        decideAfter(60, workflow, Contracts.Decision.REJECT, null);

        finish(workflow);

        assertEquals(10, held.get());
        assertEquals(0, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.reject(ORDER_NUMBER, "WIDGET-1", 10, writtenAt()));
    }

    @Test
    void expiryReleasesTheReservationAndRejects() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);

        finish(workflow);

        assertEquals(0, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.reject(ORDER_NUMBER, "WIDGET-1", 10, writtenAt()));
        assertEquals(
                List.of("validated", "reserved", "awaiting_decision", "decision_expired", "file_written"),
                eventTypes());
        assertWaited(480);
    }

    @Test
    void anUnknownSkuIsRejectedAutomatically() {
        assertAutomaticRejection("NOPE-0", 1, List.of("auto_rejected", "file_written"));
    }

    @Test
    void aQuantityOfZeroIsRejectedAutomatically() {
        assertAutomaticRejection("WIDGET-1", 0, List.of("auto_rejected", "file_written"));
    }

    @Test
    void aQuantityAboveTheStockIsRejectedAutomatically() {
        assertAutomaticRejection("GADGET-2", 11, List.of("auto_rejected", "file_written"));
    }

    @Test
    void aRefusedReservationIsRejectedAutomatically() {
        assertAutomaticRejection(SimulatedErp.BLOCKED_SKU, 1, List.of("validated", "auto_rejected", "file_written"));
    }

    @Test
    void technicalErpErrorsAreRetriedAndDoNotReject() {
        SupplierWorkflow workflow = start(SimulatedErp.FLAKY_SKU, 5);
        AtomicReference<List<String>> whileWaiting = new AtomicReference<>();
        AtomicReference<Integer> acknowledgments = new AtomicReference<>();
        environment.registerDelayedCallback(Duration.ofSeconds(60), () -> {
            whileWaiting.set(eventTypes());
            acknowledgments.set(objects.writes("to-retailer/").size());
        });
        decideAfter(120, workflow, Contracts.Decision.ACCEPT, null);

        finish(workflow);

        assertEquals(List.of("validated", "reserved", "awaiting_decision"), whileWaiting.get());
        assertEquals(0, acknowledgments.get());
        assertEquals(5, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.accept(ORDER_NUMBER, SimulatedErp.FLAKY_SKU, 5, writtenAt()));
    }

    @Test
    void aFailedWriteIsRetriedAndStillGivesOne855() {
        objects.failNextAcknowledgments(1);
        SupplierWorkflow workflow = start("WIDGET-1", 10);
        decideAfter(60, workflow, Contracts.Decision.ACCEPT, null);

        finish(workflow);

        assert855(X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 10, writtenAt()));
    }

    @Test
    void invalidChangeQuantitiesAreIgnoredWhileTheDeadlineKeepsRunning() {
        SupplierWorkflow workflow = start("WIDGET-1", 10);
        decideAfter(100, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 0);
        decideAfter(200, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 10);
        decideAfter(300, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 11);
        decideAfter(400, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, -1);
        decideAfter(450, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, null);

        finish(workflow);

        assertEquals(5, events().stream().filter(e -> e.type().equals("decision_ignored")).count());
        assertEquals(0, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.reject(ORDER_NUMBER, "WIDGET-1", 10, writtenAt()));
        // Had an ignored decision restarted the timer, the expiry would come much later.
        assertWaited(480);
    }

    @Test
    void anOrderOfQuantityOneCannotBeChanged() {
        SupplierWorkflow workflow = start("WIDGET-1", 1);
        decideAfter(60, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 1);
        decideAfter(90, workflow, Contracts.Decision.ACCEPT_WITH_CHANGES, 0);
        decideAfter(120, workflow, Contracts.Decision.ACCEPT, null);

        finish(workflow);

        assertEquals(2, events().stream().filter(e -> e.type().equals("decision_ignored")).count());
        assertEquals(1, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 1, writtenAt()));
    }

    @Test
    void aSecondStartWithTheSameWorkflowIdIsRefused() {
        SupplierWorkflow first = start("WIDGET-1", 10);

        // While the first one is running, and after it completed.
        assertThrows(WorkflowExecutionAlreadyStarted.class, () -> start("WIDGET-1", 10));
        decideAfter(60, first, Contracts.Decision.ACCEPT, null);
        finish(first);
        assertThrows(WorkflowExecutionAlreadyStarted.class, () -> start("WIDGET-1", 10));

        assertEquals(1, objects.writes("to-retailer/").size());
        assertEquals(10, erp.reservedQuantity(ORDER_NUMBER));
    }

    @Test
    void theDeadlineIsConfigurable() {
        Map<String, String> env = Map.of(
                "LAB_BUCKET", "bucket", "LAB_INSTANCE_ID", INSTANCE_ID, "SUPPLIER_DECISION_DEADLINE_SECONDS", "30");

        assertEquals(Duration.ofSeconds(30), Settings.fromEnv(env).decisionDeadline());
        for (String invalid : List.of("0", "-5", "soon")) {
            assertThrows(IllegalArgumentException.class, () -> Settings.fromEnv(Map.of(
                    "LAB_BUCKET", "bucket", "LAB_INSTANCE_ID", INSTANCE_ID,
                    "SUPPLIER_DECISION_DEADLINE_SECONDS", invalid)));
        }
        assertThrows(IllegalArgumentException.class, () -> Settings.fromEnv(Map.of("LAB_BUCKET", "bucket")));
    }

    /** Starts the workflow the way the router does. */
    private SupplierWorkflow start(String sku, int quantity) {
        SupplierWorkflow workflow = environment.getWorkflowClient().newWorkflowStub(
                SupplierWorkflow.class,
                WorkflowOptions.newBuilder()
                        .setTaskQueue(Contracts.SUPPLIER_TASK_QUEUE)
                        .setWorkflowId(Contracts.supplierWorkflowId(ORDER_NUMBER))
                        .setWorkflowIdReusePolicy(
                                WorkflowIdReusePolicy.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE)
                        .build());
        WorkflowClient.start(workflow::process, new Contracts.SupplierStart(ORDER_NUMBER, sku, quantity, SOURCE_KEY));
        return workflow;
    }

    private void decideAfter(int seconds, SupplierWorkflow workflow, Contracts.Decision decision, Integer quantity) {
        environment.registerDelayedCallback(Duration.ofSeconds(seconds),
                () -> workflow.decision(new Contracts.SupplierDecision(decision, quantity)));
    }

    private static void finish(SupplierWorkflow workflow) {
        WorkflowStub.fromTyped(workflow).getResult(Void.class);
    }

    private void assertAutomaticRejection(String sku, int quantity, List<String> expectedEvents) {
        finish(start(sku, quantity));

        assertEquals(0, erp.reservedQuantity(ORDER_NUMBER));
        assert855(X12Writer855.reject(ORDER_NUMBER, sku, quantity, writtenAt()));
        assertEquals(expectedEvents, eventTypes());
    }

    /** Exactly one 855 was written, with this content. */
    private void assert855(byte[] expected) {
        List<InMemoryObjectStore.Write> written = objects.writes("to-retailer/");
        assertEquals(1, written.size());
        assertEquals(ACK_KEY, written.getFirst().key());
        assertArrayEquals(expected, written.getFirst().content());
    }

    /** The workflow time of the 855, taken from the event that follows the write. */
    private Instant writtenAt() {
        // The document has minute precision and both steps happen within the same minute.
        return event("file_written").time();
    }

    private void assertWaited(int seconds) {
        Duration waited = Duration.between(event("awaiting_decision").time(), event("decision_expired").time());
        assertTrue(waited.toSeconds() >= seconds && waited.toSeconds() < seconds + 5, "waited " + waited);
    }

    /** The timeline, in the order the events were written. */
    private List<Contracts.Event> events() {
        return objects.writes(Keys.eventPrefix(INSTANCE_ID)).stream()
                .map(write -> {
                    try {
                        return JSON.readValue(write.content(), Contracts.Event.class);
                    } catch (IOException e) {
                        throw new UncheckedIOException(e);
                    }
                })
                .sorted(Comparator.comparing(Contracts.Event::time))
                .toList();
    }

    private List<String> eventTypes() {
        return events().stream().map(Contracts.Event::type).toList();
    }

    private Contracts.Event event(String type) {
        return events().stream().filter(e -> e.type().equals(type)).findFirst().orElseThrow();
    }
}
