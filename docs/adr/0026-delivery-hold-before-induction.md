---
title: "26. A delivery hold before induction"
---

# 26. A delivery hold before induction

## Status

Accepted (2026-12-26). Extends ADR 0003 (one consumed type) and ADR 0004 (two published types). The producer of the
consumed type is proposed in customer-ordering ADR 0023 and does not send it yet.

## Context

After checkout a shopper may ask for a later delivery day. A wave takes a package in the transaction that records its
arrival at the station and has no way to give it back, and placement uses the earliest open wave, knowing no promise
date. So only a package that has not arrived can be held.

## Decision

1. **Consume** `com.retailnetwork.commerce.customer-ordering.customerorder.DeliveryChangeRequested` from
   `retailnetwork.customer-ordering.events` under `CUSTOMER_ORDERING_CONSUMER_GROUP` (mandatory; the consumer waits
   for the topic, ADR 0023).
2. **Answer** with `deliveryhold.DeliveryHoldAccepted` or `deliveryhold.DeliveryHoldRefused` (subject and key =
   assignmentId; reasons `ALREADY_AT_STATION`, `DATE_PASSED`).
3. **Arrived** means a package history exists for the assignment, for one of the request's `trackingNumbers`, or for a
   label of the assignment. An arrival records its `assignmentId` only when the label reached this service first, so
   the assignment alone is not enough.
4. **Date passed** means `notBeforeDate` is before today in the time zone of the station that serves the first labelled
   package; when that is not known, before today at UTC-12.
5. **Hold** one row per assignment in `delivery_holds`, with the request's tracking numbers. A later accepted request
   replaces it; the same `changeId` again publishes nothing.
6. **Placement** (arrival, sweep, re-induction) skips every wave with `serviceDate` before `notBeforeDate`. A package
   matches by tracking number or by its label's assignment.
7. **Silence.** Until the station's date reaches `notBeforeDate`, a held package that no wave takes raises no
   `PackageInductionDeferred`. The scheduling sweep leaves out packages held past the last open wave date, so they do
   not use up its limit.
8. **Ordering.** Arrivals take a shared transaction advisory lock and a hold request the exclusive one, so a request
   never misses an arrival that is committing. One lock, not one per assignment, because an arrival does not always
   know its assignment.
9. A hold expires with its date. No release command.
10. **Late label.** A package that arrives before its `LabelIssued` is placed by tracking number only, so a hold that
    names just the assignment does not match it yet. When the label is consumed, a held package inducted into an OPEN
    wave dated before `notBeforeDate` is withdrawn from it and placed again (or waits `AT_STATION`, silently). This is
    the only un-induct. It raises `DeliveryWaveCapacityChanged` when the stop becomes empty. `ApplyLabelIssued` takes the
    exclusive lock of point 8, so an arrival in flight can not slip past the label.

## Consequences

- A package that arrives first is refused.
- If the request names no tracking number and the package's label is consumed only after induction into that wave has
  closed (or never), the package stays in the wave although the answer was accepted.
- Every `LabelIssued` waits for in-flight arrivals, and arrivals wait while it is applied.
- A package that arrives on or after its hold date behaves as before, deferral included.
- Hold requests wait for in-flight arrival transactions, and arrivals wait while one request is answered.
