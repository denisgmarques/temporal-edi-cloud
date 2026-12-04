package lab.supplier;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class SimulatedErpTest {

    private final SimulatedErp erp = new SimulatedErp();

    @Test
    void theCatalogHasTheLabStock() {
        assertTrue(erp.knows("WIDGET-1"));
        assertFalse(erp.knows("NOPE-0"));
        assertEquals(100, erp.availableStock("PO1", "WIDGET-1"));
        assertEquals(10, erp.availableStock("PO1", "GADGET-2"));
        assertEquals(0, erp.availableStock("PO1", "NOPE-0"));
    }

    @Test
    void reservingTwiceReservesOnce() {
        assertTrue(erp.reserve("PO1", "GADGET-2", 7));
        assertTrue(erp.reserve("PO1", "GADGET-2", 7));

        assertEquals(7, erp.reservedQuantity("PO1"));
        assertEquals(3, erp.availableStock("PO2", "GADGET-2"));
        // The order's own reservation does not count against it.
        assertEquals(10, erp.availableStock("PO1", "GADGET-2"));
    }

    @Test
    void stockHeldByOtherOrdersCannotBeReserved() {
        assertTrue(erp.reserve("PO1", "GADGET-2", 7));

        assertFalse(erp.reserve("PO2", "GADGET-2", 4));
        assertEquals(0, erp.reservedQuantity("PO2"));
        assertTrue(erp.reserve("PO2", "GADGET-2", 3));
    }

    @Test
    void invalidReservationsAreRefused() {
        assertFalse(erp.reserve("PO1", "NOPE-0", 1));
        assertFalse(erp.reserve("PO2", "WIDGET-1", 0));
        assertFalse(erp.reserve("PO3", "WIDGET-1", -1));
        assertFalse(erp.reserve("PO4", "WIDGET-1", 101));
        assertFalse(erp.reserve("PO5", SimulatedErp.BLOCKED_SKU, 1));
        assertEquals(0, erp.reservedQuantity("PO5"));
    }

    @Test
    void theFlakyProductFailsTwiceForEveryOrder() {
        for (String order : new String[] {"PO1", "PO2"}) {
            assertThrows(IllegalStateException.class, () -> erp.reserve(order, SimulatedErp.FLAKY_SKU, 1));
            assertThrows(IllegalStateException.class, () -> erp.reserve(order, SimulatedErp.FLAKY_SKU, 1));
            assertEquals(0, erp.reservedQuantity(order));
            assertTrue(erp.reserve(order, SimulatedErp.FLAKY_SKU, 1));
            assertEquals(1, erp.reservedQuantity(order));
        }
    }

    @Test
    void reducingAndReleasingCanBeRepeated() {
        erp.reserve("PO1", "WIDGET-1", 10);

        erp.reduceTo("PO1", 6);
        erp.reduceTo("PO1", 6);
        assertEquals(6, erp.reservedQuantity("PO1"));
        assertEquals(94, erp.availableStock("PO2", "WIDGET-1"));

        erp.release("PO1");
        erp.release("PO1");
        erp.reduceTo("PO1", 6);
        assertEquals(0, erp.reservedQuantity("PO1"));
        assertEquals(100, erp.availableStock("PO2", "WIDGET-1"));
    }
}
