// Package hold is the delivery hold (ADR 0026): a request to keep the packages
// of one assignment out of every delivery wave dated before a station local
// date. It is accepted only while none of them has reached the station, because
// a wave never gives a package back. A hold expires with its date; there is no
// release command.
package hold

import (
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// The refusal reasons of DeliveryHoldRefused, an open set for consumers.
const (
	ReasonAlreadyAtStation = "ALREADY_AT_STATION"
	ReasonDatePassed       = "DATE_PASSED"
)

// Request is one asked-for hold. Ids, a date and a group number only.
type Request struct {
	ChangeID     string
	OrderID      string
	GroupNo      int
	AssignmentID string
	// NotBeforeDate is a station local date, YYYY-MM-DD.
	NotBeforeDate string
	// TrackingNumbers are the packages the requester knew; it may be empty.
	TrackingNumbers []string
}

// Hold is an accepted request, one per assignment: a later accepted request
// replaces it.
type Hold struct {
	AssignmentID    string
	ChangeID        string
	NotBeforeDate   string
	TrackingNumbers []string
}

// Normalize returns the request without its unusable and repeated tracking
// numbers, and false when the request itself can not be answered.
func Normalize(r Request) (Request, bool) {
	if !shared.ValidID(r.ChangeID) || !shared.ValidID(r.OrderID) || !shared.ValidID(r.AssignmentID) ||
		r.GroupNo < 1 || r.GroupNo > shared.MaxInt32 || !shared.ValidDate(r.NotBeforeDate) {
		return Request{}, false
	}
	seen := map[string]bool{}
	numbers := []string{}
	for _, n := range r.TrackingNumbers {
		if shared.ValidID(n) && !seen[n] {
			seen[n] = true
			numbers = append(numbers, n)
		}
	}
	r.TrackingNumbers = numbers
	return r, true
}

// Decide answers a normalized request. arrived says whether a package of the
// assignment already reached a station; today is the station local date. An
// accepted request returns the hold to store; a refused one returns nil.
func Decide(r Request, arrived bool, today string, now time.Time) (*Hold, shared.Event) {
	answer := Answer{
		Header: shared.Header{Version: 1, At: shared.UTC(now)}, ChangeID: r.ChangeID, OrderID: r.OrderID, GroupNo: r.GroupNo,
		AssignmentID: r.AssignmentID, NotBeforeDate: r.NotBeforeDate,
	}
	// Two ifs, not a tagless switch: gremlins does not cover a case condition.
	if arrived {
		return nil, DeliveryHoldRefused{Answer: answer, Reason: ReasonAlreadyAtStation}
	}
	if r.NotBeforeDate < today {
		return nil, DeliveryHoldRefused{Answer: answer, Reason: ReasonDatePassed}
	}
	return &Hold{AssignmentID: r.AssignmentID, ChangeID: r.ChangeID, NotBeforeDate: r.NotBeforeDate, TrackingNumbers: r.TrackingNumbers},
		DeliveryHoldAccepted{Answer: answer}
}

// LocalDate is the calendar date of t in the zone. An empty or unknown zone
// reads the westernmost offset (UTC-12), so a date counts as passed only when
// it has passed everywhere.
func LocalDate(t time.Time, zone string) string {
	loc := time.FixedZone("UTC-12", -12*60*60)
	if zone != "" {
		if l, err := time.LoadLocation(zone); err == nil {
			loc = l
		}
	}
	return t.In(loc).Format(time.DateOnly)
}
