package main

// Preferences are what the person usually wants, kept in preferences.json so
// that nobody has to say it again each time: which studio is theirs, where in
// the room they like to start, and anything else an assistant should keep in
// mind. The file holds no login and nothing secret.
//
// The CLI itself acts on two things in it:
//
//   - home_studio is the studio of every command that is not given -location
//     (the schedule, buy, recommend, probe), and its timezone decides what
//     "today" is when TZ is not set.
//   - start is the order in which book and change-spot try spots when they
//     are not given -spot (chooseSpot).
//
// other_studios and notes are for whoever drives the CLI. It carries them,
// `barrys prefs` prints them, and nothing else reads them.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnvPrefs names a preferences file to read instead of looking for one.
const EnvPrefs = "BARRYS_PREFS"

const prefsFileName = "preferences.json"

// Studio is one Barry's location. Only ID is acted on; Name is there so the
// file can be read by a person, and Timezone so that "today" needs no lookup.
type Studio struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

func (s Studio) String() string {
	out := s.ID
	if s.Name != "" {
		out += " " + s.Name
	}
	if s.Timezone != "" {
		out += " (" + s.Timezone + ")"
	}
	return out
}

type Preferences struct {
	HomeStudio   *Studio  `json:"home_studio,omitempty"`
	OtherStudios []Studio `json:"other_studios,omitempty"`
	// Start is where to start a class, most wanted first: spot names ("T-12")
	// and spot types ("Treadmill", "Floor") in any mix.
	Start []string `json:"start,omitempty"`
	Notes []string `json:"notes,omitempty"`

	// path is the file the preferences came from, "" when there is none.
	path string
}

var errNoStudio = errors.New("no studio chosen: pass -location <id> (barrys -list-locations shows every studio), or set home_studio in " + prefsFileName)

// prefsPath is the preferences file to read, or "" when there is none:
// $BARRYS_PREFS, else preferences.json in the current directory, else beside
// the program. A file named by $BARRYS_PREFS has to exist.
func prefsPath() (string, error) {
	if p := os.Getenv(EnvPrefs); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("%s: %w", EnvPrefs, err)
		}
		return p, nil
	}
	candidates := []string{prefsFileName}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), prefsFileName))
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", nil
}

// loadPreferences reads the preferences file. No file is not an error: the
// result is then empty, and never nil, so callers need no nil checks. A file
// that does not parse, has a field this program does not know, or holds a
// value it cannot use is an error naming the file. A half-read file would
// send someone to the wrong studio or the wrong spot without a word.
func loadPreferences() (*Preferences, error) {
	path, err := prefsPath()
	if err != nil || path == "" {
		return &Preferences{}, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return &Preferences{}, err
	}
	p, err := parsePreferences(b)
	if err != nil {
		return &Preferences{path: path}, fmt.Errorf("%s: %w", path, err)
	}
	p.path = path
	return p, nil
}

func parsePreferences(b []byte) (*Preferences, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	p := &Preferences{}
	if err := dec.Decode(p); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value in the file")
	}
	if p.HomeStudio != nil {
		if err := p.HomeStudio.valid(); err != nil {
			return nil, fmt.Errorf("home_studio: %w", err)
		}
	}
	for i, s := range p.OtherStudios {
		if err := s.valid(); err != nil {
			return nil, fmt.Errorf("other_studios[%d]: %w", i, err)
		}
	}
	for i, s := range p.Start {
		if strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("start[%d] is empty: each entry is a spot name such as T-12 or a spot type such as Treadmill", i)
		}
	}
	return p, nil
}

// valid checks what can be checked without asking Barry's: the ID looks like
// one, and the timezone, when given, is one this program can load.
func (s Studio) valid() error {
	if s.ID == "" {
		return errors.New(`"id" is missing: it is the LOCATION ID that barrys -list-locations prints`)
	}
	if strings.Trim(s.ID, "0123456789") != "" {
		return fmt.Errorf(`"id" is %q, which is not a location ID: those are numbers, printed by barrys -list-locations`, s.ID)
	}
	if s.Timezone != "" {
		if _, err := time.LoadLocation(s.Timezone); err != nil {
			return fmt.Errorf(`"timezone" %q cannot be loaded: %v`, s.Timezone, err)
		}
	}
	return nil
}

// homeID is the home studio's location ID, or "" when none is set.
func (p *Preferences) homeID() string {
	if p == nil || p.HomeStudio == nil {
		return ""
	}
	return p.HomeStudio.ID
}

// applyTimezone makes "today" the home studio's today. An explicit TZ wins,
// because someone set it on purpose. Without either, today is the machine's,
// which on a cloud VM is UTC's and so, in the evening in the Americas,
// already tomorrow.
func (p *Preferences) applyTimezone() {
	if p == nil || p.HomeStudio == nil || p.HomeStudio.Timezone == "" || os.Getenv("TZ") != "" {
		return
	}
	if zone, err := time.LoadLocation(p.HomeStudio.Timezone); err == nil {
		time.Local = zone
	}
}

// todayBasis says where "today" comes from, for `barrys prefs`.
func (p *Preferences) todayBasis() string {
	switch {
	case os.Getenv("TZ") != "":
		return "TZ=" + os.Getenv("TZ")
	case p != nil && p.HomeStudio != nil && p.HomeStudio.Timezone != "":
		return "the home studio's timezone, " + p.HomeStudio.Timezone
	default:
		zone, _ := time.Now().Zone()
		return "this machine's clock, which is on " + zone + "; a home studio with a timezone would decide instead"
	}
}

// checkStudios compares the studios in the preferences with Barry's own list
// and returns what does not match, one line each. A wrong timezone or name is
// reported with the right one, so the fix is a copy.
func (p *Preferences) checkStudios(locs []Location) []string {
	byID := map[string]*Location{}
	for i := range locs {
		byID[locs[i].ID] = &locs[i]
	}
	var problems []string
	check := func(field string, s Studio) {
		l := byID[s.ID]
		switch {
		case l == nil:
			problems = append(problems, fmt.Sprintf("%s: %s is not a location ID Barry's lists (barrys -list-locations)", field, s.ID))
			return
		case !l.Listed:
			problems = append(problems, fmt.Sprintf("%s: %s (%s) is not a studio Barry's lists for booking", field, s.ID, l.Name))
		}
		if s.Name != "" && !strings.EqualFold(s.Name, l.Name) {
			problems = append(problems, fmt.Sprintf("%s: %s is named %q here, but Barry's calls it %q", field, s.ID, s.Name, l.Name))
		}
		if s.Timezone != "" && !sameZone(s.Timezone, l.Timezone) {
			problems = append(problems, fmt.Sprintf("%s: %s has timezone %q here, but Barry's says %q", field, s.ID, s.Timezone, l.Timezone))
		}
	}
	if p.HomeStudio != nil {
		check("home_studio", *p.HomeStudio)
		if p.HomeStudio.Timezone == "" {
			if l := byID[p.HomeStudio.ID]; l != nil {
				problems = append(problems, fmt.Sprintf(`home_studio: no "timezone", so "today" is not the studio's; Barry's says %q`, l.Timezone))
			}
		}
	}
	for i, s := range p.OtherStudios {
		check(fmt.Sprintf("other_studios[%d]", i), s)
	}
	return problems
}

// sameZone reports whether two timezone names keep the same time. Barry's
// names its studios' zones by old aliases ("US/Pacific") as often as by the
// current name ("America/Los_Angeles"), and either is right in the file. Two
// zones that agree at four points across the coming year are taken to be the
// same one.
func sameZone(a, b string) bool {
	if a == b {
		return true
	}
	za, erra := time.LoadLocation(a)
	zb, errb := time.LoadLocation(b)
	if erra != nil || errb != nil {
		return false
	}
	now := time.Now()
	for months := 0; months < 12; months += 3 {
		t := now.AddDate(0, months, 0)
		_, offA := t.In(za).Zone()
		_, offB := t.In(zb).Zone()
		if offA != offB {
			return false
		}
	}
	return true
}

// cmdPrefs prints the preferences as this program understands them. loadErr
// is what loading them failed with, if it did. With check it also compares
// the studios with Barry's list, which needs the network and no login. It
// exits 1 when the file cannot be used or a check fails.
func cmdPrefs(c *Client, p *Preferences, loadErr error, check, jsonOut bool) {
	if loadErr != nil {
		die(fmt.Errorf("%w\nOnly `barrys prefs` and `barrys -list-locations` will run until this is fixed. README.md describes the file, and %s shows a valid one", loadErr, "preferences.example.json"))
	}
	if jsonOut {
		printPrefsJSON(p)
	} else {
		printPrefs(p)
	}
	if !check || p.path == "" {
		return
	}
	locs, err := c.Locations()
	if err != nil {
		die(fmt.Errorf("could not fetch Barry's studio list to check against: %w", err))
	}
	problems := p.checkStudios(locs)
	out := os.Stdout
	if jsonOut {
		out = os.Stderr // keep stdout pure JSON
	}
	if len(problems) == 0 {
		fmt.Fprintln(out, "\nChecked against Barry's studio list: every studio matches.")
		return
	}
	fmt.Fprintln(out, "\nChecked against Barry's studio list:")
	for _, pr := range problems {
		fmt.Fprintln(out, "  ✗", pr)
	}
	os.Exit(1)
}

func printPrefsJSON(p *Preferences) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(struct {
		File string `json:"file"`
		*Preferences
		Today      string `json:"today"`
		TodayBasis string `json:"today_basis"`
	}{p.path, p, time.Now().Format("2006-01-02"), p.todayBasis()}); err != nil {
		die(err)
	}
}

func printPrefs(p *Preferences) {
	if p.path == "" {
		fmt.Printf("No %s: looked in the current directory and beside this program.\n", prefsFileName)
		fmt.Println("Nothing is assumed without it: the schedule, buy and recommend need -location,")
		fmt.Println("and book takes the first free spot unless it is given -spot.")
		fmt.Printf("Today        %s (%s)\n", time.Now().Format("Mon Jan 2 2006"), p.todayBasis())
		return
	}
	fmt.Printf("Preferences  %s\n", p.path)
	if p.HomeStudio != nil {
		fmt.Printf("Home studio  %s\n", p.HomeStudio)
	} else {
		fmt.Println("Home studio  not set, so the schedule, buy and recommend need -location")
	}
	for i, s := range p.OtherStudios {
		label := "Also goes to"
		if i > 0 {
			label = ""
		}
		fmt.Printf("%-12s %s\n", label, s)
	}
	if len(p.Start) > 0 {
		fmt.Printf("Start        %s, then the first free spot\n", strings.Join(p.Start, ", then "))
	} else {
		fmt.Println("Start        no preference: the first free spot, treadmills first")
	}
	for i, n := range p.Notes {
		label := "Notes"
		if i > 0 {
			label = ""
		}
		fmt.Printf("%-12s %s\n", label, n)
	}
	fmt.Printf("Today        %s (%s)\n", time.Now().Format("Mon Jan 2 2006"), p.todayBasis())
}
