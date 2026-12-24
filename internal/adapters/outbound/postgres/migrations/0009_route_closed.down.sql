-- Refuses to run while a CLOSED route or a NOT_ATTEMPTED attempt is stored:
-- the narrower checks fail, and the rows are not silently rewritten.
ALTER TABLE route_attempts DROP CONSTRAINT IF EXISTS route_attempts_outcome_check;
ALTER TABLE route_attempts
    ADD CONSTRAINT route_attempts_outcome_check CHECK (outcome IN ('DELIVERED', 'FAILED', 'COLLECTED'));
ALTER TABLE routes DROP CONSTRAINT IF EXISTS routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED'));
