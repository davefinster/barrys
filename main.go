package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

func main() {
	var (
		date     = flag.String("date", "", "start date YYYY-MM-DD (default: today)")
		days     = flag.Int("days", 1, "number of days to fetch starting at -date")
		location = flag.String("location", "", "comma-separated location IDs (default: the home studio in your preferences)")
		region   = flag.String("region", "", "region ID (all locations in the region; overrides -location)")
		// The environment is read after parsing, never as a flag default: -h
		// prints every default, and would print the password with them.
		email    = flag.String("email", "", "account email (default: $BARRYS_EMAIL)")
		password = flag.String("password", "", "account password (default: $BARRYS_PASSWORD)")
		jsonOut  = flag.Bool("json", false, "print JSON instead of a table")
		listLoc  = flag.Bool("list-locations", false, "list every Barry's location ID and exit")
		tenant   = flag.String("tenant", defaultTenant, "Mariana Tek tenant base URL")
		clientID = flag.String("client-id", defaultClientID, "OAuth client id of the booking widget")
		verbose  = flag.Bool("v", false, "verbose logging to stderr")

		classID  = flag.String("class", "", "class ID (shown by the schedule and -json output)")
		spotName = flag.String("spot", "", "book/change-spot: spot name such as T-9 or DF-26 (default: the first free one in your preferences' \"start\" list, else the first free spot)")
		resType  = flag.String("type", "standard", "book: reservation type: standard, standby or waitlist")
		resID    = flag.String("reservation", "", "cancel/change-spot: reservation ID (see 'barrys reservations')")
		dryRun   = flag.Bool("dry-run", false, "book/change-spot: validate everything but write nothing")
		force    = flag.Bool("force", false, "cancel: proceed even when it is a penalty (late) cancel")
		all      = flag.Bool("all", false, "credits: include expired, used-up and inactive entries")
		check    = flag.Bool("check", false, "prefs: also check the studios against Barry's own list")
		envLine  = flag.Bool("env", false, "prefs: print the preferences as one BARRYS_PREFS=… line, to keep in an environment's variables")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `barrys — Barry's class schedule, spot availability & booking (unofficial)

Usage: barrys [command] [flags]

Commands:
  (none)         show the schedule
  spots          show the spot map of one class     barrys spots -class 1234567
  book           book a class                       barrys book -class 1234567 [-spot T-9] [-dry-run]
  change-spot    move a booking to another spot     barrys change-spot -reservation 7654321 -spot T-20
  cancel         cancel a reservation               barrys cancel -reservation 7654321 [-force]
  reservations   list your upcoming reservations
  credits        show memberships & class credits   barrys credits [-all]
  buy            packages & memberships for sale    barrys buy [-location <id>] [-all]
  recommend      cheapest way to pay for your cadence, from attendance history
  prefs          show your preferences as understood   barrys prefs [-check] [-env] [-json]
  probe          live health check of every read-only & dry-run path   barrys probe [-json]

Schedule examples:
  barrys -list-locations                 every studio, with location and region IDs
  barrys                                 today at your home studio (from your preferences)
  barrys -location <id>,<id>             today at those studios
  barrys -date 2026-08-07 -days 3        three days starting Aug 7
  barrys -region <id>                    every studio in a region
  barrys -json                           machine-readable output

The schedule works without login. Everything about your account needs
BARRYS_EMAIL and BARRYS_PASSWORD in the environment, or a previously cached
login in ~/.config/barrys/token.json.

Your preferences are your home studio and where you like to start a class.
They are read from preferences.json, in the current directory or beside this
program, else from the BARRYS_PREFS environment variable, which holds the
same thing on one line (barrys prefs -env prints it). See README.md.

Flags:
`)
		flag.PrintDefaults()
	}

	args := os.Args[1:]
	cmd := "schedule"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}
	flag.CommandLine.Parse(args)
	if *email == "" {
		*email = os.Getenv("BARRYS_EMAIL")
	}
	if *password == "" {
		*password = os.Getenv("BARRYS_PASSWORD")
	}

	client := NewClient(*tenant, *clientID)
	client.Verbose = *verbose

	creds := &loginSource{email: *email, password: *password}

	// Preferences that cannot be used stop everything but the two commands
	// that are needed to fix them.
	prefs, err := loadPreferences()
	if err != nil && cmd != "prefs" && !*listLoc {
		die(err)
	}
	prefs.applyTimezone()
	// home is the one studio a command without -location is about.
	home := func() string {
		id := strings.TrimSpace(strings.Split(*location, ",")[0])
		if id == "" {
			id = prefs.homeID()
		}
		if id == "" {
			die(errNoStudio)
		}
		return id
	}

	if *listLoc {
		locs, err := client.Locations()
		if err != nil {
			die(err)
		}
		printLocations(locs)
		return
	}

	switch cmd {
	case "schedule":
		// Login is optional here: only warn when credentials were supplied.
		if err := client.EnsureAuth(creds); err != nil && (*email != "" || *password != "") {
			fmt.Fprintf(os.Stderr, "warning: login failed (%v); showing schedule without account info\n", err)
		}
		locations := *location
		if locations == "" && *region == "" {
			locations = home()
		}
		runSchedule(client, *date, *days, locations, *region, *jsonOut)
	case "reservations":
		mustAuth(client, creds)
		cmdReservations(client, *jsonOut)
	case "credits":
		mustAuth(client, creds)
		cmdCredits(client, *all, *jsonOut)
	case "buy":
		// Public endpoint; a login only personalizes promo validity.
		_ = client.EnsureAuth(creds)
		cmdBuy(client, home(), *all, *jsonOut)
	case "recommend":
		mustAuth(client, creds)
		cmdRecommend(client, home(), *jsonOut)
	case "spots":
		mustAuth(client, creds)
		cmdSpots(client, *classID, *jsonOut)
	case "book":
		mustAuth(client, creds)
		cmdBook(client, *classID, *spotName, prefs.Start, *resType, *dryRun)
	case "change-spot":
		mustAuth(client, creds)
		cmdChangeSpot(client, *resID, *classID, *spotName, prefs.Start, *dryRun)
	case "cancel":
		mustAuth(client, creds)
		cmdCancel(client, *resID, *classID, *force)
	case "prefs":
		cmdPrefs(client, prefs, err, *check, *envLine, *jsonOut)
	case "probe":
		cmdProbe(client, creds, home(), prefs.Start, *jsonOut)
	default:
		die(fmt.Errorf("unknown command %q (try: barrys -h)", cmd))
	}
}

func mustAuth(c *Client, creds *loginSource) {
	if err := c.EnsureAuth(creds); err != nil {
		die(err)
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

// ---------- schedule ----------

func runSchedule(client *Client, date string, days int, location, region string, jsonOut bool) {
	start := time.Now()
	if date != "" {
		var err error
		start, err = time.Parse("2006-01-02", date)
		if err != nil {
			die(fmt.Errorf("bad -date %q (want YYYY-MM-DD)", date))
		}
	}
	classes, err := fetchSchedule(client, start, days, strings.Split(location, ","), region)
	if err != nil {
		die(err)
	}

	if jsonOut {
		printJSON(classes)
		return
	}
	printTable(classes, client.Token != "")
}

// fetchSchedule fetches every class in [start, start+days) and sorts by
// start time, then location, then name.
func fetchSchedule(c *Client, start time.Time, days int, locations []string, region string) ([]Class, error) {
	if days < 1 {
		days = 1
	}
	end := start.AddDate(0, 0, days-1)

	classes, err := c.Classes(start.Format("2006-01-02"), end.Format("2006-01-02"), locations, region)
	if err != nil {
		return nil, err
	}
	sort.Slice(classes, func(i, j int) bool {
		a, b := classes[i], classes[j]
		if !a.StartDatetime.Equal(b.StartDatetime) {
			return a.StartDatetime.Before(b.StartDatetime)
		}
		if a.Location.Name != b.Location.Name {
			return a.Location.Name < b.Location.Name
		}
		return a.Name < b.Name
	})
	return classes, nil
}

// ---------- table output ----------

func printTable(classes []Class, loggedIn bool) {
	if len(classes) == 0 {
		fmt.Println("No classes found for that date/location.")
		return
	}

	locSet := map[string]bool{}
	for _, cl := range classes {
		locSet[cl.Location.ID] = true
	}
	multiLoc := len(locSet) > 1
	now := time.Now()

	byDate := map[string][]Class{}
	var dates []string
	for _, cl := range classes {
		if _, ok := byDate[cl.StartDate]; !ok {
			dates = append(dates, cl.StartDate)
		}
		byDate[cl.StartDate] = append(byDate[cl.StartDate], cl)
	}
	sort.Strings(dates)

	for _, d := range dates {
		day := byDate[d]
		header := d
		if t, err := time.Parse("2006-01-02", d); err == nil {
			header = t.Format("Monday, January 2, 2006")
		}
		fmt.Printf("%s — %d classes\n\n", header, len(day))

		w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		cols := []string{"TIME", "CLASS", "ID", "INSTRUCTOR", "AVAIL", "SPOT BREAKDOWN", "STATUS"}
		if multiLoc {
			cols = append([]string{cols[0], "LOCATION"}, cols[1:]...)
		}
		fmt.Fprintln(w, strings.Join(cols, "\t"))
		for _, cl := range day {
			row := []string{
				fmtClock(cl.StartTime),
				truncate(cl.Name, 46),
				cl.ID,
				truncate(instructorNames(cl), 24),
				fmt.Sprintf("%d/%d", cl.AvailableSpotCount, cl.Capacity),
				spotDetail(cl.SpotOptions),
				status(cl, now),
			}
			if multiLoc {
				row = append([]string{row[0], truncate(cl.Location.Name, 20)}, row[1:]...)
			}
			fmt.Fprintln(w, strings.Join(row, "\t"))
		}
		w.Flush()
		fmt.Println()
	}
	if loggedIn {
		fmt.Println("✓ logged in — STATUS reflects your bookings/waitlists")
	}
}

func fmtClock(hms string) string {
	if t, err := time.Parse("15:04:05", hms); err == nil {
		return t.Format("3:04 PM")
	}
	return hms
}

func instructorNames(cl Class) string {
	var names []string
	for _, in := range cl.Instructors {
		if in.Name != "" {
			names = append(names, in.Name)
		}
	}
	if len(names) == 0 {
		return "-"
	}
	return strings.Join(names, " + ")
}

func spotDetail(so SpotOptions) string {
	parts := []string{fmt.Sprintf("main %d", so.PrimaryAvailability)}
	if so.SecondaryCapacity > 0 || so.SecondaryAvailability > 0 {
		parts = append(parts, fmt.Sprintf("2nd %d", so.SecondaryAvailability))
	}
	if so.StandbyCapacity > 0 {
		parts = append(parts, fmt.Sprintf("stby %d/%d", so.StandbyAvailability, so.StandbyCapacity))
	}
	if so.WaitlistCapacity > 0 {
		parts = append(parts, fmt.Sprintf("wait %d/%d", so.WaitlistAvailability, so.WaitlistCapacity))
	}
	return strings.Join(parts, " · ")
}

func status(cl Class, now time.Time) string {
	switch {
	case cl.IsCancelled:
		return "CANCELLED"
	case cl.IsUserReserved:
		return "BOOKED ✓"
	case cl.IsUserWaitlisted:
		return "WAITLISTED ✓"
	case cl.IsUserGuestReserved:
		// Only a guest's spot is held: the account can still book its own.
		return "GUEST BOOKED ✓ · " + openStatus(cl, now)
	}
	return openStatus(cl, now)
}

// openStatus describes whether a class can be booked: not yet open, full
// (with the waitlist's state), or open.
func openStatus(cl Class, now time.Time) string {
	if bs, err := time.Parse(time.RFC3339, cl.BookingStart); err == nil && bs.After(now) {
		return "booking opens " + bs.Format("Jan 2 3:04 PM")
	}
	if cl.AvailableSpotCount == 0 {
		so := cl.SpotOptions
		if so.WaitlistAvailability > 0 {
			return fmt.Sprintf("FULL · %d waitlist open", so.WaitlistAvailability)
		}
		return "FULL · waitlist full"
	}
	return "open"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// ---------- booking ----------

func classWhen(cl *Class) string {
	when := cl.StartDate
	if t, err := time.Parse("2006-01-02", cl.StartDate); err == nil {
		when = t.Format("Mon Jan 2 2006")
	}
	return fmt.Sprintf("%s %s at %s", when, fmtClock(cl.StartTime), cl.Location.Name)
}

func cmdBook(c *Client, classID, spotName string, prefer []string, resType string, dryRun bool) {
	if classID == "" {
		die(fmt.Errorf("book needs -class <id>; class IDs are in the schedule output"))
	}
	res, err := book(c, classID, spotName, prefer, resType, dryRun, func(format string, args ...any) {
		fmt.Printf(format, args...)
	})
	if err != nil {
		die(err)
	}
	if dryRun {
		fmt.Println("\n[dry-run] everything checks out — stopped before creating the reservation.")
		return
	}
	fmt.Printf("\nBooked ✓   reservation %s (status: %s", res.ID, res.Status)
	if res.WaitlistPosition != nil {
		fmt.Printf(", waitlist position %d", *res.WaitlistPosition)
	}
	fmt.Println(")")
	fmt.Printf("Cancel anytime with: barrys cancel -reservation %s\n", res.ID)
}

// book plans a booking and, unless dryRun is set, makes it.
//
// A dry run sends nothing. It returns no reservation, and an error when the
// plan fails or the booking window is still closed. A real booking is sent
// even when the plan expects it to be refused as too early, because only
// Barry's knows for sure; its refusal is then followed by the plan's
// explanation.
func book(c *Client, classID, spotName string, prefer []string, resType string, dryRun bool, progress func(format string, args ...any)) (*Reservation, error) {
	plan, err := planBooking(c, classID, spotName, prefer, resType, progress)
	if err != nil {
		return nil, err
	}
	if dryRun {
		return nil, plan.NotOpen
	}
	res, err := c.CreateReservation(classID, plan.SpotID(), plan.ResType, plan.Payment.ID)
	if err != nil {
		return nil, plan.refused(err)
	}
	return res, nil
}

// bookingPlan is a fully validated booking: the class checks passed and a
// payment option (plus a spot, where the class has pick-a-spot) is resolved.
// Creating the reservation is the caller's final, separate step so that
// dry runs stop here.
type bookingPlan struct {
	Detail  *ClassDetail
	ResType string
	Payment *PaymentOption
	Spot    *Spot // nil for standby/waitlist or classes without a spot layout
	// Opening is when booking opens for the class with Payment, and NotOpen
	// the refusal to expect while that is still ahead. A dry run fails on
	// NotOpen. A real booking is still sent, because only Barry's knows for
	// sure, and NotOpen then explains its refusal (see refused).
	Opening *bookingOpening
	NotOpen error
}

// refused is Barry's refusal to create the reservation, followed by the
// reason the plan already had to expect one.
func (p *bookingPlan) refused(err error) error {
	if p.NotOpen == nil {
		return err
	}
	return fmt.Errorf("%w\n%v", err, p.NotOpen)
}

func (p *bookingPlan) SpotID() string {
	if p.Spot == nil {
		return ""
	}
	return p.Spot.ID
}

// planBooking runs every pre-booking check the booking widget would: class
// state, a usable payment option, that option's booking window, and spot
// selection. spotName names the spot to take; when it is empty the spot is
// the first free one in prefer (see chooseSpot). progress receives
// human-readable lines as facts are established (nil to discard them).
func planBooking(c *Client, classID, spotName string, prefer []string, resType string, progress func(format string, args ...any)) (*bookingPlan, error) {
	if progress == nil {
		progress = func(string, ...any) {}
	}
	resType = strings.ToLower(resType)
	if resType != "standard" && resType != "standby" && resType != "waitlist" {
		return nil, fmt.Errorf("bad reservation type %q (want standard, standby or waitlist)", resType)
	}

	d, err := c.ClassDetail(classID)
	if err != nil {
		return nil, err
	}
	progress("Class      %s\n", d.Name)
	progress("When       %s (%s)\n", classWhen(&d.Class), d.Location.Timezone)
	progress("Open       %d/%d spots · %s\n", d.AvailableSpotCount, d.Capacity, spotDetail(d.SpotOptions))
	switch {
	case d.IsCancelled:
		return nil, fmt.Errorf("this class is cancelled")
	case d.IsUserReserved:
		return nil, fmt.Errorf("you are already booked in this class")
	case d.IsUserWaitlisted:
		return nil, fmt.Errorf("you are already waitlisted for this class")
	case resType == "standard" && d.AvailableSpotCount == 0:
		return nil, fmt.Errorf("class is full — retry with reservation type waitlist (or standby)")
	}

	opts, err := c.PaymentOptions(classID)
	if err != nil {
		return nil, err
	}
	var pay *PaymentOption
	for i := range opts {
		if opts[i].ErrorCode == nil {
			pay = &opts[i]
			break
		}
	}
	if pay == nil {
		var msg strings.Builder
		msg.WriteString("no usable payment option on your account (no valid membership/credits for this class)")
		for _, o := range opts {
			if o.ErrorMessage != nil {
				fmt.Fprintf(&msg, "\n  %s: %s", o.Description, *o.ErrorMessage)
			}
		}
		return nil, fmt.Errorf("%s", msg.String())
	}
	progress("Payment    %s\n", pay.Description)

	now := time.Now()
	opening := openingFor(c, &d.Class, pay, now)
	notOpen := opening.notOpen(now)
	if notOpen != nil {
		progress("Opens      %s — not open yet\n", opening.clock(opening.At))
	}

	var spot *Spot
	if resType == "standard" && len(d.Layout.Spots) > 0 {
		var why string
		spot, why, err = chooseSpot(d, spotName, prefer)
		if err != nil {
			return nil, err
		}
		progress("Spot       %s (%s)%s\n", spot.Name, spot.SpotType.Name, why)
	}
	return &bookingPlan{Detail: d, ResType: resType, Payment: pay, Spot: spot, Opening: opening, NotOpen: notOpen}, nil
}

// errNoFreeSpots marks a class whose every spot is taken — a legitimate world
// state, which the probe's dry-run checks treat as a skip rather than a fail.
var errNoFreeSpots = errors.New("no free spots in this class")

// chooseSpot picks the spot a booking or a spot change takes, and says why
// when the choice was not the caller's own:
//
//   - name, when it is set: that spot or an error. Nothing else is tried.
//   - otherwise the first entry of prefer with a free spot. An entry is a
//     spot's name ("T-12") or a spot type's ("Treadmill"), matched without
//     regard to case; a type means its first free spot in natural order.
//   - otherwise the first free spot, primary types (treadmills) first.
//
// why is "" or starts with " — ", ready to follow the spot on a line.
func chooseSpot(d *ClassDetail, name string, prefer []string) (spot *Spot, why string, err error) {
	var free []*Spot
	for i := range d.Layout.Spots {
		s := &d.Layout.Spots[i]
		if s.IsAvailable {
			free = append(free, s)
		}
	}
	if len(free) == 0 {
		return nil, "", errNoFreeSpots
	}
	sort.Slice(free, func(i, j int) bool {
		if free[i].SpotType.IsPrimary != free[j].SpotType.IsPrimary {
			return free[i].SpotType.IsPrimary
		}
		return naturalLess(free[i].Name, free[j].Name)
	})
	if name != "" {
		for _, s := range free {
			if strings.EqualFold(s.Name, name) {
				return s, "", nil
			}
		}
		for i := range d.Layout.Spots {
			if strings.EqualFold(d.Layout.Spots[i].Name, name) {
				return nil, "", fmt.Errorf("spot %s is taken; free spots: %s", d.Layout.Spots[i].Name, spotNames(free))
			}
		}
		return nil, "", fmt.Errorf("no spot named %q in this class; free spots: %s", name, spotNames(free))
	}
	for i, want := range prefer {
		want = strings.TrimSpace(want)
		for _, s := range free {
			if strings.EqualFold(s.Name, want) || strings.EqualFold(s.SpotType.Name, want) {
				return s, fmt.Sprintf(" — preference %d of %d (%s)", i+1, len(prefer), want), nil
			}
		}
	}
	if len(prefer) > 0 {
		return free[0], fmt.Sprintf(" — none of your preferred starts is free (%s); this is the first free spot", strings.Join(prefer, ", ")), nil
	}
	return free[0], "", nil
}

func spotNames(spots []*Spot) string {
	names := make([]string, len(spots))
	for i, s := range spots {
		names[i] = s.Name
	}
	return strings.Join(names, " ")
}

// naturalLess orders T-2 before T-10.
func naturalLess(a, b string) bool {
	an, aerr := strconv.Atoi(strings.TrimFunc(a, func(r rune) bool { return r < '0' || r > '9' }))
	bn, berr := strconv.Atoi(strings.TrimFunc(b, func(r rune) bool { return r < '0' || r > '9' }))
	if aerr == nil && berr == nil {
		pa, pb := numPrefix(a), numPrefix(b)
		if pa != pb {
			return pa < pb
		}
		return an < bn
	}
	return a < b
}

func numPrefix(s string) string {
	if i := strings.IndexAny(s, "0123456789"); i >= 0 {
		return s[:i]
	}
	return s
}

// ---------- cancel ----------

func cmdCancel(c *Client, resID, classID string, force bool) {
	if resID == "" && classID == "" {
		die(fmt.Errorf("cancel needs -reservation <id> (see 'barrys reservations') or -class <id>"))
	}
	out, err := performCancel(c, resID, classID, force, func(format string, args ...any) {
		fmt.Printf(format, args...)
	})
	if errors.Is(err, errPenaltyCancel) {
		die(fmt.Errorf("this counts as a late/penalty cancel — rerun with -force to confirm"))
	}
	if err != nil {
		die(err)
	}
	if out.StatusAfter != "" {
		fmt.Printf("\nCancelled ✓  reservation %s (status now: %s)\n", out.Reservation.ID, out.StatusAfter)
	} else {
		fmt.Printf("\nCancelled ✓  reservation %s\n", out.Reservation.ID)
	}
}

// errPenaltyCancel marks a cancel refused because it would incur a late
// penalty and force was not set; callers word their own confirmation hint.
var errPenaltyCancel = errors.New("late/penalty cancel")

type cancelOutcome struct {
	Reservation *Reservation // pre-cancel state
	Penalty     *CancelPenalty
	StatusAfter string // status re-read after cancelling ("" if unavailable)
}

// resolveReservationID passes a non-empty resID through unchanged;
// otherwise it finds the upcoming reservation for classID. When the account
// holds both its own spot and a guest's in that class, its own wins.
func resolveReservationID(c *Client, resID, classID string) (string, error) {
	if resID != "" {
		return resID, nil
	}
	if classID == "" {
		return "", fmt.Errorf("need a reservation ID or a class ID")
	}
	rs, err := c.Reservations(true)
	if err != nil {
		return "", err
	}
	guest := ""
	for _, r := range rs {
		if r.ClassSession == nil || r.ClassSession.ID != classID {
			continue
		}
		if !r.ForGuest() {
			return r.ID, nil
		}
		if guest == "" {
			guest = r.ID
		}
	}
	if guest != "" {
		return guest, nil
	}
	return "", fmt.Errorf("no upcoming reservation found for class %s", classID)
}

// performCancel cancels one reservation, looked up by reservation ID or —
// when resID is empty — by class ID among the upcoming reservations. It
// checks the cancel penalty first and, unless force is set, refuses a
// late/penalty cancel with an error wrapping errPenaltyCancel. progress may be
// nil.
func performCancel(c *Client, resID, classID string, force bool, progress func(format string, args ...any)) (*cancelOutcome, error) {
	if progress == nil {
		progress = func(string, ...any) {}
	}
	resID, err := resolveReservationID(c, resID, classID)
	if err != nil {
		return nil, err
	}

	res, err := c.Reservation(resID)
	if err != nil {
		return nil, err
	}
	progress("Reservation  %s (%s%s, status: %s)\n", res.ID, res.ReservationType, guestNote(res), res.Status)
	if res.ClassSession != nil {
		progress("Class        %s — %s\n", res.ClassSession.Name, classWhen(res.ClassSession))
	}
	if res.Spot != nil {
		progress("Spot         %s (%s)\n", res.Spot.Name, res.Spot.SpotType.Name)
	}

	pen, err := c.CancelPenalty(resID)
	if err != nil {
		return nil, err
	}
	progress("Policy       %s\n", pen.Policy())
	if pen.Costs() && !force {
		return nil, fmt.Errorf("%w: %s", errPenaltyCancel, strings.TrimRight(pen.Policy(), ". "))
	}

	if _, err := c.CancelReservation(resID); err != nil {
		return nil, err
	}
	out := &cancelOutcome{Reservation: res, Penalty: pen}
	if after, err := c.Reservation(resID); err == nil {
		out.StatusAfter = after.Status
	}
	return out, nil
}

// ---------- change spot ----------

// spotChangePlan is a fully validated spot change: the reservation holds a
// spot in an upcoming class and the destination spot is free. Performing
// the swap is the caller's final, separate step so that dry runs stop here.
type spotChangePlan struct {
	Reservation *Reservation
	From        *Spot // the spot the reservation holds now
	To          *Spot // the free spot to move to
}

// planSpotChange runs every check a spot change needs: it finds the
// reservation (by ID, or by class ID among the upcoming reservations),
// verifies it holds a spot in a class that hasn't started, and resolves the
// destination by name — or auto-picks the best free spot (like booking:
// the first free spot in prefer, else primary spots such as treadmills first)
// when name is empty. progress may be nil.
func planSpotChange(c *Client, resID, classID, spotName string, prefer []string, progress func(format string, args ...any)) (*spotChangePlan, error) {
	if progress == nil {
		progress = func(string, ...any) {}
	}
	resID, err := resolveReservationID(c, resID, classID)
	if err != nil {
		return nil, err
	}
	res, err := c.Reservation(resID)
	if err != nil {
		return nil, err
	}
	progress("Reservation  %s (%s%s, status: %s)\n", res.ID, res.ReservationType, guestNote(res), res.Status)
	cs := res.ClassSession
	if cs == nil {
		return nil, fmt.Errorf("reservation %s has no class session attached", res.ID)
	}
	progress("Class        %s — %s\n", cs.Name, classWhen(cs))
	if res.Spot == nil {
		return nil, fmt.Errorf("this %s reservation holds no spot to change (only booked spots can move; waitlist/standby entries have none)", res.ReservationType)
	}
	progress("Spot now     %s (%s)\n", res.Spot.Name, res.Spot.SpotType.Name)
	if !cs.StartDatetime.IsZero() && cs.StartDatetime.Before(time.Now()) {
		return nil, fmt.Errorf("this class already started")
	}

	d, err := c.ClassDetail(cs.ID)
	if err != nil {
		return nil, err
	}
	if d.IsCancelled {
		return nil, fmt.Errorf("this class is cancelled")
	}
	if len(d.Layout.Spots) == 0 {
		return nil, fmt.Errorf("no spot layout returned for this class — it may not offer pick-a-spot")
	}
	if spotName != "" && strings.EqualFold(res.Spot.Name, spotName) {
		return nil, fmt.Errorf("the reservation already has spot %s", res.Spot.Name)
	}
	to, why, err := chooseSpot(d, spotName, prefer)
	if err != nil {
		return nil, err
	}
	progress("Moving to    %s (%s)%s\n", to.Name, to.SpotType.Name, why)
	return &spotChangePlan{Reservation: res, From: res.Spot, To: to}, nil
}

func cmdChangeSpot(c *Client, resID, classID, spotName string, prefer []string, dryRun bool) {
	if resID == "" && classID == "" {
		die(fmt.Errorf("change-spot needs -reservation <id> (see 'barrys reservations') or -class <id>"))
	}
	plan, err := planSpotChange(c, resID, classID, spotName, prefer, func(format string, args ...any) {
		fmt.Printf(format, args...)
	})
	if err != nil {
		die(err)
	}

	if dryRun {
		fmt.Println("\n[dry-run] everything checks out — stopped before changing the spot.")
		return
	}

	res, err := c.SwapSpot(plan.Reservation.ID, plan.To.ID)
	if err != nil {
		die(err)
	}
	newSpot := plan.To.Name
	if res.Spot != nil {
		newSpot = res.Spot.Name
	}
	fmt.Printf("\nSpot changed ✓  %s → %s (reservation %s)\n", plan.From.Name, newSpot, plan.Reservation.ID)
}

// ---------- reservations ----------

// jsonReservation is the machine-readable reservation shape of
// `barrys reservations -json`.
type jsonReservation struct {
	ID               string `json:"id"`
	Status           string `json:"status"`
	Type             string `json:"type"`
	WaitlistPosition *int   `json:"waitlist_position,omitempty"`
	Spot             string `json:"spot,omitempty"`
	SpotType         string `json:"spot_type,omitempty"`
	ClassID          string `json:"class_id,omitempty"`
	Class            string `json:"class,omitempty"`
	Date             string `json:"date,omitempty"`
	StartTime        string `json:"start_time,omitempty"`
	Location         string `json:"location,omitempty"`
	ForGuest         bool   `json:"for_guest,omitempty"`
}

func toJSONReservation(r Reservation) jsonReservation {
	j := jsonReservation{ID: r.ID, Status: r.Status, Type: r.ReservationType, WaitlistPosition: r.WaitlistPosition, ForGuest: r.ForGuest()}
	if r.Spot != nil {
		j.Spot, j.SpotType = r.Spot.Name, r.Spot.SpotType.Name
	}
	if r.ClassSession != nil {
		j.ClassID, j.Class = r.ClassSession.ID, r.ClassSession.Name
		j.Date, j.StartTime = r.ClassSession.StartDate, r.ClassSession.StartTime
		j.Location = r.ClassSession.Location.Name
	}
	return j
}

// guestNote is ", for a guest" for a reservation the account booked for
// someone else, for the human-readable reservation lines.
func guestNote(r *Reservation) string {
	if r.ForGuest() {
		return ", for a guest"
	}
	return ""
}

func toJSONReservations(rs []Reservation) []jsonReservation {
	out := make([]jsonReservation, 0, len(rs))
	for _, r := range rs {
		out = append(out, toJSONReservation(r))
	}
	return out
}

func cmdReservations(c *Client, jsonOut bool) {
	rs, err := c.Reservations(true)
	if err != nil {
		die(err)
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(toJSONReservations(rs)); err != nil {
			die(err)
		}
		return
	}
	if len(rs) == 0 {
		fmt.Println("No upcoming reservations.")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RESERVATION\tDATE\tTIME\tCLASS\tLOCATION\tSPOT\tTYPE\tSTATUS")
	for _, r := range rs {
		date, tm, name, loc := "-", "-", "-", "-"
		if cs := r.ClassSession; cs != nil {
			date, tm, name, loc = cs.StartDate, fmtClock(cs.StartTime), truncate(cs.Name, 40), cs.Location.Name
		}
		spot := "-"
		if r.Spot != nil {
			spot = r.Spot.Name
		}
		typ := r.ReservationType
		if r.WaitlistPosition != nil {
			typ = fmt.Sprintf("%s (#%d)", typ, *r.WaitlistPosition)
		}
		if r.ForGuest() {
			typ += " · guest"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, date, tm, name, loc, spot, typ, r.Status)
	}
	w.Flush()
}

// ---------- credits ----------

func fmtExpiration(iso *string) string {
	if iso == nil || *iso == "" {
		return "never"
	}
	if t, err := time.Parse(time.RFC3339, *iso); err == nil {
		return t.Format("Jan 2, 2006")
	}
	return *iso
}

func fmtUsage(remaining, limit *int) string {
	switch {
	case limit == nil:
		return "unlimited"
	case *limit == 0:
		return "-"
	case remaining == nil:
		return fmt.Sprintf("?/%d", *limit)
	default:
		return fmt.Sprintf("%d/%d", *remaining, *limit)
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// loadCredits fetches memberships and class credits. With all=false only
// spendable entries are kept (active memberships; unexpired credits with a
// remaining balance). Credits come back most relevant first: spendable
// before expired, soonest expiry first, entries that never expire last.
func loadCredits(c *Client, all bool) ([]Membership, []Credit, error) {
	memberships, err := c.Memberships()
	if err != nil {
		return nil, nil, err
	}
	credits, err := c.Credits()
	if err != nil {
		return nil, nil, err
	}

	if !all {
		var ms []Membership
		for _, m := range memberships {
			if m.IsActive {
				ms = append(ms, m)
			}
		}
		memberships = ms
		var cs []Credit
		for _, cr := range credits {
			if !cr.IsExpired && cr.CreditsRemaining > 0 {
				cs = append(cs, cr)
			}
		}
		credits = cs
	}
	sort.SliceStable(credits, func(i, j int) bool {
		a, b := credits[i], credits[j]
		au, bu := a.IsExpired || a.CreditsRemaining == 0, b.IsExpired || b.CreditsRemaining == 0
		if au != bu {
			return !au
		}
		if (a.Expiration == nil) != (b.Expiration == nil) {
			return b.Expiration == nil
		}
		if a.Expiration != nil && *a.Expiration != *b.Expiration {
			return *a.Expiration < *b.Expiration
		}
		return a.Name < b.Name
	})
	return memberships, credits, nil
}

// cmdCredits shows what the account can pay for classes with: active
// memberships and class-credit packs. By default only entries that can still
// be spent are shown; -all includes expired/used-up/inactive ones.
func cmdCredits(c *Client, all, jsonOut bool) {
	memberships, credits, err := loadCredits(c, all)
	if err != nil {
		die(err)
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]any{
			"memberships": memberships,
			"credits":     credits,
		}); err != nil {
			die(err)
		}
		return
	}

	fmt.Println("Memberships")
	if len(memberships) == 0 {
		fmt.Println("  none")
	} else {
		w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  NAME\tUSES LEFT\tGUEST USES\tENDS\tNEXT CHARGE\tSTATUS")
		for _, m := range memberships {
			status := "inactive"
			if m.IsActive {
				status = "active"
			}
			if m.Status != "" {
				status = strings.ToLower(m.Status)
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%s\n",
				truncate(m.Name, 50), fmtUsage(m.RemainingUsageCount, m.CustomerUsageLimit),
				fmtUsage(m.GuestRemainingUsageCount, m.GuestUsageLimit),
				m.EndDate, m.NextChargeDate, status)
		}
		w.Flush()
	}

	fmt.Println("\nClass credits")
	if len(credits) == 0 {
		if all {
			fmt.Println("  none")
		} else {
			fmt.Println("  none with remaining balance (use -all to include expired/used-up)")
		}
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "  TYPE\tREMAINING\tUSED\tGUEST OK\tEXPIRES")
	totals := 0
	for _, cr := range credits {
		expires := fmtExpiration(cr.Expiration)
		if cr.IsExpired {
			expires += " (expired)"
		}
		fmt.Fprintf(w, "  %s\t%d of %d\t%d\t%s\t%s\n",
			truncate(cr.Name, 50), cr.CreditsRemaining, cr.CreditsTotal,
			cr.CreditsUsed, yesNo(cr.IsValidForGuests), expires)
		if !cr.IsExpired {
			totals += cr.CreditsRemaining
		}
	}
	w.Flush()
	fmt.Printf("\n%d spendable credit(s) in total\n", totals)
}

// ---------- buy page ----------

func fmtMoney(amount float64, currency string) string {
	sym := map[string]string{"USD": "$", "CAD": "C$", "GBP": "£", "EUR": "€", "NOK": "kr "}[currency]
	if sym == "" {
		sym = currency + " "
	}
	return fmt.Sprintf("%s%.2f", sym, amount)
}

// fmtInterval renders Mariana Tek interval codes: (MO,1) -> "month",
// (DY,30) -> "30 days".
func fmtInterval(code string, length int) string {
	unit := map[string]string{"DY": "day", "WK": "week", "MO": "month", "YR": "year"}[code]
	if unit == "" {
		unit = strings.ToLower(code)
	}
	if length == 1 {
		return unit
	}
	return fmt.Sprintf("%d %ss", length, unit)
}

// listingEconomics derives how many classes a listing buys, its effective
// per-class price, and human-readable terms. classes is 0 when the listing
// isn't class-denominated (gift cards, retail...).
func listingEconomics(pl *ProductListing) (classes int, perClass float64, terms string) {
	switch pl.ProductType {
	case "credits":
		classes, _ = strconv.Atoi(pl.Attr("Credit Quantity"))
		if n, _ := strconv.Atoi(pl.Attr("Expiration Interval Length")); n > 0 {
			valid := fmtInterval(pl.Attr("Expiration Interval"), n)
			if n == 1 {
				valid = "1 " + valid
			}
			terms = "credits valid " + valid
		}
	case "memberships":
		classes, _ = strconv.Atoi(pl.Attr("Usage Interval Limit"))
		length, _ := strconv.Atoi(pl.Attr("Payment Interval Length"))
		if length == 0 {
			length = 1
		}
		interval := fmtInterval(pl.Attr("Payment Interval"), length)
		if classes > 0 {
			terms = fmt.Sprintf("%d classes per %s", classes, interval)
		} else {
			terms = "unlimited per " + interval
		}
		if n, _ := strconv.Atoi(pl.Attr("Commitment Length")); n > 1 {
			terms += fmt.Sprintf(", %d-%s commitment", n, interval)
		}
	}
	if classes > 0 {
		perClass = pl.DisplayPrice() / float64(classes)
	}
	return classes, perClass, terms
}

func listingGuestOK(pl *ProductListing) string {
	switch pl.ProductType {
	case "credits":
		return yesNo(strings.EqualFold(pl.Attr("Guest Usages Allowed"), "true"))
	case "memberships":
		n, _ := strconv.Atoi(pl.Attr("Guest Usage Interval Limit"))
		return yesNo(n > 0)
	}
	return "-"
}

// jsonListing is the machine-readable buy-page shape of `barrys buy -json`.
type jsonListing struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Section     string  `json:"section"`
	Type        string  `json:"type"`
	Price       float64 `json:"price"`
	Currency    string  `json:"currency"`
	Classes     int     `json:"classes,omitempty"`
	PerClass    float64 `json:"price_per_class,omitempty"`
	Terms       string  `json:"terms,omitempty"`
	GuestOK     string  `json:"guest_ok"`
	InStock     bool    `json:"in_stock"`
	Description string  `json:"description,omitempty"`
}

func toJSONListings(sections []BuyPageSection) []jsonListing {
	var out []jsonListing
	for _, s := range sections {
		for i := range s.ProductListings {
			pl := &s.ProductListings[i]
			classes, per, terms := listingEconomics(pl)
			out = append(out, jsonListing{
				ID: pl.ID, Name: pl.Name, Section: s.Name, Type: pl.ProductType,
				Price: pl.DisplayPrice(), Currency: pl.CurrencyCode,
				Classes: classes, PerClass: math.Round(per*100) / 100, Terms: terms,
				GuestOK: listingGuestOK(pl), InStock: pl.IsInStock,
				Description: pl.Description,
			})
		}
	}
	return out
}

// filterBuySections keeps only class-denominated offerings (class packages
// and memberships) unless all is set.
func filterBuySections(sections []BuyPageSection, all bool) []BuyPageSection {
	if all {
		return sections
	}
	var keep []BuyPageSection
	for _, s := range sections {
		var ls []ProductListing
		for _, pl := range s.ProductListings {
			if pl.ProductType == "credits" || pl.ProductType == "memberships" {
				ls = append(ls, pl)
			}
		}
		if len(ls) > 0 {
			keep = append(keep, BuyPageSection{Name: s.Name, ProductListings: ls})
		}
	}
	return keep
}

// cmdBuy shows what is for sale at a location. By default only the
// class-denominated offerings (class packages and memberships); -all adds
// every section (gift cards, promos, ...).
func cmdBuy(c *Client, locationID string, all, jsonOut bool) {
	sections, err := c.BuyPage(locationID)
	if err != nil {
		die(err)
	}
	sections = filterBuySections(sections, all)
	if len(sections) == 0 {
		fmt.Println("Nothing for sale at this location.")
		return
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(toJSONListings(sections)); err != nil {
			die(err)
		}
		return
	}

	for si, s := range sections {
		if si > 0 {
			fmt.Println()
		}
		fmt.Println(s.Name)
		w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  NAME\tPRICE\tCLASSES\tPER CLASS\tTERMS\tGUEST OK")
		for i := range s.ProductListings {
			pl := &s.ProductListings[i]
			classes, per, terms := listingEconomics(pl)
			classesStr, perStr := "-", "-"
			if classes > 0 {
				classesStr = strconv.Itoa(classes)
				perStr = fmtMoney(per, pl.CurrencyCode)
			}
			name := pl.Name
			if !pl.IsInStock {
				name += " (sold out)"
			}
			if terms == "" {
				terms = "-"
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%s\t%s\n",
				truncate(name, 52), fmtMoney(pl.DisplayPrice(), pl.CurrencyCode),
				classesStr, perStr, terms, listingGuestOK(pl))
		}
		w.Flush()
	}
}

// ---------- recommend ----------

const daysPerMonth = 30.44 // average Gregorian month

// recPackage is a purchasable class pack: qty credits for price, which must
// be used within validMonths (0 = never expires).
type recPackage struct {
	Name        string
	Price       float64
	Qty         int
	PerClass    float64
	ValidMonths float64
}

// recMembership is a recurring plan normalized to calendar months.
type recMembership struct {
	Name          string
	Price         float64 // per billing interval
	IntervalDays  float64
	ClassesPerMo  float64
	MonthlyPrice  float64
	ClassesPerInt int
}

type recOption struct {
	Label    string  `json:"label"`
	Kind     string  `json:"kind"` // membership | membership+packages | packages
	Monthly  float64 `json:"monthly_cost"`
	PerClass float64 `json:"cost_per_attended_class"`
	Notes    string  `json:"notes"`
}

func intervalDays(code string, length int) float64 {
	if length == 0 {
		length = 1
	}
	per := map[string]float64{"DY": 1, "WK": 7, "MO": daysPerMonth, "YR": 365.25}[code]
	if per == 0 {
		per = daysPerMonth
	}
	return per * float64(length)
}

// bestPackage returns the cheapest per-class pack whose credits can be used
// up at the given classes/month rate before they expire.
func bestPackage(packs []recPackage, rate float64) *recPackage {
	var best *recPackage
	for i := range packs {
		p := &packs[i]
		if p.ValidMonths > 0 && float64(p.Qty) > rate*p.ValidMonths {
			continue // would expire unused
		}
		if best == nil || p.PerClass < best.PerClass {
			best = p
		}
	}
	if best == nil { // even the smallest pack outlives the rate; least-risk fallback
		for i := range packs {
			if best == nil || packs[i].Qty < best.Qty {
				best = &packs[i]
			}
		}
	}
	return best
}

// recAttendance is one check-in counting window.
type recAttendance struct {
	Label string
	Days  int
	Count int
}

// recResult is everything cmdRecommend prints, and what the probe checks.
type recResult struct {
	Windows    []recAttendance
	Penalties  int
	Forgiven   int
	Rate       float64 // estimated classes per month
	Basis      string  // window label the rate came from
	Currency   string
	Packs      []recPackage
	Options    []recOption // cheapest first; empty when Rate == 0
	LocationID string
}

func (r *recResult) rateOf(i int) float64 {
	return float64(r.Windows[i].Count) / (float64(r.Windows[i].Days) / daysPerMonth)
}

// payload is the JSON shape emitted by `barrys recommend -json`.
func (r *recResult) payload() map[string]any {
	type jw struct {
		Label   string  `json:"label"`
		Count   int     `json:"checked_in"`
		PerMo   float64 `json:"per_month"`
		Primary bool    `json:"used_for_recommendation"`
	}
	ws := make([]jw, len(r.Windows))
	for i, w := range r.Windows {
		ws[i] = jw{w.Label, w.Count, math.Round(r.rateOf(i)*10) / 10, w.Label == r.Basis}
	}
	out := map[string]any{
		"assumption":     "no existing credits or membership on the account",
		"attendance":     ws,
		"estimated_rate": math.Round(r.Rate*10) / 10,
		"penalty_events": r.Penalties,
		"currency":       r.Currency,
		"options":        r.Options,
		"location_id":    r.LocationID,
	}
	if len(r.Options) > 0 {
		out["recommendation"] = r.Options[0]
	}
	return out
}

// computeRecommend estimates the account's class cadence from its check-in
// history and prices every way of paying for it at this location, assuming
// no credits or membership are currently held.
func computeRecommend(c *Client, locationID string) (*recResult, error) {
	history, err := c.PastReservations()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	r := &recResult{
		Windows: []recAttendance{
			{"last 4 weeks", 28, 0}, {"last 12 weeks", 84, 0},
			{"last 6 months", 182, 0}, {"last 12 months", 365, 0},
		},
		Currency:   "USD",
		LocationID: locationID,
	}
	for _, res := range history {
		if res.ClassSession == nil {
			continue
		}
		switch {
		case res.Status == "check in":
			age := now.Sub(res.ClassSession.StartDatetime)
			for i := range r.Windows {
				if age <= time.Duration(r.Windows[i].Days)*24*time.Hour && age >= 0 {
					r.Windows[i].Count++
				}
			}
		case strings.HasPrefix(res.Status, "penalty"):
			r.Penalties++
		default: // graced cancels, studio-cancelled classes, ...
			r.Forgiven++
		}
	}

	// Prefer the 12-week rate (current habit, smooths one-off gaps); fall
	// back to longer windows when there is too little recent data.
	r.Rate, r.Basis = r.rateOf(1), r.Windows[1].Label
	if r.Windows[1].Count < 8 {
		r.Rate, r.Basis = r.rateOf(2), r.Windows[2].Label
	}
	if r.Rate == 0 {
		r.Rate, r.Basis = r.rateOf(3), r.Windows[3].Label
	}

	sections, err := c.BuyPage(locationID)
	if err != nil {
		return nil, err
	}
	var plans []recMembership
	for _, s := range sections {
		for i := range s.ProductListings {
			pl := &s.ProductListings[i]
			if pl.CurrencyCode != "" && (pl.ProductType == "credits" || pl.ProductType == "memberships") {
				r.Currency = pl.CurrencyCode
			}
			switch {
			case pl.ProductType == "credits" && s.Name == "Class Packages":
				qty, _ := strconv.Atoi(pl.Attr("Credit Quantity"))
				if qty == 0 || !pl.IsInStock {
					continue
				}
				expLen, _ := strconv.Atoi(pl.Attr("Expiration Interval Length"))
				validMo := 0.0
				if expLen > 0 {
					validMo = intervalDays(pl.Attr("Expiration Interval"), expLen) / daysPerMonth
				}
				r.Packs = append(r.Packs, recPackage{
					Name: pl.Name, Price: pl.DisplayPrice(), Qty: qty,
					PerClass: pl.DisplayPrice() / float64(qty), ValidMonths: validMo,
				})
			case pl.ProductType == "memberships":
				limit, _ := strconv.Atoi(pl.Attr("Usage Interval Limit"))
				if limit == 0 || !pl.IsInStock {
					continue // unlimited plans can't happen at Barry's; skip oddities
				}
				payLen, _ := strconv.Atoi(pl.Attr("Payment Interval Length"))
				days := intervalDays(pl.Attr("Payment Interval"), payLen)
				plans = append(plans, recMembership{
					Name: pl.Name, Price: pl.DisplayPrice(), IntervalDays: days,
					ClassesPerInt: limit,
					ClassesPerMo:  float64(limit) * daysPerMonth / days,
					MonthlyPrice:  pl.DisplayPrice() * daysPerMonth / days,
				})
			}
		}
	}
	if len(r.Packs) == 0 && len(plans) == 0 {
		return nil, fmt.Errorf("no class packages or memberships for sale at location %s", locationID)
	}

	if r.Rate > 0 {
		for _, m := range plans {
			opt := recOption{Label: m.Name, Kind: "membership"}
			if r.Rate <= m.ClassesPerMo {
				opt.Monthly = m.MonthlyPrice
				opt.Notes = fmt.Sprintf("uses %.0f%% of the %d-class allowance", 100*r.Rate/m.ClassesPerMo, m.ClassesPerInt)
			} else if bp := bestPackage(r.Packs, r.Rate-m.ClassesPerMo); bp != nil {
				over := r.Rate - m.ClassesPerMo
				opt.Kind = "membership+packages"
				opt.Monthly = m.MonthlyPrice + over*bp.PerClass
				opt.Notes = fmt.Sprintf("plus ~%.1f classes/mo from %s", over, bp.Name)
			} else {
				continue
			}
			opt.PerClass = opt.Monthly / r.Rate
			r.Options = append(r.Options, opt)
		}
		if bp := bestPackage(r.Packs, r.Rate); bp != nil {
			r.Options = append(r.Options, recOption{
				Label: bp.Name + " (pay as you go)", Kind: "packages",
				Monthly:  r.Rate * bp.PerClass,
				PerClass: bp.PerClass,
				Notes:    fmt.Sprintf("~%.1f packs per year", r.Rate*12/float64(bp.Qty)),
			})
		}
		sort.SliceStable(r.Options, func(i, j int) bool { return r.Options[i].Monthly < r.Options[j].Monthly })
	}
	return r, nil
}

// cmdRecommend prints computeRecommend's result as JSON or as a table.
func cmdRecommend(c *Client, locationID string, jsonOut bool) {
	r, err := computeRecommend(c, locationID)
	if err != nil {
		die(err)
	}

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r.payload()); err != nil {
			die(err)
		}
		return
	}

	fmt.Println("Attendance (checked-in classes; assumes no credits/membership held)")
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	for i, win := range r.Windows {
		mark := ""
		if win.Label == r.Basis {
			mark = "  ← used for estimate"
		}
		fmt.Fprintf(w, "  %s\t%d\t≈ %.1f/month%s\n", win.Label, win.Count, r.rateOf(i), mark)
	}
	w.Flush()
	if r.Penalties > 0 || r.Forgiven > 0 {
		fmt.Printf("  (not counted: %d late cancels/no-shows, %d forgiven or studio-cancelled)\n", r.Penalties, r.Forgiven)
	}

	if r.Rate == 0 {
		fmt.Println("\nNo attendance in the past year — nothing beats paying per class when you go:")
		if bp := bestPackage(r.Packs, 0.1); bp != nil {
			fmt.Printf("  %s — %s (%s per class)\n", bp.Name, fmtMoney(bp.Price, r.Currency), fmtMoney(bp.PerClass, r.Currency))
		}
		return
	}

	fmt.Printf("\nEstimated cadence: %.1f classes/month (%s)\n\n", r.Rate, r.Basis)
	fmt.Println("Options, cheapest first")
	w = tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "  OPTION\tMONTHLY\tPER CLASS\tNOTES")
	for _, o := range r.Options {
		fmt.Fprintf(w, "  %s\t%s\t%s\t%s\n", truncate(o.Label, 56),
			fmtMoney(o.Monthly, r.Currency), fmtMoney(o.PerClass, r.Currency), o.Notes)
	}
	w.Flush()

	best := r.Options[0]
	fmt.Printf("\nRecommendation: %s — about %s/month (%s per class you actually take)\n",
		best.Label, fmtMoney(best.Monthly, r.Currency), fmtMoney(best.PerClass, r.Currency))
	if len(r.Options) > 1 {
		delta := r.Options[1].Monthly - best.Monthly
		switch {
		case delta < best.Monthly*0.05 && best.Kind != "packages" && r.Options[1].Kind == "packages":
			fmt.Printf("It is only %s/month cheaper than %s, which has no recurring commitment — worth considering if your schedule varies.\n",
				fmtMoney(delta, r.Currency), r.Options[1].Label)
		default:
			fmt.Printf("Next best (%s) would cost ~%s/month more.\n", r.Options[1].Label, fmtMoney(delta, r.Currency))
		}
	}
	if r.Penalties > 0 {
		fmt.Printf("Note: %d late-cancel/no-show events in your history — each costs a fee or a lost credit on any plan.\n", r.Penalties)
	}
}

// ---------- spots ----------

func cmdSpots(c *Client, classID string, jsonOut bool) {
	if classID == "" {
		die(fmt.Errorf("spots needs -class <id>; class IDs are in the schedule output"))
	}
	d, err := c.ClassDetail(classID)
	if err != nil {
		die(err)
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(d.Layout); err != nil {
			die(err)
		}
		return
	}
	fmt.Printf("%s — %s\n", d.Name, classWhen(&d.Class))
	fmt.Printf("Layout: %s\n\n", d.Layout.Name)
	if len(d.Layout.Spots) == 0 {
		fmt.Println("No spot map for this class (spots may only be visible when logged in).")
		return
	}
	for _, g := range groupSpots(d) {
		fmt.Printf("%s — %d/%d free\n", g.Type, len(g.Free), len(g.Free)+len(g.Taken))
		fmt.Printf("  free:  %s\n", strings.Join(g.Free, " "))
		if len(g.Taken) > 0 {
			fmt.Printf("  taken: %s\n", strings.Join(g.Taken, " "))
		}
		fmt.Println()
	}
}

// spotGroup is one spot type's availability within a class.
type spotGroup struct {
	Type string `json:"type"`
	// IsPrimary: primary spots are the stations the class is denominated in
	// (treadmills).
	IsPrimary bool     `json:"is_primary"`
	Free      []string `json:"free"`
	Taken     []string `json:"taken"`
}

// groupSpots buckets a class's spots by spot type (primary types first),
// splitting free from taken, each in natural name order (T-2 before T-10).
func groupSpots(d *ClassDetail) []spotGroup {
	byType := map[string][]*Spot{}
	var typeNames []string
	for i := range d.Layout.Spots {
		s := &d.Layout.Spots[i]
		if _, ok := byType[s.SpotType.Name]; !ok {
			typeNames = append(typeNames, s.SpotType.Name)
		}
		byType[s.SpotType.Name] = append(byType[s.SpotType.Name], s)
	}
	sort.SliceStable(typeNames, func(i, j int) bool {
		return byType[typeNames[i]][0].SpotType.IsPrimary && !byType[typeNames[j]][0].SpotType.IsPrimary
	})
	groups := make([]spotGroup, 0, len(typeNames))
	for _, tn := range typeNames {
		spots := byType[tn]
		sort.Slice(spots, func(i, j int) bool { return naturalLess(spots[i].Name, spots[j].Name) })
		g := spotGroup{Type: tn, IsPrimary: spots[0].SpotType.IsPrimary}
		for _, s := range spots {
			if s.IsAvailable {
				g.Free = append(g.Free, s.Name)
			} else {
				g.Taken = append(g.Taken, s.Name)
			}
		}
		groups = append(groups, g)
	}
	return groups
}

// ---------- JSON output ----------

// jsonSpots deliberately omits primary/secondary capacity — the list API
// returns those summed across the whole response (see SpotOptions).
type jsonSpots struct {
	MainOpen         int `json:"main_open"`
	SecondaryOpen    int `json:"secondary_open"`
	StandbyOpen      int `json:"standby_open"`
	StandbyCapacity  int `json:"standby_capacity"`
	WaitlistOpen     int `json:"waitlist_open"`
	WaitlistCapacity int `json:"waitlist_capacity"`
}

type jsonClass struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Date         string    `json:"date"`
	StartTime    string    `json:"start_time"`
	StartsAtUTC  time.Time `json:"starts_at_utc"`
	DurationMin  int       `json:"duration_minutes"`
	Instructors  []string  `json:"instructors"`
	LocationID   string    `json:"location_id"`
	Location     string    `json:"location"`
	Room         string    `json:"room"`
	Timezone     string    `json:"timezone"`
	Capacity     int       `json:"capacity"`
	Available    int       `json:"available"`
	Spots        jsonSpots `json:"spots"`
	LayoutFormat string    `json:"layout_format"`
	// BookingOpens is when booking opens under the account's widest booking
	// window. The membership that pays for the class may open it later, which
	// `book -dry-run` tells.
	BookingOpens string `json:"booking_opens,omitempty"`
	Cancelled    bool   `json:"cancelled"`
	Reserved     bool   `json:"reserved"`
	Waitlisted   bool   `json:"waitlisted"`
	// GuestReserved: the account holds a spot here that it booked for a
	// guest. Reserved stays false unless it also booked one for itself.
	GuestReserved bool `json:"guest_reserved,omitempty"`
}

func printJSON(classes []Class) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(toJSONClasses(classes)); err != nil {
		die(err)
	}
}

// toJSONClasses converts API classes to the machine-readable shape of
// `barrys -json`.
func toJSONClasses(classes []Class) []jsonClass {
	out := make([]jsonClass, 0, len(classes))
	for _, cl := range classes {
		out = append(out, toJSONClass(cl))
	}
	return out
}

func toJSONClass(cl Class) jsonClass {
	var names []string
	for _, in := range cl.Instructors {
		if in.Name != "" {
			names = append(names, in.Name)
		}
	}
	return jsonClass{
		ID:          cl.ID,
		Name:        cl.Name,
		Date:        cl.StartDate,
		StartTime:   cl.StartTime,
		StartsAtUTC: cl.StartDatetime.UTC(),
		DurationMin: cl.ClassType.Duration,
		Instructors: names,
		LocationID:  cl.Location.ID,
		Location:    cl.Location.Name,
		Room:        cl.ClassroomName,
		Timezone:    cl.Location.Timezone,
		Capacity:    cl.Capacity,
		Available:   cl.AvailableSpotCount,
		Spots: jsonSpots{
			MainOpen:         cl.SpotOptions.PrimaryAvailability,
			SecondaryOpen:    cl.SpotOptions.SecondaryAvailability,
			StandbyOpen:      cl.SpotOptions.StandbyAvailability,
			StandbyCapacity:  cl.SpotOptions.StandbyCapacity,
			WaitlistOpen:     cl.SpotOptions.WaitlistAvailability,
			WaitlistCapacity: cl.SpotOptions.WaitlistCapacity,
		},
		LayoutFormat:  cl.LayoutFormat,
		BookingOpens:  cl.BookingStart,
		Cancelled:     cl.IsCancelled,
		Reserved:      cl.IsUserReserved,
		Waitlisted:    cl.IsUserWaitlisted,
		GuestReserved: cl.IsUserGuestReserved,
	}
}

// ---------- locations listing ----------

func printLocations(locs []Location) {
	sort.Slice(locs, func(i, j int) bool {
		if locs[i].Region.Name != locs[j].Region.Name {
			return locs[i].Region.Name < locs[j].Region.Name
		}
		return locs[i].Name < locs[j].Name
	})
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "LOCATION ID\tNAME\tCITY\tREGION (ID)\tTIMEZONE")
	for _, l := range locs {
		if !l.Listed {
			continue
		}
		city := l.City
		if l.StateProvince != "" {
			city += ", " + l.StateProvince
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s (%s)\t%s\n", l.ID, l.Name, city, l.Region.Name, l.Region.ID, l.Timezone)
	}
	w.Flush()
}
