ALTER TABLE route_offers DROP COLUMN IF EXISTS position;
ALTER TABLE routes DROP COLUMN IF EXISTS offer_ttl_seconds;
ALTER TABLE routes DROP COLUMN IF EXISTS offer_candidates;
