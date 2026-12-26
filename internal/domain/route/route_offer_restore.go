package route

import (
	"errors"
	"fmt"
	"slices"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// checkSnapshotOffers: the candidate list and its TTL come together, offers are
// well formed, at most one is OPEN and only on an UNASSIGNED route (ADR 0025).
func checkSnapshotOffers(s Snapshot) error {
	if len(s.Candidates) == 0 {
		if s.OfferTTL != 0 || len(s.Offers) != 0 {
			return errors.New("offers and a TTL need a candidate list")
		}
		return nil
	}
	if err := CheckCascade(s.Candidates, s.OfferTTL); err != nil {
		return err
	}
	if i := slices.IndexFunc(s.Candidates, func(id partner.ID) bool { return !shared.ValidID(string(id)) }); i >= 0 {
		return fmt.Errorf("candidate %q is not a valid id", s.Candidates[i])
	}
	open := 0
	for _, o := range s.Offers {
		if err := checkSnapshotOffer(o); err != nil {
			return err
		}
		if o.State == OfferOpen {
			open++
		}
	}
	if open > 1 || (open == 1 && s.State != StateUnassigned) {
		return errors.New("at most one offer is OPEN, and only on an UNASSIGNED route")
	}
	return nil
}

func checkSnapshotOffer(o Offer) error {
	if !shared.ValidID(string(o.ID)) || !shared.ValidID(string(o.DSPID)) || o.Rank < 1 || !o.State.Valid() {
		return fmt.Errorf("offer %q needs valid ids, a rank of at least 1 and a state", o.ID)
	}
	if o.OfferedAt.IsZero() || !o.ExpiresAt.After(o.OfferedAt) {
		return fmt.Errorf("offer %q must expire after it was made", o.ID)
	}
	return nil
}

func normaliseOffers(in []Offer) []Offer {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	for i := range out {
		out[i].OfferedAt, out[i].ExpiresAt = shared.UTC(out[i].OfferedAt), shared.UTC(out[i].ExpiresAt)
	}
	return out
}
