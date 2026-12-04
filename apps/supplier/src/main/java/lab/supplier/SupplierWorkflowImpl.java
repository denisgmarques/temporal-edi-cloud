package lab.supplier;

import io.temporal.activity.ActivityOptions;
import io.temporal.activity.LocalActivityOptions;
import io.temporal.workflow.Workflow;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayDeque;
import java.util.Queue;

/**
 * Validates the order, reserves stock and waits for a decision. Every execution writes exactly one
 * 855.
 *
 * <p>Temporal persists no process variables: after a restart it replays the recorded history through
 * this code, so the code must be deterministic (Workflow time instead of the system clock) and all
 * side effects live in activities.
 */
public class SupplierWorkflowImpl implements SupplierWorkflow {

    // An activity is like a service task. A technical error (an exception) is retried by Temporal
    // with a growing pause until it succeeds; no incident is raised.
    private final SupplierActivities activities = Workflow.newActivityStub(
            SupplierActivities.class,
            ActivityOptions.newBuilder().setStartToCloseTimeout(Duration.ofSeconds(30)).build());

    // A local activity runs inside the workflow worker and its result is stored in the history: a
    // later change of the settings does not break the replay.
    private final SupplierActivities localActivities = Workflow.newLocalActivityStub(
            SupplierActivities.class,
            LocalActivityOptions.newBuilder().setStartToCloseTimeout(Duration.ofSeconds(5)).build());

    private final Queue<Contracts.SupplierDecision> decisions = new ArrayDeque<>();

    private Contracts.SupplierStart order;
    private int ignoredDecisions;

    @Override
    public void decision(Contracts.SupplierDecision decision) {
        // Signals are buffered here until the workflow is ready for them.
        decisions.add(decision);
    }

    @Override
    public void process(Contracts.SupplierStart start) {
        order = start;
        Duration deadline = Duration.ofSeconds(localActivities.decisionDeadlineSeconds());

        String problem = activities.validate(order.orderNumber(), order.sku(), order.quantity());
        if (problem != null) {
            rejectAutomatically(problem);
            return;
        }
        record(Contracts.EVENT_VALIDATED, "Order validated", order.quantity());

        // A refusal is a business answer, like a BPMN error, and not a technical failure.
        if (!activities.reserve(order.orderNumber(), order.sku(), order.quantity())) {
            rejectAutomatically("the ERP refused the reservation");
            return;
        }
        record(Contracts.EVENT_RESERVED, "Stock reserved", order.quantity());
        record(Contracts.EVENT_AWAITING_DECISION, "Reservation held, waiting for a decision", order.quantity());

        Contracts.SupplierDecision decision = awaitDecision(deadline);
        if (decision == null) {
            record(Contracts.EVENT_DECISION_EXPIRED, "No decision before the deadline: rejecting", null);
            reject();
            return;
        }
        switch (decision.decision()) {
            case ACCEPT -> {
                record(Contracts.EVENT_DECISION_RECEIVED, "Decision: accept", order.quantity());
                write855(Contracts.Decision.ACCEPT, order.quantity());
            }
            case ACCEPT_WITH_CHANGES -> {
                int accepted = decision.quantity();
                record(Contracts.EVENT_DECISION_RECEIVED, "Decision: accept with changes", accepted);
                activities.reduceReservation(order.orderNumber(), accepted);
                write855(Contracts.Decision.ACCEPT_WITH_CHANGES, accepted);
            }
            case REJECT -> {
                record(Contracts.EVENT_DECISION_RECEIVED, "Decision: reject", 0);
                reject();
            }
        }
    }

    /**
     * Waits for the first valid decision, like a receive task with an interrupting timer boundary
     * event. An invalid decision is ignored and does not restart the timer.
     *
     * @return null when the deadline expired
     */
    private Contracts.SupplierDecision awaitDecision(Duration deadline) {
        long expiresAt = Workflow.currentTimeMillis() + deadline.toMillis();
        while (true) {
            Duration remaining = Duration.ofMillis(Math.max(0, expiresAt - Workflow.currentTimeMillis()));
            if (!Workflow.await(remaining, () -> !decisions.isEmpty())) {
                return null;
            }
            Contracts.SupplierDecision decision = decisions.remove();
            if (isValid(decision)) {
                return decision;
            }
            ignoredDecisions++;
            record(Contracts.EVENT_DECISION_IGNORED, ignoredDecisions,
                    "Invalid decision ignored: " + decision.decision() + ", quantity " + decision.quantity(),
                    order.sourceKey(), decision.quantity());
        }
    }

    private boolean isValid(Contracts.SupplierDecision decision) {
        if (decision == null || decision.decision() == null) {
            return false;
        }
        if (decision.decision() != Contracts.Decision.ACCEPT_WITH_CHANGES) {
            return true;
        }
        // Accepting nothing is a rejection and accepting everything is no change.
        Integer quantity = decision.quantity();
        return quantity != null && quantity > 0 && quantity < order.quantity();
    }

    private void rejectAutomatically(String reason) {
        record(Contracts.EVENT_AUTO_REJECTED, "Rejected automatically: " + reason, order.quantity());
        write855(Contracts.Decision.REJECT, 0);
    }

    /** Releases the reservation before the retailer can learn about the rejection. */
    private void reject() {
        activities.releaseReservation(order.orderNumber());
        write855(Contracts.Decision.REJECT, 0);
    }

    private void write855(Contracts.Decision answer, int acceptedQuantity) {
        String key = activities.write855(order, answer, acceptedQuantity, now());
        record(Contracts.EVENT_FILE_WRITTEN, 0, "855 written", key, acceptedQuantity);
    }

    private void record(String type, String message, Integer quantity) {
        record(type, 0, message, order.sourceKey(), quantity);
    }

    private void record(String type, int n, String message, String key, Integer quantity) {
        activities.recordEvent(new Contracts.Event(
                Contracts.Event.workflowId(order.orderNumber(), type, n),
                now(),
                Contracts.SOURCE_SUPPLIER,
                type,
                message,
                order.orderNumber(),
                key,
                quantity));
    }

    private static Instant now() {
        return Instant.ofEpochMilli(Workflow.currentTimeMillis());
    }
}
