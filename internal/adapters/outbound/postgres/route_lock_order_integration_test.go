//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/application/ports"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

// pauseOnLock pauses a unit of work on its first Waves.Lock, BEFORE the lock.
type pauseOnLock struct {
	ports.WaveRepository
	once       *sync.Once
	at, resume chan struct{}
}

func (p pauseOnLock) Lock(ctx context.Context, id wave.ID) error {
	p.once.Do(func() { p.at <- struct{}{}; <-p.resume })
	return p.WaveRepository.Lock(ctx, id)
}

// P-A. The driver records the LAST package DELIVERED (route row saved twice,
// not committed, about to take the completion's waiting wave lock) while
// CloseRoute of the same route holds the wave (taken first, ADR 0022) and
// waits on the route row. Route -> wave against wave -> route.
func TestCloseRouteVsLastDeliveredAttemptDeadlock(t *testing.T) {
	d := outForDelivery(t)
	must(t, deliver(d, "route-1", "TRK-1", route.OutcomeDelivered))
	at, resume := make(chan struct{}), make(chan struct{})
	da := d
	da.Waves = pauseOnLock{WaveRepository: d.Waves, once: &sync.Once{}, at: at, resume: resume}
	attempted := make(chan error, 1)
	go func() { attempted <- deliver(da, "route-1", "TRK-2", route.OutcomeDelivered) }()
	waitFor(t, at, "the attempt never reached the completion lock")
	closed := make(chan error, 1)
	go func() { closed <- closeRoute(d, "route-1") }()
	time.Sleep(400 * time.Millisecond) // CloseRoute takes the wave and waits on the route row
	close(resume)
	e1, e2 := <-attempted, <-closed
	t.Logf("attempt: %v | close: %v", e1, e2)
	if isDeadlock(e1) || isDeadlock(e2) {
		t.Fatalf("40P01 between RecordAttempt(DELIVERED, last package) and CloseRoute of the same route: attempt=%v close=%v", e1, e2)
	}
	// The writer that lost the wave lock acts on the route as it is after the
	// lock: a CLOSED route refuses the attempt by its state, not by a stale
	// package check.
	if e2 != nil || (e1 != nil && !errors.Is(e1, route.ErrRouteNotStarted)) {
		t.Fatalf("attempt=%v close=%v, want the close to win and the attempt refused as route-not-started", e1, e2)
	}
}
