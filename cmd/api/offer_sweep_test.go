package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeSweeper struct {
	n     int
	err   error
	calls chan int
}

func (f fakeSweeper) Execute(_ context.Context, limit int) (int, error) {
	f.calls <- limit
	return f.n, f.err
}

// The loop runs at once, again on every tick, logs the outcome and ends with
// its context.
func TestOfferSweepLoopRunsAndLogs(t *testing.T) {
	for name, c := range map[string]struct {
		sweep fakeSweeper
		msg   string
		level slog.Level
	}{
		"changed": {fakeSweeper{n: 2}, "route offer sweep done", slog.LevelInfo},
		"failed":  {fakeSweeper{err: errors.New("boom")}, "route offer sweep failed", slog.LevelError},
	} {
		t.Run(name, func(t *testing.T) {
			c.sweep.calls = make(chan int)
			rec := &recorder{}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				offerSweepLoop(ctx, slog.New(rec), c.sweep, time.Millisecond, 7)
			}()
			for range 2 {
				if got := <-c.sweep.calls; got != 7 {
					t.Errorf("limit = %d", got)
				}
			}
			cancel()
			go func() {
				for range c.sweep.calls {
				}
			}()
			<-done
			close(c.sweep.calls)
			if got, ok := rec.find(c.msg); !ok || got.Level != c.level {
				t.Fatalf("no %q at %s", c.msg, c.level)
			}
		})
	}
}

// startOfferSweep is wired by run and stops on close.
func TestStartOfferSweepStops(t *testing.T) {
	d := plannedRoutesOfAnInactivePartner(t)
	worker, stop := startOfferSweep(d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	stop()
	select {
	case <-worker.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep worker did not stop")
	}
}
