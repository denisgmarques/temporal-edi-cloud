package lab.supplier;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Instant;
import org.junit.jupiter.api.Test;

/** The writer must reproduce, byte for byte, the 855 samples that the Go parser is tested with. */
class X12Writer855Test {

    private static final String ORDER_NUMBER = "PO261204120000A1B2C3";
    private static final Instant ACKNOWLEDGED_AT = Instant.parse("2026-12-04T12:03:00Z");

    @Test
    void acceptMatchesTheFixture() throws IOException {
        assertFixture("855-accept.x12", X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 10, ACKNOWLEDGED_AT));
    }

    @Test
    void acceptWithChangesMatchesTheFixture() throws IOException {
        assertFixture("855-change.x12",
                X12Writer855.acceptWithChanges(ORDER_NUMBER, "WIDGET-1", 10, 6, ACKNOWLEDGED_AT));
    }

    @Test
    void rejectMatchesTheFixture() throws IOException {
        assertFixture("855-reject.x12", X12Writer855.reject(ORDER_NUMBER, "WIDGET-1", 10, ACKNOWLEDGED_AT));
    }

    @Test
    void secondsDoNotChangeTheDocument() {
        assertArrayEquals(
                X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 10, ACKNOWLEDGED_AT),
                X12Writer855.accept(ORDER_NUMBER, "WIDGET-1", 10, ACKNOWLEDGED_AT.plusSeconds(59)));
    }

    @Test
    void shortControlNumberIsZeroPaddedInIsaOnly() {
        // CRC32 of "PO1" modulo 1000000000 has only eight digits.
        String document = text(X12Writer855.accept("PO1", "WIDGET-1", 1, ACKNOWLEDGED_AT));

        assertTrue(document.contains("*00401*049432146*0*T*>~\n"), document);
        assertTrue(document.contains("*49432146*X*004010~\n"), document);
        assertTrue(document.endsWith("GE*1*49432146~\nIEA*1*049432146~\n"), document);
    }

    @Test
    void rejectEchoesAnInvalidOrderedQuantity() {
        String document = text(X12Writer855.reject(ORDER_NUMBER, "UNKNOWN-1", -5, ACKNOWLEDGED_AT));

        assertTrue(document.contains("PO1*1*-5*EA***VP*UNKNOWN-1~\nACK*IR*0*EA~\n"), document);
        assertEquals(10, document.lines().count());
    }

    @Test
    void delimitersAreRefused() {
        assertThrows(IllegalArgumentException.class,
                () -> X12Writer855.accept(ORDER_NUMBER, "BAD*SKU", 1, ACKNOWLEDGED_AT));
        assertThrows(IllegalArgumentException.class,
                () -> X12Writer855.accept(ORDER_NUMBER, "", 1, ACKNOWLEDGED_AT));
        assertThrows(IllegalArgumentException.class,
                () -> X12Writer855.accept("po~1", "WIDGET-1", 1, ACKNOWLEDGED_AT));
    }

    private static void assertFixture(String name, byte[] written) throws IOException {
        byte[] fixture = Files.readAllBytes(Path.of("..", "..", "testdata", "x12", name));
        // Comparing the text first gives a readable failure message.
        assertEquals(text(fixture), text(written));
        assertArrayEquals(fixture, written);
    }

    private static String text(byte[] content) {
        return new String(content, StandardCharsets.UTF_8);
    }
}
