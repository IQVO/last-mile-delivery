package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The topic wait (ADR 0023) is a busy loop only in shape: it must exit the
// moment every topic exists, keep retrying while it does not (no upper
// bound), log the wait at most every ~10 s, and turn a cancelled context
// into a clean stop. lazyReader must defer the reader — and so the
// group join, which happens inside kafkago.NewReader — until after the wait.

// probeStub scripts what the broker answers and counts the polls.
type probeStub struct {
	calls  int
	answer func(call int) (map[string]bool, error)
}

func (p *probeStub) probe(_ context.Context, _ []string, _ []string) (map[string]bool, error) {
	p.calls++
	return p.answer(p.calls)
}

// sleepStub records the backoff delays without sleeping.
type sleepStub struct{ delays []time.Duration }

func (s *sleepStub) sleep(_ context.Context, d time.Duration) error {
	s.delays = append(s.delays, d)
	return nil
}

func waitWithProbe(probe func(int) (map[string]bool, error)) (topicWait, *probeStub, *sleepStub) {
	stub := &probeStub{answer: probe}
	s := &sleepStub{}
	return topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"},
		logger: quietLogger(), probe: stub.probe, sleep: s.sleep, logEvery: time.Hour,
	}, stub, s
}

func TestTopicWaitReturnsOnceEveryTopicExists(t *testing.T) {
	w, probe, sleeps := waitWithProbe(func(int) (map[string]bool, error) {
		return map[string]bool{"t": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.await(ctx); err != nil {
		t.Fatalf("await = %v, want nil", err)
	}
	if probe.calls != 1 || len(sleeps.delays) != 0 {
		t.Fatalf("calls=%d sleeps=%v, want 1 poll and no sleep", probe.calls, sleeps.delays)
	}
}

func TestTopicWaitRetriesUntilTheTopicAppears(t *testing.T) {
	w, probe, sleeps := waitWithProbe(func(call int) (map[string]bool, error) {
		if call < 4 {
			return nil, nil // missing on the first three polls
		}
		return map[string]bool{"t": true}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.await(ctx); err != nil {
		t.Fatalf("await = %v, want nil", err)
	}
	if probe.calls != 4 {
		t.Fatalf("polls = %d, want 4", probe.calls)
	}
	want := []time.Duration{topicWaitInitial, 2 * topicWaitInitial, 4 * topicWaitInitial}
	if len(sleeps.delays) != len(want) {
		t.Fatalf("delays = %v, want %v", sleeps.delays, want)
	}
	for i := range want {
		if sleeps.delays[i] != want[i] {
			t.Fatalf("delay %d = %v, want %v (doubling backoff)", i, sleeps.delays[i], want[i])
		}
	}
}

func TestTopicWaitBackoffIsCapped(t *testing.T) {
	w, _, sleeps := waitWithProbe(func(int) (map[string]bool, error) { return nil, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_ = w.await(ctx) // never succeeds; the timeout ends it
	if len(sleeps.delays) == 0 {
		t.Fatal("no sleeps recorded")
	}
	for _, d := range sleeps.delays {
		if d > topicWaitMax {
			t.Fatalf("delay %v exceeds the cap %v", d, topicWaitMax)
		}
	}
}

func TestTopicWaitSurvivesProbeErrorsAndExitsCleanOnCancel(t *testing.T) {
	w, probe, _ := waitWithProbe(func(int) (map[string]bool, error) {
		return nil, errors.New("broker unreachable") // e.g. broker down at boot
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := w.await(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("await = %v, want the context error (clean exit, never a hard failure)", err)
	}
	if probe.calls < 2 {
		t.Fatalf("polls = %d, want retries despite probe errors", probe.calls)
	}
}

func TestTopicWaitCancelledContextIsACleanStop(t *testing.T) {
	// The sleep is real: the cancellation must cut it short.
	w := topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"}, logger: quietLogger(),
		probe:    func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil },
		logEvery: time.Hour,
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if err := w.await(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("await = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("await took %v; cancellation must cut the sleep short", elapsed)
	}
}

func TestTopicWaitLogsTheMissingTopicsAtMostEveryLogEvery(t *testing.T) {
	logs := &bytes.Buffer{}
	w := topicWait{
		brokers: []string{"b:9092"}, topics: []string{"t"}, logger: slog.New(slog.NewTextHandler(logs, nil)),
		probe:    func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil },
		sleep:    func(context.Context, time.Duration) error { return nil },
		logEvery: time.Hour, // one log for the first miss, none after
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_ = w.await(ctx)
	n := strings.Count(logs.String(), "consumed topics do not exist yet")
	if n != 1 {
		t.Fatalf("logged %d times, want exactly 1 (first miss; then at most once per logEvery)", n)
	}
	if !strings.Contains(logs.String(), "missing_topics=[t]") {
		t.Fatalf("log line does not name the missing topic: %s", logs.String())
	}
}

func TestTopicWaitZeroValueIsANoop(t *testing.T) {
	// Struct-literal consumers (every unit test) must not wait.
	w := topicWait{}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := w.await(ctx); err != nil {
		t.Fatalf("await = %v, want nil", err)
	}
	if time.Since(start) > 10*time.Millisecond {
		t.Fatal("zero-value wait slept; it must be a no-op")
	}
}

func TestLazyReaderBuildsOneRealReaderFromTheConsumersOwnConfig(t *testing.T) {
	// A real kafkago.Reader starts joining a group inside NewReader, so open
	// is what must be deferred. Before open nothing exists and close is a
	// no-op; open builds exactly one reader from the consumer's own config;
	// close releases it.
	cfg := readerConfig([]string{"127.0.0.1:1"}, "", "g")
	cfg.GroupTopics = []string{"lazy-reader-a", "lazy-reader-b"}
	l := &lazyReader{cfg: cfg}
	if l.get() != nil {
		t.Fatal("get before open built a reader")
	}
	if err := l.close(); err != nil {
		t.Fatalf("close before open = %v, want nil (nothing to release)", err)
	}
	r1 := l.open()
	if r1 == nil {
		t.Fatal("open built no reader")
	}
	if r2 := l.open(); r2 != r1 {
		t.Fatal("open built a second reader; it must build exactly one")
	}
	if got := r1.Config(); len(got.GroupTopics) != 2 || got.GroupID != "g" {
		t.Fatalf("reader topics/group = %v/%q, want both topics under g", got.GroupTopics, got.GroupID)
	}
	if err := l.close(); err != nil {
		t.Fatalf("close = %v, want nil", err)
	}
}

type runner interface {
	Run(context.Context) error
	Close() error
}

// constructed pairs each production consumer, built through its public
// constructor over brokers that are never dialled, with the topics it must
// wait for and the reader it must not have built yet.
type constructed struct {
	name   string
	c      runner
	wait   *topicWait
	built  func() bool
	topics []string
}

func everyConstructor() []constructed {
	b := []string{"127.0.0.1:1"}
	var out []constructed
	for _, c := range []*Consumer{
		NewLinehaulConsumer(b, "g", nil, nil),
		NewTopologyConsumer(b, "g", nil, nil, nil),
		NewShippingConsumer(b, "g", nil, nil),
		NewOrderingConsumer(b, "g", nil, nil),
	} {
		out = append(out, constructed{c.Name, c, &c.wait, func() bool { return c.Reader != nil || c.lazy.built != nil }, []string{c.Topic}})
	}
	a := NewAnalyticsConsumer(b, OwnTopics(), AnalyticsDLQTopic, "g", &fakeProjection{}, nil)
	return append(out, constructed{"analytics consumer", a, &a.wait, func() bool { return a.Reader != nil || a.lazy.built != nil }, OwnTopics()})
}

func TestNoConstructorJoinsBeforeRun(t *testing.T) {
	for _, k := range everyConstructor() {
		if k.built() {
			t.Fatalf("%s: the constructor built a reader: the group would join before the topic wait", k.name)
		}
		if !reflect.DeepEqual(k.wait.topics, k.topics) || len(k.topics) == 0 {
			t.Fatalf("%s: wait topics = %v, want %v", k.name, k.wait.topics, k.topics)
		}
		if err := k.c.Close(); err != nil {
			t.Fatalf("%s: Close before Run = %v, want nil", k.name, err)
		}
	}
}

func TestRunCancelledDuringTheWaitStopsWithTheContextError(t *testing.T) {
	for _, k := range everyConstructor() {
		k.wait.probe = func(context.Context, []string, []string) (map[string]bool, error) { return nil, nil }
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()
		if err := k.c.Run(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s: Run cancelled during the wait = %v, want context.Canceled (the loop's own cancellation answer)", k.name, err)
		}
		if k.built() {
			t.Fatalf("%s: a reader was built although the topic never appeared", k.name)
		}
		if err := k.c.Close(); err != nil {
			t.Fatalf("%s: Close = %v, want nil", k.name, err)
		}
	}
}

func TestStructLiteralConsumersNeitherWaitNorBuildAReader(t *testing.T) {
	// The other unit tests build the consumer as a struct literal with an
	// injected reader: the wait is the zero value (no-op) and lazyReader is
	// never consulted.
	c := &Consumer{Name: "t", Topic: "t"}
	a := &AnalyticsConsumer{}
	if c.wait.await(context.Background()) != nil || c.lazy.built != nil || a.wait.await(context.Background()) != nil || a.lazy.built != nil {
		t.Fatal("a struct-literal consumer must neither wait nor build a reader")
	}
}

func TestMissingTopicsNamesOnlyTheAbsentOnes(t *testing.T) {
	got := missingTopics([]string{"a", "b"}, map[string]bool{"b": true})
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("missingTopics = %v, want [a]", got)
	}
}
