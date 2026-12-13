-- Refuses to run while a RELEASED route is stored: the narrower check fails,
-- and the rows are not silently rewritten.
DROP INDEX IF EXISTS routes_dsp_state_idx;
ALTER TABLE routes DROP CONSTRAINT IF EXISTS routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED', 'CLOSED'));
