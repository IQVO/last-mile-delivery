package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	inboundhttp "github.com/claudioed/last-mile-delivery/internal/adapters/inbound/http"
)

// startedServer listens on a free loopback port before serveUntilSignal runs,
// so the test knows the listener is up and can check it is closed afterwards.
func startedServer(t *testing.T) (*http.Server, string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		ReadHeaderTimeout: time.Second,
	}
	return srv, addr
}

func waitListening(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the HTTP server never listened on %s: %v", addr, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestADeadWorkerShutsTheHTTPServerDownBeforeRunReturns pins the exit path
// a dead consumer takes: readiness turns not-ready, the HTTP server is shut
// down and every worker is stopped, all before serveUntilSignal returns. run
// closes the Postgres pool only after that return, so no request (and no
// /readyz probe) is ever served on a closed pool.
func TestADeadWorkerShutsTheHTTPServerDownBeforeRunReturns(t *testing.T) {
	t.Setenv("SHUTDOWN_DRAIN_DELAY", "0s")
	srv, addr := startedServer(t)
	readiness := inboundhttp.NewReadiness(0, 0)

	dead := &worker{name: "linehaul consumer", done: make(chan struct{})}
	relay := &worker{name: "outbox-relay", done: make(chan struct{})}
	var order []string
	closeConsumers := func() { order = append(order, "consumers") }
	closeRelay := func() { order = append(order, "relay"); close(relay.done) }

	result := make(chan error, 1)
	go func() {
		result <- serveUntilSignal(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)),
			srv, readiness, []*worker{dead}, closeConsumers, relay, closeRelay)
	}()
	waitListening(t, addr)
	close(dead.done)

	var err error
	select {
	case err = <-result:
	case <-time.After(30 * time.Second):
		t.Fatal("serveUntilSignal did not return after a worker died")
	}
	want := "linehaul consumer stopped unexpectedly: exiting so the orchestrator restarts the service"
	if err == nil || err.Error() != want {
		t.Fatalf("serveUntilSignal returned %v, want %q", err, want)
	}
	if readiness.Ready() {
		t.Fatal("readiness still reports ready after a worker died")
	}
	if conn, dialErr := net.DialTimeout("tcp", addr, time.Second); dialErr == nil {
		_ = conn.Close()
		t.Fatalf("the HTTP server still listens on %s after serveUntilSignal returned", addr)
	}
	if got := strings.Join(order, ","); got != "consumers,relay" {
		t.Fatalf("workers stopped in order %q, want consumers,relay", got)
	}
}

// TestAFailedListenerStillStopsTheWorkers pins the other early exit: the HTTP
// server cannot listen, so its error is returned once the workers stopped.
func TestAFailedListenerStillStopsTheWorkers(t *testing.T) {
	t.Setenv("SHUTDOWN_DRAIN_DELAY", "0s")
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	srv := &http.Server{Addr: busy.Addr().String(), ReadHeaderTimeout: time.Second}
	readiness := inboundhttp.NewReadiness(0, 0)
	consumer := &worker{name: "linehaul consumer", done: make(chan struct{})}
	relay := &worker{name: "outbox-relay", done: make(chan struct{})}
	var order []string
	closeConsumers := func() { order = append(order, "consumers"); close(consumer.done) }
	closeRelay := func() { order = append(order, "relay"); close(relay.done) }

	got := serveUntilSignal(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)),
		srv, readiness, []*worker{consumer}, closeConsumers, relay, closeRelay)
	var opErr *net.OpError
	if !errors.As(got, &opErr) || opErr.Op != "listen" {
		t.Fatalf("serveUntilSignal returned %v, want the listen error", got)
	}
	if strings.Join(order, ",") != "consumers,relay" {
		t.Fatalf("workers stopped in order %v, want consumers,relay", order)
	}
}
