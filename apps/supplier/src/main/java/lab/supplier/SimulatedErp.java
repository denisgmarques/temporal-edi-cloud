package lab.supplier;

import java.util.HashMap;
import java.util.Map;

/**
 * An in-memory fake of the supplier's ERP. Everything is lost when the worker restarts.
 *
 * <p>Reservations are keyed by purchase order number, so that every operation can be repeated:
 * Temporal runs an activity at least once.
 *
 * <p>Two products misbehave on purpose: BLOCKED-9 always refuses the reservation (a business
 * answer), and FLAKY-7 raises a technical error on the first two attempts of each order.
 */
public final class SimulatedErp {

    public static final String BLOCKED_SKU = "BLOCKED-9";
    public static final String FLAKY_SKU = "FLAKY-7";

    private static final int FLAKY_FAILURES = 2;

    private static final Map<String, Integer> STOCK = Map.of(
            "WIDGET-1", 100,
            "GADGET-2", 10,
            BLOCKED_SKU, 50,
            FLAKY_SKU, 50);

    private record Reservation(String sku, int quantity) {
    }

    private final Map<String, Reservation> reservations = new HashMap<>();
    private final Map<String, Integer> flakyAttempts = new HashMap<>();

    public synchronized boolean knows(String sku) {
        return STOCK.containsKey(sku);
    }

    /** The stock of a product that other orders have not reserved. */
    public synchronized int availableStock(String orderNumber, String sku) {
        int reservedByOthers = reservations.entrySet().stream()
                .filter(entry -> !entry.getKey().equals(orderNumber) && entry.getValue().sku().equals(sku))
                .mapToInt(entry -> entry.getValue().quantity())
                .sum();
        return STOCK.getOrDefault(sku, 0) - reservedByOthers;
    }

    /**
     * Reserves stock for an order.
     *
     * @return false when the ERP refuses the reservation
     * @throws IllegalStateException on a technical error; trying again may succeed
     */
    public synchronized boolean reserve(String orderNumber, String sku, int quantity) {
        if (reservations.containsKey(orderNumber)) {
            return true;
        }
        if (FLAKY_SKU.equals(sku) && flakyAttempts.merge(orderNumber, 1, Integer::sum) <= FLAKY_FAILURES) {
            throw new IllegalStateException("simulated ERP technical error for order " + orderNumber);
        }
        if (BLOCKED_SKU.equals(sku) || quantity <= 0 || quantity > availableStock(orderNumber, sku)) {
            return false;
        }
        reservations.put(orderNumber, new Reservation(sku, quantity));
        return true;
    }

    /** Lowers the reservation of an order to the given quantity, releasing the rest. */
    public synchronized void reduceTo(String orderNumber, int quantity) {
        reservations.computeIfPresent(orderNumber, (number, held) ->
                new Reservation(held.sku(), Math.min(held.quantity(), quantity)));
    }

    /** Releases whatever an order holds. */
    public synchronized void release(String orderNumber) {
        reservations.remove(orderNumber);
    }

    public synchronized int reservedQuantity(String orderNumber) {
        Reservation held = reservations.get(orderNumber);
        return held == null ? 0 : held.quantity();
    }
}
