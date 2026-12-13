-- Releasing a route (ADR 0022): a PLANNED route of a deactivated partner may
-- end RELEASED before the van leaves. It keeps its stops for the record but
-- holds no package any more.
ALTER TABLE routes DROP CONSTRAINT routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED', 'CLOSED', 'RELEASED'));
CREATE INDEX IF NOT EXISTS routes_dsp_state_idx ON routes (dsp_id, state, route_id);
