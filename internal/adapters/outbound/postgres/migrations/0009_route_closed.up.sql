-- Closing a route (ADR 0021): a route may end CLOSED, with an internal
-- NOT_ATTEMPTED attempt (no failure reason, no detail) for every package the
-- driver never attempted. The outcome list also names COLLECTED, the outcome
-- of a PICKUP package (ADR 0017) that the first schema did not list.
ALTER TABLE routes DROP CONSTRAINT routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED', 'CLOSED'));
ALTER TABLE route_attempts DROP CONSTRAINT route_attempts_outcome_check;
ALTER TABLE route_attempts
    ADD CONSTRAINT route_attempts_outcome_check CHECK (outcome IN ('DELIVERED', 'FAILED', 'COLLECTED', 'NOT_ATTEMPTED'));
