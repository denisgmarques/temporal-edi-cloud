package lab.supplier;

import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.util.List;
import java.util.Locale;
import java.util.regex.Pattern;
import java.util.zip.CRC32;

/**
 * Writes the 855 purchase order acknowledgment, X12 004010, one line. The supplier only produces
 * this document: the 850 is parsed by the router, in Go.
 *
 * <p>Elements are separated by "*", components by "&gt;" and every segment ends with "~" and a
 * newline. A document is nested as ISA (interchange) &gt; GS (group) &gt; ST (transaction set),
 * closed by SE, GE and IEA. The control numbers derive from the order number and all dates from the
 * given time, so the same input always gives the same bytes: a retried activity rewrites the very
 * same file.
 */
public final class X12Writer855 {

    private static final String SENDER = "SUPPLIER";
    private static final String RECEIVER = "RETAILER";
    private static final String TRANSACTION_CONTROL_NUMBER = "0001";

    private static final Pattern ORDER_NUMBER = Pattern.compile("[A-Z0-9]{1,22}");
    private static final Pattern SKU = Pattern.compile("[^*~>\\r\\n]+");

    private static final DateTimeFormatter SHORT_DATE = utc("yyMMdd");
    private static final DateTimeFormatter DATE = utc("yyyyMMdd");
    private static final DateTimeFormatter TIME = utc("HHmm");

    private X12Writer855() {
    }

    /** The order is accepted unchanged. */
    public static byte[] accept(String orderNumber, String sku, int orderedQuantity, Instant createdAt) {
        return write(orderNumber, "AD", sku, orderedQuantity, "IA", orderedQuantity, createdAt);
    }

    /** The order is accepted for another quantity. */
    public static byte[] acceptWithChanges(
            String orderNumber, String sku, int orderedQuantity, int acceptedQuantity, Instant createdAt) {
        return write(orderNumber, "AC", sku, orderedQuantity, "IQ", acceptedQuantity, createdAt);
    }

    /** The order is rejected. Any ordered quantity is echoed, also an invalid one. */
    public static byte[] reject(String orderNumber, String sku, int orderedQuantity, Instant createdAt) {
        return write(orderNumber, "RD", sku, orderedQuantity, "IR", 0, createdAt);
    }

    private static byte[] write(
            String orderNumber,
            String ackType,
            String sku,
            int orderedQuantity,
            String lineStatus,
            int acceptedQuantity,
            Instant createdAt) {
        if (!ORDER_NUMBER.matcher(orderNumber).matches()) {
            throw new IllegalArgumentException("invalid purchase order number: " + orderNumber);
        }
        if (!SKU.matcher(sku).matches()) {
            throw new IllegalArgumentException("invalid SKU: " + sku);
        }

        long control = controlNumber(orderNumber);
        String interchange = String.format(Locale.ROOT, "%09d", control);
        String group = Long.toString(control);

        List<String> body = List.of(
                segment("BAK", "00", ackType, orderNumber, DATE.format(createdAt)),
                segment("PO1", "1", Integer.toString(orderedQuantity), "EA", "", "", "VP", sku),
                segment("ACK", lineStatus, Integer.toString(acceptedQuantity), "EA"),
                segment("CTT", "1"));

        StringBuilder document = new StringBuilder();
        document.append(segment("ISA", "00", pad("", 10), "00", pad("", 10),
                "ZZ", pad(SENDER, 15), "ZZ", pad(RECEIVER, 15),
                SHORT_DATE.format(createdAt), TIME.format(createdAt), "U", "00401", interchange, "0", "T", ">"));
        document.append(segment("GS", "PR", SENDER, RECEIVER,
                DATE.format(createdAt), TIME.format(createdAt), group, "X", "004010"));
        document.append(segment("ST", "855", TRANSACTION_CONTROL_NUMBER));
        body.forEach(document::append);
        // SE01 counts the segments from ST to SE, both included.
        document.append(segment("SE", Integer.toString(body.size() + 2), TRANSACTION_CONTROL_NUMBER));
        document.append(segment("GE", "1", group));
        document.append(segment("IEA", "1", interchange));
        return document.toString().getBytes(StandardCharsets.UTF_8);
    }

    /** CRC32 (IEEE) of the order number, cut to at most nine digits. */
    private static long controlNumber(String orderNumber) {
        CRC32 crc = new CRC32();
        crc.update(orderNumber.getBytes(StandardCharsets.UTF_8));
        return crc.getValue() % 1_000_000_000L;
    }

    private static String segment(String... elements) {
        return String.join("*", elements) + "~\n";
    }

    /** ISA is fixed width: its text elements are padded with spaces. */
    private static String pad(String value, int width) {
        return value + " ".repeat(width - value.length());
    }

    private static DateTimeFormatter utc(String pattern) {
        return DateTimeFormatter.ofPattern(pattern, Locale.ROOT).withZone(ZoneOffset.UTC);
    }
}
