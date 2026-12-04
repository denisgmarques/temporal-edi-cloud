package lab.supplier;

import io.temporal.activity.ActivityInterface;
import java.time.Instant;

/**
 * The side effects of the supplier workflow, comparable to the Java delegates or job workers behind
 * Camunda service tasks. Each one can safely run more than once.
 */
@ActivityInterface
public interface SupplierActivities {

    /** The configured decision deadline. It runs as a local activity. */
    long decisionDeadlineSeconds();

    /** @return null for a valid order, otherwise what is wrong with it */
    String validate(String orderNumber, String sku, int quantity);

    /** @return false when the ERP refuses the reservation */
    boolean reserve(String orderNumber, String sku, int quantity);

    void reduceReservation(String orderNumber, int quantity);

    void releaseReservation(String orderNumber);

    /**
     * Writes the acknowledgment of an order.
     *
     * @param acceptedQuantity used only for accept with changes
     * @return the S3 key of the 855
     */
    String write855(Contracts.SupplierStart order, Contracts.Decision answer, int acceptedQuantity, Instant createdAt);

    /** Adds an event to the timeline. */
    void recordEvent(Contracts.Event event);
}
