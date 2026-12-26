package kafka

import (
	"errors"
	"strings"

	"github.com/claudioed/last-mile-delivery/internal/application/errdesc"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/last-mile-delivery/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

// errText is what a log line or a span may say about err. A decode or
// validation error quotes the payload (a timestamp, an id, a number), and so
// does a Postgres data error, so those are reduced to a fixed reason; the full
// cause stays in the dead letter's x-dlq-error header, next to the payload.
func errText(err error) string {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, cloudevents.ErrNotCloudEvent):
		return "not a CloudEvents 1.0 message"
	case errors.Is(err, errBadPayload):
		return "malformed event payload"
	case errors.Is(err, shared.ErrValidation), errors.Is(err, report.ErrInvalidEvent):
		return "event failed validation"
	case errors.As(err, &pgErr):
		return "postgres error, SQLSTATE " + pgErr.Code
	case errors.Is(err, report.ErrRejected):
		return "event rejected by the analytical store"
	default:
		return sanitizeErr(err)
	}
}

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line.

// sanitizeLog strips CR and LF from s before it is logged.
func sanitizeLog(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
}

// sanitizeErr is sanitizeLog for an error's text ("" for a nil error).
func sanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	return sanitizeLog(errdesc.Safe(err))
}
