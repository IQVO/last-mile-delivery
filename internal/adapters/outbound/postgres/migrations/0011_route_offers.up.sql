-- Route offers (ADR 0025): a route may be planned without a partner
-- (UNASSIGNED, later UNCOVERED), so dsp_id is null exactly in those states, and
-- route_offers holds the offers of the cascade, at most one OPEN per route.
ALTER TABLE routes ALTER COLUMN dsp_id DROP NOT NULL;
ALTER TABLE routes DROP CONSTRAINT routes_state_check;
ALTER TABLE routes
    ADD CONSTRAINT routes_state_check CHECK (state IN ('PLANNED', 'OUT_FOR_DELIVERY', 'COMPLETED', 'CLOSED', 'RELEASED', 'UNASSIGNED', 'UNCOVERED'));
ALTER TABLE routes
    ADD CONSTRAINT routes_dsp_id_check CHECK ((dsp_id IS NULL) = (state IN ('UNASSIGNED', 'UNCOVERED')));

CREATE TABLE route_offers (
    offer_id   TEXT        PRIMARY KEY,
    route_id   TEXT        NOT NULL REFERENCES routes (route_id),
    dsp_id     TEXT        NOT NULL,
    rank       INTEGER     NOT NULL,
    state      TEXT        NOT NULL,
    offered_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT route_offers_rank_check CHECK (rank >= 1),
    CONSTRAINT route_offers_state_check CHECK (state IN ('OPEN', 'ACCEPTED', 'DECLINED', 'EXPIRED'))
);
CREATE INDEX idx_route_offers_route ON route_offers (route_id);
CREATE UNIQUE INDEX idx_route_offers_one_open ON route_offers (route_id) WHERE state = 'OPEN';
