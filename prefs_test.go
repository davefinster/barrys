package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParsePreferences(t *testing.T) {
	p, err := parsePreferences([]byte(`{
		"home_studio": {"id": "1001", "name": "Test Studio", "timezone": "US/Pacific"},
		"other_studios": [{"id": "1002"}],
		"start": ["T-12", "Treadmill"],
		"notes": ["Weekday mornings"]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.homeID() != "1001" || len(p.OtherStudios) != 1 || len(p.Start) != 2 || len(p.Notes) != 1 {
		t.Errorf("parsed %+v", p)
	}

	// An empty object is a valid file with nothing set.
	if p, err := parsePreferences([]byte(`{}`)); err != nil || p.homeID() != "" {
		t.Errorf("empty object: %+v, %v", p, err)
	}

	for name, tc := range map[string]struct{ in, want string }{
		"unknown field":    {`{"home_studios": {"id": "1001"}}`, `unknown field "home_studios"`},
		"misspelt start":   {`{"strat": ["T-1"]}`, `unknown field "strat"`},
		"not JSON":         {`home_studio: 1001`, "invalid character"},
		"two values":       {`{} {}`, "more than one JSON value"},
		"no id":            {`{"home_studio": {"name": "Test Studio"}}`, `home_studio: "id" is missing`},
		"a name as id":     {`{"home_studio": {"id": "Test Studio"}}`, "not a location ID"},
		"bad timezone":     {`{"home_studio": {"id": "1001", "timezone": "Mars/Olympus"}}`, `"timezone" "Mars/Olympus" cannot be loaded`},
		"bad other":        {`{"other_studios": [{"id": "1002"}, {"id": ""}]}`, "other_studios[1]"},
		"empty start":      {`{"start": ["T-1", " "]}`, "start[1] is empty"},
		"start not a list": {`{"start": "Treadmill"}`, "cannot unmarshal"},
	} {
		if _, err := parsePreferences([]byte(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one containing %q", name, err, tc.want)
		}
	}
}

// The example in the repository has to stay a file this program accepts.
func TestExamplePreferencesParse(t *testing.T) {
	b, err := os.ReadFile("preferences.example.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePreferences(b)
	if err != nil {
		t.Fatal(err)
	}
	if p.homeID() == "" || p.HomeStudio.Timezone == "" || len(p.Start) == 0 {
		t.Errorf("the example shows no home studio, timezone or start: %+v", p)
	}
}

func TestLoadPreferences(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv(EnvPrefs, "")

	// No file anywhere: empty, not nil, no error.
	p, err := loadPreferences()
	if err != nil || p == nil || p.path != "" || p.homeID() != "" {
		t.Fatalf("no file: %+v, %v", p, err)
	}

	// preferences.json in the current directory.
	if err := os.WriteFile(filepath.Join(dir, prefsFileName), []byte(`{"home_studio": {"id": "1001"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err = loadPreferences(); err != nil || p.homeID() != "1001" || p.path != prefsFileName {
		t.Fatalf("current directory: %+v, %v", p, err)
	}

	// $BARRYS_PREFS wins over it, and has to exist.
	other := filepath.Join(t.TempDir(), "mine.json")
	if err := os.WriteFile(other, []byte(`{"home_studio": {"id": "1002"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefs, other)
	if p, err = loadPreferences(); err != nil || p.homeID() != "1002" {
		t.Fatalf("%s: %+v, %v", EnvPrefs, p, err)
	}
	t.Setenv(EnvPrefs, filepath.Join(dir, "missing.json"))
	if p, err = loadPreferences(); err == nil || p == nil || !strings.Contains(err.Error(), EnvPrefs) {
		t.Fatalf("a missing %s file: %+v, %v", EnvPrefs, p, err)
	}

	// A file that cannot be used is an error that names it, with preferences
	// that are still safe to call.
	t.Setenv(EnvPrefs, "")
	if err := os.WriteFile(filepath.Join(dir, prefsFileName), []byte(`{"home": "1001"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err = loadPreferences()
	if err == nil || !strings.HasPrefix(err.Error(), prefsFileName+": ") || p == nil || p.homeID() != "" {
		t.Fatalf("a bad file: %+v, %v", p, err)
	}
}

func TestApplyTimezone(t *testing.T) {
	saved := time.Local
	defer func() { time.Local = saved }()
	tokyo := &Preferences{HomeStudio: &Studio{ID: "1001", Timezone: "Asia/Tokyo"}}

	// An explicit TZ wins.
	t.Setenv("TZ", "Europe/London")
	time.Local = time.UTC
	tokyo.applyTimezone()
	if time.Local != time.UTC || !strings.HasPrefix(tokyo.todayBasis(), "TZ=Europe/London") {
		t.Errorf("with TZ set: Local %v, basis %q", time.Local, tokyo.todayBasis())
	}

	// Without it, today is the home studio's.
	t.Setenv("TZ", "")
	tokyo.applyTimezone()
	if time.Local.String() != "Asia/Tokyo" || !strings.Contains(tokyo.todayBasis(), "Asia/Tokyo") {
		t.Errorf("without TZ: Local %v, basis %q", time.Local, tokyo.todayBasis())
	}

	// Nothing to go by changes nothing.
	time.Local = time.UTC
	for _, p := range []*Preferences{nil, {}, {HomeStudio: &Studio{ID: "1001"}}} {
		p.applyTimezone()
		if time.Local != time.UTC {
			t.Errorf("%+v changed the timezone to %v", p, time.Local)
		}
	}
}

func TestCheckStudios(t *testing.T) {
	locs := []Location{
		{ID: "1001", Name: "Test Studio", Timezone: "US/Pacific", Listed: true},
		{ID: "1002", Name: "Other Studio", Timezone: "US/Eastern", Listed: true},
		{ID: "1003", Name: "Closed Studio", Timezone: "US/Eastern", Listed: false},
	}
	ok := &Preferences{
		// Another case, and another name for the same zone, are not problems.
		HomeStudio:   &Studio{ID: "1001", Name: "test studio", Timezone: "America/Los_Angeles"},
		OtherStudios: []Studio{{ID: "1002"}},
	}
	if problems := ok.checkStudios(locs); len(problems) != 0 {
		t.Errorf("matching studios reported: %v", problems)
	}

	bad := &Preferences{
		HomeStudio: &Studio{ID: "1001", Name: "Wrong Name", Timezone: "America/Phoenix"},
		OtherStudios: []Studio{
			{ID: "9999"},
			{ID: "1003"},
		},
	}
	got := strings.Join(bad.checkStudios(locs), "\n")
	for _, want := range []string{
		`home_studio: 1001 is named "Wrong Name" here, but Barry's calls it "Test Studio"`,
		`home_studio: 1001 has timezone "America/Phoenix" here, but Barry's says "US/Pacific"`,
		"other_studios[0]: 9999 is not a location ID Barry's lists",
		"other_studios[1]: 1003 (Closed Studio) is not a studio Barry's lists for booking",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("problems lack %q:\n%s", want, got)
		}
	}

	// A home studio with no timezone leaves "today" to the machine: say so,
	// with the value to put in.
	noZone := &Preferences{HomeStudio: &Studio{ID: "1002"}}
	if got := strings.Join(noZone.checkStudios(locs), "\n"); !strings.Contains(got, `no "timezone"`) || !strings.Contains(got, `"US/Eastern"`) {
		t.Errorf("a missing timezone: %q", got)
	}
}

// spotRoom is a class with free T-2, T-10, F-1 and DF-1, and taken T-1 and F-2.
func spotRoom() *ClassDetail {
	d := &ClassDetail{}
	add := func(name, typ string, primary, free bool) {
		s := Spot{ID: "id-" + name, Name: name, IsAvailable: free}
		s.SpotType.Name, s.SpotType.IsPrimary = typ, primary
		d.Layout.Spots = append(d.Layout.Spots, s)
	}
	add("F-2", "Floor", false, false)
	add("T-10", "Treadmill", true, true)
	add("DF-1", "Double Floor", false, true)
	add("T-1", "Treadmill", true, false)
	add("F-1", "Floor", false, true)
	add("T-2", "Treadmill", true, true)
	return d
}

func TestChooseSpotByPreference(t *testing.T) {
	for name, tc := range map[string]struct {
		spot    string
		prefer  []string
		want    string
		wantWhy string
	}{
		"no preference":              {"", nil, "T-2", ""},
		"a named spot":               {"", []string{"T-10"}, "T-10", "preference 1 of 1 (T-10)"},
		"the first one that is free": {"", []string{"T-1", "F-1", "T-2"}, "F-1", "preference 2 of 3 (F-1)"},
		"a type, in natural order":   {"", []string{"Treadmill"}, "T-2", "preference 1 of 1 (Treadmill)"},
		"a type, whatever its case":  {"", []string{" double floor "}, "DF-1", "preference 1 of 1 (double floor)"},
		"a spot, then a type":        {"", []string{"F-2", "Floor"}, "F-1", "preference 2 of 2 (Floor)"},
		"nothing preferred is free":  {"", []string{"T-1", "Bike"}, "T-2", "none of your preferred starts is free (T-1, Bike)"},
		"-spot beats the list":       {"df-1", []string{"Treadmill"}, "DF-1", ""},
	} {
		got, why, err := chooseSpot(spotRoom(), tc.spot, tc.prefer)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.Name != tc.want {
			t.Errorf("%s: picked %s, want %s", name, got.Name, tc.want)
		}
		if tc.wantWhy == "" && why != "" || !strings.Contains(why, tc.wantWhy) {
			t.Errorf("%s: why %q, want %q", name, why, tc.wantWhy)
		}
	}

	// A named spot that is taken is an error, never a fall back to the list.
	if _, _, err := chooseSpot(spotRoom(), "T-1", []string{"Treadmill"}); err == nil || !strings.Contains(err.Error(), "spot T-1 is taken") {
		t.Errorf("a taken -spot: %v", err)
	}
}

// The list reaches a spot change the same way it reaches a booking.
func TestPlanSpotChangeByPreference(t *testing.T) {
	f := newSpotChangeFixture(time.Now().Add(48 * time.Hour))
	var said strings.Builder
	plan, err := planSpotChange(f.client(t), "77", "", "", []string{"Floor"}, func(format string, args ...any) {
		fmt.Fprintf(&said, format, args...)
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.To.Name != "F-1" { // without the list it is T-2, the free treadmill
		t.Errorf("moved to %s, want F-1", plan.To.Name)
	}
	if want := "Moving to    F-1 (Floor) — preference 1 of 1 (Floor)\n"; !strings.Contains(said.String(), want) {
		t.Errorf("progress lacks %q:\n%s", want, said.String())
	}
}
