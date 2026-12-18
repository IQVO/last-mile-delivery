package http_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// fzWorld builds one delivery day over the in-memory service. In the running
// world (even phase) wave-1 is DISPATCHED with route-1 OUT_FOR_DELIVERY (TRK-1
// not yet attempted) and wave-2 is OPEN; in the planning world (odd phase)
// wave-1 is INDUCTION_CLOSED with TRK-1 and TRK-2 inducted, partner dsp-1 is
// contracted and no route exists yet. Between them every write route has a
// state in which a well-formed body is accepted.
func fzWorld(t *testing.T, phase uint8) *app {
	t.Helper()
	a := newApp(t)
	step := func(what string, r reply, code int) {
		t.Helper()
		if r.Code != code {
			t.Fatalf("%s = %d %s, want %d", what, r.Code, r.Body, code)
		}
	}
	small := `{"stationNodeId":"node-ds-01","serviceDate":"2026-10-24","inductCutoffAt":"2026-10-24T08:00:00Z","windowStart":"2026-10-24T12:00:00Z","windowEnd":"2026-10-24T20:00:00Z","stopCapacity":2}`
	step("schedule wave-1", a.post("/waves", small), http.StatusCreated)
	step("contract", a.post("/partners", `{"stationNodeId":"node-ds-01","vanCapacity":2}`), http.StatusCreated)
	a.arrive("e1", "TRK-1", "TRK-2")
	if phase%2 == 1 {
		step("close wave-1", a.post("/waves/wave-1/induction-closures", ""), http.StatusOK)
		return a
	}
	step("schedule wave-2", a.post("/waves", waveBodyJSON), http.StatusCreated)
	a.arrive("e2", "TRK-3")
	step("close wave-1", a.post("/waves/wave-1/induction-closures", ""), http.StatusOK)
	step("plan", a.post("/routes", `{"waveId":"wave-1","dspId":"dsp-1","stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]},{"stopNo":2,"trackingNumbers":["TRK-2"]}]}`), http.StatusCreated)
	step("dispatch", a.post("/waves/wave-1/dispatches", ""), http.StatusOK)
	step("start", a.post("/routes/route-1/starts", ""), http.StatusOK)
	return a
}

// fzKeyed sends one POST under a key no other request of the world used.
func (a *app) fzKeyed(path, body string) reply {
	a.n++
	return a.do(http.MethodPost, path, body, map[string]string{"Idempotency-Key": "fz-" + string(rune('a'+a.n%26)) + "-" + path + "-" + string(rune('a'+a.n/26%26))})
}

// FuzzWriteRequestBodies: any body sent to any state-changing route answers
// with a 2xx or a 4xx problem and never a 5xx: a 4xx is
// application/problem+json with a non-empty slug, a 2xx is JSON, and a refused
// write leaves the world exactly as it was (no row stored, no version moved, no
// outbox event).
func FuzzWriteRequestBodies(f *testing.F) {
	bodies := []string{
		`{}`, ``, `null`, `[]`, waveBodyJSON, `{"reason":"dock closed"}`, `{"costPerStopCents":100}`, `{"gCo2ePerStop":850}`,
		`{"waveId":"wave-1","dspId":"dsp-1","stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]},{"stopNo":2,"trackingNumbers":["TRK-2"]}]}`,
		`{"trackingNumber":"TRK-2","outcome":"DELIVERED","at":"2026-10-24T13:00:00Z"}`,
		`{"trackingNumber":"TRK-2","outcome":"FAILED","outcomeDetail":"NOT_HOME","failureReason":"nobody home","at":"2026-10-24T13:00:00Z"}`,
		`{"trackingNumber":"TRK-2","outcome":"COLLECTED","at":"2026-10-24T13:00:00Z"}`,
		`{"closedAt":"2026-10-24T15:00:00Z","reason":"van broke down"}`, `{"stationNodeId":"node-ds-01","vanCapacity":3}`,
		`{"a":1}`, `{}}`, `{"reason":"a\u0000b"}`, `{"costPerStopCents":-1}`, `{"stopCapacity":2147483648}`,
	}
	for i := range 15 {
		for _, b := range bodies {
			f.Add(uint8(i), uint8(i/2), []byte(b))
		}
	}
	f.Fuzz(func(t *testing.T, target, phase uint8, body []byte) {
		a := fzWorld(t, phase)
		paths := []string{
			"/waves", "/waves/wave-1/induction-closures", "/waves/wave-1/dispatches", "/waves/wave-2/cancellations", "/waves/wave-1/cost-declarations",
			"/waves/wave-2/emission-declarations", "/routes", "/routes/route-1/starts", "/routes/route-1/attempts", "/routes/route-1/closures", "/partners",
			"/partners/dsp-1/deactivations", "/waves/wave-1/cancellations", "/waves/wave-2/cost-declarations",
			"/waves/wave-2/induction-closures",
		}
		path := paths[int(target)%len(paths)]
		before := a.store.Counts()
		got := a.fzKeyed(path, string(body))
		switch {
		case got.Code >= 500:
			t.Fatalf("POST %s with %q answered %d %s", path, body, got.Code, got.Body)
		case got.Code >= 400:
			if got.Header.Get("Content-Type") != "application/problem+json" {
				t.Fatalf("POST %s with %q answered %d %q (%s), want problem+json", path, body, got.Code, got.Header.Get("Content-Type"), got.Body)
			}
			var p struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal([]byte(got.Body), &p); err != nil || p.Type == "" {
				t.Fatalf("POST %s with %q answered %d %s without a slug", path, body, got.Code, got.Body)
			}
			if after := a.store.Counts(); after != before {
				t.Fatalf("POST %s with %q was refused with %d but changed the world: %+v -> %+v", path, body, got.Code, before, after)
			}
		default:
			if !json.Valid([]byte(got.Body)) {
				t.Fatalf("POST %s with %q answered %d with invalid JSON %q", path, body, got.Code, got.Body)
			}
		}
	})
}
