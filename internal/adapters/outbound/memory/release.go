package memory

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// The row-lock and listing methods of the route release (ADR 0022).

// ListOfPartner returns at most limit ids of the partner's routes in state,
// ascending.
func (r *RouteRepository) ListOfPartner(ctx context.Context, dsp partner.ID, state route.State, limit int) ([]route.ID, error) {
	defer r.s.enter(ctx)()
	return r.ids(func(s route.Snapshot) bool { return s.DSPID == dsp && s.State == state }, "", limit), nil
}

// ListPlannedOfInactivePartners returns at most limit ids of PLANNED routes of
// INACTIVE partners after the cursor, ascending.
func (r *RouteRepository) ListPlannedOfInactivePartners(ctx context.Context, after route.ID, limit int) ([]route.ID, error) {
	defer r.s.enter(ctx)()
	return r.ids(func(s route.Snapshot) bool {
		p, ok := r.s.st.partners[s.DSPID]
		return s.State == route.StatePlanned && ok && p.State == partner.StateInactive
	}, after, limit), nil
}

// ListDueOffers returns at most limit ids of the UNASSIGNED routes the offer
// sweep has work for, after the cursor, ascending.
func (r *RouteRepository) ListDueOffers(ctx context.Context, now time.Time, after route.ID, limit int) ([]route.ID, error) {
	defer r.s.enter(ctx)()
	return r.ids(func(s route.Snapshot) bool {
		if s.State != route.StateUnassigned {
			return false
		}
		if w, ok := r.s.st.waves[s.WaveID]; ok && !w.WindowEnd.After(now) {
			return true
		}
		return slices.ContainsFunc(s.Offers, func(o route.Offer) bool {
			p, ok := r.s.st.partners[o.DSPID]
			return o.State == route.OfferOpen && (!o.ExpiresAt.After(now) || (ok && p.State == partner.StateInactive))
		})
	}, after, limit), nil
}

func (r *RouteRepository) ids(keep func(route.Snapshot) bool, after route.ID, limit int) []route.ID {
	out := []route.ID{}
	for id, s := range r.s.st.routes {
		if id > after && keep(s) {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// TryLock always gets the lock: the store serialises every unit of work, so
// no other writer can hold the route.
func (r *RouteRepository) TryLock(ctx context.Context, id route.ID) (bool, error) {
	defer r.s.enter(ctx)()
	if _, ok := r.s.st.routes[id]; !ok {
		return false, ports.ErrNotFound
	}
	return true, nil
}

// TryLock always gets the wave: the store serialises every unit of work, so no
// other writer can hold it.
func (r *WaveRepository) TryLock(ctx context.Context, id wave.ID) (bool, error) {
	defer r.s.enter(ctx)()
	if _, ok := r.s.st.waves[id]; !ok {
		return false, ports.ErrNotFound
	}
	return true, nil
}

// Lock is a no-op beyond the existence check: the store serialises every unit
// of work.
func (r *WaveRepository) Lock(ctx context.Context, id wave.ID) error {
	defer r.s.enter(ctx)()
	if _, ok := r.s.st.waves[id]; !ok {
		return ports.ErrNotFound
	}
	return nil
}

// LockOpen is a no-op: the store serialises every unit of work.
func (r *WaveRepository) LockOpen(context.Context, string, time.Time) error { return nil }
