package main

// Tests for the change-spot flow: planSpotChange's validation and lookup
// logic, and the swap_spots wire format SwapSpot emits (verified against the
// live tenant on 2026-08-07: flat {"spot": "<id>"} body, not the
// {"data": {...}} shape the endpoint's OPTIONS docstring shows).

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// spotChangeFixture serves the minimal API surface the change-spot flow
// touches: one standard reservation (id 77) holding spot T-1 in class 900,
// whose layout has one other free treadmill (T-2), a free floor spot (F-1)
// and a taken one (F-2).
type spotChangeFixture struct {
	resJSON      map[string]any
	classJSON    map[string]any
	swapBodies   []string
	swapStatus   int
	swapResponse map[string]any
}

func fixtureSpot(id, name, typ string, primary, available bool) map[string]any {
	return map[string]any{
		"id": id, "name": name, "is_available": available,
		"spot_type": map[string]any{"id": "st-" + typ, "name": typ, "is_primary": primary},
	}
}

func newSpotChangeFixture(start time.Time) *spotChangeFixture {
	class := map[string]any{
		"id": "900", "name": "RUN x LIFT", "is_cancelled": false,
		"start_date": start.Format("2006-01-02"), "start_time": start.Format("15:04:05"),
		"start_datetime": start.Format(time.RFC3339),
		"location":       map[string]any{"id": "1001", "name": "Test Studio", "timezone": "America/Los_Angeles"},
	}
	detail := map[string]any{}
	maps.Copy(detail, class)
	detail["layout"] = map[string]any{
		"id": "L1", "name": "Test layout",
		"spots": []any{
			fixtureSpot("30072", "T-1", "Treadmill", true, false), // held by reservation 77
			fixtureSpot("30071", "T-2", "Treadmill", true, true),
			fixtureSpot("30099", "F-1", "Floor", false, true),
			fixtureSpot("30098", "F-2", "Floor", false, false),
		},
	}
	return &spotChangeFixture{
		resJSON: map[string]any{
			"id": "77", "reservation_type": "standard", "status": "pending",
			"spot":          fixtureSpot("30072", "T-1", "Treadmill", true, false),
			"class_session": class,
		},
		classJSON:  detail,
		swapStatus: http.StatusOK,
	}
}

func (f *spotChangeFixture) client(t *testing.T) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/customer/v1/me/reservations/77", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(f.resJSON)
	})
	mux.HandleFunc("GET /api/customer/v1/me/reservations", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"results": []any{f.resJSON}})
	})
	mux.HandleFunc("GET /api/customer/v1/classes/900", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(f.classJSON)
	})
	mux.HandleFunc("POST /api/customer/v1/me/reservations/77/swap_spots", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.swapBodies = append(f.swapBodies, strings.TrimSpace(string(b)))
		if f.swapStatus != http.StatusOK {
			w.WriteHeader(f.swapStatus)
			w.Write([]byte(`{"spot":["The spot that was requested does not exist."]}`))
			return
		}
		resp := f.swapResponse
		if resp == nil {
			resp = f.resJSON
		}
		json.NewEncoder(w).Encode(resp)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "test-client")
	c.Token = "test-token"
	return c
}

func TestPlanSpotChangeByName(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	plan, err := planSpotChange(f.client(t), "77", "", "t-2", nil, nil) // names are case-insensitive
	if err != nil {
		t.Fatal(err)
	}
	if plan.From.Name != "T-1" || plan.To.ID != "30071" || plan.To.Name != "T-2" {
		t.Fatalf("got from %s to %s (%s)", plan.From.Name, plan.To.Name, plan.To.ID)
	}
}

func TestPlanSpotChangeAutoPickPrefersPrimary(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	plan, err := planSpotChange(f.client(t), "77", "", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.To.ID != "30071" { // T-2: the only free primary spot beats free F-1
		t.Fatalf("auto-pick chose %s (%s), want T-2", plan.To.Name, plan.To.ID)
	}
}

func TestPlanSpotChangeByClassLookup(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	plan, err := planSpotChange(f.client(t), "", "900", "T-2", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Reservation.ID != "77" {
		t.Fatalf("lookup by class found reservation %s, want 77", plan.Reservation.ID)
	}
}

func TestPlanSpotChangeRejects(t *testing.T) {
	future := time.Now().Add(48 * time.Hour)
	cases := []struct {
		name    string
		start   time.Time
		mutate  func(*spotChangeFixture)
		spot    string
		wantErr string
	}{
		{"same spot", future, nil, "T-1", "already has spot T-1"},
		{"taken spot", future, nil, "F-2", "is taken"},
		{"unknown spot", future, nil, "X-9", `no spot named "X-9"`},
		{"started class", time.Now().Add(-time.Hour), nil, "T-2", "already started"},
		{"waitlist holds no spot", future, func(f *spotChangeFixture) {
			f.resJSON["spot"] = nil
			f.resJSON["reservation_type"] = "waitlist"
		}, "T-2", "holds no spot"},
		{"cancelled class", future, func(f *spotChangeFixture) {
			f.classJSON["is_cancelled"] = true
		}, "T-2", "cancelled"},
		{"no layout", future, func(f *spotChangeFixture) {
			f.classJSON["layout"] = map[string]any{"spots": []any{}}
		}, "T-2", "no spot layout"},
		{"no ids at all", future, nil, "", "need a reservation ID or a class ID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSpotChangeFixture(tc.start)
			if tc.mutate != nil {
				tc.mutate(f)
			}
			resID := "77"
			if tc.wantErr == "need a reservation ID or a class ID" {
				resID = ""
			}
			_, err := planSpotChange(f.client(t), resID, "", tc.spot, nil, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantErr)
			}
			if len(f.swapBodies) != 0 {
				t.Fatalf("planSpotChange must never call swap_spots, but sent %v", f.swapBodies)
			}
		})
	}
}

func TestSwapSpotWireFormat(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	f.swapResponse = map[string]any{
		"id": "77", "reservation_type": "standard", "status": "pending",
		"spot": fixtureSpot("30071", "T-2", "Treadmill", true, false),
	}
	res, err := f.client(t).SwapSpot("77", "30071")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.swapBodies) != 1 || f.swapBodies[0] != `{"spot":"30071"}` {
		t.Fatalf("swap_spots body = %v, want flat {\"spot\":\"30071\"}", f.swapBodies)
	}
	if res.Spot == nil || res.Spot.Name != "T-2" {
		t.Fatalf("updated reservation spot = %+v, want T-2", res.Spot)
	}
}

func TestSwapSpotValidationError(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	f.swapStatus = http.StatusUnprocessableEntity
	_, err := f.client(t).SwapSpot("77", "30071")
	if err == nil || !strings.Contains(err.Error(), "The spot that was requested does not exist") {
		t.Fatalf("got %v, want the flattened 422 validation message", err)
	}
}
