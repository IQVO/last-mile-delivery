package hold

import "github.com/claudioed/last-mile-delivery/internal/domain/shared"

const entity = "deliveryhold"

// Answer is what both answers to a hold request carry. The subject is the
// assignmentId.
type Answer struct {
	shared.Header
	ChangeID      string
	OrderID       string
	GroupNo       int
	AssignmentID  string
	NotBeforeDate string
}

// Entity returns "deliveryhold".
func (Answer) Entity() string { return entity }

// SubjectID returns the assignmentId.
func (a Answer) SubjectID() string { return a.AssignmentID }

// DeliveryHoldAccepted: the packages wait until NotBeforeDate.
type DeliveryHoldAccepted struct{ Answer }

// EventName returns "DeliveryHoldAccepted".
func (DeliveryHoldAccepted) EventName() string { return "DeliveryHoldAccepted" }

// DeliveryHoldRefused: nothing is held. Reason is one of the Reason codes.
type DeliveryHoldRefused struct {
	Answer
	Reason string
}

// EventName returns "DeliveryHoldRefused".
func (DeliveryHoldRefused) EventName() string { return "DeliveryHoldRefused" }

var (
	_ shared.Event = DeliveryHoldAccepted{}
	_ shared.Event = DeliveryHoldRefused{}
)
