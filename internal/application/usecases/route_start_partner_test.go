package usecases_test

import (
	"context"
	"testing"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
)

// A PLANNED route can still belong to an INACTIVE partner for a moment: a
// PlanRoute that committed while the deactivation ran is invisible to the
// deactivation's listing and waits for the heal pass (ADR 0022). Until then
// StartRoute refuses it: a deactivated partner starts no route.
func TestStartRouteRefusesARouteOfAnInactivePartner(t *testing.T) {
	e := dispatchedRoute(t, true)
	ctx := context.Background()
	p, err := e.deps.Partners.Get(ctx, "dsp-1")
	noErr(t, err)
	noErr(t, p.Deactivate())
	noErr(t, e.deps.Partners.Save(ctx, p)) // the partner only: no release ran
	e.wantUnchanged(t, func() {
		_, err := usecases.NewStartRoute(e.deps).Execute(ctx, "route-1")
		wantIs(t, err, route.ErrPartnerInactive)
	})
	if r := e.loadRoute(t, "route-1"); r.State() != route.StatePlanned {
		t.Fatalf("route-1 = %s, want PLANNED (the heal pass releases it)", r.State())
	}
}
