package calendar

import (
	"testing"
	"time"
)

func TestParseDateTime(t *testing.T) {
	ny := mustLoc("America/New_York")
	cases := []struct {
		name   string
		value  string
		params map[string]string
		want   time.Time
		allDay bool
	}{
		{"journée entière", "20261103", map[string]string{"VALUE": "DATE"}, time.Date(2026, 11, 3, 0, 0, 0, 0, paris), true},
		{"date sans VALUE", "20261103", nil, time.Date(2026, 11, 3, 0, 0, 0, 0, paris), true},
		{"UTC", "20261103T090000Z", nil, time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC), false},
		{"TZID", "20261103T100000", map[string]string{"TZID": "Europe/Paris"}, time.Date(2026, 11, 3, 10, 0, 0, 0, paris), false},
		{"TZID New York", "20261103T100000", map[string]string{"TZID": "America/New_York"}, time.Date(2026, 11, 3, 10, 0, 0, 0, ny), false},
		{"TZID préfixé", "20261103T100000", map[string]string{"TZID": "/mozilla.org/20070129_1/Europe/Paris"}, time.Date(2026, 11, 3, 10, 0, 0, 0, paris), false},
		{"TZID inconnu", "20261103T100000", map[string]string{"TZID": "Customized Time Zone"}, time.Date(2026, 11, 3, 10, 0, 0, 0, paris), false},
		{"flottante", "20261103T100000", nil, time.Date(2026, 11, 3, 10, 0, 0, 0, paris), false},
	}
	for _, c := range cases {
		got, allDay, err := parseDateTime(c.value, c.params, paris)
		if err != nil {
			t.Errorf("%s : %v", c.name, err)
			continue
		}
		if !got.Equal(c.want) || allDay != c.allDay {
			t.Errorf("%s : %v (journée %v), veut %v (journée %v)", c.name, got, allDay, c.want, c.allDay)
		}
	}
	// Le fuseau de l'événement est gardé : c'est lui qui fixe l'heure murale
	// des occurrences.
	got, _, _ := parseDateTime("20261103T100000", map[string]string{"TZID": "America/New_York"}, paris)
	if got.Location().String() != "America/New_York" {
		t.Errorf("fuseau = %s", got.Location())
	}
	for _, bad := range []string{"", "2026-11-03", "20261303", "20261103T25", "20261103T250000"} {
		if _, _, err := parseDateTime(bad, nil, paris); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

func TestParseDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"PT1H30M":     90 * time.Minute,
		"P1D":         24 * time.Hour,
		"P1W":         7 * 24 * time.Hour,
		"PT45S":       45 * time.Second,
		"+P1DT2H":     26 * time.Hour,
		"P0DT0H30M0S": 30 * time.Minute,
	}
	for in, want := range cases {
		got, err := parseDuration(in)
		if err != nil || got != want {
			t.Errorf("parseDuration(%q) = %v, %v ; veut %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"-PT15M", "", "1H", "PT", "PTH", "P1Y"} {
		if _, err := parseDuration(bad); err == nil {
			t.Errorf("parseDuration(%q) accepté", bad)
		}
	}
}
