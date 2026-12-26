package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeHealer struct {
	calls chan int
	err   error
}

func (f *fakeHealer) Execute(_ context.Context, limit int) (int, error) {
	f.calls <- limit
	return 0, f.err
}

// The heal loop runs a bounded pass at once, again every tick, survives a
// failing pass and returns when the context ends.
func TestReleaseHealLoopRunsAtOnceThenEveryTickAndStopsOnCancel(t *testing.T) {
	f := &fakeHealer{calls: make(chan int, 16), err: errors.New("down")}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		releaseHealLoop(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), f, 5*time.Millisecond, 7)
	}()
	for i := 0; i < 3; i++ {
		select {
		case limit := <-f.calls:
			if limit != 7 {
				t.Fatalf("pass %d limit = %d, want the batch 7", i+1, limit)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("pass %d never ran", i+1)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop with its context")
	}
}

// The composition root starts the heal loop with the other workers and stops
// it on shutdown.
func TestRunWiresTheReleaseHeal(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"startReleaseHeal(ad.deps, logger)", "append(consumers, purge, heal, sweep)", "closeHeal()"} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("cmd/api/main.go does not contain %q", want)
		}
	}
}
