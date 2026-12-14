package postgres

import (
	"context"
	"errors"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// TryLock locks the wave row for the current transaction without waiting
// (FOR UPDATE SKIP LOCKED): false when another transaction holds it. Callers
// run it inside a unit of work, otherwise the lock ends with the statement.
func (r *WaveRepository) TryLock(ctx context.Context, id wave.ID) (bool, error) {
	q := queryFor(ctx, r.pool)
	var got string
	err := q.QueryRow(ctx, `SELECT wave_id FROM delivery_waves WHERE wave_id = $1 FOR UPDATE SKIP LOCKED`, string(id)).Scan(&got)
	if err == nil {
		return true, nil
	}
	if !errors.Is(missOr(err), ports.ErrNotFound) {
		return false, err
	}
	var exists bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM delivery_waves WHERE wave_id = $1)`, string(id)).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ports.ErrNotFound
	}
	return false, nil
}

// Lock locks the wave row for the current transaction, waiting for another
// holder to finish.
func (r *WaveRepository) Lock(ctx context.Context, id wave.ID) error {
	var got string
	err := queryFor(ctx, r.pool).QueryRow(ctx, `SELECT wave_id FROM delivery_waves WHERE wave_id = $1 FOR UPDATE`, string(id)).Scan(&got)
	return missOr(err)
}
