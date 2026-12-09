package main

// Tests for the booking-window check. The fixture is the case that shows the
// problem: a membership with a 10-day window in its last days, one with a
// 7-day window to follow, and a class after the first one's end that the
// schedule lists as open since the 10-day mark.

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The live API's booking_window_display has a narrow no-break space (U+202F)
// before AM/PM. rule7 and rule10 are the same rules as they are shown.
const (
	window7  = "Reserve from 12:00\u202fPM 7 days in advance"
	window10 = "Reserve from 12:00\u202fPM 10 days in advance"
	rule7    = "Reserve from 12:00 PM 7 days in advance"
	rule10   = "Reserve from 12:00 PM 10 days in advance"
)

func TestParseBookingWindow(t *testing.T) {
	for display, want := range map[string]bookingWindow{
		window10:                                 {Hour: 12, Days: 10},
		window7:                                  {Hour: 12, Days: 7},
		rule7:                                    {Hour: 12, Days: 7},
		"Reserve from 12:00PM 7 days in advance": {Hour: 12, Days: 7},
		" Reserve  from 12:00\u00a0PM 7\u2009days in advance ": {Hour: 12, Days: 7},
		"reserve from 9:30 am 1 day in advance":                {Hour: 9, Minute: 30, Days: 1},
		"Reserve from 12:00 AM 14 days in advance":             {Days: 14},
		"Reserve from 11:59 PM 0 days in advance.":             {Hour: 23, Minute: 59},
	} {
		if got, ok := parseBookingWindow(display); !ok || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", display, got, ok, want)
		}
	}
	for _, display := range []string{
		"",
		"Reserve 7 days in advance",
		"Reserve from 13:00 PM 7 days in advance",
		"Reserve from 12:60 PM 7 days in advance",
		"Reserve from 0:00 AM 7 days in advance",
		"Book up to a week ahead",
	} {
		if got, ok := parseBookingWindow(display); ok {
			t.Errorf("%q: read as %+v, want it left alone", display, got)
		}
	}
}

func windowClass(date, timezone, bookingStart string) *Class {
	cl := &Class{StartDate: date, BookingStart: bookingStart}
	cl.Location.Timezone = timezone
	return cl
}

func TestBookingWindowOpensFor(t *testing.T) {
	for _, tc := range []struct {
		name string
		cl   *Class
		days int
		want string // "" = cannot be worked out
	}{
		// The two times the live API gave for the classes of 2026-12-16:
		// logged out (7 days) and logged in with a 10-day membership.
		{"studio default", windowClass("2026-12-16", "US/Pacific", ""), 7, "2026-12-09T12:00:00-08:00"},
		{"wider membership", windowClass("2026-12-16", "US/Pacific", ""), 10, "2026-12-06T12:00:00-08:00"},
		{"across a clock change", windowClass("2027-03-16", "America/Los_Angeles", ""), 7, "2027-03-09T12:00:00-08:00"},
		{"across a month", windowClass("2027-01-03", "America/Los_Angeles", ""), 7, "2026-12-27T12:00:00-08:00"},
		{"unknown zone, offset of the listed time", windowClass("2026-12-16", "Mars/Olympus", "2026-12-06T12:00:00-08:00"), 7, "2026-12-09T12:00:00-08:00"},
		{"no zone at all", windowClass("2026-12-16", "", ""), 7, ""},
		{"no date", windowClass("", "US/Pacific", ""), 7, ""},
	} {
		got, ok := bookingWindow{Hour: 12, Days: tc.days}.opensFor(tc.cl)
		if tc.want == "" {
			if ok {
				t.Errorf("%s: got %s, want none", tc.name, got.Format(time.RFC3339))
			}
			continue
		}
		if !ok || got.Format(time.RFC3339) != tc.want {
			t.Errorf("%s: got %s, %v; want %s", tc.name, got.Format(time.RFC3339), ok, tc.want)
		}
	}
}

// windowFixture serves one class (901), its payment options and the
// account's memberships, and counts what a booking would cost: reservation
// POSTs and membership fetches.
type windowFixture struct {
	class       map[string]any
	options     []any
	memberships []any
	refusal     string // what the reservation POST answers with a 422; "" books

	posts, membershipGets int
}

func (f *windowFixture) client(t *testing.T) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/customer/v1/classes/901", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(f.class)
	})
	mux.HandleFunc("GET /api/customer/v1/classes/901/payment_options", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"user_payment_options": f.options})
	})
	mux.HandleFunc("GET /api/customer/v1/me/memberships", func(w http.ResponseWriter, r *http.Request) {
		f.membershipGets++
		json.NewEncoder(w).Encode(map[string]any{"results": f.memberships})
	})
	mux.HandleFunc("POST /api/customer/v1/me/reservations", func(w http.ResponseWriter, r *http.Request) {
		f.posts++
		if f.refusal != "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			json.NewEncoder(w).Encode(map[string]any{"non_field_errors": []string{f.refusal}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "555", "status": "pending"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "test-client")
	c.Token = "test-token"
	return c
}

const windowZone = "America/Los_Angeles"

// noonBefore is 12:00 PM in day's zone, days before it.
func noonBefore(day time.Time, days int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()-days, 12, 0, 0, 0, day.Location())
}

// newWindowFixture is that account, with the class daysAhead days from
// today: listed as open since the 10-day mark, payable only by the 7-day
// membership because the 10-day one ends tomorrow.
func newWindowFixture(t *testing.T, daysAhead int) (f *windowFixture, classDate, endDate time.Time) {
	t.Helper()
	zone, err := time.LoadLocation(windowZone)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(zone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	classDate, endDate = today.AddDate(0, 0, daysAhead), today.AddDate(0, 0, 1)
	listed := noonBefore(classDate, 10)

	membership := func(id, name, status, window, end string, active bool) map[string]any {
		return map[string]any{
			"id": id, "name": name, "status": status, "is_active": active,
			"booking_window_display": window, "end_date": end,
		}
	}
	next := membership("102", "Standard Membership", "Pending Customer Activation", window7, "", true)
	return &windowFixture{
		class: map[string]any{
			"id": "901", "name": "RUN x LIFT", "available_spot_count": 43, "capacity": 47,
			"start_date": classDate.Format("2006-01-02"), "start_time": "06:00:00",
			"start_datetime":         classDate.Add(6 * time.Hour).Format(time.RFC3339),
			"booking_start_datetime": listed.Format(time.RFC3339),
			"location":               map[string]any{"id": "1001", "name": "Test Studio", "timezone": windowZone},
			"layout": map[string]any{"id": "L1", "name": "Red Room", "spots": []any{
				fixtureSpot("40010", "T-10", "Treadmill", true, true),
			}},
		},
		options: []any{map[string]any{
			"id": "membership-102", "description": "Standard Membership (24/30, Unactivated)",
			"error_code": nil, "error_message": nil, "membership_payment": next,
		}},
		memberships: []any{
			membership("100", "Early Access Membership", "Expired", window10, endDate.AddDate(0, -6, 0).Format("2006-01-02"), false),
			membership("101", "Early Access Membership", "Active", window10, endDate.Format("2006-01-02"), true),
			next,
		},
	}, classDate, endDate
}

func TestPlanBookingChecksThePayingMembershipsWindow(t *testing.T) {
	// 8 days ahead: inside the 10-day window the schedule lists, outside the
	// 7-day one of the membership that pays. It opens tomorrow at noon.
	f, classDate, endDate := newWindowFixture(t, 8)
	plan, err := planBooking(f.client(t), "901", "", nil, "standard", nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NotOpen == nil {
		t.Fatal("a class outside the paying membership's window planned as open")
	}
	opens := noonBefore(classDate, 7)
	if !plan.Opening.At.Equal(opens) || plan.Opening.Rule != rule7 {
		t.Errorf("opening %s by %q, want %s by the 7-day rule", plan.Opening.At, plan.Opening.Rule, opens)
	}
	msg := plan.NotOpen.Error()
	for _, want := range []string{
		"not open yet: it opens " + opens.Format("Mon Jan 2 3:04 PM") + " (" + windowZone + ")",
		"Standard Membership (24/30, Unactivated)", `"` + rule7 + `"`,
		"The schedule's earlier time, " + noonBefore(classDate, 10).Format("Mon Jan 2 3:04 PM"),
		"Early Access Membership (\"" + rule10 + "\")",
		"ends " + endDate.Format("2006-01-02") + ", before this class",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal lacks %q:\n%s", want, msg)
		}
	}

	// Barry's own refusal comes first, the explanation after it.
	refusal := &httpStatusError{Op: "POST /me/reservations", Status: 422, Detail: "too early"}
	if got := plan.refused(refusal).Error(); !strings.HasPrefix(got, refusal.Error()+"\n") || !strings.HasSuffix(got, msg) {
		t.Errorf("refused: %q", got)
	}
	if _, ok := errors.AsType[*httpStatusError](plan.refused(refusal)); !ok {
		t.Error("refused hides the HTTP status")
	}
}

func TestPlanBookingInsideTheWindow(t *testing.T) {
	// 3 days ahead: open by both rules. Nothing to explain, so the
	// memberships are not fetched at all.
	f, _, _ := newWindowFixture(t, 3)
	plan, err := planBooking(f.client(t), "901", "", nil, "standard", nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NotOpen != nil {
		t.Fatalf("a class inside the window: %v", plan.NotOpen)
	}
	if plan.Opening.Rule != rule7 || f.membershipGets != 0 {
		t.Errorf("rule %q, %d membership fetches; want the option's own rule and none", plan.Opening.Rule, f.membershipGets)
	}
	if err := plan.refused(errNoFreeSpots); err != errNoFreeSpots {
		t.Errorf("refused changed an unrelated error: %v", err)
	}
}

func TestPlanBookingWindowFromTheMembershipList(t *testing.T) {
	// An option that does not carry its membership still gets that
	// membership's rule, found by the ID in the option's own.
	for name, payment := range map[string]any{
		"absent":           nil,
		"not an object":    "102",
		"window of a type": map[string]any{"booking_window_display": 7},
	} {
		f, _, _ := newWindowFixture(t, 8)
		opt := f.options[0].(map[string]any)
		if payment == nil {
			delete(opt, "membership_payment")
		} else {
			opt["membership_payment"] = payment
		}
		plan, err := planBooking(f.client(t), "901", "", nil, "standard", nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if plan.NotOpen == nil || plan.Opening.Rule != rule7 || f.membershipGets != 1 {
			t.Errorf("%s: not open %v, rule %q, %d membership fetches", name, plan.NotOpen, plan.Opening.Rule, f.membershipGets)
		}
	}
}

func TestPlanBookingWithoutAReadableWindow(t *testing.T) {
	// A credit has no rule of its own, and a rule in an unknown form is not
	// guessed at: the class's listed time is all there is to go by.
	for name, tc := range map[string]struct {
		option  map[string]any
		listed  time.Duration // from now
		notOpen bool
	}{
		"credit, listed open":     {map[string]any{"id": "credit-1", "description": "10 Class Pack"}, -time.Hour, false},
		"credit, listed not open": {map[string]any{"id": "credit-1", "description": "10 Class Pack"}, time.Hour, true},
		"unknown form": {map[string]any{"id": "membership-9", "description": "All Access",
			"membership_payment": map[string]any{"booking_window_display": "Book up to a week ahead"}}, -time.Hour, false},
	} {
		f, _, _ := newWindowFixture(t, 8)
		f.options = []any{tc.option}
		f.class["booking_start_datetime"] = time.Now().Add(tc.listed).Format(time.RFC3339)
		plan, err := planBooking(f.client(t), "901", "", nil, "standard", nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (plan.NotOpen != nil) != tc.notOpen || plan.Opening.Rule != "" {
			t.Errorf("%s: not open %v, rule %q", name, plan.NotOpen, plan.Opening.Rule)
		}
		if tc.notOpen && strings.Contains(plan.NotOpen.Error(), "schedule's earlier time") {
			t.Errorf("%s: explains a difference there is none of: %v", name, plan.NotOpen)
		}
	}
}

func TestOpeningNamesNoMembershipItCannotMatch(t *testing.T) {
	// The listed time is no membership's window: say so without naming one.
	f, classDate, _ := newWindowFixture(t, 8)
	f.class["booking_start_datetime"] = noonBefore(classDate, 9).Format(time.RFC3339)
	plan, err := planBooking(f.client(t), "901", "", nil, "standard", nil)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NotOpen == nil || plan.Opening.Wider != nil {
		t.Fatalf("not open %v, wider %+v", plan.NotOpen, plan.Opening.Wider)
	}
	if msg := plan.NotOpen.Error(); !strings.Contains(msg, "the widest booking window on the account, not this payment's") {
		t.Errorf("refusal: %s", msg)
	}

	// A wider membership with no end in sight is named, without the claim
	// that it cannot pay.
	f, _, _ = newWindowFixture(t, 8)
	f.memberships[1].(map[string]any)["end_date"] = ""
	plan, err = planBooking(f.client(t), "901", "", nil, "standard", nil)
	if err != nil {
		t.Fatal(err)
	}
	if msg := plan.NotOpen.Error(); !strings.Contains(msg, "which is not what would pay for this class") || strings.Contains(msg, "ends ") {
		t.Errorf("refusal: %s", msg)
	}
}

func TestBookAndTheWindow(t *testing.T) {
	// Outside the window a dry run fails with the opening time and sends
	// nothing. A real booking is still sent: only Barry's knows for sure.
	// When it is refused, the explanation follows Barry's own words.
	f, _, _ := newWindowFixture(t, 8)
	f.refusal = "It is too early to book this class."
	c := f.client(t)
	bookIt := func(c *Client, dryRun bool) (*Reservation, error) {
		return book(c, "901", "", nil, "standard", dryRun, nil)
	}
	res, err := bookIt(c, true)
	if err == nil || res != nil || !strings.Contains(err.Error(), "not open yet") || f.posts != 0 {
		t.Fatalf("dry run: %+v, %v, %d posts", res, err, f.posts)
	}
	_, err = bookIt(c, false)
	if err == nil || f.posts != 1 {
		t.Fatalf("booking: %v, %d posts", err, f.posts)
	}
	if msg := err.Error(); !strings.Contains(msg, f.refusal) || !strings.Contains(msg, "not open yet") {
		t.Errorf("refusal: %s", msg)
	}

	// Had the prediction been wrong, the booking stands.
	f.refusal = ""
	res, err = bookIt(c, false)
	if err != nil || res == nil || res.ID != "555" {
		t.Fatalf("booking Barry's accepts: %+v, %v", res, err)
	}

	// Inside the window a dry run passes, and still sends nothing.
	f, _, _ = newWindowFixture(t, 3)
	res, err = bookIt(f.client(t), true)
	if err != nil || res != nil || f.posts != 0 {
		t.Fatalf("dry run inside the window: %+v, %v, %d posts", res, err, f.posts)
	}
}
