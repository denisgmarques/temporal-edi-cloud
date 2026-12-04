package lab.supplier;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.time.Instant;

/**
 * What the supplier must agree on with the Go applications: names, JSON payloads (see
 * asyncapi.yaml) and timeline events. The Go counterpart is internal/contract; both are tested
 * against the samples in testdata/contracts.
 *
 * <p>The records need no annotations to be read or written by the default JSON converter of
 * Temporal. Optional fields are left out of the JSON when they are null.
 */
public final class Contracts {

    /** A task queue is roughly a Camunda job type: workers poll it. */
    public static final String SUPPLIER_TASK_QUEUE = "supplier";

    /** Signals are the Temporal counterpart of Camunda message correlation. */
    public static final String DECISION_SIGNAL_NAME = "decision";

    /** Event source of everything the supplier records. */
    public static final String SOURCE_SUPPLIER = "supplier";

    // Event types recorded by the supplier.
    public static final String EVENT_VALIDATED = "validated";
    public static final String EVENT_RESERVED = "reserved";
    public static final String EVENT_AWAITING_DECISION = "awaiting_decision";
    public static final String EVENT_DECISION_RECEIVED = "decision_received";
    public static final String EVENT_DECISION_EXPIRED = "decision_expired";
    public static final String EVENT_DECISION_IGNORED = "decision_ignored";
    public static final String EVENT_AUTO_REJECTED = "auto_rejected";
    public static final String EVENT_FILE_WRITTEN = "file_written";

    private Contracts() {
    }

    /** The business key of the supplier side of an order. */
    public static String supplierWorkflowId(String orderNumber) {
        return "supplier-po-" + orderNumber;
    }

    /** Input of the supplier workflow, sent by the router. */
    public record SupplierStart(String orderNumber, String sku, int quantity, String sourceKey) {
    }

    /** Answer of the supplier panel user. */
    public enum Decision {
        ACCEPT,
        ACCEPT_WITH_CHANGES,
        REJECT
    }

    /**
     * Payload of the decision signal.
     *
     * @param quantity set only for {@link Decision#ACCEPT_WITH_CHANGES}, otherwise null
     */
    @JsonInclude(JsonInclude.Include.NON_NULL)
    public record SupplierDecision(Decision decision, Integer quantity) {
    }

    /**
     * One timeline entry, stored as one JSON object under events/.
     *
     * @param time encoded as RFC 3339
     * @param orderNumber optional
     * @param key optional S3 key of the file the event is about
     * @param quantity optional; null differs from a quantity of 0
     */
    @JsonInclude(JsonInclude.Include.NON_NULL)
    public record Event(
            String id,
            Instant time,
            String source,
            String type,
            String message,
            String orderNumber,
            String key,
            Integer quantity) {

        /**
         * The deterministic id of an event recorded by the supplier workflow, so that an activity
         * retry overwrites the event instead of adding one. Use n &gt; 0 to number events of a type
         * that can repeat, otherwise 0.
         */
        public static String workflowId(String orderNumber, String type, int n) {
            String id = orderNumber + "-" + SOURCE_SUPPLIER + "-" + type;
            return n > 0 ? id + "-" + n : id;
        }
    }
}
