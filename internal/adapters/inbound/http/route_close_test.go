package http_test

import (
	"strings"
	"testing"
)

// routeHalfDelivered returns an app whose route-1 (TRK-1, TRK-2) is OUT_FOR_DELIVERY
// and has TRK-1 delivered.
func routeHalfDelivered(t *testing.T) *app {
	t.Helper()
	a := newApp(t)
	a.post("/waves", waveBodyJSON)
	a.post("/partners", `{"stationNodeId":"node-ds-01","vanCapacity":2}`)
	a.arrive("e1", "TRK-1", "TRK-2")
	a.post("/waves/wave-1/induction-closures", "")
	expect(t, "plan", a.post("/routes", `{"waveId":"wave-1","dspId":"dsp-1","stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]},{"stopNo":2,"trackingNumbers":["TRK-2"]}]}`), 201, nil)
	a.post("/waves/wave-1/dispatches", "")
	expect(t, "start", a.post("/routes/route-1/starts", ""), 200, nil)
	expect(t, "deliver", a.post("/routes/route-1/attempts", `{"trackingNumber":"TRK-1","outcome":"DELIVERED","at":"2026-10-24T13:00:00Z"}`), 201, nil)
	return a
}

func TestCloseRouteThroughHTTPClosesTheRouteAndCompletesTheWave(t *testing.T) {
	a := routeHalfDelivered(t)
	closed := expect(t, "close", a.post("/routes/route-1/closures", `{"closedAt":"2026-10-24T15:00:00Z","reason":"van broke down"}`), 200, map[string]any{"state": "CLOSED"})
	if strings.Contains(closed.Body, "NOT_ATTEMPTED") || strings.Count(closed.Body, `"trackingNumber"`) != 1 {
		t.Fatalf("closed route body leaks the internal outcome or drops the kept attempt: %s", closed.Body)
	}
	list := a.get("/waves?stationNodeId=node-ds-01&serviceDate=2026-10-24")
	if !strings.Contains(list.Body, `"waveId":"wave-1"`) || !strings.Contains(list.Body, `"state":"COMPLETED"`) {
		t.Fatalf("the wave of the closed route did not complete: %s", list.Body)
	}
	again := expect(t, "close twice", a.post("/routes/route-1/closures", `{"closedAt":"2026-10-24T15:00:00Z","reason":"van broke down"}`), 409, nil)
	if again.slug(t) != "illegal-transition" {
		t.Fatalf("close twice: %s", again.Body)
	}
}

func TestCloseRouteThroughHTTPRefusesABadRequestAndAnUnknownRoute(t *testing.T) {
	a := routeHalfDelivered(t)
	for name, body := range map[string]string{
		"no reason":   `{"closedAt":"2026-10-24T15:00:00Z","reason":"  "}`,
		"long reason": `{"closedAt":"2026-10-24T15:00:00Z","reason":"` + strings.Repeat("x", 201) + `"}`,
		"no closedAt": `{"reason":"van broke down"}`,
		"unknown key": `{"closedAt":"2026-10-24T15:00:00Z","reason":"x","outcome":"FAILED"}`,
	} {
		if r := a.post("/routes/route-1/closures", body); r.Code != 422 || r.slug(t) != "validation-failed" {
			t.Fatalf("%s = %d %s", name, r.Code, r.Body)
		}
	}
	if r := a.post("/routes/nope/closures", `{"closedAt":"2026-10-24T15:00:00Z","reason":"x"}`); r.Code != 404 || r.slug(t) != "not-found" {
		t.Fatalf("unknown route = %d %s", r.Code, r.Body)
	}
	expect(t, "still open", a.get("/routes/route-1"), 200, map[string]any{"state": "OUT_FOR_DELIVERY"})
}
