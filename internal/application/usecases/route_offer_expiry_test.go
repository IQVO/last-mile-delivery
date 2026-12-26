package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
)

// sweepRoutes is a RouteRepository whose due list and locks the test controls.
type sweepRoutes struct {
	ports.RouteRepository
	due    []route.ID
	after  []route.ID
	err    error
	locked bool
}

func (s *sweepRoutes) ListDueOffers(_ context.Context, _ time.Time, after route.ID, _ int) ([]route.ID, error) {
	s.after = append(s.after, after)
	return s.due, s.err
}

func (s *sweepRoutes) TryLock(context.Context, route.ID) (bool, error) {
	if s.locked {
		return false, nil
	}
	return false, errors.New("boom")
}

func TestExpireRouteOffersKeepsACursorAndJoinsErrors(t *testing.T) {
	e := newEnv(t)
	routes := &sweepRoutes{RouteRepository: e.deps.Routes, due: []route.ID{"route-1", "route-2"}}
	d := e.deps
	d.Routes = routes
	sweep := usecases.NewExpireRouteOffers(d)
	if n, err := sweep.Execute(context.Background(), 2); n != 0 || err == nil {
		t.Fatalf("a failing route: %d, %v", n, err)
	}
	routes.locked, routes.due = true, []route.ID{"route-3"}
	for range 2 {
		if n, err := sweep.Execute(context.Background(), 2); n != 0 || err != nil {
			t.Fatalf("a held route: %d, %v", n, err)
		}
	}
	if len(routes.after) != 3 || routes.after[0] != "" || routes.after[1] != "route-2" || routes.after[2] != "" {
		t.Fatalf("cursors = %v, want the start, route-2, the start", routes.after)
	}
	routes.err = errors.New("down")
	if _, err := sweep.Execute(context.Background(), 2); !errors.Is(err, routes.err) {
		t.Fatalf("list error = %v", err)
	}
}
