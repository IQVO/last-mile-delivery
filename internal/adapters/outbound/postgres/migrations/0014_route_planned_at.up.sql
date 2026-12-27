-- When an UNASSIGNED route was planned (ADR 0025): the start of the
-- plan-to-accept histogram. Null on older rows and on routes planned with a partner.
ALTER TABLE routes ADD COLUMN planned_at TIMESTAMPTZ;
