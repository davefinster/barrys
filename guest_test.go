package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Spots the account booked for a guest: the reservation carries
// is_booked_for_me=false, and its class is_user_guest_reserved=true with
// is_user_reserved=false. Every output has to say so, or an agent reading
// list_reservations reports the guest's spot as the user's own, and one
// reading get_schedule reports the user as not booked there at all.

func boolp(b bool) *bool { return &b }

func TestReservationForGuest(t *testing.T) {
	for _, tc := range []struct {
		forMe *bool
		want  bool
	}{
		{nil, false}, // field absent: the account's own
		{boolp(true), false},
		{boolp(false), true},
	} {
		r := Reservation{ID: "1", IsBookedForMe: tc.forMe}
		if got := r.ForGuest(); got != tc.want {
			t.Errorf("IsBookedForMe %v: ForGuest() = %v, want %v", tc.forMe, got, tc.want)
		}
		if got := toJSONReservation(r).ForGuest; got != tc.want {
			t.Errorf("IsBookedForMe %v: jsonReservation.ForGuest = %v, want %v", tc.forMe, got, tc.want)
		}
	}
}

func TestJSONOmitsGuestFieldsUnlessSet(t *testing.T) {
	own, _ := json.Marshal(toJSONReservation(Reservation{ID: "1", IsBookedForMe: boolp(true)}))
	if strings.Contains(string(own), "for_guest") {
		t.Errorf("own reservation JSON carries for_guest: %s", own)
	}
	guest, _ := json.Marshal(toJSONReservation(Reservation{ID: "2", IsBookedForMe: boolp(false)}))
	if !strings.Contains(string(guest), `"for_guest":true`) {
		t.Errorf("guest reservation JSON lacks for_guest: %s", guest)
	}

	cl, _ := json.Marshal(toJSONClass(Class{ID: "900", IsUserGuestReserved: true}))
	if !strings.Contains(string(cl), `"guest_reserved":true`) || !strings.Contains(string(cl), `"reserved":false`) {
		t.Errorf("guest-reserved class JSON: %s", cl)
	}
	plain, _ := json.Marshal(toJSONClass(Class{ID: "901"}))
	if strings.Contains(string(plain), "guest_reserved") {
		t.Errorf("plain class JSON carries guest_reserved: %s", plain)
	}
}

func TestStatusGuestReserved(t *testing.T) {
	now := time.Now()
	open := Class{IsUserGuestReserved: true, AvailableSpotCount: 4}
	if got := status(open, now); got != "GUEST BOOKED ✓ · open" {
		t.Errorf("guest-booked class with room: %q", got)
	}
	full := Class{IsUserGuestReserved: true}
	full.SpotOptions.WaitlistAvailability = 30
	if got := status(full, now); got != "GUEST BOOKED ✓ · FULL · 30 waitlist open" {
		t.Errorf("guest-booked full class: %q", got)
	}
	both := Class{IsUserReserved: true, IsUserGuestReserved: true}
	if got := status(both, now); got != "BOOKED ✓" {
		t.Errorf("class with own and guest spot: %q", got)
	}
}

// reservationsServer serves the given upcoming reservations.
func reservationsServer(t *testing.T, res ...map[string]any) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/customer/v1/me/reservations", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"results": res})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "test-client")
	c.Token = "test-token"
	return c
}

func fixtureRes(id, classID string, forMe bool) map[string]any {
	return map[string]any{
		"id": id, "reservation_type": "standard", "status": "pending",
		"is_booked_by_me": true, "is_booked_for_me": forMe,
		"class_session": map[string]any{"id": classID},
	}
}

func TestResolveReservationIDPrefersOwnSpot(t *testing.T) {
	// The guest's spot comes first, as it would if booked first.
	c := reservationsServer(t, fixtureRes("78", "900", false), fixtureRes("77", "900", true))
	if id, err := resolveReservationID(c, "", "900"); err != nil || id != "77" {
		t.Fatalf("class 900 with own and guest spot: got %q, %v; want 77", id, err)
	}

	// Only a guest's spot in the class: that is the reservation to act on.
	c = reservationsServer(t, fixtureRes("77", "900", true), fixtureRes("78", "902", false))
	if id, err := resolveReservationID(c, "", "902"); err != nil || id != "78" {
		t.Fatalf("class 902 with only a guest spot: got %q, %v; want 78", id, err)
	}
	if _, err := resolveReservationID(c, "", "999"); err == nil {
		t.Fatal("class with no reservation resolved")
	}
}
