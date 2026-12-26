package http

import (
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
)

// handleOfferRoute starts the offer cascade of an UNASSIGNED route (ADR 0025).
func (s *Server) handleOfferRoute(w http.ResponseWriter, r *http.Request) {
	var req offerRouteRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	ranked := make([]partner.ID, 0, len(req.RankedDSPIDs))
	for _, id := range req.RankedDSPIDs {
		ranked = append(ranked, partner.ID(id))
	}
	v, err := s.OfferRoute.Execute(r.Context(), usecases.OfferRouteCommand{
		RouteID: route.ID(chi.URLParam(r, "routeId")), Ranked: ranked, TTL: offerTTL(req.OfferTTLSeconds),
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toRouteBody(v))
}

// offerTTL converts the requested seconds; a value that would overflow a
// Duration becomes one the domain refuses.
func offerTTL(seconds *int) time.Duration {
	switch {
	case seconds == nil:
		return route.DefaultOfferTTL
	case *seconds < 0 || *seconds > math.MaxInt32:
		return 0
	}
	return time.Duration(*seconds) * time.Second
}

func (s *Server) handleAcceptOffer(w http.ResponseWriter, r *http.Request) {
	v, err := s.AcceptOffer.Execute(r.Context(), route.ID(chi.URLParam(r, "routeId")), route.OfferID(chi.URLParam(r, "offerId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRouteBody(v))
}

func (s *Server) handleDeclineOffer(w http.ResponseWriter, r *http.Request) {
	v, err := s.DeclineOffer.Execute(r.Context(), route.ID(chi.URLParam(r, "routeId")), route.OfferID(chi.URLParam(r, "offerId")))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toRouteBody(v))
}
