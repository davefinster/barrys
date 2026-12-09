package main

// `barrys probe` is a live health check of every read-only and dry-run code
// path against the real tenant. The API is unofficial, so unit tests can pass
// while it drifts; this is the check that tells.
//
//   public    the studio list, the buy page
//   auth      the full headless OAuth login (or the cached token)
//   account   the schedule (cross-checked against the account's own
//             reservations), a class's spot map, reservations, credits, the
//             plan recommendation
//   dry-run   planBooking and planSpotChange, the exact validation `book` and
//             `change-spot` run before their final POST, which the probe
//             never issues
//
// Nothing the probe does creates, changes or cancels a reservation.
//
// Every failure is classified:
//
//   client    HTTP 4xx, responses that no longer parse, broken invariants:
//             drift that a change to this program can plausibly fix
//   upstream  HTTP 5xx/429 and transport-level failures: Mariana Tek's
//             outage, nothing to fix here
//
// Exit codes: 0 all pass; 2 when any upstream failure occurred (an outage
// explains every other failure, so upstream wins); 1 for pure client
// failures. With -json a machine-readable report goes to stdout and progress
// to stderr.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"time"
)

const (
	probeExitPass     = 0
	probeExitClient   = 1
	probeExitUpstream = 2

	probeClassClient   = "client"
	probeClassUpstream = "upstream"

	probeAttempts     = 3 // total tries per check
	probeScheduleDays = 7 // window candidate classes are picked from
)

// probeRetryPause is doubled after each failed attempt; a variable so tests
// don't sleep for real.
var probeRetryPause = 5 * time.Second

type probeCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // pass | fail | skip
	Class      string `json:"class,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Error      string `json:"error,omitempty"`
	Attempts   int    `json:"attempts,omitempty"` // only set when retries were needed
	DurationMS int64  `json:"duration_ms"`
}

type probeReport struct {
	Status     string       `json:"status"` // pass | fail
	Class      string       `json:"class,omitempty"`
	ExitCode   int          `json:"exit_code"`
	StartedAt  time.Time    `json:"started_at"`
	DurationMS int64        `json:"duration_ms"`
	Tenant     string       `json:"tenant"`
	LocationID string       `json:"location_id"`
	Revision   string       `json:"revision,omitempty"`
	Passed     int          `json:"passed"`
	Failed     int          `json:"failed"`
	Skipped    int          `json:"skipped"`
	Checks     []probeCheck `json:"checks"`
}

// probeSkip marks a check that could not run for a legitimate reason that is
// not a defect — e.g. no upcoming reservation to dry-run a spot change with.
type probeSkip struct{ reason string }

func (s probeSkip) Error() string { return s.reason }

// classifyProbeError sorts a failure into client (plausibly fixable in this
// program) or upstream (Mariana Tek outage). Anything not recognizably
// transport- or server-side — 4xx, JSON that stopped parsing, violated
// invariants, the login form drifting — is client: exactly the failures this
// probe exists to catch.
func classifyProbeError(err error) string {
	if hs, ok := errors.AsType[*httpStatusError](err); ok {
		if hs.Status == 429 || hs.Status >= 500 {
			return probeClassUpstream
		}
		return probeClassClient
	}
	if _, ok := errors.AsType[*url.Error](err); ok { // DNS, refused connections, TLS, timeouts
		return probeClassUpstream
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return probeClassUpstream
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return probeClassUpstream
	}
	return probeClassClient
}

// pickBookableClass returns the soonest class the account could book right
// now: not started (with margin so it doesn't begin mid-probe), booking
// window open, not cancelled, not already booked or waitlisted, and with
// enough open spots that it is unlikely to fill between the schedule fetch
// and the dry run. classes must be in fetchSchedule's soonest-first order.
func pickBookableClass(classes []Class, now time.Time) *Class {
	for i := range classes {
		cl := &classes[i]
		switch {
		case cl.IsCancelled || cl.IsUserReserved || cl.IsUserWaitlisted:
		case cl.StartDatetime.IsZero() || cl.StartDatetime.Before(now.Add(30*time.Minute)):
		case cl.AvailableSpotCount < 3:
		default:
			if bs, err := time.Parse(time.RFC3339, cl.BookingStart); err == nil && bs.After(now) {
				continue // booking hasn't opened yet
			}
			return cl
		}
	}
	return nil
}

type prober struct {
	client   *Client
	creds    *loginSource
	home     string
	prefer   []string // the preferences' start list, as book would use it
	now      time.Time
	progress func(format string, args ...any)

	loggedIn   bool
	schedule   []Class
	candidate  *Class       // class the dry-run booking validates against
	changeRes  *Reservation // reservation the dry-run spot change validates against
	resFetched bool         // list_reservations ran (changeRes == nil is then meaningful)
	report     probeReport
}

// run executes one named check, retrying failures (transient half-broken
// responses can classify as client, so every failure gets the retries) and
// recording the outcome. fn returns a human-readable detail line on success,
// or a probeSkip to record the check as skipped without retrying.
func (p *prober) run(name string, fn func() (string, error)) {
	start := time.Now()
	var detail string
	var err error
	attempts := 0
	for attempts < probeAttempts {
		attempts++
		detail, err = fn()
		if skip, ok := errors.AsType[probeSkip](err); ok {
			p.record(probeCheck{Name: name, Status: "skip", Detail: skip.reason,
				DurationMS: time.Since(start).Milliseconds()})
			return
		}
		if err == nil {
			c := probeCheck{Name: name, Status: "pass", Detail: detail,
				DurationMS: time.Since(start).Milliseconds()}
			if attempts > 1 {
				c.Attempts = attempts
			}
			p.record(c)
			return
		}
		if attempts < probeAttempts {
			p.progress("  %s attempt %d/%d failed, retrying: %v\n", name, attempts, probeAttempts, err)
			time.Sleep(probeRetryPause << (attempts - 1))
		}
	}
	p.record(probeCheck{Name: name, Status: "fail", Class: classifyProbeError(err),
		Error: err.Error(), Attempts: attempts, DurationMS: time.Since(start).Milliseconds()})
}

func (p *prober) record(c probeCheck) {
	p.report.Checks = append(p.report.Checks, c)
	switch c.Status {
	case "pass":
		p.report.Passed++
		p.progress("✓ %-20s %s\n", c.Name, c.Detail)
	case "fail":
		p.report.Failed++
		p.progress("✗ %-20s [%s] %s\n", c.Name, c.Class, c.Error)
	case "skip":
		p.report.Skipped++
		p.progress("- %-20s skipped: %s\n", c.Name, c.Detail)
	}
}

// authed wraps a check that needs the account, skipping it when login failed.
func (p *prober) authed(fn func() (string, error)) func() (string, error) {
	return func() (string, error) {
		if !p.loggedIn {
			return "", probeSkip{"login failed — no account attached"}
		}
		return fn()
	}
}

func buildRevision() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	var rev, dirty string
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if rev == "" {
		return ""
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	return rev + dirty
}

// runProbe executes every check against the live tenant and returns the
// report; it never calls os.Exit so tests can drive it. progress may be nil.
func runProbe(c *Client, creds *loginSource, home string, prefer []string, progress func(format string, args ...any)) *probeReport {
	if progress == nil {
		progress = func(string, ...any) {}
	}
	p := &prober{
		client: c, creds: creds, home: home, prefer: prefer,
		now: time.Now(), progress: progress,
	}
	p.report = probeReport{
		StartedAt:  p.now,
		Tenant:     c.Tenant,
		LocationID: home,
		Revision:   buildRevision(),
	}

	p.run("list_locations", p.checkLocations)
	p.run("get_buy_options", p.checkBuyOptions)
	p.run("login", p.checkLogin)
	p.run("get_schedule", p.checkSchedule)
	p.run("pick_bookable_class", p.authed(p.checkPickBookable))
	p.run("get_class", p.authed(p.checkClassDetail))
	p.run("list_reservations", p.authed(p.checkReservations))
	p.run("get_credits", p.authed(p.checkCredits))
	p.run("recommend_plan", p.authed(p.checkRecommend))
	p.run("book_dry_run", p.authed(p.checkBookDryRun))
	p.run("change_spot_dry_run", p.authed(p.checkChangeSpotDryRun))

	r := &p.report
	r.DurationMS = time.Since(p.now).Milliseconds()
	r.Status, r.ExitCode = "pass", probeExitPass
	for _, c := range r.Checks {
		if c.Status != "fail" {
			continue
		}
		r.Status = "fail"
		// Upstream wins: an outage explains any concurrent client-class
		// failure.
		if c.Class == probeClassUpstream {
			r.Class, r.ExitCode = probeClassUpstream, probeExitUpstream
		} else if r.ExitCode == probeExitPass {
			r.Class, r.ExitCode = probeClassClient, probeExitClient
		}
	}
	summary := strings.ToUpper(r.Status)
	if r.Class != "" {
		summary += " (" + r.Class + ")"
	}
	p.progress("\nprobe: %s — %d passed, %d failed, %d skipped in %.1fs\n",
		summary, r.Passed, r.Failed, r.Skipped, float64(r.DurationMS)/1000)
	return r
}

// cmdProbe is the CLI entry point: human progress while running, the JSON
// report on stdout with -json, and the classification as the exit code.
func cmdProbe(c *Client, creds *loginSource, home string, prefer []string, jsonOut bool) {
	progressW := os.Stdout
	if jsonOut {
		progressW = os.Stderr // keep stdout pure JSON
	}
	report := runProbe(c, creds, home, prefer, func(format string, args ...any) {
		fmt.Fprintf(progressW, format, args...)
	})
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			die(err)
		}
	}
	os.Exit(report.ExitCode)
}

// ---------- the checks ----------

func (p *prober) checkLocations() (string, error) {
	locs, err := p.client.Locations()
	if err != nil {
		return "", err
	}
	if len(locs) < 10 {
		return "", fmt.Errorf("only %d locations returned — expected the full studio list", len(locs))
	}
	listed := 0
	var home *Location
	for i := range locs {
		if locs[i].Listed {
			listed++
		}
		if locs[i].ID == p.home {
			home = &locs[i]
		}
	}
	if home == nil {
		return "", fmt.Errorf("home location %s missing from the %d locations returned", p.home, len(locs))
	}
	if home.Region.ID == "" {
		return "", fmt.Errorf("location %s (%s) has no region ID", home.ID, home.Name)
	}
	if _, err := time.LoadLocation(home.Timezone); err != nil {
		return "", fmt.Errorf("location %s has unusable timezone %q: %v", home.ID, home.Timezone, err)
	}
	return fmt.Sprintf("%d studios (%d listed); home %s (%s), region %s",
		len(locs), listed, home.ID, home.Name, home.Region.ID), nil
}

func (p *prober) checkBuyOptions() (string, error) {
	sections, err := p.client.BuyPage(p.home)
	if err != nil {
		return "", err
	}
	if len(sections) == 0 {
		return "", fmt.Errorf("buy page for location %s has no sections", p.home)
	}
	total, priced := 0, 0
	var example string
	for _, s := range filterBuySections(sections, false) {
		for i := range s.ProductListings {
			pl := &s.ProductListings[i]
			total++
			classes, per, _ := listingEconomics(pl)
			if classes > 0 && per > 0 && pl.DisplayPrice() > 0 {
				priced++
				if example == "" {
					example = fmt.Sprintf("%s at %s/class", pl.Name, fmtMoney(per, pl.CurrencyCode))
				}
			}
		}
	}
	if priced == 0 {
		return "", fmt.Errorf("no class package or membership with parseable per-class pricing among %d sections — product_display_attributes drift?", len(sections))
	}
	return fmt.Sprintf("%d class-denominated listings, %d priced (e.g. %s)", total, priced, example), nil
}

func (p *prober) checkLogin() (string, error) {
	if err := p.client.EnsureAuth(p.creds); err != nil {
		return "", err
	}
	if p.client.Token == "" {
		return "", fmt.Errorf("EnsureAuth reported success but no bearer token is attached")
	}
	// A cached token can be revoked server-side before it expires. Verify
	// with one cheap authed call and fall back to wiping the cache and
	// logging in fresh, once.
	verify := func() error {
		var junk struct{}
		return p.client.getJSON(p.client.Tenant+"/api/customer/v1/me/memberships?page_size=1", &junk)
	}
	err := verify()
	if hs, ok := errors.AsType[*httpStatusError](err); ok && (hs.Status == 401 || hs.Status == 403) {
		if path := tokenCachePath(); path != "" {
			os.Remove(path)
		}
		p.client.Token = ""
		if err := p.client.EnsureAuth(p.creds); err != nil {
			return "", fmt.Errorf("fresh login after the cached token was rejected: %w", err)
		}
		if err := verify(); err != nil {
			return "", fmt.Errorf("token rejected even after a fresh login: %w", err)
		}
		p.loggedIn = true
		return "cached token was rejected; fresh login succeeded", nil
	}
	if err != nil {
		return "", err // network/5xx — classified like any other failure
	}
	p.loggedIn = true
	return "bearer token attached and verified", nil
}

func (p *prober) checkSchedule() (string, error) {
	classes, err := fetchSchedule(p.client, p.now, probeScheduleDays, []string{p.home}, "")
	if err != nil {
		return "", err
	}
	if len(classes) == 0 {
		return "", fmt.Errorf("no classes at location %s in the next %d days — schedule endpoint or location drift?", p.home, probeScheduleDays)
	}
	withCapacity := 0
	for i := range classes {
		cl := &classes[i]
		if cl.ID == "" {
			return "", fmt.Errorf("schedule contains a class with an empty id (name %q)", cl.Name)
		}
		if cl.StartDatetime.IsZero() {
			return "", fmt.Errorf("class %s has no parseable start_datetime", cl.ID)
		}
		if cl.Location.ID == "" {
			return "", fmt.Errorf("class %s has no location id", cl.ID)
		}
		if cl.Capacity > 0 {
			withCapacity++
		}
	}
	if withCapacity == 0 {
		return "", fmt.Errorf("all %d classes report zero capacity — spot_options drift?", len(classes))
	}
	p.schedule = classes
	return fmt.Sprintf("%d classes over %d days at %s", len(classes), probeScheduleDays, p.home), nil
}

func (p *prober) checkPickBookable() (string, error) {
	if p.schedule == nil {
		return "", probeSkip{"get_schedule failed"}
	}
	cl := pickBookableClass(p.schedule, p.now)
	if cl == nil {
		return "", probeSkip{fmt.Sprintf("no bookable class in the next %d days (full, already booked, or booking not open) — dry-run checks will be skipped", probeScheduleDays)}
	}
	p.candidate = cl
	return fmt.Sprintf("class %s — %s %s, %d/%d open", cl.ID, cl.StartDate, fmtClock(cl.StartTime), cl.AvailableSpotCount, cl.Capacity), nil
}

func (p *prober) checkClassDetail() (string, error) {
	if p.candidate == nil {
		return "", probeSkip{"no bookable class picked"}
	}
	d, err := p.client.ClassDetail(p.candidate.ID)
	if err != nil {
		return "", err
	}
	if d.ID != p.candidate.ID {
		return "", fmt.Errorf("asked for class %s, response is for %q", p.candidate.ID, d.ID)
	}
	if len(d.Layout.Spots) == 0 {
		return "", fmt.Errorf("class %s has no spot layout on an authenticated request — layout drift?", d.ID)
	}
	free := 0
	for i := range d.Layout.Spots {
		s := &d.Layout.Spots[i]
		if s.ID == "" || s.Name == "" || s.SpotType.Name == "" {
			return "", fmt.Errorf("class %s layout has a spot with missing id/name/type (id %q, name %q)", d.ID, s.ID, s.Name)
		}
		if s.IsAvailable {
			free++
		}
	}
	return fmt.Sprintf("layout %q: %d spots, %d free", d.Layout.Name, len(d.Layout.Spots), free), nil
}

func (p *prober) checkReservations() (string, error) {
	rs, err := p.client.Reservations(true)
	if err != nil {
		return "", err
	}
	byClass := map[string]*Class{}
	for i := range p.schedule {
		byClass[p.schedule[i].ID] = &p.schedule[i]
	}
	crosschecked, guestWaitlist := 0, 0
	for i := range rs {
		r := &rs[i]
		if r.ID == "" || r.Status == "" {
			return "", fmt.Errorf("reservation with missing id/status (id %q, status %q)", r.ID, r.Status)
		}
		if r.ClassSession == nil {
			continue
		}
		// Personalization cross-check: an upcoming reservation whose class is
		// in the schedule we just fetched must be flagged there.
		if cl := byClass[r.ClassSession.ID]; cl != nil && (r.ReservationType == "standard" || r.ReservationType == "waitlist") {
			if r.ForGuest() && r.ReservationType == "waitlist" {
				// The class carries one guest flag, is_user_guest_reserved,
				// and no guest counterpart of is_user_waitlisted, so nothing
				// is sure to mark a guest's waitlist entry: not checkable.
				guestWaitlist++
				continue
			}
			// A reservation the account made for a guest is flagged
			// is_user_guest_reserved, not is_user_reserved.
			flagged := cl.IsUserReserved || cl.IsUserWaitlisted || (r.ForGuest() && cl.IsUserGuestReserved)
			if !flagged {
				return "", fmt.Errorf("reservation %s exists for class %s but the schedule does not flag it reserved/waitlisted — personalization drift?", r.ID, cl.ID)
			}
			crosschecked++
		}
		// Remember a reservation the spot-change dry run can validate.
		if p.changeRes == nil && r.ReservationType == "standard" && r.Spot != nil &&
			!r.ClassSession.StartDatetime.IsZero() && r.ClassSession.StartDatetime.After(p.now.Add(5*time.Minute)) {
			p.changeRes = r
		}
	}
	p.resFetched = true
	detail := fmt.Sprintf("%d upcoming; %d cross-checked against schedule flags", len(rs), crosschecked)
	if guestWaitlist > 0 {
		detail += fmt.Sprintf("; %d guest waitlist not checkable", guestWaitlist)
	}
	return detail, nil
}

func (p *prober) checkCredits() (string, error) {
	memberships, credits, err := loadCredits(p.client, true)
	if err != nil {
		return "", err
	}
	active := 0
	for i := range memberships {
		if memberships[i].ID == "" {
			return "", fmt.Errorf("membership with an empty id (name %q)", memberships[i].Name)
		}
		if memberships[i].IsActive {
			active++
		}
	}
	for i := range credits {
		if credits[i].ID == "" {
			return "", fmt.Errorf("credit entry with an empty id (name %q)", credits[i].Name)
		}
	}
	return fmt.Sprintf("%d memberships (%d active), %d credit entries incl. inactive", len(memberships), active, len(credits)), nil
}

func (p *prober) checkRecommend() (string, error) {
	r, err := computeRecommend(p.client, p.home)
	if err != nil {
		return "", err
	}
	if r.Currency == "" {
		return "", fmt.Errorf("recommendation has no currency")
	}
	if _, err := json.Marshal(r.payload()); err != nil {
		return "", fmt.Errorf("recommendation payload does not marshal: %v", err)
	}
	if r.Rate == 0 {
		return fmt.Sprintf("no attendance in the past year; %d packs priced", len(r.Packs)), nil
	}
	if len(r.Options) == 0 {
		return "", fmt.Errorf("cadence is %.1f classes/month but no plan options were priced", r.Rate)
	}
	best := r.Options[0]
	return fmt.Sprintf("cadence %.1f/mo (%s); %d options, top: %s at %s/mo",
		r.Rate, r.Basis, len(r.Options), best.Label, fmtMoney(best.Monthly, r.Currency)), nil
}

func (p *prober) checkBookDryRun() (string, error) {
	if p.candidate == nil {
		return "", probeSkip{"no bookable class picked"}
	}
	// planBooking is exactly what `book -dry-run` executes: class state,
	// payment option and spot selection, stopping before the reservation
	// POST, which the probe never makes.
	plan, err := planBooking(p.client, p.candidate.ID, "", p.prefer, "standard", nil)
	if err != nil {
		return "", err
	}
	if plan.Payment == nil || plan.Payment.ID == "" {
		return "", fmt.Errorf("booking plan for class %s has no payment option", p.candidate.ID)
	}
	// A membership's own booking window is what a dry run is checked against
	// (window.go); if it can no longer be read, dry runs go back to passing
	// for classes Barry's then refuses as too early.
	if plan.Payment.MembershipID() != "" && plan.Opening.Rule == "" {
		return "", fmt.Errorf("class %s: no booking window could be read for membership payment %q (booking_window_display %q)",
			p.candidate.ID, plan.Payment.Description, plan.Payment.BookingWindow())
	}
	if plan.NotOpen != nil {
		return "", probeSkip{fmt.Sprintf("class %s: %v", p.candidate.ID, plan.NotOpen)}
	}
	if len(plan.Detail.Layout.Spots) > 0 && (plan.Spot == nil || plan.Spot.ID == "") {
		return "", fmt.Errorf("class %s has a spot layout but the plan picked no spot", p.candidate.ID)
	}
	spot := "no pick-a-spot layout"
	if plan.Spot != nil {
		spot = fmt.Sprintf("spot %s (%s)", plan.Spot.Name, plan.Spot.SpotType.Name)
	}
	window := ""
	if plan.Opening.Rule != "" {
		window = fmt.Sprintf(" (%s: open since %s)", plan.Opening.Rule, plan.Opening.clock(plan.Opening.At))
	}
	return fmt.Sprintf("class %s: payment %q%s, %s — validated, nothing booked", p.candidate.ID, plan.Payment.Description, window, spot), nil
}

func (p *prober) checkChangeSpotDryRun() (string, error) {
	if p.changeRes == nil {
		if p.resFetched {
			return "", probeSkip{"no upcoming reservation holds a spot to test a change against"}
		}
		return "", probeSkip{"list_reservations failed"}
	}
	// planSpotChange is exactly what `change-spot -dry-run` executes; the
	// swap_spots POST never happens.
	plan, err := planSpotChange(p.client, p.changeRes.ID, "", "", p.prefer, nil)
	if errors.Is(err, errNoFreeSpots) {
		return "", probeSkip{fmt.Sprintf("reservation %s's class has no free spot to move to", p.changeRes.ID)}
	}
	if err != nil {
		return "", err
	}
	if plan.To == nil || plan.To.ID == "" || plan.To.ID == plan.From.ID {
		return "", fmt.Errorf("spot-change plan for reservation %s picked an unusable destination", p.changeRes.ID)
	}
	return fmt.Sprintf("reservation %s could move %s → %s — validated, nothing changed",
		plan.Reservation.ID, plan.From.Name, plan.To.Name), nil
}
