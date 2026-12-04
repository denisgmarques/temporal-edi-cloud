package lab.supplier;

/** S3 object keys used by the supplier. The Go counterpart is internal/contract/keys.go. */
public final class Keys {

    private Keys() {
    }

    /** The deterministic key of the 855 of an order. */
    public static String acknowledgmentKey(String instanceId, String orderNumber) {
        return "to-retailer/" + instanceId + "/" + orderNumber + "-855.x12";
    }

    /** The prefix of the timeline events of one instance. */
    public static String eventPrefix(String instanceId) {
        return "events/" + instanceId + "/";
    }

    /** The key of one timeline event. */
    public static String eventKey(String instanceId, String eventId) {
        return eventPrefix(instanceId) + eventId + ".json";
    }
}
