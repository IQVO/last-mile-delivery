package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
)

var fzTools = []string{"list_waves", "get_wave_stops", "get_route", "no_such_tool"}

// FuzzToolCallRawArguments: any JSON arguments to any tool name never panic the
// server and never poison the session: a well-formed call afterwards still
// answers from the seeded world.
func FuzzToolCallRawArguments(f *testing.F) {
	for i, s := range []string{
		`{}`, `{"stationNodeId":"node-ds-01","serviceDate":"2026-10-24"}`, `{"waveId":"wave-1"}`, `{"routeId":"route-1"}`, `{"routeId":1}`,
		`{"serviceDate":1e999}`, `[]`, `null`, `"x"`, `{"routeId":null,"unknown":true}`, `{"waveId":"a\u0000b"}`,
	} {
		f.Add(uint8(i), []byte(s))
	}
	f.Fuzz(func(t *testing.T, toolIdx uint8, args []byte) {
		if !json.Valid(args) {
			t.Skip()
		}
		h := withRoute(t)
		_, _ = h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: fzTools[int(toolIdx)%len(fzTools)], Arguments: json.RawMessage(args)})
		if got := h.ok(t, "get_route", map[string]any{"routeId": "route-1"}); got["routeId"] != "route-1" {
			t.Fatalf("the session answers %v after a fuzzed call", got)
		}
	})
}

// FuzzListWavesArguments: the station and the date are matched exactly: one
// that is not a well-formed id or a real YYYY-MM-DD date is refused as
// validation-failed (a tool error, never a transport error); any other pair
// answers with the one wave of the seeded day for exactly that pair and with an
// empty list for every other.
func FuzzListWavesArguments(f *testing.F) {
	for _, s := range [][2]string{
		{"node-ds-01", "2026-10-24"}, {"node-ds-01", "2026-10-25"}, {"node-ds-02", "2026-10-24"}, {"NODE-DS-01", "2026-10-24"}, {"node-ds-01", "2026-2-4"},
		{"node-ds-01", "2026-02-30"}, {"", ""}, {" ", "2026-10-24"}, {"node-ds-01", " 2026-10-24"}, {"node ds", "2026-10-24"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, station, date string) {
		if !utf8.ValidString(station + date) {
			t.Skip() // JSON text is UTF-8; a client would have replaced the bytes
		}
		h := withWave(t)
		args := map[string]any{"stationNodeId": station, "serviceDate": date}
		if !shared.ValidID(station) || !shared.ValidDate(date) {
			failWith(t, h.session, "list_waves", args, "validation-failed")
			return
		}
		items := h.ok(t, "list_waves", args)["items"].([]any)
		want := 0
		if station == "node-ds-01" && date == "2026-10-24" {
			want = 1
		}
		if len(items) != want {
			t.Fatalf("list_waves(%q, %q) returned %d waves, want %d", station, date, len(items), want)
		}
		for _, it := range items {
			if w := it.(map[string]any); w["stationNodeId"] != station || w["serviceDate"] != date {
				t.Fatalf("list_waves(%q, %q) returned %v", station, date, w)
			}
		}
	})
}

// FuzzGetRouteID: a route id is matched exactly: only route-1 is found, every
// other string is a not-found tool error, never a transport error.
func FuzzGetRouteID(f *testing.F) {
	for _, s := range []string{"", "route-1", "Route-1", " route-1", "\x00", "a/b", "\u00e9", strings.Repeat("x", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if !utf8.ValidString(id) {
			t.Skip()
		}
		h := withRoute(t)
		if id == "route-1" {
			if got := h.ok(t, "get_route", map[string]any{"routeId": id}); got["routeId"] != id || got["stopCount"] != float64(2) {
				t.Fatalf("get_route(%q) = %v", id, got)
			}
			return
		}
		failWith(t, h.session, "get_route", map[string]any{"routeId": id}, "not-found")
	})
}

// FuzzGetWaveStopsID: a wave id is matched exactly: only wave-1 is found (and
// lists its two stops, one per stop key), every other string is a not-found tool error.
func FuzzGetWaveStopsID(f *testing.F) {
	for _, s := range []string{"", "wave-1", "Wave-1", "wave-1 ", "wave-2", "\x00", "a/b", "\u00e9"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if !utf8.ValidString(id) {
			t.Skip()
		}
		h := withWave(t)
		if id == "wave-1" {
			items := h.ok(t, "get_wave_stops", map[string]any{"waveId": id})["items"].([]any)
			if len(items) != 2 || items[0].(map[string]any)["stopKey"] != "stop-se-1" || items[1].(map[string]any)["stopKey"] != "stop-se-2" {
				t.Fatalf("get_wave_stops(%q) = %v, want the two seeded stops in induction order", id, items)
			}
			return
		}
		failWith(t, h.session, "get_wave_stops", map[string]any{"waveId": id}, "not-found")
	})
}
