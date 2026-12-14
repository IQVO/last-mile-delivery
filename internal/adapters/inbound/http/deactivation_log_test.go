package http_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
)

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

// A deactivation is a normal outcome: its record is INFO, never WARN, and it
// names the released, skipped and untouched routes (ADR 0022).
func TestDeactivationIsLoggedAtInfoWithTheRouteLists(t *testing.T) {
	rec := &recorder{}
	prev := slog.Default()
	slog.SetDefault(slog.New(rec))
	t.Cleanup(func() { slog.SetDefault(prev) })
	a := newApp(t)
	if r := a.post("/partners", `{"stationNodeId":"node-ds-01","vanCapacity":3}`); r.Code != 201 {
		t.Fatalf("contract = %d %s", r.Code, r.Body)
	}
	if r := a.post("/partners/dsp-1/deactivations", ""); r.Code != 200 {
		t.Fatalf("deactivate = %d %s", r.Code, r.Body)
	}
	got, ok := rec.find("partner deactivated")
	if !ok {
		t.Fatal("no \"partner deactivated\" record")
	}
	if got.Level != slog.LevelInfo {
		t.Fatalf("level = %s, want INFO", got.Level)
	}
	attrs := map[string]bool{}
	got.Attrs(func(a slog.Attr) bool { attrs[a.Key] = true; return true })
	for _, k := range []string{"dspId", "releasedRoutes", "skippedRoutes", "untouchedRoutes"} {
		if !attrs[k] {
			t.Fatalf("attribute %s missing: %v", k, attrs)
		}
	}
}
