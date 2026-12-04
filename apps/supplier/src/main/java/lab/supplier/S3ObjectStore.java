package lab.supplier;

import software.amazon.awssdk.core.sync.RequestBody;
import software.amazon.awssdk.services.s3.S3Client;

/** The object store of one S3 bucket. */
public final class S3ObjectStore implements ObjectStore {

    private final S3Client client;
    private final String bucket;

    /**
     * @param client built from the default configuration: the region comes from AWS_REGION and the
     *     credentials from the default chain, which on the lab instance is the IAM role
     */
    public S3ObjectStore(S3Client client, String bucket) {
        this.client = client;
        this.bucket = bucket;
    }

    @Override
    public void put(String key, byte[] content) {
        client.putObject(request -> request.bucket(bucket).key(key), RequestBody.fromBytes(content));
    }
}
