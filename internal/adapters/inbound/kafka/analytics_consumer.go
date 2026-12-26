package kafka

// The analytics projector's consumer (ADR 0012): it reads this context's OWN
// two topics (the integration topic and the analytics topic) with one reader
// under one fixed, env-supplied consumer group and folds the eight projected
// event types into the analytical model through report.Projection. It shares
// the at-least-once run loop of the domain consumers, with a different
// delivery policy:
//
//   - not a CloudEvents 1.0 message, or a CloudEvent of a type the projection
//     neither projects nor acknowledges: skipped and committed past, with a
//     sampled WARN;
//   - a projected type whose payload can never be projected (undecodable, the
//     subject is not the aggregate id, a required field missing) or that the
//     store deterministically rejects (report.ErrRejected: Postgres class 22
//     or 23): dead-lettered at once to AnalyticsDLQTopic, then committed past;
//   - any other failure is transient: the SAME message is retried forever
//     with capped exponential backoff and never dead-lettered, because a
//     database outage must not turn into silently missing analytics.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
)

const (
	// OwnEventsTopic is this context's integration topic and OwnAnalyticsTopic
	// its analytics-only topic (RoutePlanned): the projector's only sources (it
	// never reads a sibling's topic).
	OwnEventsTopic    = "retailnetwork.last-mile-delivery.events"
	OwnAnalyticsTopic = "retailnetwork.last-mile-delivery.analytics"
	// AnalyticsDLQTopic receives the projector's poison messages. It is not
	// "<topic>.dlq": those names belong to the sibling consumers of this
	// context's topics, whose dead letters must not mix with the projector's.
	AnalyticsDLQTopic = "retailnetwork.last-mile-delivery.analytics.dlq"
)

// OwnTopics is the projector's subscription: both of this context's topics.
func OwnTopics() []string { return []string{OwnEventsTopic, OwnAnalyticsTopic} }

// errUnknownType is the reason logged for a type the projection does not know.
// The type itself is producer-chosen text, so it is not repeated.
var errUnknownType = errors.New("unknown CloudEvents type")

// skipWarnEvery bounds the WARN lines for skipped messages: the first skip is
// logged, then at most one line per interval carrying the number suppressed.
func skipWarnEvery() time.Duration { return time.Minute }

// AnalyticsConsumer is the projector's consumer; see the file comment for the
// outcome of each message.
type AnalyticsConsumer struct {
	// Reader, when set, is used as-is (unit tests inject one); nil means Run
	// builds the real reader, after the topic wait (ADR 0023).
	Reader     Reader
	Projection report.Projection
	DLQ        DeadLetterWriter
	// Topic names the span of a message that carries no topic.
	Topic    string
	DLQTopic string
	Logger   *slog.Logger
	Retry    RetryPolicy
	// Now is the clock of the skip-warning sampler (time.Now when nil).
	Now func() time.Time

	skipMu sync.Mutex
	skips  *skipSampler
	sleep  sleepFunc // test hook; nil => real, ctx-cancellable sleep

	lazy lazyReader // builds the real reader after the wait
	wait topicWait  // ADR 0023: no group join before every topic exists
}

// NewAnalyticsConsumer constructs the consumer of topics (one reader, one
// group) under groupID (an env-configured value from the composition root,
// never a literal) writing its dead letters to dlqTopic. Nothing dials Kafka
// and no group joins here: Run builds the reader once every topic exists
// (ADR 0023).
func NewAnalyticsConsumer(brokers, topics []string, dlqTopic, groupID string, projection report.Projection, logger *slog.Logger) *AnalyticsConsumer {
	cfg := readerConfig(brokers, "", groupID)
	cfg.GroupTopics = topics
	topic := ""
	if len(topics) > 0 {
		topic = topics[0]
	}
	return &AnalyticsConsumer{
		lazy:       lazyReader{cfg: cfg},
		wait:       newTopicWait(brokers, topics, defaultLogger(logger)),
		Projection: projection,
		DLQ:        newDomainDLQWriter(brokers),
		Topic:      topic,
		DLQTopic:   dlqTopic,
		Logger:     defaultLogger(logger),
	}
}

// Run first waits for every topic to exist (ADR 0023), then builds the reader
// and joins the group; a cancellation during the wait ends Run with the context
// error. It consumes until ctx is cancelled or the reader fails. A transient
// failure is retried without a bound (maxAttempts is left at zero on purpose).
func (c *AnalyticsConsumer) Run(ctx context.Context) error {
	reader := c.Reader
	if reader == nil { // an injected Reader (unit tests) is used as-is: no wait
		if err := c.wait.await(ctx); err != nil {
			return err // only ever the context error: cancelled while waiting
		}
		reader = c.lazy.open()
	}
	loop := consumeLoop{
		reader: reader,
		handle: func(ctx context.Context, msg kafkago.Message) error {
			return processTraced(ctx, c.Topic, msg, func(ctx context.Context) error { return c.HandleMessage(ctx, msg) })
		},
		logger: defaultLogger(c.Logger),
		name:   "analytics consumer",
		retry:  c.Retry,
		sleep:  c.sleep,
	}
	return loop.run(ctx)
}

// Close releases the reader (the injected one, or the one Run built; none
// before Run is a no-op) and the dead-letter writer.
func (c *AnalyticsConsumer) Close() error {
	var err error
	if c.Reader != nil {
		err = c.Reader.Close()
	} else {
		err = c.lazy.close()
	}
	if c.DLQ != nil {
		err = errors.Join(err, c.DLQ.Close())
	}
	return err
}

// HandleMessage processes one message. A non-nil error is always transient
// (including a failed dead-letter write): the loop retries the message.
func (c *AnalyticsConsumer) HandleMessage(ctx context.Context, msg kafkago.Message) error {
	evt, err := cloudevents.Decode(msg.Value)
	if err != nil {
		c.skipped(ctx, msg, err)
		return nil
	}
	kind, projected := projectedKinds()[evt.Type()]
	if !projected {
		if !acknowledgedTypes()[evt.Type()] {
			c.skipped(ctx, msg, errUnknownType)
		}
		return nil
	}
	event, err := toEvent(kind, evt)
	if err != nil {
		//dlq:deterministic toEvent is a pure decode+validation of the event bytes (DataAs, subject and required-field checks; no ctx, no I/O), so cancellation cannot produce this error and the same bytes always fail
		return c.deadLetter(ctx, msg, fmt.Errorf("%w: %w", errBadPayload, err))
	}
	if _, err := c.Projection.Apply(ctx, event); err != nil {
		if errors.Is(err, report.ErrRejected) {
			//dlq:deterministic only report.ErrRejected reaches here (validation, SQLSTATE class 22/23); every other Apply error, cancellation included, is returned below as transient
			return c.deadLetter(ctx, msg, err)
		}
		return fmt.Errorf("analytics: project %s %s: %w", kind, evt.ID(), err)
	}
	return nil
}

// skipped logs a skipped message, sampled.
func (c *AnalyticsConsumer) skipped(ctx context.Context, msg kafkago.Message, cause error) {
	c.skipMu.Lock()
	if c.skips == nil {
		now := c.Now
		if now == nil {
			now = time.Now
		}
		c.skips = &skipSampler{every: skipWarnEvery(), now: now}
	}
	c.skipMu.Unlock()
	if emit, suppressed := c.skips.allow(); emit {
		defaultLogger(c.Logger).WarnContext(ctx, "analytics: skipping a message that is not a projected CloudEvent "+
			"(further skips are counted, not logged, until the next interval)",
			"error", errText(cause), "topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset,
			"suppressed_since_last_warning", suppressed)
	}
}

// deadLetter publishes the raw message to the DLQ with x-dlq-* headers, then
// lets the loop commit past it. A DLQ write failure is returned (transient: the
// loop retries the message), so a poison message is never lost.
func (c *AnalyticsConsumer) deadLetter(ctx context.Context, msg kafkago.Message, cause error) error {
	defaultLogger(c.Logger).ErrorContext(ctx, "analytics: dead-lettering a message that can never be projected",
		"error", errText(cause), "dlq_topic", c.DLQTopic, "topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset)
	trace.SpanFromContext(ctx).SetStatus(codes.Error, errText(cause))
	if err := publishDeadLetter(ctx, c.DLQ, c.DLQTopic, msg, cause); err != nil {
		return fmt.Errorf("analytics: publish to dead-letter topic %s: %w", c.DLQTopic, err)
	}
	return nil
}

// skipSampler lets the first call through, then at most one per interval,
// reporting how many were suppressed in between.
type skipSampler struct {
	mu         sync.Mutex
	every      time.Duration
	now        func() time.Time
	last       time.Time
	suppressed int64
}

func (s *skipSampler) allow() (emit bool, suppressed int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.last.IsZero() || now.Sub(s.last) >= s.every {
		suppressed, s.suppressed, s.last = s.suppressed, 0, now
		return true, suppressed
	}
	s.suppressed++
	return false, 0
}
