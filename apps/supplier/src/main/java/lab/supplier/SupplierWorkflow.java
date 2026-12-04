package lab.supplier;

import io.temporal.workflow.SignalMethod;
import io.temporal.workflow.WorkflowInterface;
import io.temporal.workflow.WorkflowMethod;

/**
 * The supplier side of one purchase order. The router, written in Go, starts it by its type name,
 * which is the simple name of this interface.
 *
 * <p>For a Camunda reader: the workflow method is the process definition and one execution of it is
 * a process instance.
 */
@WorkflowInterface
public interface SupplierWorkflow {

    @WorkflowMethod
    void process(Contracts.SupplierStart order);

    /** A signal is like a correlated message: the panel sends the user's answer with it. */
    @SignalMethod(name = Contracts.DECISION_SIGNAL_NAME)
    void decision(Contracts.SupplierDecision decision);
}
