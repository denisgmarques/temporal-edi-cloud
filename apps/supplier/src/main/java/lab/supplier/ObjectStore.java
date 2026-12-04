package lab.supplier;

/** The only thing the supplier needs from object storage: it writes files and events. */
public interface ObjectStore {

    /** Creates the object, or replaces the one with the same key. */
    void put(String key, byte[] content);
}
