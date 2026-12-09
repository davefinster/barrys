package main

// Booking windows. When a class opens for booking depends on what pays for
// it: every membership has its own rule ("Reserve from 12:00 PM 7 days in
// advance"), and Barry's applies it only when the reservation is created.
// Nothing it sends before that applies it (live tenant, 2026-12-08):
//
//   - A class's booking_start_datetime is, logged in, the widest window among
//     the account's memberships. That includes a membership that ends before
//     the class and so cannot pay for it. Logged out, it is the studio's
//     default.
//   - payment_options lists a membership with no error_code for a class whose
//     booking has not opened for that membership, or for anyone.
//
// So an account whose 10-day membership was about to end, with a 7-day one to
// follow, was shown classes as open three days before it could book them.

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	// The live tenant names its studios' timezones by old aliases such as
	// "US/Pacific", which newer distributions no longer ship.
	_ "time/tzdata"
)

// bookingWindow is a membership's booking rule: booking opens Days before the
// class's date, at Hour:Minute in the studio's timezone.
type bookingWindow struct {
	Hour, Minute, Days int
}

var bookingWindowRule = regexp.MustCompile(`(?i)^reserve from (\d{1,2}):(\d{2}) ?([ap])m (\d{1,4}) days? in advance\.?$`)

// cleanWindow is a booking_window_display with plain spaces. The live tenant
// puts a narrow no-break space (U+202F) between the time and AM/PM, which
// neither matches \s nor prints as itself under %q.
func cleanWindow(display string) string {
	return strings.Join(strings.Fields(display), " ")
}

// parseBookingWindow reads a booking_window_display. The one form seen is
// "Reserve from 12:00 PM 10 days in advance"; anything else is not guessed at.
func parseBookingWindow(display string) (bookingWindow, bool) {
	m := bookingWindowRule.FindStringSubmatch(cleanWindow(display))
	if m == nil {
		return bookingWindow{}, false
	}
	hour, _ := strconv.Atoi(m[1])
	minute, _ := strconv.Atoi(m[2])
	days, _ := strconv.Atoi(m[4])
	if hour < 1 || hour > 12 || minute > 59 {
		return bookingWindow{}, false
	}
	hour %= 12
	if strings.EqualFold(m[3], "p") {
		hour += 12
	}
	return bookingWindow{Hour: hour, Minute: minute, Days: days}, true
}

// opensFor is when w opens booking for cl. It is false when the class's date
// or its studio's timezone cannot be read.
func (w bookingWindow) opensFor(cl *Class) (time.Time, bool) {
	zone := studioZone(cl)
	if zone == nil {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation("2006-01-02", cl.StartDate, zone)
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day()-w.Days, w.Hour, w.Minute, 0, 0, zone), true
}

// studioZone is the timezone of cl's studio. Where its name cannot be loaded
// it is the UTC offset of the class's own booking_start_datetime instead,
// which differs only across a clock change.
func studioZone(cl *Class) *time.Location {
	if cl.Location.Timezone != "" {
		if zone, err := time.LoadLocation(cl.Location.Timezone); err == nil {
			return zone
		}
	}
	if t, err := time.Parse(time.RFC3339, cl.BookingStart); err == nil {
		return t.Location()
	}
	return nil
}

// bookingOpening is when booking opens for one class with the payment option
// a booking of it would use.
type bookingOpening struct {
	At      time.Time // zero when unknown
	Payment string    // the option's description
	// Rule is the paying membership's own rule (cleanWindow) when At was
	// worked out from it. When it is empty, At is the class's
	// booking_start_datetime.
	Rule string
	// Listed is the class's booking_start_datetime, set when it is earlier
	// than At and At is still ahead. Wider is then the membership whose
	// window it is, when one of the account's matches it.
	Listed time.Time
	Wider  *Membership

	classDate string
	timezone  string
}

// openingFor works out when booking opens for cl when pay pays for it. It
// fetches the account's memberships only when the option does not carry its
// own rule, or to name the membership behind an earlier listed time. That
// fetch is best effort: without it the answer is explained less, not wrong.
func openingFor(c *Client, cl *Class, pay *PaymentOption, now time.Time) *bookingOpening {
	o := &bookingOpening{Payment: pay.Description, classDate: cl.StartDate, timezone: cl.Location.Timezone}
	listed, _ := time.Parse(time.RFC3339, cl.BookingStart)
	o.At = listed

	var all []Membership
	fetched := false
	memberships := func() []Membership {
		if !fetched {
			all, _ = c.Memberships()
			fetched = true
		}
		return all
	}

	rule := cleanWindow(pay.BookingWindow())
	if rule == "" && pay.MembershipID() != "" {
		for _, m := range memberships() {
			if m.ID == pay.MembershipID() {
				rule = cleanWindow(m.BookingWindow)
			}
		}
	}
	w, ok := parseBookingWindow(rule)
	if !ok {
		return o
	}
	at, ok := w.opensFor(cl)
	if !ok {
		return o
	}
	o.At, o.Rule = at, rule
	if listed.IsZero() || !listed.Before(at) || !at.After(now) {
		return o
	}

	o.Listed = listed
	for _, m := range memberships() {
		if !m.IsActive || m.ID == pay.MembershipID() {
			continue
		}
		mw, ok := parseBookingWindow(m.BookingWindow)
		if !ok {
			continue
		}
		if t, ok := mw.opensFor(cl); !ok || !t.Equal(listed) {
			continue
		}
		// Prefer the one that explains itself: over before the class.
		if o.Wider == nil || endsBefore(&m, cl.StartDate) {
			o.Wider = &m
		}
	}
	return o
}

// endsBefore reports whether m's last day is before date (YYYY-MM-DD). A
// membership with no end date, or an unreadable one, does not.
func endsBefore(m *Membership, date string) bool {
	if len(m.EndDate) < len("2006-01-02") {
		return false
	}
	end := m.EndDate[:len("2006-01-02")]
	if _, err := time.Parse("2006-01-02", end); err != nil {
		return false
	}
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return false
	}
	return end < date
}

// notOpen is the refusal to expect from Barry's while the opening is still
// ahead: nil once it has passed, or when it is not known.
func (o *bookingOpening) notOpen(now time.Time) error {
	if o.At.IsZero() || !o.At.After(now) {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "booking for this class is not open yet: it opens %s", o.clock(o.At))
	if o.timezone != "" {
		fmt.Fprintf(&b, " (%s)", o.timezone)
	}
	if o.Rule == "" {
		return errors.New(b.String())
	}
	fmt.Fprintf(&b, " for what would pay for it, %s, whose booking window is \"%s\".", o.Payment, o.Rule)
	switch {
	case o.Listed.IsZero():
	case o.Wider == nil:
		fmt.Fprintf(&b, " The schedule's earlier time, %s, is the widest booking window on the account, not this payment's.", o.clock(o.Listed))
	default:
		fmt.Fprintf(&b, " The schedule's earlier time, %s, is the booking window of %s (\"%s\")", o.clock(o.Listed), o.Wider.Name, cleanWindow(o.Wider.BookingWindow))
		if endsBefore(o.Wider, o.classDate) {
			fmt.Fprintf(&b, ", which ends %s, before this class, so it cannot pay for it.", o.Wider.EndDate[:len("2006-01-02")])
		} else {
			b.WriteString(", which is not what would pay for this class.")
		}
	}
	return errors.New(b.String())
}

func (o *bookingOpening) clock(t time.Time) string {
	return t.Format("Mon Jan 2 3:04 PM")
}
