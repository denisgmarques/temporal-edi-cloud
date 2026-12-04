package lab.supplier;

import java.time.Duration;
import java.util.Map;

/**
 * The configuration of the supplier worker, read from environment variables.
 *
 * @param temporalAddress host and port of the Temporal server
 * @param decisionDeadline how long a reservation waits for a decision
 */
public record Settings(String bucket, String instanceId, String temporalAddress, Duration decisionDeadline) {

    private static final String DEFAULT_TEMPORAL_ADDRESS = "localhost:7233";
    private static final long DEFAULT_DECISION_DEADLINE_SECONDS = 480;

    public static Settings fromEnv(Map<String, String> env) {
        return new Settings(
                required(env, "LAB_BUCKET"),
                required(env, "LAB_INSTANCE_ID"),
                optional(env, "TEMPORAL_ADDRESS", DEFAULT_TEMPORAL_ADDRESS),
                seconds(env, "SUPPLIER_DECISION_DEADLINE_SECONDS", DEFAULT_DECISION_DEADLINE_SECONDS));
    }

    private static String optional(Map<String, String> env, String name, String fallback) {
        String value = env.get(name);
        return value == null || value.isEmpty() ? fallback : value;
    }

    private static String required(Map<String, String> env, String name) {
        String value = optional(env, name, null);
        if (value == null) {
            throw new IllegalArgumentException(name + " is not set");
        }
        return value;
    }

    private static Duration seconds(Map<String, String> env, String name, long fallback) {
        String text = optional(env, name, Long.toString(fallback));
        long value;
        try {
            value = Integer.parseInt(text);
        } catch (NumberFormatException e) {
            value = 0;
        }
        if (value <= 0) {
            throw new IllegalArgumentException(name + " must be a positive number of seconds, got \"" + text + "\"");
        }
        return Duration.ofSeconds(value);
    }
}
