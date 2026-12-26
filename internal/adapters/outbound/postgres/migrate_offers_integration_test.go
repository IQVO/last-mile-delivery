//go:build integration

package postgres_test

import (
	"context"
	"testing"
)

// TestMigrationsAllowAnUnassignedRoute proves migration 0011 (ADR 0025): a route
// has no dsp_id exactly when UNASSIGNED or UNCOVERED, a route has one OPEN offer,
// down refuses while such a route is stored and otherwise restores dsp_id.
func TestMigrationsAllowAnUnassignedRoute(t *testing.T) {
	r := newReleasedMigration(t)
	must(t, r.m.Migrate(11))
	insertNoPartner := func(id, state string) error {
		_, err := r.pool.Exec(context.Background(), `INSERT INTO routes (route_id, wave_id, station_node_id, state, version) VALUES ($1, 'wave-u', 'node-ds-01', $2, 1)`, id, state)
		return err
	}
	must(t, insertNoPartner("route-u", "UNASSIGNED"))
	if err := insertNoPartner("route-p", "PLANNED"); err == nil {
		t.Fatal("a PLANNED route needs a dsp_id")
	}
	if err := r.insert("route-d", "UNASSIGNED"); err == nil {
		t.Fatal("an UNASSIGNED route has no dsp_id")
	}
	offer := func(id string) error {
		_, err := r.pool.Exec(context.Background(), `INSERT INTO route_offers (offer_id, route_id, dsp_id, rank, state, offered_at, expires_at)
			VALUES ($1, 'route-u', 'dsp-1', 1, 'OPEN', now(), now())`, id)
		return err
	}
	must(t, offer("offer-1"))
	if err := offer("offer-2"); err == nil {
		t.Fatal("a second OPEN offer of a route must be refused")
	}
	if err := r.m.Steps(-1); err == nil {
		t.Fatal("0011 down must refuse while an UNASSIGNED route is stored")
	}
	if got := r.stateOf("route-u"); got != "UNASSIGNED" {
		t.Fatalf("the refused down changed the row: %s", got)
	}
	must(t, r.m.Force(11)) // the refused down left the version dirty
	r.exec(`DELETE FROM route_offers`)
	r.exec(`DELETE FROM routes WHERE route_id = 'route-u'`)
	must(t, r.m.Steps(-1))
	if err := insertNoPartner("route-n", "PLANNED"); err == nil {
		t.Fatal("0011 down must restore dsp_id NOT NULL")
	}
	must(t, r.m.Up())
}
