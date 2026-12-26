-- Refuses to run while an UNASSIGNED or UNCOVERED route is stored: the narrower
-- check fails, and the rows are not silently rewritten.
DROP TABLE IF EXISTS route_offers;
ALTER TABLE routes DROP CONSTRAINT IF EXISTS routes_dsp_id_check;
ALTER TABLE routes DROP CONSTRAINT IF EXISTS routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED', 'CLOSED', 'RELEASED'));
ALTER TABLE routes ALTER COLUMN dsp_id SET NOT NULL;
