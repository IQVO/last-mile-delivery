package report_test

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/last-mile-delivery/internal/analytics/report"
)

var propToday = time.Date(2026, 12, 19, 15, 4, 5, 0, time.UTC)

// propDay is a calendar day as an offset from propToday's date.
func propDay(offset int) time.Time {
	return time.Date(propToday.Year(), propToday.Month(), propToday.Day()+offset, 0, 0, 0, 0, time.UTC)
}

// TestParseRangeMatchesAReferenceProp compares ParseRange with a naive
// reference built from day counts: with both bounds given the range is
// accepted exactly when from <= to and it spans at most MaxDays days
// (boundaries 0, 1, MaxDays-1, MaxDays, MaxDays+1 drawn explicitly); an omitted
// `to` is today and an omitted `from` is DefaultDays-1 days before `to`; an
// accepted range is [from, to+1 day) and its FirstDay/LastDay read back the
// inputs; a refusal is a parameter error naming the broken rule.
func TestParseRangeMatchesAReferenceProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		to := rapid.IntRange(-800, 800).Draw(t, "to")
		span := rapid.SampledFrom([]int{0, 1, 2, 29, report.MaxDays() - 1, report.MaxDays(), report.MaxDays() + 1, -1, -2}).Draw(t, "span")
		from := to - span
		fromRaw, toRaw := propDay(from).Format("2006-01-02"), propDay(to).Format("2006-01-02")
		if rapid.IntRange(0, 4).Draw(t, "omitTo") == 0 {
			toRaw, to = "", 0
		}
		if rapid.IntRange(0, 4).Draw(t, "omitFrom") == 0 {
			fromRaw, from = "", to-(report.DefaultDays()-1)
		}
		var want error
		switch days := to - from + 1; {
		case from > to:
			want = report.ErrInvertedRange
		case days > report.MaxDays():
			want = report.ErrRangeTooLarge
		}
		got, err := report.ParseRange(fromRaw, toRaw, propToday)
		if want != nil {
			if !errors.Is(err, want) || !report.IsParameterError(err) || got != (report.Range{}) {
				t.Fatalf("ParseRange(%q, %q) = %+v, %v, want %v", fromRaw, toRaw, got, err, want)
			}
			return
		}
		wantRange := report.Range{From: propDay(from), To: propDay(to + 1)}
		if err != nil || got != wantRange {
			t.Fatalf("ParseRange(%q, %q) = %+v, %v, want %+v", fromRaw, toRaw, got, err, wantRange)
		}
		if got.FirstDay() != propDay(from).Format("2006-01-02") || got.LastDay() != propDay(to).Format("2006-01-02") {
			t.Fatalf("range %+v reads back %s..%s", got, got.FirstDay(), got.LastDay())
		}
	})
}

// TestRatioProp: Ratio is undefined (nil) exactly for a non-positive
// denominator, else num/den: multiplying back gives num, and a larger
// numerator never gives a smaller ratio (metamorphic, same denominator).
func TestRatioProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		num := rapid.IntRange(0, 1_000_000).Draw(t, "num")
		den := rapid.OneOf(rapid.IntRange(-3, 3), rapid.IntRange(1, 1_000_000)).Draw(t, "den")
		got := report.Ratio(float64(num), den)
		if den <= 0 {
			if got != nil {
				t.Fatalf("Ratio(%d, %d) = %v, want nil", num, den, *got)
			}
			return
		}
		if got == nil || *got*float64(den) < float64(num)-1e-6 || *got*float64(den) > float64(num)+1e-6 {
			t.Fatalf("Ratio(%d, %d) = %v", num, den, got)
		}
		if more := report.Ratio(float64(num+1), den); *more <= *got {
			t.Fatalf("Ratio(%d, %d) = %v is not above Ratio(%d, %d) = %v", num+1, den, *more, num, den, *got)
		}
	})
}

// TestComputeFreshnessProp: no projected event means no freshness; otherwise
// AsOf is the same instant in UTC and the lag is now - asOf in seconds, never
// negative (a clock behind the projection reads 0).
func TestComputeFreshnessProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		if rapid.IntRange(0, 5).Draw(t, "none") == 0 {
			if got := report.ComputeFreshness(nil, propToday); got.AsOf != nil || got.LagSeconds != nil {
				t.Fatalf("freshness of nothing is %+v", got)
			}
			return
		}
		lag := rapid.SampledFrom([]int{-3600, -1, 0, 1, 59, 86400}).Draw(t, "lag")
		asOf := propToday.Add(-time.Duration(lag) * time.Second).In(time.FixedZone("BRT", -3*3600))
		got := report.ComputeFreshness(&asOf, propToday)
		if got.AsOf == nil || got.LagSeconds == nil || !got.AsOf.Equal(asOf) || got.AsOf.Location() != time.UTC || *got.LagSeconds != float64(max(lag, 0)) {
			t.Fatalf("freshness of %v at %v is %+v", asOf, propToday, got)
		}
	})
}

// FuzzParseRange: any pair of query strings never panics ParseRange; a
// refusal is a parameter error, an accepted range starts on a day boundary,
// spans 1 to MaxDays days, and reads back every bound that was given.
func FuzzParseRange(f *testing.F) {
	for _, s := range [][2]string{{"", ""}, {"2026-01-01", "2026-01-31"}, {"2026-02-30", ""}, {"", "2026-13-01"}, {"2025-01-01", "2026-01-02"}, {"2026-01-02", "2026-01-01"}, {"+2026-01-01", "2026-1-1"}} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, from, to string) {
		r, err := report.ParseRange(from, to, propToday)
		if err != nil {
			if !report.IsParameterError(err) {
				t.Fatalf("ParseRange(%q, %q) refused with %v, not a parameter error", from, to, err)
			}
			return
		}
		days := int(r.To.Sub(r.From) / (24 * time.Hour))
		if !r.From.Equal(r.From.Truncate(24*time.Hour)) || days < 1 || days > report.MaxDays() || r.To.Sub(r.From)%(24*time.Hour) != 0 {
			t.Fatalf("ParseRange(%q, %q) = %+v (%d days)", from, to, r, days)
		}
		if (from != "" && r.FirstDay() != from) || (to != "" && r.LastDay() != to) {
			t.Fatalf("ParseRange(%q, %q) reads back %s..%s", from, to, r.FirstDay(), r.LastDay())
		}
	})
}
