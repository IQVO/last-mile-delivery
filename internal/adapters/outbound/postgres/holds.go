package postgres

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

// HoldRepository is the pgx-backed ports.HoldRepository (delivery_holds).
type HoldRepository struct{ pool *pgxpool.Pool }

// NewHoldRepository constructs the repository over pool.
func NewHoldRepository(pool *pgxpool.Pool) *HoldRepository { return &HoldRepository{pool} }

// Get returns the hold of the assignment or ports.ErrNotFound.
func (r *HoldRepository) Get(ctx context.Context, assignmentID string) (hold.Hold, error) {
	var h hold.Hold
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT assignment_id, change_id, not_before, tracking_numbers FROM delivery_holds WHERE assignment_id = $1`, assignmentID).
		Scan(&h.AssignmentID, &h.ChangeID, &h.NotBeforeDate, &h.TrackingNumbers)
	if err != nil {
		return hold.Hold{}, missOr(err)
	}
	return h, nil
}

// NotBefore returns the latest hold date of the package, "" when not held.
func (r *HoldRepository) NotBefore(ctx context.Context, trackingNumber, assignmentID string) (string, error) {
	var notBefore string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT COALESCE(MAX(not_before), '') FROM delivery_holds
		WHERE assignment_id = $2 OR tracking_numbers @> ARRAY[$1::text]`, trackingNumber, assignmentID).Scan(&notBefore)
	return notBefore, err
}

// Save stores the hold, replacing the one of the same assignment.
func (r *HoldRepository) Save(ctx context.Context, h hold.Hold) error {
	numbers := h.TrackingNumbers
	if numbers == nil {
		numbers = []string{}
	}
	_, err := queryFor(ctx, r.pool).Exec(ctx, `INSERT INTO delivery_holds (assignment_id, change_id, not_before, tracking_numbers)
		VALUES ($1, $2, $3, $4) ON CONFLICT (assignment_id)
		DO UPDATE SET change_id = EXCLUDED.change_id, not_before = EXCLUDED.not_before, tracking_numbers = EXCLUDED.tracking_numbers`,
		h.AssignmentID, h.ChangeID, h.NotBeforeDate, numbers)
	return err
}

// holdLockKey names the transaction advisory lock of ADR 0026.
const holdLockKey = `hashtextextended('last-mile-delivery.delivery-holds', 0)`

// LockArrival takes the shared advisory lock until the transaction ends.
func (r *HoldRepository) LockArrival(ctx context.Context) error {
	_, err := queryFor(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+holdLockKey+`)`)
	return err
}

// LockRequest takes the exclusive advisory lock until the transaction ends.
func (r *HoldRepository) LockRequest(ctx context.Context) error {
	_, err := queryFor(ctx, r.pool).Exec(ctx, `SELECT pg_advisory_xact_lock(`+holdLockKey+`)`)
	return err
}
