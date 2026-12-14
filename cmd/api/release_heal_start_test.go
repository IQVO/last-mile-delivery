package main

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/memory"
	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/repocontract"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// plannedRoutesOfAnInactivePartner stores, in a memory store, wave-1
// INDUCTION_CLOSED with TRK-1 and two PLANNED routes of dsp-1, then
// deactivates dsp-1 without releasing them: the input of a heal pass.
func plannedRoutesOfAnInactivePartner(t *testing.T) usecases.Deps {
	t.Helper()
	ctx := context.Background()
	s := memory.NewStore()
	now := repocontract.Now
	d := usecases.Deps{Waves: s.Waves(), Routes: s.Routes(), Partners: s.Partners(), Histories: s.Histories(),
		Outbox: s.Outbox(), UoW: s.UnitOfWork(), Clock: memory.NewClock(now), IDs: &memory.SequentialIDs{}}
	w := repocontract.NewWave(t, "wave-1", "node-ds-01", "2026-10-24", 2)
	must(t, d.Waves.Save(ctx, w))
	_, err := w.Induct("TRK-1", "k-1", wave.KindDelivery, now, now)
	must(t, err)
	must(t, d.Waves.Save(ctx, w))
	must(t, w.CloseInduction())
	must(t, d.Waves.Save(ctx, w))
	p := repocontract.NewPartner(t, "dsp-1", "node-ds-01")
	must(t, d.Partners.Save(ctx, p))
	for _, id := range []route.ID{"route-1", "route-2"} {
		r, _, err := route.Plan(id, []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-1"}}}, route.Planning{Wave: w, Partner: p}, now)
		must(t, err)
		must(t, d.Routes.Save(ctx, r))
	}
	must(t, p.Deactivate())
	must(t, d.Partners.Save(ctx, p))
	return d
}

func bothReleased(t *testing.T, d usecases.Deps) (bool, string) {
	t.Helper()
	r1, err := d.Routes.Get(context.Background(), "route-1")
	must(t, err)
	r2, err := d.Routes.Get(context.Background(), "route-2")
	must(t, err)
	return r1.State() == route.StateReleased && r2.State() == route.StateReleased, string(r1.State()) + "/" + string(r2.State())
}

// recorder keeps every slog record it handles.
type recorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (r *recorder) Enabled(context.Context, slog.Level) bool { return true }

func (r *recorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec.Clone())
	return nil
}

func (r *recorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *recorder) WithGroup(string) slog.Handler      { return r }

func (r *recorder) find(msg string) (slog.Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.records {
		if rec.Message == msg {
			return rec, true
		}
	}
	return slog.Record{}, false
}

// A heal pass that released routes is a normal outcome: INFO, never WARN,
// with the count.
func TestReleaseHealDoneIsLoggedAtInfoWithTheCount(t *testing.T) {
	d := plannedRoutesOfAnInactivePartner(t)
	rec := &recorder{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		releaseHealLoop(ctx, slog.New(rec), usecases.NewReleaseRoutesOfInactivePartners(d), time.Hour, usecases.ReleaseBatch)
	}()
	deadline := time.Now().Add(5 * time.Second)
	got, ok := rec.find("route release heal done")
	for ; !ok && time.Now().Before(deadline); got, ok = rec.find("route release heal done") {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !ok {
		t.Fatal("no \"route release heal done\" record")
	}
	var released int64
	got.Attrs(func(a slog.Attr) bool {
		if a.Key == "released" {
			released = a.Value.Int64()
		}
		return true
	})
	if got.Level != slog.LevelInfo || released != 2 {
		t.Fatalf("level %s released %d, want INFO and 2", got.Level, released)
	}
}

// startReleaseHeal runs the real heal use case with the full batch at once:
// two PLANNED routes of an INACTIVE partner are both released by the first
// pass, long before the one-minute tick, and the worker stops on close.
func TestStartReleaseHealReleasesTheBatchAtOnce(t *testing.T) {
	d := plannedRoutesOfAnInactivePartner(t)
	worker, stop := startReleaseHeal(d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	deadline := time.Now().Add(5 * time.Second)
	for {
		ok, states := bothReleased(t, d)
		if ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 5 s route-1/route-2 = %s, want both RELEASED by the first pass", states)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	select {
	case <-worker.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the heal worker did not stop")
	}
}
