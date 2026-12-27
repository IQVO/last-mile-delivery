-- Delivery holds (ADR 0026): no wave dated before not_before may take a package
-- of the assignment. A row expires with its date; nothing deletes it.
CREATE TABLE delivery_holds (
    assignment_id    TEXT PRIMARY KEY,
    change_id        TEXT NOT NULL,
    not_before       TEXT NOT NULL CHECK (not_before ~ '^\d{4}-\d{2}-\d{2}$'),
    tracking_numbers TEXT[] NOT NULL DEFAULT '{}'
);
CREATE INDEX delivery_holds_tracking_numbers ON delivery_holds USING GIN (tracking_numbers);
CREATE INDEX package_histories_assignment ON package_histories (assignment_id);
CREATE INDEX rm_package_stops_assignment ON rm_package_stops (assignment_id);
