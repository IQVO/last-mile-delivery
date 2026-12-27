// Package ports declares the application's OUT ports: interfaces only (enforced
// by internal/architecture). Their non-interface vocabulary is the two sentinels
// of errors.go, the filters of internal/application/repository and the read DTOs
// of internal/application/views.
//
// Optimistic concurrency: every aggregate Save expects the stored version to be
// aggregate.Version()-1; a create (Version() 1) expects that the id is not
// stored. Any mismatch, including an update of a row that no longer exists, is
// ErrConcurrentUpdate. Inside a UnitOfWork every repository joins the
// transaction carried by the ctx the unit handed to its function.
package ports

import (
	"context"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/outbox"
	"github.com/claudioed/last-mile-delivery/internal/application/repository"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/deliverypoint"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// WaveRepository persists DeliveryWave aggregates with their inductions.
type WaveRepository interface {
	// Get returns the wave with every induction, or ErrNotFound.
	Get(ctx context.Context, id wave.ID) (*wave.DeliveryWave, error)
	// List returns the waves matching filter ordered by inductCutoffAt then
	// waveId ascending; no match is an empty list, never an error.
	List(ctx context.Context, filter repository.WaveFilter) ([]*wave.DeliveryWave, error)
	// Save persists the wave under the concurrency rule of the package
	// comment. An adapter stores the inductions the wave holds that are not
	// stored yet and deletes the stored ones it no longer holds (withdrawn,
	// ADR 0026).
	Save(ctx context.Context, w *wave.DeliveryWave) error
	// TryLock takes the wave's row lock for the current unit of work without
	// waiting (FOR UPDATE SKIP LOCKED): false means another writer holds the
	// wave (a dispatch, a cancel, a completion), so a route release skips the
	// route and the heal pass retries it (ADR 0022). A missing wave is
	// ErrNotFound.
	TryLock(ctx context.Context, id wave.ID) (bool, error)
	// Lock takes the wave's row lock for the current unit of work, waiting
	// for it: a writer that decides on the wave's routes (wave completion)
	// holds the wave before it reads them (ADR 0022). A missing wave is
	// ErrNotFound.
	Lock(ctx context.Context, id wave.ID) error
	// LockOpen takes, in one statement and in (inductCutoffAt, waveId)
	// order, the row locks of every OPEN wave of the station whose cutoff is
	// after the instant, waiting for them. A writer that re-inducts packages
	// onto next waves calls it once, after its own wave and before its first
	// placement, so every such writer takes next-wave rows in one global
	// order (ADR 0022).
	LockOpen(ctx context.Context, station string, after time.Time) error
}

// RouteRepository persists Route aggregates with their stops and attempts.
type RouteRepository interface {
	// Get returns the route, or ErrNotFound.
	Get(ctx context.Context, id route.ID) (*route.Route, error)
	// PackagesInWave returns every tracking number held by any route of the
	// wave that is neither RELEASED nor UNCOVERED (empty when none), ordered
	// ascending: such a route holds no package (ADR 0022, 0025).
	PackagesInWave(ctx context.Context, id wave.ID) ([]string, error)
	// CountUncompleted returns how many routes of the wave are neither
	// COMPLETED, CLOSED (ADR 0021), RELEASED (ADR 0022) nor UNCOVERED
	// (ADR 0025).
	CountUncompleted(ctx context.Context, id wave.ID) (int, error)
	// Save persists the route under the concurrency rule of the package
	// comment; an adapter appends the attempts not stored yet.
	Save(ctx context.Context, r *route.Route) error
	// ListOfPartner returns at most limit ids of the partner's routes in the
	// state, ordered by routeId ascending (empty when none).
	ListOfPartner(ctx context.Context, dsp partner.ID, state route.State, limit int) ([]route.ID, error)
	// ListPlannedOfInactivePartners returns at most limit ids of PLANNED
	// routes whose partner is INACTIVE and whose routeId sorts after the
	// cursor ("" = from the start), ascending (ADR 0022 heal pass).
	ListPlannedOfInactivePartners(ctx context.Context, after route.ID, limit int) ([]route.ID, error)
	// ListDueOffers returns at most limit ids of the UNASSIGNED routes the
	// offer sweep has work for, whose routeId sorts after the cursor,
	// ascending (ADR 0025): an OPEN offer that expires at or before now or
	// whose partner is INACTIVE, or a wave whose delivery window ended at or
	// before now.
	ListDueOffers(ctx context.Context, now time.Time, after route.ID, limit int) ([]route.ID, error)
	// TryLock takes the route's row lock for the current unit of work without
	// waiting (FOR UPDATE SKIP LOCKED): false means another writer holds it,
	// so a batch writer skips the row and a later pass takes it (ADR 0022).
	// A missing route is ErrNotFound.
	TryLock(ctx context.Context, id route.ID) (bool, error)
}

// PartnerRepository persists DeliveryServicePartner aggregates.
type PartnerRepository interface {
	// Get returns the partner, or ErrNotFound.
	Get(ctx context.Context, id partner.ID) (*partner.DeliveryServicePartner, error)
	// Save persists the partner under the concurrency rule of the package comment.
	Save(ctx context.Context, p *partner.DeliveryServicePartner) error
}

// HistoryRepository persists PackageAttemptHistory aggregates by tracking number.
type HistoryRepository interface {
	// Get returns the history of the tracking number, or ErrNotFound.
	Get(ctx context.Context, trackingNumber string) (*history.History, error)
	// ListWaiting returns at most limit histories of the station in status
	// AT_STATION ordered by arrivedAt then trackingNumber ascending. A package
	// whose delivery hold starts after latestServiceDate (the last date of the
	// waves that can take it now, "" = none) is left out, so held packages
	// never use up the limit (ADR 0026).
	ListWaiting(ctx context.Context, stationNodeID, latestServiceDate string, limit int) ([]*history.History, error)
	// AnyArrived reports whether a history exists for the assignment (by its
	// own assignmentId, by one of the tracking numbers, or by a label of that
	// assignment), so a hold can no longer be kept (ADR 0026).
	AnyArrived(ctx context.Context, assignmentID string, trackingNumbers []string) (bool, error)
	// Save persists the history under the concurrency rule of the package comment.
	Save(ctx context.Context, h *history.History) error
}

// HoldRepository persists the accepted delivery holds, one per assignment
// (ADR 0026).
type HoldRepository interface {
	// Get returns the hold of the assignment, or ErrNotFound.
	Get(ctx context.Context, assignmentID string) (hold.Hold, error)
	// NotBefore returns the latest notBeforeDate of the holds that name the
	// tracking number or the assignment ("" = unknown assignment), and "" when
	// no hold does.
	NotBefore(ctx context.Context, trackingNumber, assignmentID string) (string, error)
	// Save stores the hold, replacing the one of the same assignment.
	Save(ctx context.Context, h hold.Hold) error
	// LockArrival and LockRequest serialise arrivals against hold requests
	// until the current unit of work ends: arrivals share the lock, a request
	// (and a LabelIssued, which can apply a hold) takes it alone. It covers a
	// package whose assignment is not known yet.
	LockArrival(ctx context.Context) error
	LockRequest(ctx context.Context) error
}

// DeliveryPointRepository persists DeliveryPointProfile aggregates by stopKey.
type DeliveryPointRepository interface {
	// Get returns the profile of the stop key, or ErrNotFound.
	Get(ctx context.Context, stopKey string) (*deliverypoint.Profile, error)
	// GetMany returns the profiles of the stop keys that have one, keyed by
	// stop key; a key with no profile is simply absent, never an error.
	GetMany(ctx context.Context, stopKeys []string) (map[string]*deliverypoint.Profile, error)
	// Save persists the profile under the concurrency rule of the package
	// comment: a create (version 1) expects absence, a unique violation is
	// ErrConcurrentUpdate.
	Save(ctx context.Context, p *deliverypoint.Profile) error
}

// StationRepository is the StationView read model fed by NodeRegistered.
type StationRepository interface {
	// Get returns the delivery station, or ErrNotFound.
	Get(ctx context.Context, nodeID string) (views.Station, error)
	// Save stores the station; saving a known node is a no-op.
	Save(ctx context.Context, s views.Station) error
}

// ServiceAreaRepository is the StationView read model fed by ServiceAreaAssigned.
type ServiceAreaRepository interface {
	// Get returns the assignment of the prefix, or ErrNotFound.
	Get(ctx context.Context, postalPrefix string) (views.ServiceArea, error)
	// Save stores the assignment only when its version is higher than the
	// stored one (or none is stored) and reports whether it did.
	Save(ctx context.Context, a views.ServiceArea) (bool, error)
}

// PackageStopRepository is the PackageStopView read model fed by LabelIssued.
type PackageStopRepository interface {
	// Get returns the label data of the package, or ErrNotFound.
	Get(ctx context.Context, trackingNumber string) (views.PackageStop, error)
	// Save stores the label data; the first stored values of a package win.
	Save(ctx context.Context, s views.PackageStop) error
}

// InboundPackageRepository is the InboundPackagesView read model fed by LoadArrived.
type InboundPackageRepository interface {
	// Get returns the arrival of the package in the load, or ErrNotFound.
	Get(ctx context.Context, loadID, trackingNumber string) (views.InboundPackage, error)
	// Save records an arrival; a (load, package) pair already stored is a no-op.
	Save(ctx context.Context, p views.InboundPackage) error
}

// Inbox makes every consumer idempotent on the CloudEvents id.
type Inbox interface {
	// Claim records the event id as processed inside the current unit of work
	// and reports whether it was new; false means it was applied before.
	Claim(ctx context.Context, eventID, eventType string) (bool, error)
}

// EventOutbox is the write side of the transactional outbox. Called with the ctx
// handed to UnitOfWork.Do it joins the SAME transaction as the aggregate Save
// calls, so the aggregates and their raised events commit or roll back together.
// The adapter encodes each event into its CloudEvents envelope (the id is minted
// once, at append) and stores one row per event in order; a relay drains the rows
// to Kafka afterwards. Appending no events is a no-op.
type EventOutbox interface {
	Append(ctx context.Context, events ...shared.Event) error
}

// EventEncoder turns domain events into the already-encoded outbox messages (the
// CloudEvents envelope, the topic and the Kafka key). The CloudEvents id is
// minted here, once, and stored with the row.
type EventEncoder interface {
	Encode(events ...shared.Event) ([]outbox.Message, error)
}

// UnitOfWork runs fn as ONE atomic unit: every repository and outbox call fn
// makes with the ctx it is handed commits together when fn returns nil, or rolls
// back together when fn returns an error (or panics).
//
//   - fn MUST use the ctx passed to it for every call that should participate.
//   - Do is re-entrant: when ctx already carries an open unit, Do joins it and
//     the outermost Do owns commit and rollback.
//   - The error fn returns is returned from Do unchanged (errors.Is keeps
//     working); a commit failure is returned wrapped.
type UnitOfWork interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

// Clock is the service's notion of "now"; use cases stamp aggregates with it.
type Clock interface {
	Now() time.Time
}

// IDGenerator mints the opaque ids of new aggregates (ADR 0002, A27).
type IDGenerator interface {
	NewWaveID() wave.ID
	NewRouteID() route.ID
	NewPartnerID() partner.ID
	NewOfferID() route.OfferID
}

// AttemptMetrics records the business outcome of every delivery attempt a
// driver reports (Tier 2 of the fleet metrics convention). RecordAttempt calls
// it once per command: AttemptDelivered or AttemptFailed when the attempt was
// recorded, AttemptRejected otherwise, with the problem slug that says why (the
// `type` suffix the REST adapter answers with: "route-not-started",
// "already-delivered", ...). The implementation lives in
// internal/adapters/outbound/telemetry; a nil Deps.Metrics records nothing.
type AttemptMetrics interface {
	// AttemptDelivered counts a recorded attempt that delivered the package.
	AttemptDelivered(ctx context.Context)
	// AttemptFailed counts a recorded attempt that did not deliver the package.
	AttemptFailed(ctx context.Context)
	// AttemptRejected counts an attempt report that recorded nothing; reason
	// is a stable, low-cardinality slug.
	AttemptRejected(ctx context.Context, reason string)
	// PointFlagged counts a DeliveryPointFlagged raised by the attempt; reason
	// is NOT_HOME or ACCESS_PROBLEM.
	PointFlagged(ctx context.Context, reason string)
}

// EtaMetrics records what StartRoute did about the day-of ETA windows (ADR
// 0013). The implementation lives in internal/adapters/outbound/telemetry; a
// nil Deps.EtaMetrics records nothing.
type EtaMetrics interface {
	// EtaAssigned counts n StopEtaWindowAssigned events raised by a committed start.
	EtaAssigned(ctx context.Context, n int)
	// EtaSkipped counts a committed start that raised no ETA; reason is a
	// stable slug ("window_elapsed").
	EtaSkipped(ctx context.Context, reason string)
}

// OfferMetrics records how route offers end (ADR 0025), after the change is
// committed. The implementation lives in internal/adapters/outbound/telemetry;
// a nil Deps.OfferMetrics records nothing.
type OfferMetrics interface {
	// OfferClosed counts an offer that was accepted, declined or expired.
	OfferClosed(ctx context.Context, outcome string)
	// RouteUncovered counts a route nobody took, by reason.
	RouteUncovered(ctx context.Context, reason string)
	// PlanToAccept observes the time from planning a route without a partner to
	// the acceptance of an offer of it.
	PlanToAccept(ctx context.Context, d time.Duration)
}

// AreaMetrics counts what the carrier-area exclusion (ADR 0015) refused. The
// implementation lives in internal/adapters/outbound/telemetry; a nil
// Deps.AreaMetrics records nothing.
type AreaMetrics interface {
	// CarrierAreaSkipped counts a package whose induction was refused because
	// its destination prefix is assigned to a CARRIER_HANDOFF area.
	CarrierAreaSkipped(ctx context.Context)
}
