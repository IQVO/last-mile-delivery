-- The offer cascade of a route (ADR 0025): the planner's ranked candidates and
-- the TTL of each offer, and the order of the offers of a route.
ALTER TABLE routes ADD COLUMN offer_candidates TEXT[];
ALTER TABLE routes ADD COLUMN offer_ttl_seconds INTEGER;
ALTER TABLE route_offers ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
