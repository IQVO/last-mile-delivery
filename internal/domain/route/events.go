package route

import (
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

const entity = "route"

// RoutePlanned is raised by Plan (analytics only).
type RoutePlanned struct {
	shared.Header
	RouteID   ID
	WaveID    wave.ID
	DSPID     partner.ID
	StopCount int
}

// EventName returns "RoutePlanned".
func (RoutePlanned) EventName() string { return "RoutePlanned" }

// Entity returns "route".
func (RoutePlanned) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RoutePlanned) SubjectID() string { return string(e.RouteID) }

// PackageOutForDelivery is raised by Start, once per tracking number.
type PackageOutForDelivery struct {
	shared.Header
	RouteID        ID
	TrackingNumber string
	StationNodeID  string
	At             time.Time
}

// EventName returns "PackageOutForDelivery".
func (PackageOutForDelivery) EventName() string { return "PackageOutForDelivery" }

// Entity returns "route".
func (PackageOutForDelivery) Entity() string { return entity }

// SubjectID returns the routeId.
func (e PackageOutForDelivery) SubjectID() string { return string(e.RouteID) }

// PackagePickupOut is raised by Start, once per PICKUP tracking number
// (ADR 0017): the package is on the van to collect from the stop, not to
// deliver to it. It shares topic, subject and Kafka key with
// PackageOutForDelivery, so the two streams stay ordered per route.
type PackagePickupOut struct {
	shared.Header
	RouteID        ID
	TrackingNumber string
	StopKey        string
	StationNodeID  string
	At             time.Time
}

// EventName returns "PackagePickupOut".
func (PackagePickupOut) EventName() string { return "PackagePickupOut" }

// Entity returns "route".
func (PackagePickupOut) Entity() string { return entity }

// SubjectID returns the routeId.
func (e PackagePickupOut) SubjectID() string { return string(e.RouteID) }

// DeliveryAttempted is raised by RecordAttempt, once per package.
type DeliveryAttempted struct {
	shared.Header
	RouteID        ID
	TrackingNumber string
	Outcome        Outcome
	Detail         Detail
	FailureReason  string
	At             time.Time
}

// EventName returns "DeliveryAttempted".
func (DeliveryAttempted) EventName() string { return "DeliveryAttempted" }

// Entity returns "route".
func (DeliveryAttempted) Entity() string { return entity }

// SubjectID returns the routeId.
func (e DeliveryAttempted) SubjectID() string { return string(e.RouteID) }

// StopEtaWindowAssigned is raised by Start, once per stop, after every
// PackageOutForDelivery (ADR 0013). The header instant is the route start
// instant, which consumers read as the assignment time.
type StopEtaWindowAssigned struct {
	shared.Header
	RouteID         ID
	StopNo          int
	StopKey         string
	TrackingNumbers []string
	EtaStart        time.Time
	EtaEnd          time.Time
}

// EventName returns "StopEtaWindowAssigned".
func (StopEtaWindowAssigned) EventName() string { return "StopEtaWindowAssigned" }

// Entity returns "route".
func (StopEtaWindowAssigned) Entity() string { return entity }

// SubjectID returns the routeId.
func (e StopEtaWindowAssigned) SubjectID() string { return string(e.RouteID) }

// PackageNotAttempted is raised by Close, once per package the driver never
// attempted, in stop order (ADR 0021). It shares topic, subject and Kafka key
// with DeliveryAttempted, so a route's facts stay ordered.
type PackageNotAttempted struct {
	shared.Header
	RouteID        ID
	WaveID         wave.ID
	TrackingNumber string
	StationNodeID  string
	ClosedAt       time.Time
	Reason         string
}

// EventName returns "PackageNotAttempted".
func (PackageNotAttempted) EventName() string { return "PackageNotAttempted" }

// Entity returns "route".
func (PackageNotAttempted) Entity() string { return entity }

// SubjectID returns the routeId.
func (e PackageNotAttempted) SubjectID() string { return string(e.RouteID) }

// RouteReleased is raised by Release (ADR 0022): a PLANNED route was released
// before the van left, so none of its packages is held by it any more.
type RouteReleased struct {
	shared.Header
	RouteID         ID
	WaveID          wave.ID
	DSPID           partner.ID
	StationNodeID   string
	TrackingNumbers []string
	Reason          ReleaseReason
}

// EventName returns "RouteReleased".
func (RouteReleased) EventName() string { return "RouteReleased" }

// Entity returns "route".
func (RouteReleased) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteReleased) SubjectID() string { return string(e.RouteID) }

// RouteOffered is raised when a route is offered to a partner (ADR 0025).
type RouteOffered struct {
	shared.Header
	RouteID       ID
	WaveID        wave.ID
	OfferID       OfferID
	DSPID         partner.ID
	StationNodeID string
	Rank          int
	StopCount     int
	ExpiresAt     time.Time
}

// EventName returns "RouteOffered".
func (RouteOffered) EventName() string { return "RouteOffered" }

// Entity returns "route".
func (RouteOffered) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteOffered) SubjectID() string { return string(e.RouteID) }

// RouteOfferAccepted is raised by AcceptOffer, with RoutePlanned.
type RouteOfferAccepted struct {
	shared.Header
	RouteID ID
	OfferID OfferID
	DSPID   partner.ID
}

// EventName returns "RouteOfferAccepted".
func (RouteOfferAccepted) EventName() string { return "RouteOfferAccepted" }

// Entity returns "route".
func (RouteOfferAccepted) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteOfferAccepted) SubjectID() string { return string(e.RouteID) }

// RouteOfferDeclined is raised by DeclineOffer.
type RouteOfferDeclined struct {
	shared.Header
	RouteID ID
	OfferID OfferID
	DSPID   partner.ID
}

// EventName returns "RouteOfferDeclined".
func (RouteOfferDeclined) EventName() string { return "RouteOfferDeclined" }

// Entity returns "route".
func (RouteOfferDeclined) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteOfferDeclined) SubjectID() string { return string(e.RouteID) }

// RouteOfferExpired is raised by Expire when the open offer was not answered in
// time or its partner is no longer active.
type RouteOfferExpired struct {
	shared.Header
	RouteID ID
	OfferID OfferID
	DSPID   partner.ID
}

// EventName returns "RouteOfferExpired".
func (RouteOfferExpired) EventName() string { return "RouteOfferExpired" }

// Entity returns "route".
func (RouteOfferExpired) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteOfferExpired) SubjectID() string { return string(e.RouteID) }

// RouteUncovered is raised when nobody will take a route (ADR 0025): it holds
// none of the listed packages any more.
type RouteUncovered struct {
	shared.Header
	RouteID         ID
	WaveID          wave.ID
	StationNodeID   string
	TrackingNumbers []string
	Reason          UncoveredReason
}

// EventName returns "RouteUncovered".
func (RouteUncovered) EventName() string { return "RouteUncovered" }

// Entity returns "route".
func (RouteUncovered) Entity() string { return entity }

// SubjectID returns the routeId.
func (e RouteUncovered) SubjectID() string { return string(e.RouteID) }

var (
	_ shared.Event = RouteOfferExpired{}
	_ shared.Event = RouteUncovered{}
	_ shared.Event = RouteOffered{}
	_ shared.Event = RouteOfferAccepted{}
	_ shared.Event = RouteOfferDeclined{}
	_ shared.Event = RouteReleased{}
	_ shared.Event = PackageNotAttempted{}
	_ shared.Event = RoutePlanned{}
	_ shared.Event = PackageOutForDelivery{}
	_ shared.Event = PackagePickupOut{}
	_ shared.Event = DeliveryAttempted{}
	_ shared.Event = StopEtaWindowAssigned{}
)
