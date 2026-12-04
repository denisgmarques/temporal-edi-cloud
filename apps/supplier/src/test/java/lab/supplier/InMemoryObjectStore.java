package lab.supplier;

import java.util.ArrayList;
import java.util.List;

/** An object store for tests that remembers every write, in order. */
final class InMemoryObjectStore implements ObjectStore {

    record Write(String key, byte[] content) {
    }

    private final List<Write> writes = new ArrayList<>();
    private int failures;

    @Override
    public synchronized void put(String key, byte[] content) {
        if (failures > 0 && key.startsWith("to-retailer/")) {
            failures--;
            throw new IllegalStateException("temporary storage failure");
        }
        writes.add(new Write(key, content.clone()));
    }

    /** Makes the next writes of an 855 fail. */
    synchronized void failNextAcknowledgments(int count) {
        failures = count;
    }

    synchronized List<Write> writes(String prefix) {
        return writes.stream().filter(write -> write.key().startsWith(prefix)).toList();
    }
}
