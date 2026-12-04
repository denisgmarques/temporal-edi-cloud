package lab.supplier;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.ObjectMapper;
import io.temporal.common.converter.JacksonJsonPayloadConverter;
import java.io.UncheckedIOException;
import java.time.Instant;

/** The activities, backed by the simulated ERP and the object store. */
public class SupplierActivitiesImpl implements SupplierActivities {

    // The same JSON settings as Temporal payloads: times are written as RFC 3339 text.
    private static final ObjectMapper JSON = JacksonJsonPayloadConverter.newDefaultObjectMapper();

    private final SimulatedErp erp;
    private final ObjectStore objects;
    private final Settings settings;

    public SupplierActivitiesImpl(SimulatedErp erp, ObjectStore objects, Settings settings) {
        this.erp = erp;
        this.objects = objects;
        this.settings = settings;
    }

    @Override
    public long decisionDeadlineSeconds() {
        return settings.decisionDeadline().toSeconds();
    }

    @Override
    public String validate(String orderNumber, String sku, int quantity) {
        if (!erp.knows(sku)) {
            return "unknown SKU " + sku;
        }
        if (quantity <= 0) {
            return "the quantity must be greater than 0, got " + quantity;
        }
        int available = erp.availableStock(orderNumber, sku);
        if (quantity > available) {
            return "the quantity " + quantity + " exceeds the available stock of " + available;
        }
        return null;
    }

    @Override
    public boolean reserve(String orderNumber, String sku, int quantity) {
        return erp.reserve(orderNumber, sku, quantity);
    }

    @Override
    public void reduceReservation(String orderNumber, int quantity) {
        erp.reduceTo(orderNumber, quantity);
    }

    @Override
    public void releaseReservation(String orderNumber) {
        erp.release(orderNumber);
    }

    @Override
    public String write855(
            Contracts.SupplierStart order, Contracts.Decision answer, int acceptedQuantity, Instant createdAt) {
        String number = order.orderNumber();
        byte[] document = switch (answer) {
            case ACCEPT -> X12Writer855.accept(number, order.sku(), order.quantity(), createdAt);
            case ACCEPT_WITH_CHANGES ->
                    X12Writer855.acceptWithChanges(number, order.sku(), order.quantity(), acceptedQuantity, createdAt);
            case REJECT -> X12Writer855.reject(number, order.sku(), order.quantity(), createdAt);
        };
        // The key and the bytes depend only on the input, so a retry rewrites the same file.
        String key = Keys.acknowledgmentKey(settings.instanceId(), number);
        objects.put(key, document);
        return key;
    }

    @Override
    public void recordEvent(Contracts.Event event) {
        try {
            objects.put(Keys.eventKey(settings.instanceId(), event.id()), JSON.writeValueAsBytes(event));
        } catch (JsonProcessingException e) {
            throw new UncheckedIOException(e);
        }
    }
}
