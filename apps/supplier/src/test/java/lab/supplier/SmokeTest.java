package lab.supplier;

import static org.junit.jupiter.api.Assertions.assertNotNull;

import io.temporal.testing.TestWorkflowEnvironment;
import org.junit.jupiter.api.Test;

/** Proves that the test toolchain works offline, with no Temporal server and no AWS. */
class SmokeTest {

    @Test
    void temporalTestEnvironmentStartsInMemory() {
        try (TestWorkflowEnvironment environment = TestWorkflowEnvironment.newInstance()) {
            assertNotNull(environment.getWorkflowClient());
        }
    }
}
