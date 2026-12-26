package http_test

import (
	"testing"
)

// wavePlanningApp is a closed wave with two packages and one partner.
func wavePlanningApp(t *testing.T) *app {
	t.Helper()
	a := newApp(t)
	a.post("/waves", waveBodyJSON)
	a.post("/partners", `{"stationNodeId":"node-ds-01","vanCapacity":2}`)
	a.arrive("e1", "TRK-1", "TRK-2")
	a.post("/waves/wave-1/induction-closures", "")
	return a
}

func oneStopJSON(tn string) string {
	return `"stops":[{"stopNo":1,"trackingNumbers":["` + tn + `"]}]`
}

// A dspId that is sent but blank, null or of the wrong type must not plan an
// UNASSIGNED route (ADR 0025).
func TestPlanRouteRefusesASentUnusableDSPID(t *testing.T) {
	a := wavePlanningApp(t)
	for name, dsp := range map[string]string{"blank": `""`, "null": `null`} {
		if r := a.post("/routes", `{"waveId":"wave-1","dspId":`+dsp+`,`+oneStopJSON("TRK-1")+`}`); r.Code != 404 || r.slug(t) != "not-found" {
			t.Fatalf("%s dspId = %d %s, want 404 not-found", name, r.Code, r.Body)
		}
	}
	if r := a.post("/routes", `{"waveId":"wave-1","dspId":7,`+oneStopJSON("TRK-1")+`}`); r.Code != 422 || r.slug(t) != "validation-failed" {
		t.Fatalf("numeric dspId = %d %s", r.Code, r.Body)
	}
}

// The bytes of a direct-partner answer must not change with ADR 0025; an
// omitted dspId plans an UNASSIGNED route that cannot be driven.
func TestPlanRouteWithAndWithoutAPartner(t *testing.T) {
	a := wavePlanningApp(t)
	direct := a.post("/routes", `{"waveId":"wave-1","dspId":"dsp-1",`+oneStopJSON("TRK-1")+`}`)
	const wantDirect = `{"routeId":"route-1","waveId":"wave-1","dspId":"dsp-1","stationNodeId":"node-ds-01","state":"PLANNED","stopCount":1,"stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]}],"attempts":[]}` + "\n"
	if direct.Code != 201 || direct.Body != wantDirect {
		t.Fatalf("direct = %d %q", direct.Code, direct.Body)
	}

	open := a.post("/routes", `{"waveId":"wave-1",`+oneStopJSON("TRK-2")+`}`)
	const wantOpen = `{"routeId":"route-2","waveId":"wave-1","stationNodeId":"node-ds-01","state":"UNASSIGNED","stopCount":1,"stops":[{"stopNo":1,"trackingNumbers":["TRK-2"]}],"attempts":[]}` + "\n"
	if open.Code != 201 || open.Body != wantOpen {
		t.Fatalf("unassigned = %d %q", open.Code, open.Body)
	}

	a.post("/waves/wave-1/dispatches", "")
	refused := map[string]struct{ path, body, slug string }{
		"start":   {"/routes/route-2/starts", "", "illegal-transition"},
		"attempt": {"/routes/route-2/attempts", `{"trackingNumber":"TRK-2","outcome":"DELIVERED","at":"2026-10-24T13:00:00Z"}`, "route-not-started"},
		"close":   {"/routes/route-2/closures", `{"closedAt":"2026-10-24T15:00:00Z","reason":"x"}`, "illegal-transition"},
	}
	for name, c := range refused {
		if r := a.post(c.path, c.body); r.Code != 409 || r.slug(t) != c.slug {
			t.Fatalf("%s on unassigned = %d %s", name, r.Code, r.Body)
		}
	}
}
