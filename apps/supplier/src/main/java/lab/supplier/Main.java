package lab.supplier;

import io.temporal.client.WorkflowClient;
import io.temporal.serviceclient.WorkflowServiceStubs;
import io.temporal.serviceclient.WorkflowServiceStubsOptions;
import io.temporal.worker.Worker;
import io.temporal.worker.WorkerFactory;
import software.amazon.awssdk.services.s3.S3Client;

/** Entry point of the supplier worker. */
public final class Main {

    private Main() {
    }

    public static void main(String[] args) {
        Settings settings = Settings.fromEnv(System.getenv());

        WorkflowServiceStubs service = WorkflowServiceStubs.newServiceStubs(
                WorkflowServiceStubsOptions.newBuilder().setTarget(settings.temporalAddress()).build());
        WorkerFactory factory = WorkerFactory.newInstance(WorkflowClient.newInstance(service));

        // A worker polls a task queue, much like a Camunda external task worker. There is no
        // deployment step: the process definition is this program.
        register(
                factory.newWorker(Contracts.SUPPLIER_TASK_QUEUE),
                new SupplierActivitiesImpl(
                        new SimulatedErp(),
                        new S3ObjectStore(S3Client.create(), settings.bucket()),
                        settings));

        try {
            factory.start();
        } catch (RuntimeException e) {
            // Exit so that the container is restarted, for example while Temporal is still booting.
            e.printStackTrace();
            System.exit(1);
        }
    }

    static void register(Worker worker, SupplierActivities activities) {
        worker.registerWorkflowImplementationTypes(SupplierWorkflowImpl.class);
        worker.registerActivitiesImplementations(activities);
    }
}
