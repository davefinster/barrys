package main

// Preferences are what the person usually wants, kept so that nobody has to
// say it again each time: which studio is theirs, where in the room they like
// to start, and anything else an assistant should keep in mind. They hold no
// login and nothing secret.
//
// They are one JSON document, and it can live in two places:
//
//   - preferences.json, in the current directory or beside the program;
//   - the BARRYS_PREFS environment variable, which holds the same document
//     encoded onto one line. That is for a cloud session: it starts on a new
//     machine every time, and the environment's variables are what carries
//     over. `barrys prefs -env` prints the line.
//
// The file wins when both exist, so a session that started from the variable
// can change a preference by writing the file.
//
// The CLI itself acts on two things in the document:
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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnvPrefs is the environment variable that holds the preferences themselves,
// as encodePreferences writes them.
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

	// source is where the preferences came from: a file's path, or envSource.
	// It is "" when there are none.
	source string
	// envIgnored: $BARRYS_PREFS is set as well, and the file won.
	envIgnored bool
}

// envSource is how preferences from the environment variable are named.
const envSource = "$" + EnvPrefs

var errNoStudio = errors.New("no studio chosen: pass -location <id> (barrys -list-locations shows every studio), or set a home studio in the preferences (barrys prefs)")

// prefsFile is the preferences file to read, or "" when there is none:
// preferences.json in the current directory, else beside the program.
//
// An empty file counts as none. `barrys prefs -json > preferences.json` is
// how preferences held in the environment get written out to be changed, and
// the shell creates that file, empty, before this program starts.
func prefsFile() string {
	candidates := []string{prefsFileName}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), prefsFileName))
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 0 {
			return p
		}
	}
	return ""
}

// loadPreferences reads the preferences: from the file when there is one,
// else from $BARRYS_PREFS. Neither is not an error: the result is then
// empty, and never nil, so callers need no nil checks. Preferences that do
// not parse, have a field this program does not know, or hold a value it
// cannot use are an error naming where they came from. Half-read ones would
// send someone to the wrong studio or the wrong spot without a word.
func loadPreferences() (*Preferences, error) {
	env := strings.TrimSpace(os.Getenv(EnvPrefs))
	if path := prefsFile(); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return &Preferences{}, err
		}
		p, err := parsePreferences(b)
		if err != nil {
			return &Preferences{source: path}, fmt.Errorf("%s: %w", path, err)
		}
		p.source, p.envIgnored = path, env != ""
		return p, nil
	}
	if env == "" {
		return &Preferences{}, nil
	}
	p, err := decodePreferences(env)
	if err != nil {
		return &Preferences{source: envSource}, fmt.Errorf("%s: %w", envSource, err)
	}
	p.source = envSource
	return p, nil
}

// encodePreferences is the document on one line, for an environment
// variable: compact JSON in unpadded URL-safe base64.
//
// It is encoded because the document is full of what a .env file gives
// meaning to (quotes, spaces, #, $, and the apostrophe in "Barry's"), and
// nothing says how the place it is pasted into reads those. Letters, digits,
// - and _ come through anything. It is not encryption, and is not meant as
// any: `barrys prefs` shows what is in it.
func encodePreferences(p *Preferences) (string, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// decodePreferences reads the value of $BARRYS_PREFS. It takes what
// encodePreferences writes, in either base64 alphabet and with or without
// padding, and also the bare JSON document, for someone who exports the
// variable by hand in a shell. One pair of quotes around the value is
// dropped, since some readers of .env files leave them on.
func decodePreferences(value string) (*Preferences, error) {
	value = strings.TrimSpace(value)
	if n := len(value); n >= 2 && (value[0] == '\'' || value[0] == '"') && value[n-1] == value[0] {
		value = strings.TrimSpace(value[1 : n-1])
	}
	if strings.HasPrefix(value, "{") {
		return parsePreferences([]byte(value))
	}
	std := strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimRight(value, "="))
	b, err := base64.RawURLEncoding.DecodeString(std)
	if err != nil {
		return nil, errors.New("its value is not preferences: it should be the line that `barrys prefs -env` prints, whole")
	}
	p, err := parsePreferences(b)
	if err != nil {
		return nil, fmt.Errorf("its value decodes to something that is not preferences (%w): it should be the line that `barrys prefs -env` prints, whole", err)
	}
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
// the studios with Barry's list, which needs the network and no login. With
// envLine it prints only the line that keeps them in an environment's
// variables. It exits 1 when the preferences cannot be used or a check fails.
func cmdPrefs(c *Client, p *Preferences, loadErr error, check, envLine, jsonOut bool) {
	if loadErr != nil {
		die(fmt.Errorf("%w\nOnly `barrys prefs` and `barrys -list-locations` will run until this is fixed. README.md, \"Preferences\", describes them, and %s is a valid file", loadErr, "preferences.example.json"))
	}
	if envLine {
		printPrefsEnvLine(p)
		return
	}
	if jsonOut {
		printPrefsJSON(p)
	} else {
		printPrefs(p)
	}
	if !check || p.source == "" {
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

// printPrefsEnvLine prints the preferences as the one line that keeps them
// in an environment's variables. Only that line goes to stdout, so it can be
// copied whole.
func printPrefsEnvLine(p *Preferences) {
	if p.source == "" {
		die(fmt.Errorf("there are no preferences to print: write %s first", prefsFileName))
	}
	line, err := encodePreferences(p)
	if err != nil {
		die(err)
	}
	fmt.Printf("%s=%s\n", EnvPrefs, line)
	fmt.Fprintf(os.Stderr, "\nThis one line holds the preferences from %s. In an environment's variables it replaces any %s line already there, and sessions started after that begin with them.\n", p.source, EnvPrefs)
}

// printPrefsJSON prints the document itself, so the output is a valid
// preferences.json whichever place the preferences came from.
func printPrefsJSON(p *Preferences) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		die(err)
	}
}

func printPrefs(p *Preferences) {
	if p.source == "" {
		fmt.Printf("No preferences: there is no %s here, and %s is not set.\n", prefsFileName, envSource)
		fmt.Println("Nothing is assumed without them: the schedule, buy and recommend need -location,")
		fmt.Println("and book takes the first free spot unless it is given -spot.")
		fmt.Printf("Today        %s (%s)\n", time.Now().Format("Mon Jan 2 2006"), p.todayBasis())
		return
	}
	switch {
	case p.source == envSource:
		fmt.Printf("Preferences  %s, in the environment's variables\n", envSource)
	case p.envIgnored:
		fmt.Printf("Preferences  %s (%s is set as well, and is not used while this file exists)\n", p.source, envSource)
	default:
		fmt.Printf("Preferences  %s\n", p.source)
	}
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
