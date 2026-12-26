//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	adapter "github.com/claudioed/last-mile-delivery/internal/adapters/outbound/postgres"
	"github.com/claudioed/last-mile-delivery/internal/testing/pgtest"
)

// releasedMigration drives migration 0010 on a fresh database.
type releasedMigration struct {
	t    *testing.T
	pool pgtest.Pool
	m    *migrate.Migrate
}

func newReleasedMigration(t *testing.T) *releasedMigration {
	t.Helper()
	url := pgtest.URL(t)
	pool, err := adapter.NewPool(context.Background(), url)
	must(t, err)
	t.Cleanup(pool.Close)
	src, err := iofs.New(adapter.MigrationsFS(), "migrations")
	must(t, err)
	m, err := migrate.NewWithSourceInstance("iofs", src, url)
	must(t, err)
	t.Cleanup(func() { _, _ = m.Close() })
	return &releasedMigration{t: t, pool: pool, m: m}
}

func (r *releasedMigration) insert(id, state string) error {
	_, err := r.pool.Exec(context.Background(), `INSERT INTO routes (route_id, wave_id, dsp_id, station_node_id, state, version) VALUES ($1, 'wave-r', 'dsp-r', 'node-ds-01', $2, 1)`, id, state)
	return err
}

func (r *releasedMigration) exec(sql string) {
	r.t.Helper()
	_, err := r.pool.Exec(context.Background(), sql)
	must(r.t, err)
}

func (r *releasedMigration) stateOf(id string) string {
	r.t.Helper()
	var s string
	must(r.t, r.pool.QueryRow(context.Background(), `SELECT state FROM routes WHERE route_id = $1`, id).Scan(&s))
	return s
}

func (r *releasedMigration) indexExists() bool {
	r.t.Helper()
	var ok bool
	must(r.t, r.pool.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'routes_dsp_state_idx')`).Scan(&ok))
	return ok
}

// TestMigrationsAllowAReleasedRoute proves migration 0010 (route state
// RELEASED, index routes_dsp_state_idx, ADR 0022): up admits RELEASED and
// creates the index; down refuses to run while a RELEASED route is stored
// (23514, the row is kept); without one it drops the index and restores the
// narrower check; up again keeps the existing PLANNED and CLOSED rows.
func TestMigrationsAllowAReleasedRoute(t *testing.T) {
	r := newReleasedMigration(t)
	must(t, r.m.Migrate(10))
	if !r.indexExists() {
		t.Fatal("0010 up must create routes_dsp_state_idx")
	}
	must(t, r.insert("route-r", "RELEASED"))
	err := r.m.Steps(-1)
	if err == nil || !strings.Contains(err.Error(), `check constraint "routes_state_check"`) {
		t.Fatalf("0010 down with a RELEASED route stored: err=%v, want the routes_state_check violation (23514)", err)
	}
	if got := r.stateOf("route-r"); got != "RELEASED" {
		t.Fatalf("the refused down changed the RELEASED row: %s", got)
	}
	must(t, r.m.Force(10)) // the refused down left the version dirty
	r.exec(`DELETE FROM routes WHERE route_id = 'route-r'`)
	must(t, r.m.Steps(-1))
	if r.indexExists() {
		t.Fatal("0010 down must drop routes_dsp_state_idx")
	}
	if err := r.insert("route-s", "RELEASED"); err == nil {
		t.Fatal("0010 down must restore the state check without RELEASED")
	}
	must(t, r.insert("route-p", "PLANNED"))
	must(t, r.insert("route-c", "CLOSED"))
	must(t, r.m.Up())
	if r.stateOf("route-p") != "PLANNED" || r.stateOf("route-c") != "CLOSED" || !r.indexExists() {
		t.Fatal("0010 up again must keep the PLANNED and CLOSED rows and recreate the index")
	}
	must(t, r.insert("route-r2", "RELEASED"))
}
