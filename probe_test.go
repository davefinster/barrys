package main

// Tests for the probe: failure classification, bookable-class selection, and
// three full runs against a fake tenant — everything healthy, an upstream
// outage (5xx must not classify as fixable-in-code), and
// product_display_attributes drift (the classic client-class failure).

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClassifyProbeError(t *testing.T) {
	jsonErr := json.Unmarshal([]byte("{"), &struct{}{})
	if jsonErr == nil {
		t.Fatal("expected a syntax error")
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"http 404", &httpStatusError{Op: "GET /x", Status: 404}, probeClassClient},
		{"http 422", &httpStatusError{Op: "POST /x", Status: 422}, probeClassClient},
		{"http 429", &httpStatusError{Op: "GET /x", Status: 429}, probeClassUpstream},
		{"http 503", &httpStatusError{Op: "GET /x", Status: 503}, probeClassUpstream},
		{"wrapped 503", fmt.Errorf("authorize: %w", &httpStatusError{Op: "GET /o/authorize/", Status: 503}), probeClassUpstream},
		{"transport", &url.Error{Op: "Get", URL: "https://x", Err: errors.New("connection refused")}, probeClassUpstream},
		{"dns", &net.DNSError{Err: "no such host", Name: "x"}, probeClassUpstream},
		{"json drift", jsonErr, probeClassClient},
		{"invariant", errors.New("no classes at location 1001"), probeClassClient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyProbeError(tc.err); got != tc.want {
				t.Fatalf("classify(%v) = %s, want %s", tc.err, got, tc.want)
			}
		})
	}
}

func TestHTTPStatusErrorFormat(t *testing.T) {
	withDetail := &httpStatusError{Op: "GET https://x", Status: 404, Detail: "nope"}
	if got := withDetail.Error(); got != "GET https://x: HTTP 404: nope" {
		t.Fatalf("got %q", got)
	}
	bare := &httpStatusError{Op: "GET https://x", Status: 403}
	if got := bare.Error(); got != "GET https://x: HTTP 403" {
		t.Fatalf("got %q", got)
	}
}

func TestPickBookableClass(t *testing.T) {
	now := time.Now()
	mk := func(id string, mut func(*Class)) Class {
		cl := Class{ID: id, AvailableSpotCount: 10, Capacity: 40, StartDatetime: now.Add(2 * time.Hour)}
		if mut != nil {
			mut(&cl)
		}
		return cl
	}
	cases := []struct {
		name    string
		classes []Class
		want    string // "" = nil
	}{
		{"eligible", []Class{mk("1", nil)}, "1"},
		{"cancelled", []Class{mk("1", func(c *Class) { c.IsCancelled = true })}, ""},
		{"already booked", []Class{mk("1", func(c *Class) { c.IsUserReserved = true })}, ""},
		{"waitlisted", []Class{mk("1", func(c *Class) { c.IsUserWaitlisted = true })}, ""},
		{"starts too soon", []Class{mk("1", func(c *Class) { c.StartDatetime = now.Add(10 * time.Minute) })}, ""},
		{"nearly full", []Class{mk("1", func(c *Class) { c.AvailableSpotCount = 2 })}, ""},
		{"booking not open", []Class{mk("1", func(c *Class) {
			c.BookingStart = now.Add(24 * time.Hour).Format(time.RFC3339)
		})}, ""},
		{"no start time", []Class{mk("1", func(c *Class) { c.StartDatetime = time.Time{} })}, ""},
		{"skips to the first eligible", []Class{
			mk("1", func(c *Class) { c.IsUserReserved = true }),
			mk("2", nil),
		}, "2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pickBookableClass(tc.classes, now)
			switch {
			case tc.want == "" && got != nil:
				t.Fatalf("picked class %s, want none", got.ID)
			case tc.want != "" && (got == nil || got.ID != tc.want):
				t.Fatalf("picked %v, want class %s", got, tc.want)
			}
		})
	}
}

// ---------- full-probe fixture ----------

// probeFixture fakes the whole API surface the probe touches: locations,
// buy page, the OAuth authorize/token pair (the authorize endpoint issues a
// code immediately, standing in for an already-authenticated session), the
// schedule with one already-reserved class (900, held by reservation 77 on
// spot T-1) and one bookable candidate (901), plus the account endpoints.
type probeFixture struct {
	now           time.Time
	classesStatus int    // when set, GET /classes returns this status instead
	attrDrift     bool   // rename the display attributes pricing derives from
	requireToken  string // when set, /me/memberships 401s any other bearer token
	seedStale     bool   // pre-seed the token cache with a token the API rejects
	cfgDir        string // XDG config dir of the run, for inspecting the cache
	guestRes      bool   // the account also holds a reservation booked for a guest (class 902)
	guestNoFlag   bool   // with guestRes: class 902 lacks is_user_guest_reserved (real drift)
	guestWaitlist bool   // the account also holds a guest's waitlist entry (class 903), flagged nowhere
	windowDrift   bool   // the membership's booking window reads in a form the client does not know
}

func (f *probeFixture) classJSON(id string, start time.Time, avail int, reserved bool) map[string]any {
	return map[string]any{
		"id": id, "name": "RUN x LIFT " + id,
		"available_spot_count": avail, "capacity": 47,
		"start_date": start.Format("2006-01-02"), "start_time": start.Format("15:04:05"),
		"start_datetime": start.Format(time.RFC3339),
		"is_cancelled":   false, "is_user_reserved": reserved, "is_user_waitlisted": false,
		"class_type": map[string]any{"name": "RUN x LIFT", "duration": 50},
		"location": map[string]any{
			"id": "1001", "name": "Test Studio", "timezone": "America/Los_Angeles",
			"listed": true, "region": map[string]any{"id": "2001", "name": "Test Region"},
		},
		"spot_options": map[string]any{"primary_availability": avail},
	}
}

func (f *probeFixture) reservation77() map[string]any {
	return map[string]any{
		"id": "77", "reservation_type": "standard", "status": "pending",
		"spot":          fixtureSpot("30072", "T-1", "Treadmill", true, false),
		"class_session": f.classJSON("900", f.now.Add(24*time.Hour), 5, true),
	}
}

// guestClass is a class the account holds a guest reservation in: the
// schedule flags is_user_guest_reserved and leaves is_user_reserved false.
func (f *probeFixture) guestClass() map[string]any {
	c := f.classJSON("902", f.now.Add(72*time.Hour), 0, false)
	c["is_user_guest_reserved"] = !f.guestNoFlag
	return c
}

// guestWaitlistClass is a full class where the account waitlisted a guest.
// The class API has no guest counterpart of is_user_waitlisted, so no flag
// marks it.
func (f *probeFixture) guestWaitlistClass() map[string]any {
	return f.classJSON("903", f.now.Add(96*time.Hour), 0, false)
}

func (f *probeFixture) handler() http.Handler {
	attrName := map[string]string{"credits": "Credit Quantity", "memberships": "Usage Interval Limit"}
	if f.attrDrift {
		attrName = map[string]string{"credits": "CreditQty", "memberships": "UsageLimit"}
	}
	attr := func(name, value string) map[string]any {
		return map[string]any{"name": name, "value": value}
	}
	writeJSON := func(w http.ResponseWriter, v any) {
		json.NewEncoder(w).Encode(v)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/customer/v1/locations", func(w http.ResponseWriter, r *http.Request) {
		var locs []any
		for i := range 10 {
			id := fmt.Sprintf("10%02d", i)
			name := "Studio " + id
			if id == "1001" {
				name = "Test Studio"
			}
			locs = append(locs, map[string]any{
				"id": id, "name": name, "city": "Testville", "state_province": "CA",
				"timezone": "America/Los_Angeles", "listed": true,
				"region": map[string]any{"id": "2001", "name": "Test Region"},
			})
		}
		writeJSON(w, map[string]any{"results": locs})
	})
	mux.HandleFunc("GET /api/customer/v1/locations/1001/buy-page", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"buy_page_sections": []any{
			map[string]any{"name": "Class Packages", "product_listings": []any{map[string]any{
				"id": "p1", "name": "10 Class Pack", "price": 300.0, "price_incl_tax": 300.0,
				"currency_code": "USD", "product_type": "credits", "is_in_stock": true,
				"product_display_attributes": []any{
					attr(attrName["credits"], "10"),
					attr("Expiration Interval", "MO"), attr("Expiration Interval Length", "12"),
				},
			}}},
			map[string]any{"name": "Memberships", "product_listings": []any{map[string]any{
				"id": "m1", "name": "All Access 8", "price": 400.0, "price_incl_tax": 400.0,
				"currency_code": "USD", "product_type": "memberships", "is_in_stock": true,
				"product_display_attributes": []any{
					attr(attrName["memberships"], "8"),
					attr("Payment Interval", "MO"), attr("Payment Interval Length", "1"),
				},
			}}},
		}})
	})

	// Headless OAuth, minus the login form: authorize issues a code at once.
	mux.HandleFunc("GET /o/authorize/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=probe-code&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /o/token/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"access_token": "fixture-token", "refresh_token": "r1", "expires_in": 604800})
	})

	mux.HandleFunc("GET /api/customer/v1/classes", func(w http.ResponseWriter, r *http.Request) {
		if f.classesStatus != 0 {
			w.WriteHeader(f.classesStatus)
			w.Write([]byte(`{"detail":"upstream sad"}`))
			return
		}
		classes := []any{
			f.classJSON("900", f.now.Add(24*time.Hour), 5, true), // the user's own booking
			f.classJSON("901", f.now.Add(48*time.Hour), 10, false),
		}
		if f.guestRes {
			classes = append(classes, f.guestClass())
		}
		if f.guestWaitlist {
			classes = append(classes, f.guestWaitlistClass())
		}
		writeJSON(w, map[string]any{"results": classes})
	})
	mux.HandleFunc("GET /api/customer/v1/classes/900", func(w http.ResponseWriter, r *http.Request) {
		d := f.classJSON("900", f.now.Add(24*time.Hour), 5, true)
		d["layout"] = map[string]any{"id": "L1", "name": "Red Room", "spots": []any{
			fixtureSpot("30072", "T-1", "Treadmill", true, false), // held by reservation 77
			fixtureSpot("30071", "T-2", "Treadmill", true, true),
			fixtureSpot("30099", "F-1", "Floor", false, true),
		}}
		writeJSON(w, d)
	})
	mux.HandleFunc("GET /api/customer/v1/classes/901", func(w http.ResponseWriter, r *http.Request) {
		d := f.classJSON("901", f.now.Add(48*time.Hour), 10, false)
		d["layout"] = map[string]any{"id": "L1", "name": "Red Room", "spots": []any{
			fixtureSpot("40010", "T-10", "Treadmill", true, true),
			fixtureSpot("40011", "T-11", "Treadmill", true, true),
			fixtureSpot("40005", "F-5", "Floor", false, false),
		}}
		writeJSON(w, d)
	})
	mux.HandleFunc("GET /api/customer/v1/classes/901/payment_options", func(w http.ResponseWriter, r *http.Request) {
		window := "Reserve from 12:00\u202fPM 7 days in advance" // U+202F, as the live API sends it
		if f.windowDrift {
			window = "Book up to a week ahead"
		}
		writeJSON(w, map[string]any{"user_payment_options": []any{
			map[string]any{"id": "membership-1", "description": "All Access", "error_code": nil,
				"membership_payment": map[string]any{"id": "1", "booking_window_display": window}},
		}})
	})

	mux.HandleFunc("GET /api/customer/v1/me/reservations", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("is_upcoming") == "true" {
			res := []any{f.reservation77()}
			if f.guestRes {
				res = append(res, map[string]any{
					"id": "78", "reservation_type": "standard", "status": "pending",
					"is_booked_by_me": true, "is_booked_for_me": false,
					"spot":          fixtureSpot("30080", "T-10", "Treadmill", true, false),
					"class_session": f.guestClass(),
				})
			}
			if f.guestWaitlist {
				res = append(res, map[string]any{
					"id": "79", "reservation_type": "waitlist", "status": "pending",
					"is_booked_by_me": true, "is_booked_for_me": false, "waitlist_position": 3,
					"class_session": f.guestWaitlistClass(),
				})
			}
			writeJSON(w, map[string]any{"results": res})
			return
		}
		var hist []any // 9 weekly check-ins: enough for the 12-week cadence window
		for k := 1; k <= 9; k++ {
			hist = append(hist, map[string]any{
				"id": fmt.Sprintf("h%d", k), "reservation_type": "standard", "status": "check in",
				"class_session": f.classJSON(fmt.Sprintf("old%d", k), f.now.Add(-time.Duration(k*7)*24*time.Hour), 0, false),
			})
		}
		writeJSON(w, map[string]any{"results": hist})
	})
	mux.HandleFunc("GET /api/customer/v1/me/reservations/77", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, f.reservation77())
	})
	mux.HandleFunc("GET /api/customer/v1/me/memberships", func(w http.ResponseWriter, r *http.Request) {
		if f.requireToken != "" && r.Header.Get("Authorization") != "Bearer "+f.requireToken {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"detail":"Invalid token."}`))
			return
		}
		writeJSON(w, map[string]any{"results": []any{map[string]any{
			"id": "m1", "name": "All Access", "is_active": true, "status": "active",
		}}})
	})
	mux.HandleFunc("GET /api/customer/v1/me/credits", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"results": []any{map[string]any{
			"id": "c1", "name": "Single Class", "credits_remaining": 2, "credits_total": 5, "credits_used": 3,
		}}})
	})
	return mux
}

func (f *probeFixture) run(t *testing.T) *probeReport {
	t.Helper()
	dir := t.TempDir() // keep the token cache away from ~/.config/barrys
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	f.cfgDir = dir
	if f.seedStale {
		// What actions/cache restoring a since-revoked token looks like: the
		// cache file says the token is valid for another hour, the API 401s it.
		b, _ := json.Marshal(cachedToken{
			Email: "probe@example.com", AccessToken: "stale-token",
			ExpiresAt: time.Now().Add(time.Hour),
		})
		cfg := filepath.Join(dir, "barrys")
		if err := os.MkdirAll(cfg, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfg, "token.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldPause := probeRetryPause
	probeRetryPause = time.Millisecond
	t.Cleanup(func() { probeRetryPause = oldPause })

	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "test-client")
	return runProbe(c, &loginSource{email: "probe@example.com", password: "pw"}, "1001", nil, nil)
}

func checkStatuses(r *probeReport) map[string]string {
	m := make(map[string]string, len(r.Checks))
	for _, c := range r.Checks {
		m[c.Name] = c.Status
	}
	return m
}

func TestProbeAllHealthy(t *testing.T) {
	f := &probeFixture{now: time.Now()}
	r := f.run(t)
	if r.Status != "pass" || r.ExitCode != probeExitPass || r.Failed != 0 || r.Skipped != 0 {
		t.Fatalf("status %s exit %d (failed %d, skipped %d): %+v", r.Status, r.ExitCode, r.Failed, r.Skipped, r.Checks)
	}
	if len(r.Checks) != 11 {
		t.Fatalf("got %d checks, want 11", len(r.Checks))
	}
	for _, c := range r.Checks {
		if c.Status != "pass" {
			t.Fatalf("check %s: %s (%s)", c.Name, c.Status, c.Error)
		}
	}
	details := map[string]string{}
	for _, c := range r.Checks {
		details[c.Name] = c.Detail
	}
	if !strings.Contains(details["book_dry_run"], "class 901") {
		t.Fatalf("dry-run booked against the wrong class: %q", details["book_dry_run"])
	}
	if !strings.Contains(details["change_spot_dry_run"], "T-1 → T-2") {
		t.Fatalf("spot change plan: %q", details["change_spot_dry_run"])
	}
}

func TestProbeGuestReservation(t *testing.T) {
	f := &probeFixture{now: time.Now(), guestRes: true}
	r := f.run(t)
	if st := checkStatuses(r); st["list_reservations"] != "pass" {
		t.Fatalf("list_reservations = %s, want pass (%+v)", st["list_reservations"], r.Checks)
	}
}

// A guest's spot still has to be flagged: is_user_guest_reserved missing on
// its class is drift, not something the guest exemption should swallow.
func TestProbeGuestReservationUnflagged(t *testing.T) {
	f := &probeFixture{now: time.Now(), guestRes: true, guestNoFlag: true}
	r := f.run(t)
	if st := checkStatuses(r); st["list_reservations"] != "fail" {
		t.Fatalf("list_reservations = %s, want fail (%+v)", st["list_reservations"], r.Checks)
	}
}

func TestProbeGuestWaitlistNotCrossChecked(t *testing.T) {
	f := &probeFixture{now: time.Now(), guestWaitlist: true}
	r := f.run(t)
	for _, c := range r.Checks {
		if c.Name != "list_reservations" {
			continue
		}
		if c.Status != "pass" {
			t.Fatalf("list_reservations = %s (%s), want pass", c.Status, c.Error)
		}
		if want := "2 upcoming; 1 cross-checked against schedule flags; 1 guest waitlist not checkable"; c.Detail != want {
			t.Fatalf("detail %q, want %q", c.Detail, want)
		}
		return
	}
	t.Fatal("no list_reservations check in the report")
}

func TestProbeUpstreamOutage(t *testing.T) {
	f := &probeFixture{now: time.Now(), classesStatus: http.StatusServiceUnavailable}
	r := f.run(t)
	if r.Status != "fail" || r.ExitCode != probeExitUpstream || r.Class != probeClassUpstream {
		t.Fatalf("status %s exit %d class %s, want fail/2/upstream", r.Status, r.ExitCode, r.Class)
	}
	st := checkStatuses(r)
	for name, want := range map[string]string{
		"get_schedule": "fail", "pick_bookable_class": "skip", "get_class": "skip",
		"book_dry_run": "skip", "list_reservations": "pass", "change_spot_dry_run": "pass",
	} {
		if st[name] != want {
			t.Fatalf("check %s = %s, want %s (%+v)", name, st[name], want, r.Checks)
		}
	}
	for _, c := range r.Checks {
		if c.Name == "get_schedule" {
			if c.Class != probeClassUpstream || c.Attempts != probeAttempts {
				t.Fatalf("get_schedule class %s after %d attempts, want %s after %d", c.Class, c.Attempts, probeClassUpstream, probeAttempts)
			}
		}
	}
}

func TestProbeStaleCachedToken(t *testing.T) {
	f := &probeFixture{now: time.Now(), requireToken: "fixture-token", seedStale: true}
	r := f.run(t)
	if r.Status != "pass" || r.ExitCode != probeExitPass {
		t.Fatalf("status %s exit %d, want a clean recovery: %+v", r.Status, r.ExitCode, r.Checks)
	}
	var loginDetail string
	for _, c := range r.Checks {
		if c.Name == "login" {
			loginDetail = c.Detail
		}
	}
	if !strings.Contains(loginDetail, "fresh login succeeded") {
		t.Fatalf("login detail %q, want the rejected-cache recovery path", loginDetail)
	}
	b, err := os.ReadFile(filepath.Join(f.cfgDir, "barrys", "token.json"))
	if err != nil {
		t.Fatalf("token cache after recovery: %v", err)
	}
	if !strings.Contains(string(b), "fixture-token") || strings.Contains(string(b), "stale-token") {
		t.Fatalf("token cache still stale after recovery: %s", b)
	}
}

// A booking window the client cannot read is drift: dry runs would go back
// to passing for classes Barry's refuses as too early.
func TestProbeBookingWindowDrift(t *testing.T) {
	f := &probeFixture{now: time.Now(), windowDrift: true}
	r := f.run(t)
	st := checkStatuses(r)
	if st["book_dry_run"] != "fail" || r.Failed != 1 {
		t.Fatalf("book_dry_run=%s, failed %d; want it alone to fail: %+v", st["book_dry_run"], r.Failed, r.Checks)
	}
}

func TestProbeAttributeDrift(t *testing.T) {
	f := &probeFixture{now: time.Now(), attrDrift: true}
	r := f.run(t)
	if r.Status != "fail" || r.ExitCode != probeExitClient || r.Class != probeClassClient {
		t.Fatalf("status %s exit %d class %s, want fail/1/client", r.Status, r.ExitCode, r.Class)
	}
	st := checkStatuses(r)
	if st["get_buy_options"] != "fail" || st["recommend_plan"] != "fail" {
		t.Fatalf("buy=%s recommend=%s, want both fail (%+v)", st["get_buy_options"], st["recommend_plan"], r.Checks)
	}
	if r.Failed != 2 {
		t.Fatalf("failed %d checks, want exactly the two pricing-dependent ones: %+v", r.Failed, r.Checks)
	}
}
