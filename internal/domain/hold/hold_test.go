package hold_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/last-mile-delivery/internal/domain/hold"
)

var now = time.Date(2026, 10, 24, 6, 0, 0, 0, time.UTC)

func request() hold.Request {
	return hold.Request{ChangeID: "c-1", OrderID: "o-1", GroupNo: 1, AssignmentID: "a-1", NotBeforeDate: "2026-10-26", TrackingNumbers: []string{"TRK-1"}}
}

func TestNormalize(t *testing.T) {
	r := request()
	r.TrackingNumbers = []string{"TRK-1", "", "bad id", "TRK-1", "TRK-2"}
	got, ok := hold.Normalize(r)
	if !ok || !reflect.DeepEqual(got.TrackingNumbers, []string{"TRK-1", "TRK-2"}) {
		t.Fatalf("got %v %v", got.TrackingNumbers, ok)
	}
	for name, broken := range map[string]func(*hold.Request){
		"changeId":     func(r *hold.Request) { r.ChangeID = "" },
		"orderId":      func(r *hold.Request) { r.OrderID = " " },
		"assignmentId": func(r *hold.Request) { r.AssignmentID = "" },
		"group zero":   func(r *hold.Request) { r.GroupNo = 0 },
		"group huge":   func(r *hold.Request) { r.GroupNo = 2147483648 },
		"date":         func(r *hold.Request) { r.NotBeforeDate = "2026-13-01" },
	} {
		bad := request()
		broken(&bad)
		if _, ok := hold.Normalize(bad); ok {
			t.Errorf("%s: accepted", name)
		}
	}
	edge := request()
	edge.GroupNo = 2147483647
	if _, ok := hold.Normalize(edge); !ok {
		t.Error("the largest group number was refused")
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name    string
		arrived bool
		today   string
		reason  string
	}{
		{"before the date", false, "2026-10-24", ""},
		{"on the date", false, "2026-10-26", ""},
		{"after the date", false, "2026-10-27", hold.ReasonDatePassed},
		{"arrived", true, "2026-10-24", hold.ReasonAlreadyAtStation},
		{"arrived and late", true, "2026-10-27", hold.ReasonAlreadyAtStation},
	}
	for _, c := range cases {
		h, ev := hold.Decide(request(), c.arrived, c.today, now)
		if ev.SubjectID() != "a-1" || ev.Entity() != "deliveryhold" || ev.AggregateVersion() != 1 || !ev.OccurredAt().Equal(now) {
			t.Fatalf("%s: event %+v", c.name, ev)
		}
		if c.reason == "" {
			want := &hold.Hold{AssignmentID: "a-1", ChangeID: "c-1", NotBeforeDate: "2026-10-26", TrackingNumbers: []string{"TRK-1"}}
			if !reflect.DeepEqual(h, want) || ev.EventName() != "DeliveryHoldAccepted" {
				t.Fatalf("%s: %+v %s", c.name, h, ev.EventName())
			}
			continue
		}
		refused, ok := ev.(hold.DeliveryHoldRefused)
		if h != nil || !ok || refused.Reason != c.reason || ev.EventName() != "DeliveryHoldRefused" {
			t.Fatalf("%s: %+v %+v", c.name, h, ev)
		}
	}
}

func TestLocalDate(t *testing.T) {
	at := time.Date(2026, 10, 24, 11, 0, 0, 0, time.UTC)
	for zone, want := range map[string]string{
		"": "2026-10-23", "Not/AZone": "2026-10-23", "UTC": "2026-10-24", "Pacific/Kiritimati": "2026-10-25",
	} {
		if got := hold.LocalDate(at, zone); got != want {
			t.Errorf("%q = %s, want %s", zone, got, want)
		}
	}
}
