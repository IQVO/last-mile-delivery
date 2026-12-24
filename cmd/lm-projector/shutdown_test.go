package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// freeAddr returns a loopback address nothing listens on yet.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func listening(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitListening(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !listening(addr) {
		if time.Now().After(deadline) {
			t.Fatalf("the admin server never listened on %s", addr)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// fakeConsumer stands in for the analytics consumer. It fails with dieWith
// once die is closed; otherwise it runs until its context is cancelled, then
// records whether the admin server was still listening at that moment and
// returns the cancellation.
type fakeConsumer struct {
	addr          string
	die           chan struct{}
	dieWith       error
	stopped       atomic.Bool
	adminAtCancel atomic.Bool
}

func (f *fakeConsumer) Run(ctx context.Context) error {
	select {
	case <-f.die:
		return f.dieWith
	case <-ctx.Done():
		f.adminAtCancel.Store(listening(f.addr))
		time.Sleep(20 * time.Millisecond) // the message in flight
		f.stopped.Store(true)
		return ctx.Err()
	}
}

func serveAsync(ctx context.Context, addr string, consumer consumerLoop) <-chan error {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	result := make(chan error, 1)
	go func() { result <- serve(ctx, quiet, addr, "svc", fakeDB{}, consumer) }()
	return result
}

func awaitServe(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("serve did not return")
		return nil
	}
}

// TestADeadConsumerShutsTheAdminServerDownBeforeServeReturns pins the exit a
// failing consumer takes: the admin server is shut down before serve returns,
// so run closes the analytical pool only once nothing answers /readyz on it.
func TestADeadConsumerShutsTheAdminServerDownBeforeServeReturns(t *testing.T) {
	addr := freeAddr(t)
	boom := errors.New("reader failed")
	consumer := &fakeConsumer{addr: addr, die: make(chan struct{}), dieWith: boom}
	result := serveAsync(context.Background(), addr, consumer)
	waitListening(t, addr)
	close(consumer.die)

	err := awaitServe(t, result)
	if !errors.Is(err, boom) || err.Error() != "analytics consumer stopped unexpectedly: reader failed" {
		t.Fatalf("serve returned %v, want the consumer failure", err)
	}
	if listening(addr) {
		t.Fatalf("the admin server still listens on %s after serve returned", addr)
	}
}

// TestAFailedAdminServerStopsTheConsumerBeforeServeReturns pins the other
// early exit: the admin server cannot listen, so the consumer is cancelled and
// waited for (its message in flight finishes) before serve returns the error.
func TestAFailedAdminServerStopsTheConsumerBeforeServeReturns(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	consumer := &fakeConsumer{addr: busy.Addr().String(), die: make(chan struct{})}

	got := awaitServe(t, serveAsync(context.Background(), busy.Addr().String(), consumer))
	var opErr *net.OpError
	if !errors.As(got, &opErr) || opErr.Op != "listen" {
		t.Fatalf("serve returned %v, want the admin listen error", got)
	}
	if !consumer.stopped.Load() {
		t.Fatal("the consumer was still running when serve returned; the pool would close under it")
	}
}

// TestASignalShutsTheAdminServerDownBeforeTheConsumer pins the order of the
// graceful path: the admin server is already closed when the consumer is
// cancelled, and serve waits for the consumer before it returns.
func TestASignalShutsTheAdminServerDownBeforeTheConsumer(t *testing.T) {
	addr := freeAddr(t)
	consumer := &fakeConsumer{addr: addr, die: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	result := serveAsync(ctx, addr, consumer)
	waitListening(t, addr)
	cancel()

	if err := awaitServe(t, result); err != nil {
		t.Fatalf("a graceful stop returned %v, want nil", err)
	}
	if consumer.adminAtCancel.Load() {
		t.Fatal("the consumer was cancelled while the admin server still listened")
	}
	if !consumer.stopped.Load() {
		t.Fatal("serve returned before the consumer stopped")
	}
}
