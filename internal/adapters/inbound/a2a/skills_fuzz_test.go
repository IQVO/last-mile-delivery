package a2a

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/last-mile-delivery/internal/adapters/outbound/memory"
	"github.com/claudioed/last-mile-delivery/internal/application/usecases"
	"github.com/claudioed/last-mile-delivery/internal/application/views"
	"github.com/claudioed/last-mile-delivery/internal/domain/partner"
	"github.com/claudioed/last-mile-delivery/internal/domain/route"
	"github.com/claudioed/last-mile-delivery/internal/domain/shared"
	"github.com/claudioed/last-mile-delivery/internal/domain/wave"
)

var fzT0 = time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)

// fzDeps is one delivery day over the in-memory repositories (the real use
// cases, no database): station node-ds-01 runs wave-1 on 2026-10-24 and route-1
// of partner dsp-1 carries TRK-1 and TRK-2. It is only read afterwards, so one
// copy serves every fuzz iteration.
func fzDeps(tb testing.TB) Deps {
	tb.Helper()
	store := memory.NewStore()
	d := usecases.Deps{
		Waves: store.Waves(), Routes: store.Routes(), Partners: store.Partners(), Histories: store.Histories(), Stations: store.Stations(),
		ServiceAreas: store.ServiceAreas(), PackageStops: store.PackageStops(), DeliveryPoints: store.DeliveryPoints(), Inbound: store.Inbound(), Holds: store.Holds(), Inbox: store.Inbox(),
		Outbox: store.Outbox(), UoW: store.UnitOfWork(), Clock: memory.NewClock(fzT0), IDs: &memory.SequentialIDs{},
	}
	ctx := context.Background()
	must := func(err error) {
		tb.Helper()
		if err != nil {
			tb.Fatal(err)
		}
	}
	must(d.Stations.Save(ctx, views.Station{NodeID: "node-ds-01", NodeType: views.DeliveryStation, RegionID: "region-se"}))
	must(usecases.NewInductOnArrival(d).Execute(ctx, usecases.LoadArrivedCommand{
		EventID: "e1", EventType: "LoadArrived", LoadID: "load-1", DepartureID: "dep-1", DestinationNodeID: "node-ds-01",
		NodeType: views.DeliveryStation, TrackingNumbers: []string{"TRK-1", "TRK-2"}, ArrivedAt: fzT0,
	}))
	_, err := usecases.NewScheduleWave(d).Execute(ctx, usecases.ScheduleWaveCommand{
		StationNodeID: "node-ds-01", ServiceDate: "2026-10-24",
		InductCutoffAt: fzT0.Add(2 * time.Hour), WindowStart: fzT0.Add(6 * time.Hour), WindowEnd: fzT0.Add(14 * time.Hour), StopCapacity: 5,
	})
	must(err)
	_, err = usecases.NewContractPartner(d).Execute(ctx, usecases.ContractPartnerCommand{StationNodeID: "node-ds-01", VanCapacity: 5})
	must(err)
	_, err = usecases.NewCloseInduction(d).Execute(ctx, wave.ID("wave-1"))
	must(err)
	_, err = usecases.NewPlanRoute(d).Execute(ctx, usecases.PlanRouteCommand{
		WaveID: wave.ID("wave-1"), DSPID: partner.ID("dsp-1"),
		Stops: []route.Stop{{No: 1, TrackingNumbers: []string{"TRK-1"}}, {No: 2, TrackingNumbers: []string{"TRK-2"}}},
	})
	must(err)
	return Deps{ListWaves: usecases.NewListWaves(d), GetRoute: usecases.NewGetRoute(d)}
}

// FuzzParseSkillRequestText: a text part holding any string never panics the
// request parser; an accepted request names a skill and came from valid JSON;
// a rejected one is a 400 malformed-skill-request problem and a zero request.
func FuzzParseSkillRequestText(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `{"skill":"list_waves","arguments":{"stationNodeId":"node-ds-01","serviceDate":"2026-10-24"}}`, `{"skill":""}`, `{"skill":"x"} {}`,
		`{"skill":"x","extra":1}`, `[]`, `null`, "\x00", `{"skill":"x"}}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		req, p := parseSkillRequest(ec)
		if p != nil {
			if p.Status != 400 || p.Type != "malformed-skill-request" || req.Skill != "" || req.Arguments != nil {
				t.Fatalf("rejected %q with %+v and a non-zero request %+v", text, p, req)
			}
			return
		}
		if req.Skill == "" || !json.Valid([]byte(text)) {
			t.Fatalf("accepted %q as %+v", text, req)
		}
	})
}

// FuzzSkillArguments: arbitrary argument bytes to either skill never panic and
// never end in an internal error: they come back as a result or as a 400
// (unusable arguments), 404 (unknown route) or 422 (a station or date that is
// not well formed) problem. Over a healthy store an unusable argument is never
// a 500.
func FuzzSkillArguments(f *testing.F) {
	deps := fzDeps(f)
	for _, s := range []string{
		``, `{}`, `{"stationNodeId":"node-ds-01","serviceDate":"2026-10-24"}`, `{"stationNodeId":"x","serviceDate":"2026-02-30"}`, `{"routeId":"route-1"}`,
		`{"routeId":"nope"}`, `{"routeId":1}`, `{"routeId":"a\u0000b"}`, `{"stationNodeId":null}`, `[]`, `{"x":1}`, `{}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		ctx := context.Background()
		if _, p := deps.listWaves(ctx, raw); p != nil && p.Status != 400 && p.Status != 422 {
			t.Fatalf("list_waves(%q) = %+v, want a result, 400 or 422", raw, p)
		}
		if _, p := deps.getRoute(ctx, raw); p != nil && p.Status != 400 && p.Status != 404 {
			t.Fatalf("get_route(%q) = %+v, want a result, 400 or 404", raw, p)
		}
	})
}

// FuzzAnswerTextPart: a whole delegation (any text in the first part) is always
// answered, never raised: the reply is one agent message with a data part and a
// text summary, whose envelope carries exactly one of a result and a problem.
func FuzzAnswerTextPart(f *testing.F) {
	deps := fzDeps(f)
	for _, s := range []string{
		``, `{"skill":"list_waves","arguments":{"stationNodeId":"node-ds-01","serviceDate":"2026-10-24"}}`, `{"skill":"get_route","arguments":{"routeId":"route-1"}}`,
		`{"skill":"get_route","arguments":{}}`, `{"skill":"nope"}`, `not json`, `{"skill":"list_waves","arguments":[]}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text))}
		msg, ok := answer(context.Background(), deps, ec).(*a2a.Message)
		if !ok || msg.Role != a2a.MessageRoleAgent || len(msg.Parts) != 2 {
			t.Fatalf("answer(%q) = %#v, want one agent message with a data and a text part", text, msg)
		}
		data, isData := msg.Parts[0].Content.(a2a.Data)
		if _, isText := msg.Parts[1].Content.(a2a.Text); !isData || !isText {
			t.Fatalf("answer(%q) parts are %T and %T", text, msg.Parts[0].Content, msg.Parts[1].Content)
		}
		raw, err := json.Marshal(data.Value)
		if err != nil {
			t.Fatalf("envelope does not marshal: %v", err)
		}
		var env struct {
			Data    map[string]any `json:"data"`
			Problem map[string]any `json:"problem"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatalf("envelope %s: %v", raw, err)
		}
		if hasData, hasProblem := len(env.Data) > 0, env.Problem != nil; hasData == hasProblem {
			t.Fatalf("answer(%q) envelope %s has data=%v problem=%v, want exactly one", text, raw, hasData, hasProblem)
		}
		if p := env.Problem; p != nil && strings.HasPrefix(p["type"].(string), "internal") {
			t.Fatalf("answer(%q) is an internal error over a healthy store: %v", text, p)
		}
	})
}

// FuzzListWavesArguments: the station and the date are matched exactly: a blank
// one is a 400, one that is not a well-formed id or a real YYYY-MM-DD date is a
// 422, any other pair answers with a list that is the one wave of the seeded
// day for that exact pair and empty for every other.
func FuzzListWavesArguments(f *testing.F) {
	deps := fzDeps(f)
	for _, s := range [][2]string{
		{"node-ds-01", "2026-10-24"}, {"node-ds-01", "2026-10-25"}, {"node-ds-02", "2026-10-24"}, {"NODE-DS-01", "2026-10-24"}, {"node-ds-01", "2026-2-4"},
		{"node-ds-01", "2026-02-30"}, {"", ""}, {" ", "2026-10-24"}, {"node-ds-01", " 2026-10-24"}, {"node ds", "2026-10-24"}, {"node-ds-01\x00", "2026-10-24"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, station, date string) {
		if !utf8.ValidString(station + date) {
			t.Skip() // JSON text is UTF-8; a client would have replaced the bytes
		}
		raw, err := json.Marshal(listWavesArgs{StationNodeID: station, ServiceDate: date})
		if err != nil {
			t.Skip()
		}
		got, p := deps.listWaves(context.Background(), raw)
		switch {
		case strings.TrimSpace(station) == "" || strings.TrimSpace(date) == "":
			fzWantProblem(t, p, 400, station, date)
		case !shared.ValidID(station) || !shared.ValidDate(date):
			fzWantProblem(t, p, 422, station, date)
		default:
			want := 0
			if station == "node-ds-01" && date == "2026-10-24" {
				want = 1
			}
			if p != nil || len(got.Items) != want || got.StationNodeID != station || got.ServiceDate != date {
				t.Fatalf("list_waves(%q, %q) = %+v, %+v, want %d wave(s) for exactly that pair", station, date, got, p, want)
			}
		}
	})
}

func fzWantProblem(t *testing.T, p *problem, status int, args ...string) {
	t.Helper()
	if p == nil || p.Status != status {
		t.Fatalf("list_waves(%q) = %+v, want a %d problem", args, p, status)
	}
}

// FuzzGetRouteID: a route id is matched exactly: only route-1 is found, a blank
// one is a 400 and every other string is a 404, never a 500.
func FuzzGetRouteID(f *testing.F) {
	deps := fzDeps(f)
	for _, s := range []string{"route-1", "Route-1", " route-1", "route-1 ", "route-2", "", " ", "\x00", "a/b", strings.Repeat("x", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, id string) {
		if !utf8.ValidString(id) {
			t.Skip()
		}
		raw, err := json.Marshal(getRouteArgs{RouteID: id})
		if err != nil {
			t.Skip()
		}
		got, p := deps.getRoute(context.Background(), raw)
		switch {
		case strings.TrimSpace(id) == "":
			if p == nil || p.Status != 400 {
				t.Fatalf("get_route(%q) = %+v, want a 400 problem", id, p)
			}
		case id == "route-1":
			if p != nil || got.RouteID != id || got.StopCount != 2 || len(got.Stops) != 2 {
				t.Fatalf("get_route(%q) = %+v, %+v, want the seeded route", id, got, p)
			}
		default:
			if p == nil || p.Status != 404 {
				t.Fatalf("get_route(%q) = %+v, %+v, want a 404 problem", id, got, p)
			}
		}
	})
}
