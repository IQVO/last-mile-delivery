package http_test

import (
	"strings"
	"testing"
)

// The request rules of the offer routes (ADR 0025).
func TestOfferRouteRequestRules(t *testing.T) {
	a := wavePlanningApp(t)
	a.post("/routes", `{"waveId":"wave-1",`+oneStopJSON("TRK-1")+`}`)
	for name, c := range map[string]struct {
		path, body string
		code       int
		slug       string
	}{
		"no candidates":   {"/routes/route-1/offers", `{}`, 422, "validation-failed"},
		"repeated":        {"/routes/route-1/offers", `{"rankedDspIds":["dsp-1","dsp-1"]}`, 422, "validation-failed"},
		"short ttl":       {"/routes/route-1/offers", `{"rankedDspIds":["dsp-1"],"offerTtlSeconds":59}`, 422, "validation-failed"},
		"zero ttl":        {"/routes/route-1/offers", `{"rankedDspIds":["dsp-1"],"offerTtlSeconds":0}`, 422, "validation-failed"},
		"overflowing ttl": {"/routes/route-1/offers", `{"rankedDspIds":["dsp-1"],"offerTtlSeconds":18446744074}`, 422, "validation-failed"},
		"amount":          {"/routes/route-1/offers", `{"rankedDspIds":["dsp-1"],"amountCents":1}`, 422, "validation-failed"},
		"unknown partner": {"/routes/route-1/offers", `{"rankedDspIds":["dsp-9"]}`, 404, "not-found"},
		"unknown route":   {"/routes/route-9/offers", `{"rankedDspIds":["dsp-1"]}`, 404, "not-found"},
		"unknown offer":   {"/routes/route-1/offers/offer-9/acceptances", "", 404, "not-found"},
		"unknown decline": {"/routes/route-1/offers/offer-9/declines", "", 404, "not-found"},
	} {
		if r := a.post(c.path, c.body); r.Code != c.code || r.slug(t) != c.slug {
			t.Errorf("%s = %d %s", name, r.Code, r.Body)
		}
	}
}

// A repeated acceptance under one key replays; a route never offered keeps its
// bytes (no offers field).
func TestAcceptOfferIsKeyed(t *testing.T) {
	a := wavePlanningApp(t)
	open := a.post("/routes", `{"waveId":"wave-1",`+oneStopJSON("TRK-1")+`}`)
	if strings.Contains(open.Body, "offers") {
		t.Fatalf("unoffered route = %s", open.Body)
	}
	a.post("/routes/route-1/offers", `{"rankedDspIds":["dsp-1"]}`)
	key := map[string]string{"Idempotency-Key": "accept-1"}
	first := a.do("POST", "/routes/route-1/offers/offer-1/acceptances", "", key)
	second := a.do("POST", "/routes/route-1/offers/offer-1/acceptances", "", key)
	if first.Code != 200 || second.Body != first.Body || second.Header.Get("Idempotency-Replayed") != "true" {
		t.Fatalf("first = %d %s, second = %d %s", first.Code, first.Body, second.Code, second.Body)
	}
}
