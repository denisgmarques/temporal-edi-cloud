# Developer answers (confirmed)

- Q-01: A. Supplier side gets a third button "accept with changes": user enters a smaller quantity, the 855 is marked as changed; any change or unknown acknowledgment code leads the retailer to `needs review`. Reservation is kept only for the accepted quantity. Update RF-08, RF-09, UI-03.
- Q-02: A. 855 for an unknown order goes to the DLQ. 855 for an ended workflow and 850 with an already used order number are consumed and ignored, with a timeline entry.
- Q-03: B (not the recommendation). When the supplier decision deadline expires: release the reservation and send a rejecting 855; retailer ends `rejected`. Note: with default timers the retailer's `cancelled without response` no longer happens in the normal live flow; it must stay reachable and tested (e.g. configurable timers, or the supplier worker being unavailable); document how to see it.
- Q-04: A. Validation: known SKU, quantity > 0 and within simulated stock. Validation failure or ERP refusal yields an automatic rejecting 855. Technical ERP errors use Temporal retries. Panel has a minimal form (SKU, quantity). ERP is an in-memory fake inside the Java worker. New requirement approved.
- Q-05: A. 5 delivery attempts, 30s apart, then DLQ; recovery by resend; documented in README.
- Q-06: A. Reminder 5 min, 855 deadline 10 min, supplier decision 8 min, panel refresh 3 s; all configurable.
- Q-07: A. `make up` recreates a self-terminated instance; order numbers unique across instances; old files remain in the bucket.
- Q-08: A. Resend rewrites the same content to the same S3 key, for any selected 850 or 855. Broken file is always new, on the 850 path.
- Q-09: A. `make check` covers what `make up` creates (including runtime-created items such as log groups); the IAM removal script verifies its own result.
- Q-10: B. Tag Project=temporal-edi-cloud.
- Q-11: changed by developer: commits may carry the developer's own email (already public on their GitHub profile). No noreply requirement and no email check on commit metadata. File contents still contain no emails, keys, account id or credit data.
- Architecture marker: "missing (accepted by developer)".
