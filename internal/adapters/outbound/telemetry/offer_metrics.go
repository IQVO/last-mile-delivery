package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
)

// The instruments of the route offer cascade (ADR 0025).
const (
	routeOffersName     = "last_mile_delivery.route_offers"
	routesUncoveredName = "last_mile_delivery.routes_uncovered"
	planToAcceptName    = "last_mile_delivery.route.plan_to_accept"
)

// planToAcceptBuckets are in seconds, from one minute to two days: offers live
// 60 s to 24 h each and a cascade chains up to 20 of them.
var planToAcceptBuckets = []float64{60, 300, 900, 1800, 3600, 7200, 14400, 28800, 86400, 172800}

// OfferMetrics implements ports.OfferMetrics against the global MeterProvider.
type OfferMetrics struct {
	offers       metric.Int64Counter
	uncovered    metric.Int64Counter
	planToAccept metric.Float64Histogram
}

var _ ports.OfferMetrics = (*OfferMetrics)(nil)

// NewOfferMetrics registers the instruments. Call it after Setup so they bind
// to the real MeterProvider.
func NewOfferMetrics() (*OfferMetrics, error) {
	meter := otel.Meter(meterName)
	offers, err := meter.Int64Counter(
		routeOffersName,
		metric.WithDescription("Route offers that ended, by outcome (accepted, declined or expired). A rising expired share "+
			"means partners do not answer in time."),
		metric.WithUnit("{offer}"),
	)
	if err != nil {
		return nil, err
	}
	uncovered, err := meter.Int64Counter(
		routesUncoveredName,
		metric.WithDescription("Offered routes nobody took, by reason (EXHAUSTED or WINDOW_CLOSED). Their packages have to be planned again."),
		metric.WithUnit("{route}"),
	)
	if err != nil {
		return nil, err
	}
	planToAccept, err := meter.Float64Histogram(
		planToAcceptName,
		metric.WithDescription("Time from planning a route without a partner to a partner accepting it."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(planToAcceptBuckets...),
	)
	if err != nil {
		return nil, err
	}
	return &OfferMetrics{offers: offers, uncovered: uncovered, planToAccept: planToAccept}, nil
}

// OfferClosed counts one ended offer.
func (m *OfferMetrics) OfferClosed(ctx context.Context, outcome string) {
	m.offers.Add(ctx, 1, metric.WithAttributes(outcomeKey.String(outcome)))
}

// RouteUncovered counts one route nobody took.
func (m *OfferMetrics) RouteUncovered(ctx context.Context, reason string) {
	m.uncovered.Add(ctx, 1, metric.WithAttributes(reasonKey.String(reason)))
}

// PlanToAccept observes one acceptance.
func (m *OfferMetrics) PlanToAccept(ctx context.Context, d time.Duration) {
	m.planToAccept.Record(ctx, d.Seconds())
}
