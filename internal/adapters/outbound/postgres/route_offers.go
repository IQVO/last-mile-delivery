package postgres

import (
	"context"
	"fmt"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
)

func loadOffers(ctx context.Context, q querier, routeID string) ([]route.Offer, error) {
	rows, err := q.Query(ctx, `SELECT offer_id, dsp_id, rank, state, offered_at, expires_at FROM route_offers WHERE route_id = $1 ORDER BY position`, routeID)
	if err != nil {
		return nil, fmt.Errorf("load offers: %w", err)
	}
	defer rows.Close()
	var out []route.Offer
	for rows.Next() {
		var o route.Offer
		var id, dsp, state string
		if err := rows.Scan(&id, &dsp, &o.Rank, &state, &o.OfferedAt, &o.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan offer: %w", err)
		}
		o.ID, o.DSPID, o.State = route.OfferID(id), partner.ID(dsp), route.OfferState(state)
		out = append(out, o)
	}
	return out, rows.Err()
}

// saveOffers inserts the new offers and updates the state of the stored ones, in
// order: a declined offer is closed before the next OPEN one is inserted, as the
// one-OPEN-per-route index requires.
func saveOffers(ctx context.Context, q querier, s route.Snapshot) error {
	for i, o := range s.Offers {
		if _, err := q.Exec(ctx, `INSERT INTO route_offers (offer_id, route_id, dsp_id, rank, state, offered_at, expires_at, position)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (offer_id) DO UPDATE SET state = EXCLUDED.state`,
			string(o.ID), string(s.ID), string(o.DSPID), o.Rank, string(o.State), o.OfferedAt, o.ExpiresAt, i); err != nil {
			return fmt.Errorf("save offer: %w", err)
		}
	}
	return nil
}
