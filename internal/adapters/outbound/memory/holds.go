package memory

import (
	"context"
	"slices"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/history"
	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

// HoldRepository is the in-memory ports.HoldRepository. Its locks are no-ops:
// the store's UnitOfWork already runs one unit at a time.
type HoldRepository struct{ s *Store }

// Holds returns the HoldRepository double.
func (s *Store) Holds() *HoldRepository { return &HoldRepository{s} }

// Get returns the hold of the assignment or ports.ErrNotFound.
func (r *HoldRepository) Get(ctx context.Context, assignmentID string) (hold.Hold, error) {
	defer r.s.enter(ctx)()
	h, ok := r.s.st.holds[assignmentID]
	if !ok {
		return hold.Hold{}, ports.ErrNotFound
	}
	h.TrackingNumbers = slices.Clone(h.TrackingNumbers)
	return h, nil
}

// NotBefore returns the latest hold date of the package, "" when not held.
func (r *HoldRepository) NotBefore(ctx context.Context, trackingNumber, assignmentID string) (string, error) {
	defer r.s.enter(ctx)()
	return r.s.st.notBefore(trackingNumber, assignmentID), nil
}

// Save stores the hold, replacing the one of the same assignment.
func (r *HoldRepository) Save(ctx context.Context, h hold.Hold) error {
	defer r.s.enter(ctx)()
	h.TrackingNumbers = slices.Clone(h.TrackingNumbers)
	r.s.st.holds[h.AssignmentID] = h
	return nil
}

// LockArrival is a no-op.
func (r *HoldRepository) LockArrival(context.Context) error { return nil }

// LockRequest is a no-op.
func (r *HoldRepository) LockRequest(context.Context) error { return nil }

func (st state) notBefore(trackingNumber, assignmentID string) string {
	latest := ""
	for id, h := range st.holds {
		if id == assignmentID || slices.Contains(h.TrackingNumbers, trackingNumber) {
			latest = max(latest, h.NotBeforeDate)
		}
	}
	return latest
}

// assignmentOf is the assignment of a history: its label's, else its own.
func (st state) assignmentOf(h history.Snapshot) string {
	if stop, ok := st.stops[h.TrackingNumber]; ok && stop.AssignmentID != "" {
		return stop.AssignmentID
	}
	return h.AssignmentID
}

// AnyArrived reports whether a package of the assignment has a history.
func (r *HistoryRepository) AnyArrived(ctx context.Context, assignmentID string, trackingNumbers []string) (bool, error) {
	defer r.s.enter(ctx)()
	for tn, h := range r.s.st.histories {
		if h.AssignmentID == assignmentID || r.s.st.stops[tn].AssignmentID == assignmentID || slices.Contains(trackingNumbers, tn) {
			return true, nil
		}
	}
	return false, nil
}
