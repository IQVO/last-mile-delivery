package shared

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

var propIDShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

// TestValidIDMatchesItsShapeProp: ValidID accepts exactly the documented shape
// (1 to MaxID characters of A-Z a-z 0-9 . _ : -, starting with a letter or a
// digit), for strings drawn from the id alphabet, near-misses of it and bytes.
func TestValidIDMatchesItsShapeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.OneOf(
			rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9._:-]{0,70}`),
			rapid.StringMatching(`[A-Za-z0-9._:/ \\-]{0,8}`),
			rapid.Custom(func(t *rapid.T) string {
				return strings.Repeat("a", rapid.IntRange(MaxID-3, MaxID+3).Draw(t, "length"))
			}),
			rapid.String(),
		).Draw(t, "s")
		if got, want := ValidID(s), propIDShape.MatchString(s); got != want {
			t.Fatalf("ValidID(%q) = %v, the shape says %v", s, got, want)
		}
	})
}

// TestValidTextNProp: free text is accepted exactly when it is non-blank,
// trimmed, control-free and within the limit counted in characters: a text built
// to satisfy the rules is accepted, and each rule broken on its own refuses it.
func TestValidTextNProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		limit := rapid.IntRange(1, 40).Draw(t, "limit")
		core := rapid.StringMatching(`[A-Za-z0-9éç语 .,-]{0,60}`).Draw(t, "core")
		text := strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, core))
		runes := []rune(text)
		if len(runes) > limit {
			text = strings.TrimSpace(string(runes[:limit]))
		}
		if text != "" && !ValidTextN(text, limit) {
			t.Fatalf("ValidTextN(%q, %d) refuses a trimmed, control-free text within the limit", text, limit)
		}
		if text == "" {
			return
		}
		for name, broken := range map[string]string{
			"leading space":  " " + text,
			"trailing space": text + " ",
			"control":        text + "\x00",
			"tab inside":     text + "\ta",
			"delete":         "a\x7f" + text,
			"over the limit": strings.Repeat("é", limit+1),
			"blank":          strings.Repeat(" ", limit),
			"empty":          "",
		} {
			if ValidTextN(broken, limit) {
				t.Fatalf("ValidTextN(%q, %d) accepts %s", broken, limit, name)
			}
		}
		if !ValidTextN(strings.Repeat("é", limit), limit) {
			t.Fatalf("ValidTextN refuses %d characters under a limit of %d (characters, not bytes)", limit, limit)
		}
	})
}

// TestValidDateProp: a date is valid exactly when it is a real calendar day
// written YYYY-MM-DD: every real day formats to a valid date, and the same day
// with a rolled-over month or day, without padding or with another separator is
// refused.
func TestValidDateProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		d := time.Date(rapid.IntRange(1, 9999).Draw(t, "year"), time.Month(rapid.IntRange(1, 12).Draw(t, "month")), rapid.IntRange(1, 28).Draw(t, "day"), 0, 0, 0, 0, time.UTC)
		iso := d.Format("2006-01-02")
		if !ValidDate(iso) {
			t.Fatalf("ValidDate(%q) refuses a real day", iso)
		}
		y, m, day := d.Year(), int(d.Month()), d.Day()
		for name, broken := range map[string]string{
			"day 32":       fmt.Sprintf("%04d-%02d-32", y, m),
			"month 13":     fmt.Sprintf("%04d-13-%02d", y, day),
			"unpadded":     fmt.Sprintf("%d-%d-%d", y, m, day),
			"slashes":      fmt.Sprintf("%04d/%02d/%02d", y, m, day),
			"day 0":        fmt.Sprintf("%04d-%02d-00", y, m),
			"trailing":     iso + " ",
			"with time":    iso + "T00:00:00Z",
			"february 30":  fmt.Sprintf("%04d-02-30", y),
			"empty":        "",
			"day first":    fmt.Sprintf("%02d-%02d-%04d", day, m, y),
			"plus year":    "+" + iso,
			"unicode digs": strings.Replace(iso, "0", "٠", 1),
		} {
			if broken != iso && ValidDate(broken) {
				t.Fatalf("ValidDate(%q) accepts %s", broken, name)
			}
		}
	})
}

// FuzzValidatorsNeverPanic: the id, text, stop key and date validators never
// panic on any string; ValidID agrees with its shape, a valid stop key is a
// valid text of at most MaxStopKey characters, and a valid date reads back to
// the same string.
func FuzzValidatorsNeverPanic(f *testing.F) {
	for _, s := range []string{"", "TRK-1", "-lead", "a b", "2026-10-24", "2026-02-30", "2026-1-4", "é", "\x00", " pad ", strings.Repeat("x", MaxID+1)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got, want := ValidID(s), propIDShape.MatchString(s); got != want {
			t.Fatalf("ValidID(%q) = %v, the shape says %v", s, got, want)
		}
		if ValidStopKey(s) != ValidTextN(s, MaxStopKey) || ValidText(s) != ValidTextN(s, MaxText) {
			t.Fatalf("ValidStopKey/ValidText disagree with ValidTextN for %q", s)
		}
		if ValidDate(s) {
			if d, err := time.Parse("2006-01-02", s); err != nil || d.Format("2006-01-02") != s {
				t.Fatalf("ValidDate(%q) accepted a date that does not read back", s)
			}
		}
	})
}
